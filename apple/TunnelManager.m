#import "TunviVPN.h"
#import "TunnelCredential.h"

@import NetworkExtension;

static const int64_t StartupNanos = 50 * NSEC_PER_SEC;

typedef void (^SnapshotReply)(int32_t state, TunviVPNCode code, BOOL verified);
typedef void (^LoadReply)(NETunnelProviderManager *manager, TunviVPNCode code);

static NSString *ProviderIdentifier(void) {
    return [NSBundle.mainBundle objectForInfoDictionaryKey:@"TunviPacketProviderIdentifier"];
}

static BOOL Down(NEVPNStatus status) {
    return status == NEVPNStatusDisconnected || status == NEVPNStatusInvalid;
}

static NSString *Attempt(NETunnelProviderManager *manager) {
    NETunnelProviderProtocol *protocol = (NETunnelProviderProtocol *)manager.protocolConfiguration;
    id value = protocol.providerConfiguration[TunviAttemptKey];
    return TunviValidAttempt(value) ? value : nil;
}

static void LoadOwned(LoadReply reply) {
    NSString *identifier = ProviderIdentifier();
    if (identifier.length == 0) {
        reply(nil, TunviVPNUnsupported);
        return;
    }
    [NETunnelProviderManager loadAllFromPreferencesWithCompletionHandler:
        ^(NSArray<NETunnelProviderManager *> *managers, NSError *error) {
        dispatch_async(dispatch_get_main_queue(), ^{
            if (error != nil) {
                reply(nil, TunviVPNStatusUnavailable);
                return;
            }
            NETunnelProviderManager *owned = nil;
            for (NETunnelProviderManager *manager in managers) {
                NEVPNProtocol *configuration = manager.protocolConfiguration;
                if (![configuration isKindOfClass:NETunnelProviderProtocol.class]) {
                    continue;
                }
                NETunnelProviderProtocol *protocol = (NETunnelProviderProtocol *)configuration;
                if (![protocol.providerBundleIdentifier isEqualToString:identifier]) {
                    continue;
                }
                // Fail closed on duplicates or an unknown configuration using our
                // provider identifier. Never pick one arbitrarily or reconfigure it.
                if (owned != nil || ![TunviOwner isEqual:protocol.providerConfiguration[TunviOwnerKey]] ||
                    Attempt(manager) == nil) {
                    reply(nil, TunviVPNStatusUnavailable);
                    return;
                }
                owned = manager;
            }
            reply(owned, TunviVPNOK);
        });
    }];
}

@interface TunviStart : NSObject
@property(nonatomic, copy) NSString *attempt;
@property(nonatomic, strong) NSData *link;
@property(nonatomic, strong) NSDate *deadline;
@property(nonatomic, strong) NETunnelProviderManager *manager;
@property(nonatomic) BOOL submitted;
@property(nonatomic) BOOL canceled;
@property(nonatomic) BOOL sawActive;
@end

@implementation TunviStart
@end

// All methods and manager callbacks run on the main queue. The OS owns the
// tunnel; this state only tracks app-side permission/start submission and
// fences callbacks. A new app process discovers its own profile from the OS.
@interface TunviManager : NSObject
@property(nonatomic, strong) TunviStart *start;
@property(nonatomic, copy) NSString *cancelAttempt;
@property(nonatomic, copy) NSString *stoppingAttempt;
@property(nonatomic, copy) NSString *clearedAttempt;
@property(nonatomic) TunviVPNCode failure;
@property(nonatomic) NSUInteger epoch;
- (void)query:(SnapshotReply)reply;
- (void)connect:(NSData *)link policy:(int32_t)policy reply:(SnapshotReply)reply;
- (void)stop:(BOOL)cancelOnly reply:(SnapshotReply)reply;
@end

@implementation TunviManager

- (BOOL)revoke:(NSString *)attempt {
    if ([self.clearedAttempt isEqualToString:attempt]) {
        return YES;
    }
    if (!TunviDeleteCredential(attempt)) {
        return NO;
    }
    self.clearedAttempt = attempt;
    return YES;
}

- (void)finishStart:(TunviStart *)attempt code:(TunviVPNCode)code {
    if (self.start != attempt) {
        return;
    }
    self.start = nil;
    if (code != TunviVPNOK) {
        self.failure = code;
    }
}

- (void)stopStart:(TunviStart *)attempt {
    attempt.canceled = YES;
    attempt.link = nil;
    if (attempt.submitted) {
        // Revoke the handoff before asking the OS to stop. If the OS hasn't
        // launched the provider yet it cannot start using this attempt.
        [self revoke:attempt.attempt];
        self.stoppingAttempt = attempt.attempt;
        [attempt.manager.connection stopVPNTunnel];
    }
}

- (void)persistStart:(TunviStart *)attempt manager:(NETunnelProviderManager *)manager {
    manager = manager ?: [NETunnelProviderManager new];
    NETunnelProviderProtocol *protocol = [NETunnelProviderProtocol new];
    protocol.providerBundleIdentifier = ProviderIdentifier();
    protocol.serverAddress = @"Tunvi"; // Display only; never persist a profile or its host.
    protocol.providerConfiguration = @{
        TunviOwnerKey: TunviOwner,
        TunviAttemptKey: attempt.attempt,
    };
    protocol.includeAllNetworks = YES;
    protocol.excludeLocalNetworks = NO;
    if (@available(iOS 16.4, macOS 13.3, *)) {
        protocol.excludeAPNs = NO;
        protocol.excludeCellularServices = NO;
    }
    if (@available(iOS 17.4, macOS 14.4, *)) {
        protocol.excludeDeviceCommunication = NO;
    }
    manager.protocolConfiguration = protocol;
    manager.localizedDescription = @"Tunvi";
    manager.enabled = YES;
    manager.onDemandEnabled = NO;
    manager.onDemandRules = nil;
    [manager saveToPreferencesWithCompletionHandler:^(NSError *error) {
        if (self.start != attempt || attempt.canceled || attempt.deadline.timeIntervalSinceNow <= 0) {
            [self finishStart:attempt code:attempt.canceled ? TunviVPNOK : TunviVPNTimeout];
            return;
        }
        if (error != nil) {
            [self finishStart:attempt code:TunviVPNPermissionDenied];
            return;
        }
        LoadOwned(^(NETunnelProviderManager *fresh, TunviVPNCode code) {
            if (self.start != attempt || attempt.canceled || attempt.deadline.timeIntervalSinceNow <= 0) {
                [self finishStart:attempt code:attempt.canceled ? TunviVPNOK : TunviVPNTimeout];
                return;
            }
            if (code != TunviVPNOK || ![Attempt(fresh) isEqualToString:attempt.attempt] ||
                !Down(fresh.connection.status) || !fresh.enabled ||
                ![fresh.connection isKindOfClass:NETunnelProviderSession.class]) {
                [self finishStart:attempt code:TunviVPNConnectFailed];
                return;
            }
            if (!TunviStoreCredential(attempt.attempt, attempt.link)) {
                [self finishStart:attempt code:TunviVPNPermissionDenied];
                return;
            }
            attempt.link = nil;
            NETunnelProviderSession *session = (NETunnelProviderSession *)fresh.connection;
            attempt.manager = fresh;
            BOOL started = [session startTunnelWithOptions:@{
                TunviAttemptKey: attempt.attempt,
                TunviDeadlineKey: @(attempt.deadline.timeIntervalSince1970),
            } andReturnError:NULL];
            if (!started) {
                [self revoke:attempt.attempt];
                [self finishStart:attempt code:TunviVPNConnectFailed];
                return;
            }
            attempt.submitted = YES;
        });
    }];
}

- (void)connect:(NSData *)link policy:(int32_t)policy reply:(SnapshotReply)reply {
    if (link.length == 0 || link.length > TunviVPNMaxProfileBytes) {
        reply(-1, TunviVPNInvalidProfile, NO);
        return;
    }
    // This provider implements only strict full routing; do not downgrade an
    // explicit opt-in request or bring up a weaker tunnel.
    if (policy != 0) {
        reply(-1, TunviVPNUnsupported, NO);
        return;
    }
    if (self.start != nil || self.stoppingAttempt != nil) {
        reply(-1, TunviVPNBusy, NO);
        return;
    }
    self.failure = TunviVPNOK;
    self.epoch++;
    TunviStart *attempt = [TunviStart new];
    attempt.attempt = NSUUID.UUID.UUIDString;
    attempt.link = link;
    attempt.deadline = [NSDate dateWithTimeIntervalSinceNow:(double)StartupNanos / NSEC_PER_SEC];
    self.start = attempt;
    self.cancelAttempt = attempt.attempt;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, StartupNanos), dispatch_get_main_queue(), ^{
        if (self.start == attempt && !attempt.canceled) {
            NEVPNStatus status = attempt.manager.connection.status;
            if (attempt.submitted && (status == NEVPNStatusConnected || status == NEVPNStatusReasserting)) {
                // The provider independently verified startup. The app need
                // not be polling for a tunnel it started to remain active.
                [self finishStart:attempt code:TunviVPNOK];
                return;
            }
            self.failure = TunviVPNTimeout;
            self.epoch++;
            [self stopStart:attempt];
        }
    });
    LoadOwned(^(NETunnelProviderManager *manager, TunviVPNCode code) {
        if (self.start != attempt || attempt.canceled) {
            [self finishStart:attempt code:TunviVPNOK];
            reply(-1, TunviVPNOK, NO);
            return;
        }
        if (attempt.deadline.timeIntervalSinceNow <= 0) {
            [self finishStart:attempt code:TunviVPNTimeout];
            reply(-1, TunviVPNTimeout, NO);
            return;
        }
        if (code != TunviVPNOK || (manager != nil && !Down(manager.connection.status))) {
            [self finishStart:attempt code:TunviVPNOK];
            reply(-1, code != TunviVPNOK ? code : TunviVPNBusy, NO);
            return;
        }
        if (!TunviClearCredentials()) {
            [self finishStart:attempt code:TunviVPNOK];
            reply(-1, TunviVPNPermissionDenied, NO);
            return;
        }
        [self persistStart:attempt manager:manager];
        reply(-1, TunviVPNOK, NO);
    });
}

- (void)query:(SnapshotReply)reply {
    TunviStart *start = self.start;
    if (start != nil && !start.submitted) {
        reply(start.canceled ? TunviVPNDisconnecting : TunviVPNAwaitingPermission, TunviVPNOK, NO);
        return;
    }
    NSUInteger epoch = self.epoch;
    LoadOwned(^(NETunnelProviderManager *manager, TunviVPNCode code) {
        if (code != TunviVPNOK || epoch != self.epoch ||
            (start != nil && ![Attempt(manager) isEqualToString:start.attempt])) {
            reply(-1, code != TunviVPNOK ? code : TunviVPNStatusUnavailable, NO);
            return;
        }
        NETunnelProviderSession *connection = (NETunnelProviderSession *)manager.connection;
        NEVPNStatus status = connection.status;
        NSString *attempt = Attempt(manager);
        if (Down(status)) {
            if (start != nil && !start.canceled && !start.sawActive) {
                // startTunnel may return before the status leaves Disconnected.
                reply(TunviVPNConnecting, TunviVPNOK, NO);
                return;
            }
            if (attempt != nil && ![self revoke:attempt]) {
                reply(-1, TunviVPNCleanupFailed, NO);
                return;
            }
            self.stoppingAttempt = nil;
            [self finishStart:start code:TunviVPNOK];
            TunviVPNCode failure = self.failure;
            if (start != nil && !start.canceled && failure == TunviVPNOK) {
                [connection fetchLastDisconnectErrorWithCompletionHandler:^(NSError *error) {
                    dispatch_async(dispatch_get_main_queue(), ^{
                        if (self.epoch != epoch || !Down(connection.status)) {
                            reply(-1, TunviVPNStatusUnavailable, NO);
                            return;
                        }
                        TunviVPNCode result = TunviVPNConnectFailed;
                        if ([error.domain isEqualToString:TunviTunnelErrorDomain] &&
                            (error.code == TunviVPNProbeFailed || error.code == TunviVPNTimeout)) {
                            result = (TunviVPNCode)error.code;
                        }
                        self.failure = result;
                        reply(TunviVPNFailed, result, NO);
                    });
                }];
                return;
            }
            reply(failure == TunviVPNOK ? TunviVPNIdle : TunviVPNFailed, failure, NO);
            return;
        }
        start.sawActive = YES;
        if ([self.stoppingAttempt isEqualToString:attempt] || start.canceled ||
            status == NEVPNStatusDisconnecting) {
            reply(TunviVPNDisconnecting, TunviVPNOK, NO);
        } else if (status == NEVPNStatusConnecting) {
            if (self.cancelAttempt == nil) {
                self.cancelAttempt = attempt;
            }
            reply(TunviVPNConnecting, TunviVPNOK, NO);
        } else if (status == NEVPNStatusReasserting) {
            reply(TunviVPNReconnecting, TunviVPNOK, NO);
        } else if (status == NEVPNStatusConnected &&
                   [connection isKindOfClass:NETunnelProviderSession.class]) {
            // A connected OS status is not proof that the requested data
            // plane works. The response must be fresh and from this session.
            __block BOOL answered = NO;
            void (^report)(BOOL) = ^(BOOL healthy) {
                if (answered) {
                    return;
                }
                answered = YES;
                if (epoch != self.epoch || connection.status != NEVPNStatusConnected) {
                    reply(-1, TunviVPNStatusUnavailable, NO);
                } else {
                    if (healthy) {
                        [self finishStart:start code:TunviVPNOK];
                    }
                    reply(TunviVPNConnected, TunviVPNOK, healthy);
                }
            };
            NSData *message = [TunviHealthMessage dataUsingEncoding:NSUTF8StringEncoding];
            BOOL accepted = [connection sendProviderMessage:message returnError:NULL
                                            responseHandler:^(NSData *response) {
                dispatch_async(dispatch_get_main_queue(), ^{
                    uint8_t value = 0;
                    if (response.length == 1) {
                        [response getBytes:&value length:1];
                    }
                    report(value == 1);
                });
            }];
            if (accepted) {
                dispatch_after(dispatch_time(DISPATCH_TIME_NOW, NSEC_PER_SEC),
                               dispatch_get_main_queue(), ^{ report(NO); });
            } else {
                report(NO);
            }
        } else {
            reply(-1, TunviVPNStatusUnavailable, NO);
        }
    });
}

- (void)stop:(BOOL)cancelOnly reply:(SnapshotReply)reply {
    self.epoch++;
    NSUInteger epoch = self.epoch;
    TunviStart *start = self.start;
    if (start != nil && (!cancelOnly || [self.cancelAttempt isEqualToString:start.attempt])) {
        [self stopStart:start];
        reply(-1, TunviVPNOK, NO);
        return;
    }
    NSString *target = cancelOnly ? self.cancelAttempt : nil;
    if (cancelOnly && target == nil) {
        reply(-1, TunviVPNOK, NO);
        return;
    }
    LoadOwned(^(NETunnelProviderManager *manager, TunviVPNCode code) {
        if (epoch != self.epoch) {
            reply(-1, TunviVPNBusy, NO);
            return;
        }
        if (code != TunviVPNOK) {
            reply(-1, code, NO);
            return;
        }
        NSString *attempt = Attempt(manager);
        if (manager != nil && (!cancelOnly || [target isEqualToString:attempt])) {
            BOOL deleted = [self revoke:attempt];
            if (!Down(manager.connection.status)) {
                self.stoppingAttempt = attempt;
                [manager.connection stopVPNTunnel];
            }
            reply(-1, deleted ? TunviVPNOK : TunviVPNCleanupFailed, NO);
        } else {
            reply(-1, TunviVPNOK, NO);
        }
    });
}
@end

void TunviVPNRequest(uint64_t requestID, int32_t op, const char *link, int32_t policy,
                     TunviVPNCompletion completion) {
    if (completion == NULL) {
        return;
    }
    @autoreleasepool {
        // Bound and copy the input synchronously; no borrowed Go memory
        // crosses the async operation. Only Keychain persists the bytes.
        size_t length = op == TunviVPNConnect && link != NULL ? strnlen(link, TunviVPNMaxProfileBytes + 1) : 0;
        NSData *credential = length > 0 && length <= TunviVPNMaxProfileBytes ?
            [NSData dataWithBytes:link length:length] : nil;
        dispatch_async(dispatch_get_main_queue(), ^{
            static TunviManager *manager;
            if (manager == nil) {
                manager = [TunviManager new];
            }
            SnapshotReply reply = ^(int32_t state, TunviVPNCode code, BOOL verified) {
                completion(requestID, state, code, verified);
            };
            switch (op) {
                case TunviVPNQuery: [manager query:reply]; break;
                case TunviVPNConnect: [manager connect:credential policy:policy reply:reply]; break;
                case TunviVPNDisconnect: [manager stop:NO reply:reply]; break;
                case TunviVPNCancel: [manager stop:YES reply:reply]; break;
                default: reply(-1, TunviVPNUnsupported, NO); break;
            }
        });
    }
}

//go:build darwin && !ios

#import "TunviVPN.h"
#import "TunnelCredential.h"

@import NetworkExtension;
#if TARGET_OS_OSX
#import "CredentialIPC.h"
#import "SystemExtension.h"
#endif

static const int64_t StartupNanos = 50 * NSEC_PER_SEC;

typedef void (^SnapshotReply)(int32_t state, TunviVPNCode code, BOOL verified);
typedef void (^LoadReply)(NETunnelProviderManager *manager, TunviVPNCode code);

static NSString *ProviderIdentifier(void) {
    id identifier = [NSBundle.mainBundle objectForInfoDictionaryKey:@"TunviPacketProviderIdentifier"];
    return [identifier isEqual:@"io.github.honorens.tunvi.packet"] ? identifier : nil;
}

int32_t TunviVPNAvailable(void) {
    @autoreleasepool {
        NSString *identifier = ProviderIdentifier();
        if (identifier == nil) return 0;
#if TARGET_OS_OSX
        return TunviSystemExtensionAvailable(identifier);
#else
        NSURL *url = [NSBundle.mainBundle.builtInPlugInsURL
            URLByAppendingPathComponent:@"TunviPacketTunnel.appex" isDirectory:YES];
        NSBundle *extension = url == nil ? nil : [NSBundle bundleWithURL:url];
        id group = [NSBundle.mainBundle objectForInfoDictionaryKey:@"TunviKeychainAccessGroup"];
        return [extension.bundleIdentifier isEqualToString:identifier] &&
            [group isEqual:[extension objectForInfoDictionaryKey:@"TunviKeychainAccessGroup"]] &&
            TunviCredentialAvailable();
#endif
    }
}

static void StageCredential(NSString *attempt, NSData *link, void (^reply)(BOOL)) {
#if TARGET_OS_OSX
    TunviCredentialIPCStage(attempt, link, reply);
#else
    reply(TunviStoreCredential(attempt, link));
#endif
}

static void RevokeCredential(NSString *attempt, void (^reply)(BOOL)) {
#if TARGET_OS_OSX
    TunviCredentialIPCRevoke(attempt, reply);
#else
    reply(TunviDeleteCredential(attempt));
#endif
}

static BOOL Down(NEVPNStatus status) {
    return status == NEVPNStatusDisconnected || status == NEVPNStatusInvalid;
}

static NSString *Attempt(NETunnelProviderManager *manager) {
    NEVPNProtocol *configuration = manager.protocolConfiguration;
    if (![configuration isKindOfClass:NETunnelProviderProtocol.class]) return nil;
    NETunnelProviderProtocol *protocol = (NETunnelProviderProtocol *)configuration;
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
@property(nonatomic) NSTimeInterval deadline;
@property(nonatomic) NSTimeInterval handoffExpires;
@property(nonatomic, strong) NETunnelProviderManager *manager;
@property(nonatomic, strong) id activation;
@property(nonatomic) BOOL submitted;
@property(nonatomic) BOOL canceled;
@property(nonatomic) BOOL sawActive;
@property(nonatomic) BOOL revoking;
@property(nonatomic) BOOL revoked;
@property(nonatomic) BOOL stopIssued;
@property(nonatomic) TunviVPNCode failure;
@property(nonatomic) BOOL killSwitch;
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
@property(nonatomic, copy) NSString *verifiedAttempt;
@property(nonatomic) TunviVPNCode failure;
@property(nonatomic) NSUInteger epoch;
@property(nonatomic) BOOL autostart; // of the next connection; iOS only
- (void)query:(SnapshotReply)reply;
- (void)connect:(NSData *)link policy:(int32_t)policy killSwitch:(BOOL)killSwitch reply:(SnapshotReply)reply;
- (void)autostart:(BOOL)on reply:(SnapshotReply)reply;
- (void)stop:(BOOL)cancelOnly reply:(SnapshotReply)reply;
@end

@implementation TunviManager

- (void)finishStart:(TunviStart *)attempt code:(TunviVPNCode)code {
    if (attempt == nil || self.start != attempt) {
        return;
    }
    attempt.activation = nil;
    attempt.link = nil;
    self.start = nil;
    if (code != TunviVPNOK) {
        self.failure = code;
    }
}

- (void)stopStart:(TunviStart *)attempt code:(TunviVPNCode)code {
    attempt.canceled = YES;
    attempt.link = nil;
    if (code != TunviVPNOK) attempt.failure = code;
    if (attempt.activation != nil) {
        // Activation itself can complete later; no preferences or handoff
        // have been touched. The detached callback cannot start a tunnel.
        [self finishStart:attempt code:attempt.failure];
        return;
    }
    if (attempt.handoffExpires == 0 || attempt.revoking || attempt.revoked) return;
    attempt.revoking = YES;
    void (^finishRevoke)(BOOL) = ^(BOOL ok) {
        attempt.revoking = NO;
        attempt.revoked = ok;
        if (ok) self.clearedAttempt = attempt.attempt;
        // Stop even if the credential service is unavailable. Do not
        // confirm rollback until revocation (or bounded expiry) and OS down.
        if (attempt.submitted && !attempt.stopIssued) {
            attempt.stopIssued = YES;
            self.stoppingAttempt = attempt.attempt;
            [attempt.manager.connection stopVPNTunnel];
        }
        if (!attempt.submitted && ok) [self finishStart:attempt code:attempt.failure];
    };
#if TARGET_OS_OSX
    if (TunviMonotonicTime() >= attempt.handoffExpires) {
        finishRevoke(YES); // A staged record is guaranteed to have expired.
        return;
    }
#endif
    RevokeCredential(attempt.attempt, finishRevoke);
}

- (void)persistStart:(TunviStart *)attempt manager:(NETunnelProviderManager *)manager {
    manager = manager ?: [NETunnelProviderManager new];
    NETunnelProviderProtocol *protocol = [NETunnelProviderProtocol new];
    protocol.providerBundleIdentifier = ProviderIdentifier();
    protocol.serverAddress = @"Tunvi"; // Display only; never persist a profile or its host.
    protocol.providerConfiguration = @{
        TunviOwnerKey: TunviOwner,
        TunviAttemptKey: attempt.attempt,
        TunviKillSwitchKey: @(attempt.killSwitch),
        TunviAutostartKey: @(self.autostart),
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
    void (^saved)(NSError *) = ^(NSError *error) {
        if (self.start != attempt || attempt.canceled || TunviMonotonicTime() >= attempt.deadline) {
            [self finishStart:attempt code:attempt.canceled ? attempt.failure : TunviVPNTimeout];
            return;
        }
        if (error != nil) {
            [self finishStart:attempt code:TunviVPNPermissionDenied];
            return;
        }
        LoadOwned(^(NETunnelProviderManager *fresh, TunviVPNCode code) {
            if (self.start != attempt || attempt.canceled || TunviMonotonicTime() >= attempt.deadline) {
                [self finishStart:attempt code:attempt.canceled ? attempt.failure : TunviVPNTimeout];
                return;
            }
            if (code != TunviVPNOK || ![Attempt(fresh) isEqualToString:attempt.attempt] ||
                !Down(fresh.connection.status) || !fresh.enabled ||
                ![fresh.connection isKindOfClass:NETunnelProviderSession.class]) {
                [self finishStart:attempt code:TunviVPNConnectFailed];
                return;
            }
            attempt.manager = fresh;
            // On macOS the transfer request is valid for at most 5 seconds
            // and an accepted stage expires at most 50 seconds after receipt.
            attempt.handoffExpires = TunviMonotonicTime() + 55;
            NSData *link = attempt.link;
            attempt.link = nil;
            StageCredential(attempt.attempt, link, ^(BOOL staged) {
                if (self.start != attempt || attempt.canceled) return;
                if (!staged || TunviMonotonicTime() >= attempt.deadline) {
                    [self stopStart:attempt code:staged ? TunviVPNTimeout : TunviVPNPermissionDenied];
                    return;
                }
                NETunnelProviderSession *session = (NETunnelProviderSession *)fresh.connection;
                BOOL started = Down(session.status) && [session startTunnelWithOptions:@{
                    TunviAttemptKey: attempt.attempt,
                    TunviDeadlineKey: @(attempt.deadline),
                } andReturnError:NULL];
                if (!started) {
                    [self stopStart:attempt code:TunviVPNConnectFailed];
                    return;
                }
                attempt.submitted = YES;
            });
        });
    };
    [manager saveToPreferencesWithCompletionHandler:^(NSError *error) {
        dispatch_async(dispatch_get_main_queue(), ^{ saved(error); });
    }];
}

- (void)connect:(NSData *)link policy:(int32_t)policy killSwitch:(BOOL)killSwitch reply:(SnapshotReply)reply {
    if (link.length == 0 || link.length > TunviVPNMaxProfileBytes || memchr(link.bytes, 0, link.length) != NULL) {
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
    attempt.killSwitch = killSwitch;
    attempt.deadline = TunviMonotonicTime() + (NSTimeInterval)StartupNanos / NSEC_PER_SEC;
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
            self.epoch++;
            [self stopStart:attempt code:TunviVPNTimeout];
        }
    });
    LoadOwned(^(NETunnelProviderManager *manager, TunviVPNCode code) {
        if (self.start != attempt || attempt.canceled) {
            [self finishStart:attempt code:attempt.failure];
            reply(-1, TunviVPNOK, NO);
            return;
        }
        if (TunviMonotonicTime() >= attempt.deadline) {
            [self finishStart:attempt code:TunviVPNTimeout];
            reply(-1, TunviVPNTimeout, NO);
            return;
        }
        if (code != TunviVPNOK || (manager != nil && !Down(manager.connection.status))) {
            [self finishStart:attempt code:TunviVPNOK];
            reply(-1, code != TunviVPNOK ? code : TunviVPNBusy, NO);
            return;
        }
#if TARGET_OS_IOS
        if (!TunviClearCredentials()) {
            [self finishStart:attempt code:TunviVPNOK];
            reply(-1, TunviVPNPermissionDenied, NO);
            return;
        }
        [self persistStart:attempt manager:manager];
#else
        __weak TunviStart *weakAttempt = attempt;
        attempt.activation = TunviActivateSystemExtension(ProviderIdentifier(), ^(TunviVPNCode activationCode) {
            TunviStart *current = weakAttempt;
            if (current == nil || self.start != current || current.canceled) return;
            current.activation = nil;
            if (activationCode != TunviVPNOK || TunviMonotonicTime() >= current.deadline) {
                [self finishStart:current code:activationCode == TunviVPNOK ? TunviVPNTimeout : activationCode];
                return;
            }
            // Preferences may have changed while waiting for approval.
            LoadOwned(^(NETunnelProviderManager *fresh, TunviVPNCode loadCode) {
                if (self.start != current || current.canceled || TunviMonotonicTime() >= current.deadline) {
                    [self finishStart:current code:current.canceled ? current.failure : TunviVPNTimeout];
                } else if (loadCode != TunviVPNOK || (fresh != nil && !Down(fresh.connection.status))) {
                    [self finishStart:current code:loadCode != TunviVPNOK ? loadCode : TunviVPNBusy];
                } else {
                    [self persistStart:current manager:fresh];
                }
            });
        });
#endif
        reply(-1, TunviVPNOK, NO);
    });
}

- (void)query:(SnapshotReply)reply {
    TunviStart *start = self.start;
    if (start != nil && !start.submitted) {
        if (start.canceled) [self stopStart:start code:TunviVPNOK];
        if (self.start != start) {
            reply(self.failure == TunviVPNOK ? TunviVPNIdle : TunviVPNFailed, self.failure, NO);
            return;
        }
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
            if (start != nil && start.canceled && !start.revoked) {
                [self stopStart:start code:TunviVPNOK];
                reply(TunviVPNDisconnecting, TunviVPNOK, NO);
                return;
            }
#if TARGET_OS_IOS
            // On demand iOS starts the tunnel again, with the same credential.
            if (attempt != nil && !manager.onDemandEnabled && ![self.clearedAttempt isEqualToString:attempt] &&
                !TunviDeleteCredential(attempt)) {
                reply(-1, TunviVPNCleanupFailed, NO);
                return;
            }
            if (!manager.onDemandEnabled) self.clearedAttempt = attempt;
#endif
            BOOL loss = [self.verifiedAttempt isEqualToString:attempt] &&
                ![self.stoppingAttempt isEqualToString:attempt];
            self.stoppingAttempt = nil;
            self.verifiedAttempt = nil;
            [self finishStart:start code:start.failure];
            TunviVPNCode failure = self.failure;
            if ((loss || (start != nil && !start.canceled)) && failure == TunviVPNOK) {
                [connection fetchLastDisconnectErrorWithCompletionHandler:^(NSError *error) {
                    dispatch_async(dispatch_get_main_queue(), ^{
                        if (self.epoch != epoch || !Down(connection.status)) {
                            reply(-1, TunviVPNStatusUnavailable, NO);
                            return;
                        }
                        TunviVPNCode result = loss && error == nil ? TunviVPNOK : TunviVPNConnectFailed;
                        if ([error.domain isEqualToString:TunviTunnelErrorDomain]) {
                            switch (error.code) {
                                case TunviVPNInvalidProfile:
                                case TunviVPNUnsupported:
                                case TunviVPNPermissionDenied:
                                case TunviVPNProbeFailed:
                                case TunviVPNTimeout:
                                    result = (TunviVPNCode)error.code;
                                    break;
                                default:
                                    break;
                            }
                        }
                        self.failure = result;
                        reply(result == TunviVPNOK ? TunviVPNIdle : TunviVPNFailed, result, NO);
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
                        if (![self.verifiedAttempt isEqualToString:attempt]) [self keepOnDemand:manager];
                        self.verifiedAttempt = attempt;
                        [self finishStart:start code:TunviVPNOK];
                    }
                    reply(healthy ? TunviVPNConnected : TunviVPNReconnecting, TunviVPNOK, healthy);
                }
            };
            NSData *message = [[TunviHealthMessage stringByAppendingString:attempt]
                dataUsingEncoding:NSUTF8StringEncoding];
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

// Only a connection that has worked is handed over to iOS. Doing it earlier
// would let iOS compete with the start of the app.
- (void)keepOnDemand:(NETunnelProviderManager *)manager {
    NETunnelProviderProtocol *protocol = (NETunnelProviderProtocol *)manager.protocolConfiguration;
    if (manager.onDemandEnabled || ![protocol.providerConfiguration[TunviAutostartKey] isEqual:@YES]) return;
    manager.onDemandRules = @[[NEOnDemandRuleConnect new]];
    manager.onDemandEnabled = YES;
    [manager saveToPreferencesWithCompletionHandler:^(NSError *error) {}];
}

- (void)autostart:(BOOL)on reply:(SnapshotReply)reply {
    self.autostart = on;
    if (on) {
        reply(-1, TunviVPNOK, NO);
        return;
    }
    LoadOwned(^(NETunnelProviderManager *manager, TunviVPNCode code) {
        if (code != TunviVPNOK || !manager.onDemandEnabled) {
            reply(-1, code, NO);
            return;
        }
        [self endOnDemand:manager then:^(BOOL ok) { reply(-1, ok ? TunviVPNOK : TunviVPNPermissionDenied, NO); }];
    });
}

- (void)endOnDemand:(NETunnelProviderManager *)manager then:(void (^)(BOOL ok))then {
    manager.onDemandEnabled = NO;
    manager.onDemandRules = nil;
    [manager saveToPreferencesWithCompletionHandler:^(NSError *error) {
        dispatch_async(dispatch_get_main_queue(), ^{ then(error == nil); });
    }];
}

- (void)stop:(BOOL)cancelOnly reply:(SnapshotReply)reply {
    self.epoch++;
    NSUInteger epoch = self.epoch;
    TunviStart *start = self.start;
    if (start != nil && (!cancelOnly || [self.cancelAttempt isEqualToString:start.attempt])) {
        [self stopStart:start code:TunviVPNOK];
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
        if (manager.onDemandEnabled) {
            // Otherwise iOS connects again right after the stop.
            [self endOnDemand:manager then:^(BOOL ok) {
                if (ok && epoch == self.epoch) [self stop:cancelOnly reply:reply];
                else reply(-1, ok ? TunviVPNBusy : TunviVPNDisconnectFailed, NO);
            }];
            return;
        }
        if (manager != nil && (!cancelOnly || [target isEqualToString:attempt])) {
#if TARGET_OS_IOS
            BOOL deleted = [self.clearedAttempt isEqualToString:attempt] || TunviDeleteCredential(attempt);
            if (deleted) self.clearedAttempt = attempt;
#else
            // Revocation is only needed for an uncommitted handoff. Stop the
            // OS session directly if reattaching to an existing connection;
            // a provider's stop handler discards its in-memory credential.
            BOOL deleted = YES;
#endif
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

void TunviVPNRequest(uint64_t requestID, int32_t op, const char *link, int32_t policy, int32_t enabled,
                     TunviVPNCompletion completion) {
    if (completion == NULL) {
        return;
    }
    @autoreleasepool {
        // Bound and copy the input synchronously; no borrowed Go memory
        // crosses the async operation. No credentials enter NE preferences.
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
                case TunviVPNConnect: [manager connect:credential policy:policy killSwitch:enabled != 0 reply:reply]; break;
                case TunviVPNDisconnect: [manager stop:NO reply:reply]; break;
                case TunviVPNCancel: [manager stop:YES reply:reply]; break;
#if TARGET_OS_IOS
                case TunviVPNAutostart: [manager autostart:enabled != 0 reply:reply]; break;
#endif
                default: reply(-1, TunviVPNUnsupported, NO); break;
            }
        });
    }
}

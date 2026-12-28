//go:build darwin && !ios

#import "CredentialIPC.h"
#import "TunviVPN.h"

#import <os/lock.h>
#import <string.h>
#import <time.h>
#import <xpc/xpc.h>

@import Security;

static NSString *const HostID = @"io.github.honorens.tunvi";
static NSString *const ProviderID = @"io.github.honorens.tunvi.packet";

static const uint64_t RecordLifetime = 50 * NSEC_PER_SEC;
static const uint64_t RequestLifetime = 5 * NSEC_PER_SEC;
static const NSUInteger MaxRecords = 64;
static const NSUInteger MaxPeers = 32;

typedef NS_ENUM(uint64_t, Operation) {
    Bootstrap = 1, Stage, Revoke,
};

static uint64_t Now(void) {
    // Unlike wall clock or uptime, advances across sleep and ignores clock changes.
    return clock_gettime_nsec_np(CLOCK_MONOTONIC_RAW);
}

static NSString *Requirement(NSString *identifier, NSString *team) {
    if (team.length != 10 ||
        [team rangeOfCharacterFromSet:
            [[NSCharacterSet characterSetWithCharactersInString:@"ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"]
                invertedSet]].location != NSNotFound) {
        return nil;
    }
    // Developer ID Application designated requirement, pinned to the exact
    // signing identifier and team. Neither ad hoc nor other Apple-issued
    // signing certificate types satisfy this requirement.
    return [NSString stringWithFormat:
        @"identifier \"%@\" and anchor apple generic"
         " and certificate 1[field.1.2.840.113635.100.6.2.6] exists"
         " and certificate leaf[field.1.2.840.113635.100.6.1.13] exists"
         " and certificate leaf[subject.OU] = \"%@\"", identifier, team];
}

static NSString *SigningTeam(NSString *identifier) {
    SecCodeRef selfCode = NULL;
    SecStaticCodeRef staticCode = NULL;
    CFDictionaryRef info = NULL;
    SecRequirementRef requirement = NULL;
    NSString *team = nil;
    if (SecCodeCopySelf(kSecCSDefaultFlags, &selfCode) == errSecSuccess &&
        SecCodeCopyStaticCode(selfCode, kSecCSDefaultFlags, &staticCode) == errSecSuccess &&
        SecCodeCopySigningInformation(staticCode, kSecCSSigningInformation, &info) == errSecSuccess) {
        id candidate = ((__bridge NSDictionary *)info)[(__bridge NSString *)kSecCodeInfoTeamIdentifier];
        NSString *text = [candidate isKindOfClass:NSString.class] ? Requirement(identifier, candidate) : nil;
        if (text != nil &&
            SecRequirementCreateWithString((__bridge CFStringRef)text, kSecCSDefaultFlags,
                                           &requirement) == errSecSuccess &&
            SecCodeCheckValidity(selfCode, kSecCSDefaultFlags, requirement) == errSecSuccess) {
            team = candidate;
        }
    }
    if (requirement != NULL) CFRelease(requirement);
    if (info != NULL) CFRelease(info);
    if (staticCode != NULL) CFRelease(staticCode);
    if (selfCode != NULL) CFRelease(selfCode);
    return team;
}

static NSString *ServiceName(NSString *team) {
    return [NSString stringWithFormat:@"%@.%@", team, ProviderID];
}

static BOOL HasGroup(NSString *team) {
    SecTaskRef task = SecTaskCreateFromSelf(kCFAllocatorDefault);
    if (task == NULL) return NO;
    id value = CFBridgingRelease(SecTaskCopyValueForEntitlement(
        task, CFSTR("com.apple.security.application-groups"), NULL));
    CFRelease(task);
    return [value isKindOfClass:NSArray.class] &&
        [value containsObject:[NSString stringWithFormat:@"%@.%@", team, HostID]];
}

static NSString *ClientTeam(void) {
    static dispatch_once_t once;
    static NSString *team;
    dispatch_once(&once, ^{
        NSString *candidate = SigningTeam(HostID);
        if (candidate != nil && HasGroup(candidate)) team = candidate;
    });
    return team;
}

BOOL TunviCredentialIPCClientAvailable(void) {
    return ClientTeam() != nil;
}

static dispatch_queue_t ServerQueue(void) {
    static dispatch_once_t once;
    static dispatch_queue_t queue;
    dispatch_once(&once, ^{ queue = dispatch_queue_create("tunvi.credential.server", DISPATCH_QUEUE_SERIAL); });
    return queue;
}

static dispatch_queue_t ClientQueue(void) {
    static dispatch_once_t once;
    static dispatch_queue_t queue;
    dispatch_once(&once, ^{ queue = dispatch_queue_create("tunvi.credential.client", DISPATCH_QUEUE_SERIAL); });
    return queue;
}

static NSUUID *AttemptUUID(id attempt) {
    if (![attempt isKindOfClass:NSString.class] || [attempt length] != 36) return nil;
    return [[NSUUID alloc] initWithUUIDString:attempt];
}

static BOOL ValidProfile(const void *bytes, size_t length) {
    return bytes != NULL && length > 0 && length <= TunviVPNMaxProfileBytes &&
           memchr(bytes, 0, length) == NULL;
}

// No serialization, files, preferences, Keychain, or tunnel messages. The
// provider can claim a record directly while the server handles XPC requests.
@interface TunviCredentialRecord : NSObject
@property(nonatomic, strong) NSData *profile;
@property(nonatomic) uint64_t expires;
@property(nonatomic) BOOL claimed;
@end

@implementation TunviCredentialRecord
@end

static os_unfair_lock RecordsLock = OS_UNFAIR_LOCK_INIT;
static NSMutableDictionary<NSUUID *, TunviCredentialRecord *> *Records;
static dispatch_source_t Reaper;

// Caller holds RecordsLock. Tombstones block an in-flight stage after a
// revoke, and a duplicate stage after a take. Only the UUID is kept.
static void Prune(uint64_t now) {
    for (NSUUID *attempt in Records.allKeys) {
        if (Records[attempt].expires <= now) [Records removeObjectForKey:attempt];
    }
}

// Caller holds RecordsLock. Do not wake an idle system extension on a timer.
static void ScheduleReap(uint64_t now) {
    if (Reaper == NULL) return;
    uint64_t expires = UINT64_MAX;
    for (TunviCredentialRecord *record in Records.objectEnumerator) {
        if (record.expires < expires) expires = record.expires;
    }
    // A short repeating deadline while records are present bounds cleanup
    // latency on waking from sleep (dispatch_time excludes sleep).
    uint64_t remaining = expires > now ? expires - now : 0;
    dispatch_time_t when = expires == UINT64_MAX ? DISPATCH_TIME_FOREVER :
        dispatch_time(DISPATCH_TIME_NOW, MIN(remaining, NSEC_PER_SEC));
    dispatch_source_set_timer(Reaper, when, DISPATCH_TIME_FOREVER, NSEC_PER_SEC / 10);
}

static BOOL UpdateRecord(NSUUID *attempt, NSData *profile, uint64_t requestExpires) {
    os_unfair_lock_lock(&RecordsLock);
    uint64_t now = Now();
    Prune(now);
    TunviCredentialRecord *record = Records[attempt];
    BOOL ok = requestExpires > now && requestExpires - now <= RequestLifetime &&
              (profile == nil || record == nil) && (record != nil || Records.count < MaxRecords);
    if (ok) {
        if (Records == nil) Records = [NSMutableDictionary new];
        if (record == nil) {
            record = [TunviCredentialRecord new];
            Records[attempt] = record;
        }
        record.profile = profile;
        record.claimed = NO;
        record.expires = now + RecordLifetime;
        ScheduleReap(now);
    }
    os_unfair_lock_unlock(&RecordsLock);
    return ok;
}

NSData *TunviCredentialIPCTake(NSString *attempt) {
    NSUUID *uuid = AttemptUUID(attempt);
    if (uuid == nil) return nil;
    os_unfair_lock_lock(&RecordsLock);
    uint64_t now = Now();
    Prune(now);
    TunviCredentialRecord *record = Records[uuid];
    NSData *profile = record.profile;
    if (profile != nil) {
        record.profile = nil;
        record.claimed = YES;
    }
    os_unfair_lock_unlock(&RecordsLock);
    return profile;
}

BOOL TunviCredentialIPCCommit(NSString *attempt) {
    NSUUID *uuid = AttemptUUID(attempt);
    if (uuid == nil) return NO;
    os_unfair_lock_lock(&RecordsLock);
    Prune(Now());
    TunviCredentialRecord *record = Records[uuid];
    BOOL allowed = record.claimed;
    record.claimed = NO;
    os_unfair_lock_unlock(&RecordsLock);
    return allowed;
}

static xpc_object_t Field(xpc_object_t message, const char *key, xpc_type_t type) {
    xpc_object_t value = xpc_dictionary_get_value(message, key);
    return value != NULL && xpc_get_type(value) == type ? value : NULL;
}

static Operation MessageOperation(xpc_object_t message) {
    if (xpc_get_type(message) != XPC_TYPE_DICTIONARY) return 0;
    xpc_object_t op = Field(message, "op", XPC_TYPE_UINT64);
    return op != NULL ? xpc_uint64_get_value(op) : 0;
}

static BOOL ApplyMessage(xpc_object_t message) {
    Operation op = MessageOperation(message);
    if ((op != Stage && op != Revoke) || xpc_dictionary_get_count(message) != (op == Stage ? 4 : 3)) {
        return NO;
    }
    xpc_object_t uuid = Field(message, "attempt", XPC_TYPE_UUID);
    xpc_object_t expires = Field(message, "expires", XPC_TYPE_UINT64);
    if (uuid == NULL || expires == NULL) return NO;

    NSData *profile = nil;
    if (op == Stage) {
        xpc_object_t data = Field(message, "profile", XPC_TYPE_DATA);
        if (data == NULL) return NO;
        size_t length = xpc_data_get_length(data);
        if (length == 0 || length > TunviVPNMaxProfileBytes) return NO;
        const void *bytes = xpc_data_get_bytes_ptr(data);
        if (!ValidProfile(bytes, length)) return NO;
        profile = [[NSData alloc] initWithBytes:bytes length:length];
    }
    NSUUID *attempt = [[NSUUID alloc] initWithUUIDBytes:xpc_uuid_get_bytes(uuid)];
    return UpdateRecord(attempt, profile, xpc_uint64_get_value(expires));
}

// Accepted peers are pinned before activation, not inspected by PID or UID.
// For each connection exactly one request is permitted.
static void ConfigureListener(xpc_connection_t listener, NSString *requirement, xpc_endpoint_t endpoint) {
    __block NSUInteger activePeers = 0;
    xpc_connection_set_event_handler(listener, ^(xpc_object_t event) {
        if (xpc_get_type(event) != XPC_TYPE_CONNECTION) return;
        xpc_connection_t peer = (xpc_connection_t)event;
        if (activePeers >= MaxPeers ||
            xpc_connection_set_peer_code_signing_requirement(peer, requirement.UTF8String) != 0) {
            xpc_connection_cancel(peer);
            return;
        }
        activePeers++;
        __block BOOL handled = NO;
        __weak xpc_connection_t weakPeer = peer;
        xpc_connection_set_target_queue(peer, ServerQueue());
        xpc_connection_set_event_handler(peer, ^(xpc_object_t message) {
            xpc_connection_t sender = weakPeer;
            if (xpc_get_type(message) == XPC_TYPE_ERROR) {
                if (message == XPC_ERROR_CONNECTION_INVALID) activePeers--;
                else if (sender != NULL) xpc_connection_cancel(sender);
                return;
            }
            if (sender == NULL) return;
            if (handled || xpc_get_type(message) != XPC_TYPE_DICTIONARY) {
                xpc_connection_cancel(sender);
                return;
            }
            handled = YES;
            xpc_object_t response = xpc_dictionary_create_reply(message);
            if (response == NULL) {
                xpc_connection_cancel(sender);
                return;
            }
            if (endpoint != NULL) {
                if (MessageOperation(message) != Bootstrap || xpc_dictionary_get_count(message) != 1) {
                    xpc_connection_cancel(sender);
                    return;
                }
                xpc_dictionary_set_value(response, "endpoint", endpoint);
            } else {
                xpc_dictionary_set_bool(response, "ok", ApplyMessage(message));
            }
            xpc_connection_send_message(sender, response);
        });
        xpc_connection_activate(peer);
        dispatch_after(dispatch_time(DISPATCH_TIME_NOW, RequestLifetime), ServerQueue(), ^{
            xpc_connection_t live = weakPeer;
            if (live != NULL) xpc_connection_cancel(live);
        });
    });
}

void TunviCredentialIPCInstallListener(void) {
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        dispatch_async(ServerQueue(), ^{
            NSString *team = SigningTeam(ProviderID);
            if (team == nil || !HasGroup(team)) return;
            NSString *service = ServiceName(team);
            id network = [NSBundle.mainBundle objectForInfoDictionaryKey:@"NetworkExtension"];
            if (![network isKindOfClass:NSDictionary.class] || ![service isEqual:network[@"NEMachServiceName"]]) {
                return;
            }
            NSString *hostRequirement = Requirement(HostID, team);
            static xpc_connection_t listener, transfer;
            transfer = xpc_connection_create(NULL, ServerQueue());
            if (transfer == NULL) return;
            ConfigureListener(transfer, hostRequirement, NULL);
            xpc_connection_activate(transfer);
            xpc_endpoint_t endpoint = xpc_endpoint_create(transfer);
            if (endpoint == NULL) return;
            listener = xpc_connection_create_mach_service(service.UTF8String, ServerQueue(),
                                                           XPC_CONNECTION_MACH_SERVICE_LISTENER);
            if (listener == NULL) return;
            ConfigureListener(listener, hostRequirement, endpoint);
            xpc_connection_activate(listener);

            Reaper = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, ServerQueue());
            dispatch_source_set_event_handler(Reaper, ^{
                os_unfair_lock_lock(&RecordsLock);
                uint64_t now = Now();
                Prune(now);
                ScheduleReap(now);
                os_unfair_lock_unlock(&RecordsLock);
            });
            dispatch_activate(Reaper);
        });
    });
}

@interface TunviCredentialRequest : NSObject
@property(nonatomic, strong) xpc_connection_t connection;
@property(nonatomic, copy) TunviCredentialIPCReply reply;
@property(nonatomic, strong) NSData *profile;
@property(nonatomic, strong) NSUUID *attempt;
@property(nonatomic) Operation op;
@property(nonatomic) uint64_t expires;
- (void)start;
@end

@implementation TunviCredentialRequest

- (void)finish:(BOOL)ok {
    TunviCredentialIPCReply callback = self.reply;
    if (callback == nil) return;
    self.reply = nil;
    self.profile = nil;
    if (self.connection != NULL) {
        xpc_connection_cancel(self.connection);
        self.connection = NULL;
    }
    dispatch_async(dispatch_get_main_queue(), ^{ callback(ok); });
}

- (BOOL)connect:(xpc_connection_t)connection requirement:(NSString *)requirement {
    if (connection == NULL) return NO;
    if (xpc_connection_set_peer_code_signing_requirement(connection, requirement.UTF8String) != 0) {
        // Created connections must be activated before their last release.
        // Never send any messages on this failure path.
        xpc_connection_set_event_handler(connection, ^(xpc_object_t event) { (void)event; });
        xpc_connection_activate(connection);
        xpc_connection_cancel(connection);
        return NO;
    }
    self.connection = connection;
    xpc_connection_set_target_queue(connection, ClientQueue());
    __weak TunviCredentialRequest *weakSelf = self;
    __weak xpc_connection_t weakConnection = connection;
    xpc_connection_set_event_handler(connection, ^(xpc_object_t event) {
        // No server-initiated calls or reconnection are part of the protocol.
        (void)event;
        TunviCredentialRequest *live = weakSelf;
        xpc_connection_t sender = weakConnection;
        if (sender != NULL && live.connection == sender) [live finish:NO];
    });
    xpc_connection_activate(connection);
    return YES;
}

- (void)transferAtEndpoint:(xpc_endpoint_t)endpoint requirement:(NSString *)requirement {
    if (self.reply == nil) return;
    if (Now() >= self.expires) {
        [self finish:NO];
        return;
    }
    // A code-signing requirement authenticates received messages, not an
    // outbound send. Do not send a profile to the rediscoverable Mach name.
    // This endpoint came in an authenticated reply and cannot rebind to
    // another service if the provider exits.
    xpc_connection_t connection = xpc_connection_create_from_endpoint(endpoint);
    if (![self connect:connection requirement:requirement]) {
        [self finish:NO];
        return;
    }
    xpc_object_t request = xpc_dictionary_create_empty();
    uuid_t attempt;
    [self.attempt getUUIDBytes:attempt];
    xpc_dictionary_set_uint64(request, "op", self.op);
    xpc_dictionary_set_uuid(request, "attempt", attempt);
    xpc_dictionary_set_uint64(request, "expires", self.expires);
    if (self.op == Stage) {
        xpc_dictionary_set_data(request, "profile", self.profile.bytes, self.profile.length);
        self.profile = nil;
    }
    xpc_connection_send_message_with_reply(connection, request, ClientQueue(), ^(xpc_object_t response) {
        [self finish:Now() < self.expires && xpc_get_type(response) == XPC_TYPE_DICTIONARY &&
                     xpc_dictionary_get_count(response) == 1 &&
                     Field(response, "ok", XPC_TYPE_BOOL) != NULL &&
                     xpc_dictionary_get_bool(response, "ok")];
    });
}

- (void)start {
    NSString *team = ClientTeam();
    uint64_t now = Now();
    if (team == nil || now >= self.expires) {
        [self finish:NO];
        return;
    }
    NSString *requirement = Requirement(ProviderID, team);
    xpc_connection_t connection = xpc_connection_create_mach_service(ServiceName(team).UTF8String,
                                                     ClientQueue(), XPC_CONNECTION_MACH_SERVICE_PRIVILEGED);
    if (![self connect:connection requirement:requirement]) {
        [self finish:NO];
        return;
    }
    __weak TunviCredentialRequest *weakSelf = self;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, self.expires - now), ClientQueue(), ^{
        [weakSelf finish:NO];
    });
    xpc_object_t request = xpc_dictionary_create_empty();
    xpc_dictionary_set_uint64(request, "op", Bootstrap);
    xpc_connection_send_message_with_reply(connection, request, ClientQueue(), ^(xpc_object_t response) {
        if (self.reply == nil) return;
        xpc_endpoint_t endpoint = xpc_get_type(response) == XPC_TYPE_DICTIONARY &&
                                  xpc_dictionary_get_count(response) == 1 ?
                                  Field(response, "endpoint", XPC_TYPE_ENDPOINT) : NULL;
        if (endpoint == NULL) {
            [self finish:NO];
            return;
        }
        // Ignore the canceled name connection's final error after we switch
        // to the explicitly authenticated, process-bound transfer endpoint.
        self.connection = NULL;
        xpc_connection_cancel(connection);
        [self transferAtEndpoint:endpoint requirement:requirement];
    });
}

@end

static void Submit(Operation op, NSString *attempt, NSData *profile, TunviCredentialIPCReply reply) {
    NSUUID *uuid = AttemptUUID(attempt);
    if (uuid == nil || (op == Stage && (![profile isKindOfClass:NSData.class] ||
                                       !ValidProfile(profile.bytes, profile.length)))) {
        dispatch_async(dispatch_get_main_queue(), ^{ reply(NO); });
        return;
    }
    TunviCredentialRequest *request = [TunviCredentialRequest new];
    request.attempt = uuid;
    request.profile = [profile copy];
    request.op = op;
    request.expires = Now() + RequestLifetime;
    request.reply = reply;
    dispatch_async(ClientQueue(), ^{ [request start]; });
}

void TunviCredentialIPCStage(NSString *attempt, NSData *profile, TunviCredentialIPCReply reply) {
    Submit(Stage, attempt, profile, reply);
}

void TunviCredentialIPCRevoke(NSString *attempt, TunviCredentialIPCReply reply) {
    Submit(Revoke, attempt, nil, reply);
}

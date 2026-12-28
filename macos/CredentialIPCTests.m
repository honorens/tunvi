// Focused wire/schema and state tests, without an installed extension, a
// launchd registration or signing credentials. Compile as a standalone tool.
#import "../cmd/tunvi-app/vpn_credential_ipc_darwin.m"

#include <assert.h>
#include <stdatomic.h>

static xpc_object_t Request(Operation op, NSUUID *attempt, uint64_t expires) {
    xpc_object_t message = xpc_dictionary_create_empty();
    uuid_t bytes;
    [attempt getUUIDBytes:bytes];
    xpc_dictionary_set_uuid(message, "attempt", bytes);
    xpc_dictionary_set_uint64(message, "expires", expires);
    xpc_dictionary_set_uint64(message, "op", op);
    if (op == Stage) {
        const unsigned char payload[] = {1, 2, 3};
        xpc_dictionary_set_data(message, "profile", payload, sizeof(payload));
    }
    return message;
}

static xpc_object_t FreshRequest(Operation op, NSUUID *attempt) {
    return Request(op, attempt, Now() + RequestLifetime);
}

static void TestSchema(void) {
    NSUUID *attempt = NSUUID.UUID;
    assert(!ApplyMessage(xpc_bool_create(true)));
    assert(!ApplyMessage(FreshRequest(Bootstrap, attempt)));
    xpc_object_t malformed = FreshRequest(Stage, attempt);
    xpc_dictionary_set_string(malformed, "op", "2");
    assert(!ApplyMessage(malformed));
    malformed = FreshRequest(Stage, attempt);
    xpc_dictionary_set_string(malformed, "attempt", attempt.UUIDString.UTF8String);
    assert(!ApplyMessage(malformed));
    malformed = FreshRequest(Stage, attempt);
    xpc_dictionary_set_int64(malformed, "expires", (int64_t)Now());
    assert(!ApplyMessage(malformed));
    malformed = FreshRequest(Revoke, attempt);
    xpc_dictionary_set_bool(malformed, "extra", true);
    assert(!ApplyMessage(malformed));
    malformed = FreshRequest(Stage, attempt);
    xpc_dictionary_set_string(malformed, "profile", "1");
    assert(!ApplyMessage(malformed));
    malformed = FreshRequest(Stage, attempt);
    xpc_dictionary_set_data(malformed, "profile", "", 0);
    assert(!ApplyMessage(malformed));
    unsigned char large[TunviVPNMaxProfileBytes + 1];
    memset(large, 1, sizeof(large));
    malformed = FreshRequest(Stage, attempt);
    xpc_dictionary_set_data(malformed, "profile", large, sizeof(large));
    assert(!ApplyMessage(malformed));
    unsigned char nul[] = {1, 0, 3};
    malformed = FreshRequest(Stage, attempt);
    xpc_dictionary_set_data(malformed, "profile", nul, sizeof(nul));
    assert(!ApplyMessage(malformed));
    assert(!ApplyMessage(Request(Stage, attempt, Now() - 1)));
    assert(!ApplyMessage(Request(Stage, attempt, Now() + 2 * RequestLifetime)));
    assert(TunviCredentialIPCTake(attempt.UUIDString) == nil);
    assert(TunviCredentialIPCTake(@"not-a-uuid") == nil);
}

static void TestLifecycle(void) {
    NSUUID *attempt = NSUUID.UUID;
    assert(ApplyMessage(FreshRequest(Stage, attempt)));
    assert(!ApplyMessage(FreshRequest(Stage, attempt)));
    assert(TunviCredentialIPCTake(NSUUID.UUID.UUIDString) == nil);
    __block atomic_uint claims = 0;
    dispatch_apply(16, dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^(size_t iteration) {
        (void)iteration;
        NSData *profile = TunviCredentialIPCTake(attempt.UUIDString.lowercaseString);
        if (profile != nil) {
            assert(profile.length == 3);
            atomic_fetch_add(&claims, 1);
        }
    });
    assert(atomic_load(&claims) == 1);
    assert(TunviCredentialIPCCommit(attempt.UUIDString));
    assert(!TunviCredentialIPCCommit(attempt.UUIDString));
    assert(!ApplyMessage(FreshRequest(Stage, attempt)));
    assert(ApplyMessage(FreshRequest(Revoke, attempt)));

    NSUUID *pending = NSUUID.UUID;
    assert(ApplyMessage(FreshRequest(Revoke, pending)));
    assert(ApplyMessage(FreshRequest(Revoke, pending)));
    assert(!ApplyMessage(FreshRequest(Stage, pending)));
    assert(TunviCredentialIPCTake(pending.UUIDString) == nil);

    NSUUID *staged = NSUUID.UUID;
    assert(ApplyMessage(FreshRequest(Stage, staged)));
    assert(ApplyMessage(FreshRequest(Revoke, staged)));
    assert(TunviCredentialIPCTake(staged.UUIDString) == nil);

    NSUUID *claimed = NSUUID.UUID;
    assert(ApplyMessage(FreshRequest(Stage, claimed)));
    assert(!TunviCredentialIPCCommit(claimed.UUIDString));
    assert(TunviCredentialIPCTake(claimed.UUIDString) != nil);
    assert(ApplyMessage(FreshRequest(Revoke, claimed)));
    assert(!TunviCredentialIPCCommit(claimed.UUIDString));

    NSUUID *expired = NSUUID.UUID;
    assert(ApplyMessage(FreshRequest(Stage, expired)));
    os_unfair_lock_lock(&RecordsLock);
    Records[expired].expires = Now();
    os_unfair_lock_unlock(&RecordsLock);
    assert(TunviCredentialIPCTake(expired.UUIDString) == nil);

    NSUUID *expiredClaim = NSUUID.UUID;
    assert(ApplyMessage(FreshRequest(Stage, expiredClaim)));
    assert(TunviCredentialIPCTake(expiredClaim.UUIDString) != nil);
    os_unfair_lock_lock(&RecordsLock);
    Records[expiredClaim].expires = Now();
    os_unfair_lock_unlock(&RecordsLock);
    assert(!TunviCredentialIPCCommit(expiredClaim.UUIDString));
}

static void TestRequirements(void) {
    assert(Requirement(HostID, @"ABCD1234'\"") == nil);
    assert(Requirement(HostID, @"ABCD1234") == nil);
    assert(Requirement(HostID, @"abcd123456") == nil);
    NSString *host = Requirement(HostID, @"ABCD123456");
    NSString *provider = Requirement(ProviderID, @"ABCD123456");
    assert(![host isEqualToString:provider]);
    for (NSString *text in @[host, provider]) {
        SecRequirementRef requirement = NULL;
        assert(SecRequirementCreateWithString((__bridge CFStringRef)text, kSecCSDefaultFlags,
                                              &requirement) == errSecSuccess);
        CFRelease(requirement);
    }
    assert(SigningTeam(HostID) == nil);
}

static void TestCapacity(void) {
    os_unfair_lock_lock(&RecordsLock);
    [Records removeAllObjects];
    os_unfair_lock_unlock(&RecordsLock);
    NSUUID *first = NSUUID.UUID;
    assert(ApplyMessage(FreshRequest(Stage, first)));
    for (NSUInteger i = 1; i < MaxRecords; i++) {
        assert(ApplyMessage(FreshRequest(Revoke, NSUUID.UUID)));
    }
    assert(!ApplyMessage(FreshRequest(Stage, NSUUID.UUID)));
    // The capacity limit never prevents revoking an existing record.
    assert(ApplyMessage(FreshRequest(Revoke, first)));
    assert(TunviCredentialIPCTake(first.UUIDString) == nil);
}

int main(void) {
    @autoreleasepool {
        TestSchema();
        TestLifecycle();
        TestRequirements();
        TestCapacity();
    }
    return 0;
}

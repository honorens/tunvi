#import "TunnelCredential.h"

@import Security;

NSString *const TunviOwnerKey = @"owner";
NSString *const TunviOwner = @"io.github.honorens.tunvi.packet-v1";
NSString *const TunviAttemptKey = @"attempt";
NSString *const TunviDeadlineKey = @"deadline";
NSString *const TunviHealthMessage = @"tunvi.health.v1";
NSString *const TunviTunnelErrorDomain = @"io.github.honorens.tunvi.packet";

BOOL TunviValidAttempt(id attempt) {
    return [attempt isKindOfClass:NSString.class] && [[NSUUID alloc] initWithUUIDString:attempt] != nil;
}

static NSMutableDictionary *CredentialQuery(NSString *attempt) {
    NSString *group = [NSBundle.mainBundle objectForInfoDictionaryKey:@"TunviKeychainAccessGroup"];
    if (group.length == 0 || [group containsString:@"$("]) {
        return nil;
    }
    NSMutableDictionary *query = [@{
        (__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
        (__bridge id)kSecAttrService: @"io.github.honorens.tunvi.packet-handoff-v1",
        (__bridge id)kSecAttrAccessGroup: group,
        (__bridge id)kSecAttrSynchronizable: @NO,
#if TARGET_OS_OSX
        (__bridge id)kSecUseDataProtectionKeychain: @YES,
#endif
    } mutableCopy];
    if (attempt != nil) {
        query[(__bridge id)kSecAttrAccount] = attempt;
    }
    return query;
}

BOOL TunviStoreCredential(NSString *attempt, NSData *link) {
    if (!TunviValidAttempt(attempt) || link.length == 0) {
        return NO;
    }
    NSMutableDictionary *query = CredentialQuery(attempt);
    if (query == nil) {
        return NO;
    }
    query[(__bridge id)kSecAttrAccessible] = (__bridge id)kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly;
    query[(__bridge id)kSecValueData] = link;
    return SecItemAdd((__bridge CFDictionaryRef)query, NULL) == errSecSuccess;
}

NSData *TunviReadCredential(NSString *attempt) {
    if (!TunviValidAttempt(attempt)) {
        return nil;
    }
    NSMutableDictionary *query = CredentialQuery(attempt);
    if (query == nil) {
        return nil;
    }
    query[(__bridge id)kSecReturnData] = @YES;
    query[(__bridge id)kSecMatchLimit] = (__bridge id)kSecMatchLimitOne;
    CFTypeRef result = NULL;
    if (SecItemCopyMatching((__bridge CFDictionaryRef)query, &result) != errSecSuccess) {
        return nil;
    }
    return CFBridgingRelease(result);
}

static BOOL Delete(NSString *attempt, BOOL allowMissing) {
    NSMutableDictionary *query = CredentialQuery(attempt);
    if (query == nil) {
        return NO;
    }
    OSStatus status = SecItemDelete((__bridge CFDictionaryRef)query);
    return status == errSecSuccess || (allowMissing && status == errSecItemNotFound);
}

BOOL TunviConsumeCredential(NSString *attempt) {
    return TunviValidAttempt(attempt) && Delete(attempt, NO);
}

BOOL TunviDeleteCredential(NSString *attempt) {
    return TunviValidAttempt(attempt) && Delete(attempt, YES);
}

BOOL TunviClearCredentials(void) {
    return Delete(nil, YES);
}

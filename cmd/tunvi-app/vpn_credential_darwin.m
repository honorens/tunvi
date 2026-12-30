//go:build darwin && !ios

#import "TunnelCredential.h"

@import Security;
#include <time.h>

NSString *const TunviOwnerKey = @"owner";
NSString *const TunviOwner = @"io.github.honorens.tunvi.packet-v1";
NSString *const TunviAttemptKey = @"attempt";
NSString *const TunviDeadlineKey = @"deadline";
NSString *const TunviKillSwitchKey = @"killSwitch";
NSString *const TunviAutostartKey = @"autostart";
NSString *const TunviHealthMessage = @"tunvi.health.v2:";
NSString *const TunviTunnelErrorDomain = @"io.github.honorens.tunvi.packet";

BOOL TunviValidAttempt(id attempt) {
    return [attempt isKindOfClass:NSString.class] && [attempt length] == 36 &&
        [[NSUUID alloc] initWithUUIDString:attempt] != nil;
}

NSTimeInterval TunviMonotonicTime(void) {
    return (NSTimeInterval)clock_gettime_nsec_np(CLOCK_MONOTONIC_RAW) / NSEC_PER_SEC;
}

#if TARGET_OS_IOS
static NSMutableDictionary *CredentialQuery(NSString *attempt) {
    id group = [NSBundle.mainBundle objectForInfoDictionaryKey:@"TunviKeychainAccessGroup"];
    if (![group isKindOfClass:NSString.class] ||
        ![group hasSuffix:@".io.github.honorens.tunvi.vpn"] || [group containsString:@"$("]) {
        return nil;
    }
    NSMutableDictionary *query = [@{
        (__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
        (__bridge id)kSecAttrService: @"io.github.honorens.tunvi.packet-handoff-v1",
        (__bridge id)kSecAttrAccessGroup: group,
        (__bridge id)kSecAttrSynchronizable: @NO,
    } mutableCopy];
    if (attempt != nil) {
        query[(__bridge id)kSecAttrAccount] = attempt;
    }
    return query;
}

BOOL TunviCredentialAvailable(void) {
    // Query an impossible account without modifying Keychain data. iOS does
    // not expose SecTask entitlement inspection to apps.
    NSDictionary *query = CredentialQuery(@"capability-probe");
    if (query == nil) return NO;
    OSStatus status = SecItemCopyMatching((__bridge CFDictionaryRef)query, NULL);
    return status == errSecItemNotFound || status == errSecSuccess || status == errSecInteractionNotAllowed;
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
#endif

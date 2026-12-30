#pragma once

@import Foundation;

extern NSString *const TunviOwnerKey;
extern NSString *const TunviOwner;
extern NSString *const TunviAttemptKey;
extern NSString *const TunviDeadlineKey;
extern NSString *const TunviKillSwitchKey;
extern NSString *const TunviAutostartKey;
extern NSString *const TunviHealthMessage;
extern NSString *const TunviTunnelErrorDomain;

BOOL TunviValidAttempt(id attempt);
NSTimeInterval TunviMonotonicTime(void);
#if TARGET_OS_IOS
BOOL TunviCredentialAvailable(void);
BOOL TunviStoreCredential(NSString *attempt, NSData *link);
NSData *TunviReadCredential(NSString *attempt);
BOOL TunviConsumeCredential(NSString *attempt);
BOOL TunviDeleteCredential(NSString *attempt);
BOOL TunviClearCredentials(void);
#endif

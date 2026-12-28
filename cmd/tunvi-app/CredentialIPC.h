#pragma once

@import Foundation;

NS_ASSUME_NONNULL_BEGIN

typedef void (^TunviCredentialIPCReply)(BOOL ok);

// Call once at system-extension launch after startSystemExtensionMode.
// Listener setup runs off-main; invalid signing/configuration leaves it closed.
void TunviCredentialIPCInstallListener(void);

// The host is Developer ID signed and has the expected IPC group.
BOOL TunviCredentialIPCClientAvailable(void);

// Use a fresh UUID for each start. Copies the profile before returning. Call
// startTunnel only after YES and pass only the UUID (not the profile) to NE.
// Stage and revoke complete exactly once, asynchronously on the main queue.
void TunviCredentialIPCStage(NSString *attempt, NSData *profile, TunviCredentialIPCReply reply);

// A YES idempotently revokes an unclaimed profile and fences concurrent
// staging of this attempt. It cannot recall bytes already taken by the provider.
void TunviCredentialIPCRevoke(NSString *attempt, TunviCredentialIPCReply reply);

// Provider-local, non-IPC operation. Atomically takes the unexpired profile
// at most once, or returns nil. Staged profiles expire after 50 seconds.
NSData *_Nullable TunviCredentialIPCTake(NSString *attempt);

// Commit once, if the claim is still live and has not been revoked.
BOOL TunviCredentialIPCCommit(NSString *attempt);

NS_ASSUME_NONNULL_END

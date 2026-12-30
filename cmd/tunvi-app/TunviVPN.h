#pragma once

#include <stdint.h>

// The Go profile parser's MaxLinkBytes.
enum { TunviVPNMaxProfileBytes = 4096 };

// The ops, states, and codes are shared with the Go VPN driver. A state of -1
// means a command result or a query RPC error, not a SystemSnapshot.
typedef enum {
    TunviVPNQuery, TunviVPNConnect, TunviVPNDisconnect, TunviVPNCancel,
    TunviVPNAutostart, // iOS only; the value of enabled
} TunviVPNOp;

typedef enum {
    TunviVPNIdle, TunviVPNAwaitingPermission, TunviVPNConnecting, TunviVPNConnected,
    TunviVPNReconnecting, TunviVPNDisconnecting, TunviVPNFailed,
} TunviVPNState;

typedef enum {
    TunviVPNOK, TunviVPNInvalidProfile, TunviVPNInvalidPolicy, TunviVPNBusy, TunviVPNClosed,
    TunviVPNNotActive, TunviVPNStatusUnavailable, TunviVPNUnsupported, TunviVPNPermissionDenied,
    TunviVPNConnectFailed, TunviVPNProbeFailed, TunviVPNDisconnectFailed, TunviVPNCleanupFailed,
    TunviVPNTimeout,
} TunviVPNCode;

typedef void (*TunviVPNCompletion)(uint64_t id, int32_t state, int32_t code, int32_t verified);

// Returns whether this host was packaged for native VPN. This is not an
// authorization, activation, or connection result.
int32_t TunviVPNAvailable(void);

// Copies link before returning. Completion is asynchronous and exactly once;
// the caller may independently stop waiting for a response. Connect reports
// submission, not the result of the system permission prompt or connection.
// enabled is the kill switch of Connect, and the setting of Autostart.
void TunviVPNRequest(uint64_t id, int32_t op, const char *link, int32_t policy, int32_t enabled,
                     TunviVPNCompletion completion);

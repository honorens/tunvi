package app.tunvi;

/** Wire values shared with internal/vpn/session.go. */
final class VpnStatus {
    static final int IDLE = 0, AWAITING_PERMISSION = 1, CONNECTING = 2, CONNECTED = 3,
            RECONNECTING = 4, DISCONNECTING = 5, FAILED = 6;
    static final int OK = 0, INVALID_PROFILE = 1, BUSY = 3, UNAVAILABLE = 6,
            UNSUPPORTED = 7, PERMISSION_DENIED = 8, CONNECT_FAILED = 9, PROBE_FAILED = 10,
            TIMEOUT = 13;

    private VpnStatus() {}

    static int packed(int state, int code) {
        return state << 8 | code;
    }
}

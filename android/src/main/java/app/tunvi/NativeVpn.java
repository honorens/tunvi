package app.tunvi;

/** JNI implemented by libgio in the :vpn process. Do not run Gio.main there. */
final class NativeVpn {
    private NativeVpn() {}

    static void load() {
        System.loadLibrary("gio");
    }

    /**
     * Owns tunFd on every return path. endpoint is a numeric IPv4 address; the
     * original profile host is still used for TLS/XHTTP. dns is the TUN's
     * primary IPv4 DNS server and data-plane probe target. The TUN MTU is 1280.
     * Return null only after the data-plane probe passes, or a safe diagnostic.
     * Feed only IPv4 to the data plane; captured IPv6 must be discarded.
     */
    static native String start(String link, String endpoint, String dns, int tunFd,
                               TunviVpnService socketProtector);

    /** Recheck the current engine through its data plane, never via a direct socket. */
    static native boolean probe();

    /** Cancels and joins current engine work, including a concurrent start or probe. */
    static native void stop();
}

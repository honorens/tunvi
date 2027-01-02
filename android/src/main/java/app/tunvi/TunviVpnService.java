package app.tunvi;

import static app.tunvi.VpnStatus.*;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.NetworkRequest;
import android.net.RouteInfo;
import android.net.Uri;
import android.net.VpnService;
import android.os.Build;
import android.os.Handler;
import android.os.ParcelFileDescriptor;
import android.os.Process;

import org.gioui.TunviActivity;

import java.io.IOException;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.util.HashSet;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/** Owns route installation, the native engine and its foreground lifetime in :vpn. */
public final class TunviVpnService extends VpnService {
    static final String START = "app.tunvi.START_VPN", STOP = "app.tunvi.STOP_VPN";
    /** Starts the selected server without the app. Android sends SERVICE_INTERFACE for an always-on VPN. */
    static final String RESUME = "app.tunvi.RESUME_VPN";
    static final String TOKEN = "token", LINK = "link", HOST = "host", KILL_SWITCH = "killSwitch";
    private static final String CHANNEL = "vpn";
    private static final String TUN_IPV4 = "10.103.0.2", TUN_IPV6 = "fd71:756e:7669::2";
    private static final String PRIMARY_DNS = "1.1.1.1", SECONDARY_DNS = "1.0.0.1";
    private static final int NOTIFICATION = 1, MTU = 1280;
    private static final long START_TIMEOUT = 32_000, BOOT_TIMEOUT = 300_000, STOP_TIMEOUT = 8_000, PROBE_INTERVAL = 20_000;
    private static final long PROBE_TIMEOUT = 9_000, RETRY_DELAY = 1_500, MAX_RETRY_DELAY = 30_000;

    private final Handler main = VpnControl.MAIN;
    private final ExecutorService engine = Executors.newSingleThreadExecutor();
    private final ExecutorService canceller = Executors.newSingleThreadExecutor();
    private final ExecutorService resolver = Executors.newSingleThreadExecutor();
    private ConnectivityManager connectivity;
    private NotificationManager notifications;
    private boolean callbackRegistered, foreground, finishing, recovering, stoppingEngine;
    private boolean killSwitch, holding; // holding: a failure keeps the TUN, which then leads nowhere
    private int failures; // since the last verified connection
    private String token, link, host;
    private ParcelFileDescriptor tun; // Java's copy holds strict routes during a restart.
    private int terminalCode, lastStartId;
    private volatile Attempt active;
    private Underlying tried; // the network of the last attempt
    private long nextAttempt;
    private final Runnable deadline = () -> fail(TIMEOUT);
    private final Runnable retry = this::runAttempt;
    private final Runnable health = this::checkHealth;

    private final ConnectivityManager.NetworkCallback networks = new ConnectivityManager.NetworkCallback() {
        @Override public void onAvailable(Network n) { main.post(TunviVpnService.this::networkChanged); }
        @Override public void onLost(Network n) {
            main.post(() -> {
                Attempt current = active;
                if (current != null && current.underlying.network.equals(n)) recover();
                else networkChanged();
            });
        }
        @Override public void onLinkPropertiesChanged(Network n, LinkProperties p) {
            main.post(TunviVpnService.this::networkChanged);
        }
        @Override public void onCapabilitiesChanged(Network n, NetworkCapabilities c) {
            main.post(TunviVpnService.this::networkChanged);
        }
    };

    @Override public void onCreate() {
        super.onCreate();
        connectivity = (ConnectivityManager) getSystemService(Context.CONNECTIVITY_SERVICE);
        notifications = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
        if (Build.VERSION.SDK_INT >= 26) {
            notifications.createNotificationChannel(new NotificationChannel(
                    CHANNEL, getString(R.string.vpn_channel), NotificationManager.IMPORTANCE_LOW));
        }
        VpnControl.attach(this);
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        lastStartId = startId;
        if (intent != null && STOP.equals(intent.getAction())) {
            String requested = intent.getStringExtra(TOKEN);
            if (requested != null) VpnControl.stop(requested);
            if (token == null) stopSelf(startId);
            return START_NOT_STICKY;
        }
        // A null intent: Android restarts the service after it killed the process.
        String action = intent == null ? VpnProtection.wanted(this) ? RESUME : null : intent.getAction();
        boolean unattended = RESUME.equals(action) || SERVICE_INTERFACE.equals(action);
        if (!unattended && !START.equals(action)) {
            if (token == null) stopSelf(startId);
            return START_NOT_STICKY;
        }
        if (token != null) return stickiness();
        String requested = unattended ? UUID.randomUUID().toString() : intent.getStringExtra(TOKEN);
        if (unattended && VpnControl.LEASE.reserve(requested) == OK) VpnControl.LEASE.handoff(requested);
        if (!VpnControl.LEASE.adopt(requested)) {
            // Satisfy the startForegroundService contract even for a canceled delivery.
            try {
                promote(CONNECTING);
            } catch (RuntimeException ignored) {
                // Revocation may already have removed VPN foreground eligibility.
            }
            stopForeground(STOP_FOREGROUND_REMOVE);
            foreground = false;
            stopSelf(startId);
            return START_NOT_STICKY;
        }
        token = requested;
        failures = 0;
        tried = null;
        if (unattended) {
            link = ServerStore.selected(this);
            host = link == null ? null : Uri.parse(link).getHost();
            killSwitch = VpnProtection.killSwitch(this);
        } else {
            link = intent.getStringExtra(LINK);
            host = intent.getStringExtra(HOST);
            intent.removeExtra(LINK);
            intent.removeExtra(HOST);
            killSwitch = intent.getBooleanExtra(KILL_SWITCH, true);
            VpnProtection.setKillSwitch(this, killSwitch);
        }
        // Nobody watches an unattended start, so it is protected from the
        // beginning. Another one is after the server has proved to work.
        holding = killSwitch && unattended;
        boolean approved = true;
        try {
            approved = VpnService.prepare(this) == null;
            // Meet the foreground service deadline even for an invalid start
            // if Android still permits promotion.
            promote(CONNECTING);
            if (!approved) {
                finish(PERMISSION_DENIED);
            } else if (!AndroidHost.validInput(link, host)) {
                finish(INVALID_PROFILE);
            } else {
                connectivity.registerNetworkCallback(new NetworkRequest.Builder()
                        .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                        .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN).build(), networks);
                callbackRegistered = true;
                VpnProtection.setWanted(this, true);
                // After a restart of the device the network takes a while.
                recovering = unattended;
                if (!holding) main.postDelayed(deadline, unattended ? BOOT_TIMEOUT : START_TIMEOUT);
                runAttempt();
            }
        } catch (RuntimeException ignored) {
            finish(approved ? CONNECT_FAILED : PERMISSION_DENIED);
        }
        return stickiness();
    }

    private int stickiness() { return killSwitch ? START_STICKY : START_NOT_STICKY; }

    private void promote(int state) {
        Notification notification = notification(state);
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(NOTIFICATION, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED);
        } else {
            startForeground(NOTIFICATION, notification);
        }
        foreground = true;
    }

    private Notification notification(int state) {
        int text = state == CONNECTED ? R.string.vpn_connected : state == RECONNECTING
                ? holding ? R.string.vpn_blocked : R.string.vpn_reconnecting : state == DISCONNECTING ? R.string.vpn_disconnecting
                : R.string.vpn_connecting;
        PendingIntent show = PendingIntent.getActivity(this, 0, new Intent(this, TunviActivity.class),
                PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder builder = Build.VERSION.SDK_INT >= 26
                ? new Notification.Builder(this, CHANNEL) : new Notification.Builder(this);
        builder.setSmallIcon(R.drawable.tunvi_icon).setContentTitle(getString(R.string.app_name))
                .setContentText(getString(text)).setContentIntent(show).setOnlyAlertOnce(true)
                .setOngoing(true).setVisibility(Notification.VISIBILITY_PRIVATE)
                .setCategory(Notification.CATEGORY_SERVICE);
        if (token != null && state != DISCONNECTING) {
            Intent stop = new Intent(this, TunviVpnService.class).setAction(STOP)
                    .setData(android.net.Uri.fromParts("tunvi-stop", token, null)).putExtra(TOKEN, token);
            PendingIntent action = PendingIntent.getService(this, 0, stop, PendingIntent.FLAG_IMMUTABLE);
            builder.addAction(new Notification.Action.Builder(null, getString(R.string.vpn_disconnect), action).build());
        }
        return builder.build();
    }

    private boolean report(int state) {
        if (!VpnControl.LEASE.report(token, state)) return false;
        updateNotification(state);
        return true;
    }

    private void updateNotification(int state) {
        if (!foreground) return;
        try {
            notifications.notify(NOTIFICATION, notification(state));
        } catch (RuntimeException ignored) {
            // A notification update cannot interrupt route or engine cleanup.
        }
    }

    private void runAttempt() {
        if (finishing || token == null || stoppingEngine || active != null || !VpnControl.LEASE.running(token)) return;
        try {
            Underlying network = underlying(null);
            tried = network;
            if (network == null && (!holding || tun != null)) return; // A network callback or deadline will run next.
            Network[] below = network == null ? new Network[0] : new Network[]{network.network};
            if (tun == null) {
                Builder builder = new Builder().setSession(getString(R.string.app_name)).setMtu(MTU)
                        .addAddress(TUN_IPV4, 32).addRoute("0.0.0.0", 0)
                        .addAddress(TUN_IPV6, 128).addRoute("::", 0)
                        .addDnsServer(PRIMARY_DNS).addDnsServer(SECONDARY_DNS)
                        .setUnderlyingNetworks(below).setBlocking(false);
                if (Build.VERSION.SDK_INT >= 29) builder.setMetered(false); // as the network below
                tun = builder.establish();
                if (tun == null) {
                    finish(PERMISSION_DENIED);
                    return;
                }
                if (network == null) return; // Nothing leaves the device until there is one.
            } else if (!setUnderlyingNetworks(below)) {
                fail(CONNECT_FAILED);
                return;
            }
            Attempt attempt = new Attempt(++nextAttempt, token, network);
            active = attempt;
            String server = host;
            // Network-scoped DNS asks Android's resolver on this exact non-VPN
            // netId; it does not go through the TUN or bind the entire process.
            resolver.execute(() -> {
                String ip = resolve(network.network, server);
                main.post(() -> bootstrapComplete(attempt, ip));
            });
        } catch (RuntimeException ignored) {
            fail(CONNECT_FAILED);
        }
    }

    private static String resolve(Network network, String hostname) {
        try {
            for (InetAddress ip : network.getAllByName(hostname)) {
                if (ip instanceof Inet4Address && !ip.isAnyLocalAddress() && !ip.isLoopbackAddress()
                        && !ip.isLinkLocalAddress() && !ip.isMulticastAddress()) return ip.getHostAddress();
            }
        } catch (IOException | RuntimeException ignored) {
            // Never fall back to the process default resolver.
        }
        return null;
    }

    private void bootstrapComplete(Attempt attempt, String ip) {
        if (!isCurrent(attempt)) return;
        if (ip == null) {
            if (recovering) {
                recover();
            } else {
                fail(CONNECT_FAILED);
            }
            return;
        }
        final ParcelFileDescriptor dup;
        try {
            dup = ParcelFileDescriptor.dup(tun.getFileDescriptor());
        } catch (IOException ignored) {
            fail(CONNECT_FAILED);
            return;
        }
        String profile = link;
        attempt.nativeQueued = true;
        engine.execute(() -> {
            int code = CONNECT_FAILED;
            int fd = -1;
            try {
                if (isCurrent(attempt)) {
                    NativeVpn.load();
                    int transferred = dup.detachFd();
                    String result;
                    try {
                        result = NativeVpn.start(profile, ip, PRIMARY_DNS, transferred, this);
                    } catch (UnsatisfiedLinkError ignored) {
                        fd = transferred; // Unresolved symbol: no native owner.
                        throw ignored;
                    }
                    code = result == null ? OK : "probe_failed".equals(result) ? PROBE_FAILED : CONNECT_FAILED;
                }
            } catch (LinkageError ignored) {
                // An unresolved JNI symbol never took ownership of fd.
                attempt.nativeStartMissing = true;
                code = UNSUPPORTED;
            } catch (RuntimeException ignored) {
                // Let the service tear down a possibly started engine.
            } finally {
                close(dup);
                if (fd >= 0) close(ParcelFileDescriptor.adoptFd(fd));
                int outcome = code;
                main.post(() -> startupComplete(attempt, outcome));
            }
        });
    }

    private void startupComplete(Attempt attempt, int code) {
        if (!isCurrent(attempt)) return;
        if (code == OK) {
            main.removeCallbacks(deadline);
            recovering = false;
            failures = 0;
            holding |= killSwitch;
            if (report(CONNECTED)) main.postDelayed(health, PROBE_INTERVAL);
        } else if (recovering && code != UNSUPPORTED) {
            recover();
        } else {
            fail(code);
        }
    }

    private void checkHealth() {
        Attempt attempt = active;
        if (!isCurrent(attempt)) return;
        Runnable expired = () -> {
            if (isCurrent(attempt)) recover();
        };
        main.postDelayed(expired, PROBE_TIMEOUT);
        engine.execute(() -> {
            boolean verified = false;
            try {
                verified = isCurrent(attempt) && NativeVpn.probe();
            } catch (UnsatisfiedLinkError ignored) {
                // Without an ongoing probe we cannot keep claiming a live tunnel.
            } finally {
                boolean outcome = verified;
                main.post(() -> {
                    main.removeCallbacks(expired);
                    if (!isCurrent(attempt)) return;
                    if (outcome) main.postDelayed(health, PROBE_INTERVAL);
                    else recover();
                });
            }
        });
    }

    private void networkChanged() {
        if (finishing || token == null || stoppingEngine) return;
        Attempt attempt = active;
        if (attempt == null) {
            // Only another network is a reason not to wait for the next retry.
            Underlying now = underlying(null);
            if (now == null || tried != null && tried.samePath(now)) return;
            failures = 0;
            main.removeCallbacks(retry);
            runAttempt();
            return;
        }
        Underlying now = underlying(attempt.underlying.network);
        if (now == null || !attempt.underlying.samePath(now)) recover();
    }

    private Underlying underlying(Network preferred) {
        Network defaultNetwork = connectivity.getActiveNetwork();
        Underlying best = null;
        for (Network network : connectivity.getAllNetworks()) {
            NetworkCapabilities caps = connectivity.getNetworkCapabilities(network);
            LinkProperties properties = connectivity.getLinkProperties(network);
            if (caps == null || !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                    || !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                    || properties == null || !carriesIPv4(properties)) continue;
            int score = caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) ? 8 : 0;
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)
                    || caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)) score += 4;
            if (network.equals(defaultNetwork)) score += 2;
            if (network.equals(preferred)) score += 1;
            if (best == null || score > best.score) best = new Underlying(network, properties, score);
        }
        return best;
    }

    private static boolean carriesIPv4(LinkProperties properties) {
        for (RouteInfo route : properties.getRoutes()) {
            if (route.isDefaultRoute() && route.getDestination().getAddress() instanceof Inet4Address) return true;
        }
        return translatesIPv4(properties);
    }

    /** Many mobile networks have only IPv6. Android translates IPv4 on a stacked link that it does not list. */
    private static boolean translatesIPv4(LinkProperties properties) {
        return Build.VERSION.SDK_INT >= 30 && properties.getNat64Prefix() != null;
    }

    private void recover() {
        if (finishing || !report(RECONNECTING)) return;
        if (!recovering) {
            recovering = true;
            main.removeCallbacks(deadline);
            if (!holding) main.postDelayed(deadline, START_TIMEOUT);
        }
        failures++;
        main.removeCallbacks(health);
        try {
            if (tun != null && !setUnderlyingNetworks(new Network[0]) && !holding) {
                finish(CONNECT_FAILED);
                return;
            }
        } catch (RuntimeException ignored) {
            if (!holding) {
                finish(CONNECT_FAILED);
                return;
            }
        }
        stopEngine();
    }

    /** Ends the session, or keeps trying behind the kill switch if that can help. */
    private void fail(int code) {
        if (holding && code != UNSUPPORTED) recover();
        else finish(code);
    }

    void stopFromControl(String request) {
        if (request.equals(token)) finish(OK);
    }

    @Override public void onRevoke() {
        main.post(() -> {
            if (token != null) finish(PERMISSION_DENIED);
            else stopSelf();
        });
    }

    private void finish(int code) {
        if (finishing || token == null) return;
        finishing = true;
        terminalCode = code;
        VpnProtection.setWanted(this, false);
        VpnControl.LEASE.stop(token);
        updateNotification(DISCONNECTING);
        main.removeCallbacks(retry);
        main.removeCallbacks(deadline);
        main.removeCallbacks(health);
        unregisterNetworks();
        stopEngine();
    }

    private void stopEngine() {
        if (stoppingEngine) return;
        Attempt old = active;
        active = null; // fences DNS, protection and JNI callbacks before stopping
        if (old == null || !old.nativeQueued || old.nativeStartMissing) {
            stopped();
            return;
        }
        stoppingEngine = true;
        // This is a private process. A hung or missing native teardown cannot
        // retain a TUN or protected sockets after the process exits.
        Runnable forceCleanup = () -> Process.killProcess(Process.myPid());
        main.postDelayed(forceCleanup, STOP_TIMEOUT);
        canceller.execute(() -> {
            try {
                NativeVpn.load();
                NativeVpn.stop();
            } catch (LinkageError | RuntimeException ignored) {
                main.post(forceCleanup);
                return;
            }
            engine.execute(() -> main.post(() -> {
                main.removeCallbacks(forceCleanup);
                stoppingEngine = false;
                stopped();
            }));
        });
    }

    private void stopped() {
        if (!finishing) {
            main.removeCallbacks(retry);
            // Every retry wakes the radio, so they become rarer.
            main.postDelayed(retry, Math.min(MAX_RETRY_DELAY, RETRY_DELAY << Math.min(failures, 5)));
            return;
        }
        close(tun);
        tun = null;
        link = null;
        host = null;
        String closed = token;
        token = null;
        finishing = false;
        recovering = false;
        holding = false;
        stopForeground(STOP_FOREGROUND_REMOVE);
        foreground = false;
        VpnControl.LEASE.finish(closed, terminalCode);
        stopSelf(lastStartId);
    }

    private void unregisterNetworks() {
        if (!callbackRegistered) return;
        callbackRegistered = false;
        try {
            connectivity.unregisterNetworkCallback(networks);
        } catch (IllegalArgumentException ignored) {
            // Already unregistered by Android; complete teardown regardless.
        }
    }

    @Override public void onDestroy() {
        unregisterNetworks();
        VpnControl.detach(this);
        if (token != null) {
            // Unexpected removal (for example, a system stop). Death closes
            // all descriptors even if native workers ignore cancellation.
            Process.killProcess(Process.myPid());
        }
        engine.shutdownNow();
        canceller.shutdownNow();
        resolver.shutdownNow();
        super.onDestroy();
    }

    /** JNI calls after installing the cancellation handle. Zero means abort. */
    public long getAttemptId() {
        Attempt entry = active;
        return isCurrent(entry) ? entry.id : 0;
    }

    /** JNI calls on an unconnected transport FD. No fallback to default routing. */
    public boolean protectSocket(int fd) {
        Attempt entry = active;
        if (fd < 0 || !isCurrent(entry)) return false;
        // fromFd duplicates the FD; binding the duplicate binds the socket
        // itself without giving Java ownership of the native descriptor.
        try (ParcelFileDescriptor socket = ParcelFileDescriptor.fromFd(fd)) {
            if (!protect(fd)) return false;
            entry.underlying.network.bindSocket(socket.getFileDescriptor());
            return isCurrent(entry);
        } catch (IOException | RuntimeException ignored) {
            return false;
        }
    }

    /** JNI binds the probe to our VPN, never to the underlying transport. */
    public boolean bindProbeSocket(int fd) {
        Attempt entry = active;
        if (fd < 0 || !isCurrent(entry)) return false;
        try {
            Network vpn = vpnNetwork();
            if (vpn == null || vpn.equals(entry.underlying.network)) return false;
            try (ParcelFileDescriptor socket = ParcelFileDescriptor.fromFd(fd)) {
                vpn.bindSocket(socket.getFileDescriptor());
                return isCurrent(entry) && vpn.equals(vpnNetwork());
            }
        } catch (IOException | RuntimeException ignored) {
            return false;
        }
    }

    private Network vpnNetwork() throws IOException {
        Network network = connectivity.getActiveNetwork();
        if (network == null) return null;
        NetworkCapabilities caps = connectivity.getNetworkCapabilities(network);
        LinkProperties properties = connectivity.getLinkProperties(network);
        if (caps == null || !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)
                || caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                || properties == null || properties.getInterfaceName() == null
                || !properties.getDnsServers().contains(InetAddress.getByName(PRIMARY_DNS))) return null;
        // Check both addresses and both default routes on the reported VPN link,
        // not on a stacked interface or another Network returned by Android.
        InetAddress ipv4 = InetAddress.getByName(TUN_IPV4);
        InetAddress ipv6 = InetAddress.getByName(TUN_IPV6);
        boolean addr4 = false, addr6 = false, route4 = false, route6 = false;
        for (LinkAddress address : properties.getLinkAddresses()) {
            addr4 |= address.getPrefixLength() == 32 && address.getAddress().equals(ipv4);
            addr6 |= address.getPrefixLength() == 128 && address.getAddress().equals(ipv6);
        }
        for (RouteInfo route : properties.getRoutes()) {
            if (!route.isDefaultRoute() || !properties.getInterfaceName().equals(route.getInterface())) continue;
            if (route.getDestination().getAddress() instanceof Inet4Address) route4 = true;
            else route6 = true;
        }
        return addr4 && addr6 && route4 && route6 ? network : null;
    }

    public void onNativeFailure(long attemptId) {
        main.post(() -> {
            Attempt entry = active;
            if (isCurrent(entry) && entry.id == attemptId) {
                if (recovering || entry.verified()) recover();
                else fail(CONNECT_FAILED);
            }
        });
    }

    private boolean isCurrent(Attempt attempt) {
        return attempt != null && active == attempt && VpnControl.LEASE.running(attempt.token);
    }

    private static void close(ParcelFileDescriptor fd) {
        if (fd == null) return;
        try { fd.close(); } catch (IOException ignored) {}
    }

    private static final class Underlying {
        final Network network;
        final LinkProperties properties;
        final int score;

        Underlying(Network network, LinkProperties properties, int score) {
            this.network = network;
            this.properties = properties;
            this.score = score;
        }

        /** Whether IPv4 connections survive. IPv6 addresses, for example, change all the time. */
        boolean samePath(Underlying other) {
            return network.equals(other.network)
                    && Objects.equals(properties.getInterfaceName(), other.properties.getInterfaceName())
                    && addresses().equals(other.addresses()) && routes().equals(other.routes())
                    && translatesIPv4(properties) == translatesIPv4(other.properties);
        }

        /** Without the lifetimes of a LinkAddress, which every renewal of a lease changes. */
        private Set<InetAddress> addresses() {
            Set<InetAddress> result = new HashSet<>();
            for (LinkAddress address : properties.getLinkAddresses()) {
                if (address.getAddress() instanceof Inet4Address) result.add(address.getAddress());
            }
            return result;
        }

        private Set<RouteInfo> routes() {
            Set<RouteInfo> result = new HashSet<>();
            for (RouteInfo route : properties.getRoutes()) {
                if (route.getDestination().getAddress() instanceof Inet4Address) result.add(route);
            }
            return result;
        }
    }

    private static final class Attempt {
        final long id;
        final String token;
        final Underlying underlying;
        boolean nativeQueued;
        volatile boolean nativeStartMissing;

        Attempt(long id, String token, Underlying underlying) {
            this.id = id;
            this.token = token;
            this.underlying = underlying;
        }

        boolean verified() {
            return VpnControl.LEASE.query() == packed(CONNECTED, OK);
        }
    }
}

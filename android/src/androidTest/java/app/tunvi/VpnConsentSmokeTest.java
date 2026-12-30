package app.tunvi;

import static org.junit.Assert.*;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.Activity;
import android.app.Instrumentation;
import android.app.UiAutomation;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.RouteInfo;
import android.net.VpnService;
import android.os.Bundle;
import android.os.SystemClock;
import android.system.ErrnoException;
import android.system.Os;
import android.system.OsConstants;
import android.view.accessibility.AccessibilityNodeInfo;

import androidx.test.platform.app.InstrumentationRegistry;
import androidx.test.runner.lifecycle.ActivityLifecycleMonitorRegistry;
import androidx.test.runner.lifecycle.Stage;

import org.junit.Test;

import java.io.File;
import java.io.FileDescriptor;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.BooleanSupplier;

/** Touches only the debug preview and its actual system VPN consent dialog. */
public final class VpnConsentSmokeTest {
    private static final String PREVIEW = "io.github.honorens.tunvi.preview";
    private static final int LINK_LIMIT = 4096;
    private static final int IDLE = 0, PERMISSION = 1, CONNECTING = 2, CONNECTED = 3,
            RECONNECTING = 4, FAILED = 6, UNAVAILABLE = 6, PERMISSION_DENIED = 8;
    private static final int OK = 0;

    @Test public void realVpnConsent() throws Exception {
        Instrumentation instrumentation = InstrumentationRegistry.getInstrumentation();
        Context target = instrumentation.getTargetContext();
        assertEquals("Use the isolated debug preview, never a production installation", PREVIEW, target.getPackageName());
        Bundle args = InstrumentationRegistry.getArguments();
        String mode = args.getString("vpnMode", "deny");
        assertTrue("vpnMode must be deny, start or allow", "deny".equals(mode) || "start".equals(mode) || "allow".equals(mode));
        String id = args.getString("vpnFifoId", "");
        assertTrue("vpnFifoId must contain 32 lowercase hexadecimal characters", id.matches("[a-f0-9]{32}"));
        ConnectivityManager connectivity = target.getSystemService(ConnectivityManager.class);
        assertNotNull("No connectivity manager", connectivity);
        assertFalse("Another VPN network is visible; refusing to replace any VPN", hasVisibleVpn(connectivity));
        String dialogPackage = consentPackage(target);
        Fixture fixture = readFixture(target, id);

        Intent launch = new Intent(Intent.ACTION_MAIN).setClassName(target, "org.gioui.TunviActivity")
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        Activity activity = instrumentation.startActivitySync(launch);
        UiAutomation automation = instrumentation.getUiAutomation(UiAutomation.FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES);
        assertNotNull("System dialog automation is unavailable", automation);
        AccessibilityServiceInfo automationInfo = automation.getServiceInfo();
        assertNotNull("System dialog automation did not expose its service information", automationInfo);
        automationInfo.flags |= AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS;
        automation.setServiceInfo(automationInfo); // applies only to the instrumentation connection
        assertTrue("Gio preview Activity never resumed", await(6_000, () -> resumed(instrumentation, activity)));
        int initial = AndroidHost.query();
        assertTrue("Preview owner is not in an unowned state", initial == IDLE || initial == (FAILED << 8 | PERMISSION_DENIED));

        boolean submitted = false;
        try {
            assertEquals("Denial branch could not submit a profile", OK, AndroidHost.connect(fixture.link, fixture.host, 0, 0));
            submitted = true;
            assertTrue("VPN owner never awaited Android consent", await(5_000, () -> AndroidHost.query() == (PERMISSION << 8)));
            assertTrue("Cannot find the real Android VPN consent Cancel button",
                    await(10_000, () -> clickConsentButton(automation, dialogPackage, false)));
            assertTrue("Denial was not reported after cleanup",
                    await(8_000, () -> AndroidHost.query() == (FAILED << 8 | PERMISSION_DENIED)));
            assertFalse("Denial unexpectedly established a VPN network", hasVisibleVpn(connectivity));
            submitted = false;
            if ("deny".equals(mode)) return;

            assertTrue("Gio preview Activity did not resume after denial", await(6_000, () -> resumed(instrumentation, activity)));
            assertEquals("Android changed the consent activity", dialogPackage, consentPackage(target));
            assertFalse("Another VPN appeared; refusing to approve", hasVisibleVpn(connectivity));
            assertEquals("Allow branch could not submit a profile", OK, AndroidHost.connect(fixture.link, fixture.host, 0, 0));
            submitted = true;
            assertTrue("Allow branch did not await Android consent", await(5_000, () -> AndroidHost.query() == (PERMISSION << 8)));
            assertTrue("Cannot find the real Android VPN consent OK button",
                    await(10_000, () -> clickConsentButton(automation, dialogPackage, true)));
            boolean requireConnected = "allow".equals(mode);
            assertStart(connectivity, requireConnected);
            assertEquals("Preview owner rejected disconnect", OK, AndroidHost.disconnect());
            assertTrue("Stop did not release the owned VPN and its routes", await(13_000,
                    () -> AndroidHost.query() == IDLE && !hasVisibleTunviVpn(connectivity)));
            submitted = false;
        } finally {
            if (submitted) {
                // Only touches a dialog that belongs to this submitted preview operation.
                if (AndroidHost.query() == (PERMISSION << 8)) clickConsentButton(automation, dialogPackage, false);
                int stop = AndroidHost.disconnect();
                assertTrue("Cleanup did not release preview VPN; check preview status before leaving the device",
                        stop == OK && await(13_000, () -> terminal(AndroidHost.query()) && !hasVisibleTunviVpn(connectivity)));
            }
            // Do not finish the Gio Activity: its destroy event can exit the instrumented Go process.
        }
    }

    private static void assertStart(ConnectivityManager connectivity, boolean requireConnected) {
        long deadline = SystemClock.elapsedRealtime() + 40_000;
        int status;
        do {
            status = AndroidHost.query();
            int state = status >>> 8;
            boolean realTun = isTunviVpn(connectivity, connectivity.getActiveNetwork());
            if (status == (CONNECTED << 8) && realTun) return;
            if (!requireConnected && realTun && (state == CONNECTING || state == RECONNECTING)) return;
            if (state == FAILED) break;
            SystemClock.sleep(75);
        } while (SystemClock.elapsedRealtime() < deadline);
        fail("Preview did not reach " + (requireConnected ? "probe-verified Connected" : "an installed Android TUN")
                + "; last packed status=" + status);
    }

    private static String consentPackage(Context target) {
        Intent prepare = VpnService.prepare(target);
        assertNotNull("The preview is already authorized; a fresh preview consent state is required", prepare);
        ComponentName component = prepare.getComponent();
        assertNotNull("Android did not identify an explicit VPN consent component", component);
        return component.getPackageName();
    }

    private static boolean clickConsentButton(UiAutomation automation, String dialogPackage, boolean allow) {
        AccessibilityNodeInfo root = automation.getRootInActiveWindow();
        if (root == null) return false;
        try {
            if (root.getPackageName() == null || !dialogPackage.contentEquals(root.getPackageName())) return false;
            String requested = allow ? "android:id/button1" : "android:id/button2";
            List<AccessibilityNodeInfo> nodes = root.findAccessibilityNodeInfosByViewId(requested);
            boolean clicked = false;
            for (AccessibilityNodeInfo node : nodes) {
                try {
                    if (!clicked && node.isEnabled() && node.isVisibleToUser() && node.isClickable()) {
                        clicked = node.performAction(AccessibilityNodeInfo.ACTION_CLICK);
                    }
                } finally {
                    node.recycle();
                }
            }
            return clicked;
        } finally {
            root.recycle();
        }
    }

    private static boolean resumed(Instrumentation instrumentation, Activity activity) {
        AtomicBoolean found = new AtomicBoolean();
        instrumentation.runOnMainSync(() -> found.set(ActivityLifecycleMonitorRegistry.getInstance()
                .getActivitiesInStage(Stage.RESUMED).contains(activity)));
        return found.get();
    }

    private static boolean await(long millis, BooleanSupplier condition) {
        long deadline = SystemClock.elapsedRealtime() + millis;
        do {
            if (condition.getAsBoolean()) return true;
            SystemClock.sleep(75);
        } while (SystemClock.elapsedRealtime() < deadline);
        return false;
    }

    private static boolean terminal(int status) {
        return status == IDLE || ((status >>> 8) == FAILED && (status & 0xff) != UNAVAILABLE);
    }

    @SuppressWarnings("deprecation") // getAllNetworks checks other visible VPNs, not only our default.
    private static boolean hasVisibleVpn(ConnectivityManager connectivity) {
        for (Network network : connectivity.getAllNetworks()) {
            if (isVpn(connectivity, network)) return true;
        }
        return false;
    }

    private static boolean isVpn(ConnectivityManager connectivity, Network network) {
        if (network == null) return false;
        NetworkCapabilities capabilities = connectivity.getNetworkCapabilities(network);
        return capabilities != null && capabilities.hasTransport(NetworkCapabilities.TRANSPORT_VPN);
    }

    @SuppressWarnings("deprecation")
    private static boolean hasVisibleTunviVpn(ConnectivityManager connectivity) {
        for (Network network : connectivity.getAllNetworks()) {
            if (isTunviVpn(connectivity, network)) return true;
        }
        return false;
    }

    private static boolean isTunviVpn(ConnectivityManager connectivity, Network network) {
        if (!isVpn(connectivity, network)) return false;
        LinkProperties properties = connectivity.getLinkProperties(network);
        if (properties == null || properties.getInterfaceName() == null) return false;
        boolean address = false, ipv4 = false, ipv6 = false;
        for (LinkAddress item : properties.getLinkAddresses()) {
            InetAddress ip = item.getAddress();
            address |= "10.103.0.2".equals(ip.getHostAddress()) && item.getPrefixLength() == 32;
        }
        for (RouteInfo route : properties.getRoutes()) {
            if (!route.isDefaultRoute() || !properties.getInterfaceName().equals(route.getInterface())) continue;
            if (route.getDestination().getAddress() instanceof Inet4Address) ipv4 = true;
            else ipv6 = true;
        }
        return address && ipv4 && ipv6;
    }

    private static Fixture readFixture(Context target, String id) throws Exception {
        File fifo = new File(target.getCacheDir(), "vpn-smoke-" + id + ".fifo");
        // Exclusively create a 0600 FIFO; never open/replace an existing file.
        Os.mkfifo(fifo.getAbsolutePath(), 0600);
        FileDescriptor reader = null;
        byte[] bytes = new byte[LINK_LIMIT + 1];
        try {
            // A private keepalive writer (O_RDWR) lets us apply a timeout
            // while waiting for the producer. A single newline frames the link.
            reader = Os.open(fifo.getAbsolutePath(), OsConstants.O_RDWR | OsConstants.O_NONBLOCK
                    | OsConstants.O_CLOEXEC | OsConstants.O_NOFOLLOW, 0);
            int size = 0;
            long deadline = SystemClock.elapsedRealtime() + 60_000;
            while (SystemClock.elapsedRealtime() < deadline) {
                int count;
                try {
                    count = Os.read(reader, bytes, size, bytes.length - size);
                } catch (ErrnoException error) {
                    if (error.errno == OsConstants.EINTR) continue;
                    if (error.errno != OsConstants.EAGAIN) throw error;
                    SystemClock.sleep(50);
                    continue;
                }
                for (int i = size; i < size + count; i++) {
                    if (bytes[i] == '\n') {
                        if (i + 1 != size + count) fail("Fixture must contain one newline-terminated link");
                        return parseFixture(bytes, i);
                    }
                }
                size += count;
                if (size == bytes.length) fail("Fixture exceeded 4096 bytes before its newline");
            }
            fail("Timed out waiting for a newline-terminated fixture over the preview FIFO");
            return null; // JUnit fail always throws.
        } finally {
            java.util.Arrays.fill(bytes, (byte) 0);
            try {
                if (reader != null) Os.close(reader);
            } finally {
                Os.remove(fifo.getAbsolutePath());
            }
        }
    }

    private static Fixture parseFixture(byte[] bytes, int size) {
        String link;
        try {
            link = StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(bytes, 0, size)).toString().trim();
        } catch (CharacterCodingException ignored) {
            throw new AssertionError("Fixture is not valid UTF-8");
        }
        int at = link.indexOf('@'), end = link.indexOf('?');
        if (!link.startsWith("vless://") || at <= 8 || end <= at || !link.substring(at + 1, end).endsWith(":443")) {
            throw new AssertionError("Fixture lacks a Tunvi VLESS authority");
        }
        String host = link.substring(at + 1, end - 4);
        assertTrue("Fixture host is not a DNS name", host.length() <= 253 && host.matches("[A-Za-z0-9-]+(?:\\.[A-Za-z0-9-]+)+"));
        return new Fixture(link, host);
    }

    private static final class Fixture {
        final String link, host;
        Fixture(String link, String host) {
            this.link = link;
            this.host = host;
        }
    }
}

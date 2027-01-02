package app.tunvi;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertTrue;
import static org.junit.Assert.fail;

import android.app.Instrumentation;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.os.SystemClock;
import android.util.Base64;

import androidx.test.platform.app.InstrumentationRegistry;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;

public final class InviteActivationDeviceTest {
    private static final String PROFILE = "vless://00000000-0000-4000-8000-000000000000@vpn.example.com:443"
            + "?encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
            + "&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F"
            + "&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1&host=vpn.example.com";

    @Test public void coldAndWarmBrowserIntentsImportWithoutConnecting() throws Exception {
        Instrumentation instrumentation = InstrumentationRegistry.getInstrumentation();
        Context context = instrumentation.getTargetContext();
        assertEquals("Use the isolated preview", "io.github.honorens.tunvi.preview", context.getPackageName());
        String cold = PROFILE + "#invite-cold-fixture";
        String warm = PROFILE.replace("vpn.example.com", "two.example.com") + "#invite-warm-fixture";
        Intent launch = activation(context, cold);
        assertNotNull(launch.resolveActivity(context.getPackageManager()));
        open(instrumentation, launch);
        assertSelected(cold, 1);

        open(instrumentation, activation(context, warm));
        assertSelected(warm, 2);
    }

    /** Like another app would. Some systems do not let a test without a window start one. */
    private static void open(Instrumentation instrumentation, Intent intent) throws IOException {
        ParcelFileDescriptor output = instrumentation.getUiAutomation().executeShellCommand("am start -a " + intent.getAction()
                + " -c " + Intent.CATEGORY_BROWSABLE + " -d " + intent.getDataString() + " " + intent.getPackage());
        try (InputStream reader = new ParcelFileDescriptor.AutoCloseInputStream(output)) {
            while (reader.read() != -1) {} // Android fails if nobody reads the output.
        }
    }

    private static Intent activation(Context context, String profile) {
        String fragment = Base64.encodeToString(profile.getBytes(StandardCharsets.UTF_8),
                Base64.URL_SAFE | Base64.NO_WRAP | Base64.NO_PADDING);
        return new Intent(Intent.ACTION_VIEW, Uri.parse("tunvi://open/#" + fragment))
                .addCategory(Intent.CATEGORY_BROWSABLE)
                .setPackage(context.getPackageName())
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
    }

    private static void assertSelected(String expected, int count) throws Exception {
        long deadline = SystemClock.elapsedRealtime() + 12_000;
        do {
            byte[] saved = AndroidHost.loadServers();
            if (saved != null && saved.length != 0) {
                JSONObject vault = new JSONObject(new String(saved, StandardCharsets.UTF_8));
                JSONArray links = vault.getJSONArray("links");
                int index = vault.getInt("selected");
                if (links.length() >= count && expected.equals(links.optString(index))) {
                    assertTrue("Import started the VPN", AndroidHost.query() >>> 8 == 0);
                    return;
                }
            }
            SystemClock.sleep(100);
        } while (SystemClock.elapsedRealtime() < deadline);
        fail("The browser invitation did not become the selected server");
    }
}

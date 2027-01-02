package app.tunvi;

import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.net.VpnService;
import android.os.Build;
import android.provider.Settings;

/** What the VPN owner has to know without the app. Only the :vpn process uses it. */
final class VpnProtection {
    static final int KILL_SWITCH = 1, AUTOSTART = 2;
    private static final String KILL = "killSwitch", WANTED = "wantedInBoot";
    private static final int NEVER = -1;

    private VpnProtection() {}

    static boolean save(Context context, int flags) {
        boolean saved = preferences(context).edit().putBoolean(KILL, (flags & KILL_SWITCH) != 0).commit();
        try {
            // The system asks only an enabled receiver, so its state is the setting.
            context.getPackageManager().setComponentEnabledSetting(new ComponentName(context, BootReceiver.class),
                    (flags & AUTOSTART) != 0 ? PackageManager.COMPONENT_ENABLED_STATE_ENABLED
                            : PackageManager.COMPONENT_ENABLED_STATE_DEFAULT, PackageManager.DONT_KILL_APP);
            return saved;
        } catch (RuntimeException ignored) {
            return false;
        }
    }

    static boolean killSwitch(Context context) {
        return preferences(context).getBoolean(KILL, true);
    }

    static void setKillSwitch(Context context, boolean on) {
        preferences(context).edit().putBoolean(KILL, on).commit();
    }

    /** Whether a tunnel of this run of the device should be up, although its process was killed. */
    static boolean wanted(Context context) {
        return preferences(context).getInt(WANTED, NEVER) == boot(context);
    }

    /** Written at once: the process may be killed right after. */
    static void setWanted(Context context, boolean wanted) {
        preferences(context).edit().putInt(WANTED, wanted ? boot(context) : NEVER).commit();
    }

    private static int boot(Context context) {
        return Settings.Global.getInt(context.getContentResolver(), Settings.Global.BOOT_COUNT, 0);
    }

    /** Starts the selected server without the app. */
    static void resume(Context context) {
        try {
            // Without the permission the service could not enter the foreground,
            // which Android answers with a crash.
            if (VpnService.prepare(context) != null) return;
        } catch (RuntimeException ignored) {
            return;
        }
        Intent start = new Intent(context, TunviVpnService.class).setAction(TunviVpnService.RESUME);
        try {
            if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(start);
            else context.startService(start);
        } catch (RuntimeException ignored) {
            // The system does not allow it now. The app can still connect.
        }
    }

    private static SharedPreferences preferences(Context context) {
        return context.getSharedPreferences("vpn-protection", Context.MODE_PRIVATE);
    }
}

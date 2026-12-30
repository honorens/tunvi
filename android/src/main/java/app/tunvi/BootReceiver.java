package app.tunvi;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Connects after a restart of the device or an update of the app. Disabled unless the user asks for it. */
public final class BootReceiver extends BroadcastReceiver {
    @Override public void onReceive(Context context, Intent intent) {
        String action = intent.getAction();
        if (!Intent.ACTION_BOOT_COMPLETED.equals(action) && !Intent.ACTION_MY_PACKAGE_REPLACED.equals(action)) return;
        VpnProtection.resume(context);
    }
}

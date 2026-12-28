package org.gioui;

import android.content.Intent;
import android.content.res.Configuration;
import android.os.Bundle;
import android.widget.FrameLayout;

import androidx.activity.ComponentActivity;
import androidx.activity.OnBackPressedCallback;

import app.tunvi.AndroidHost;

/** Hosts Gio's public view while giving Tunvi the Activity result callbacks. */
public final class TunviActivity extends ComponentActivity {
    public FrameLayout layer;
    private GioView view;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        AndroidHost.attach(this);
        layer = new FrameLayout(this);
        view = new GioView(this);
        layer.addView(view, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));
        setContentView(layer);
        deliverIntent(getIntent(), state == null);
        getOnBackPressedDispatcher().addCallback(this, new OnBackPressedCallback(true) {
            @Override public void handleOnBackPressed() {
                if (view.backPressed()) return;
                setEnabled(false);
                try {
                    getOnBackPressedDispatcher().onBackPressed();
                } finally {
                    setEnabled(true);
                }
            }
        });
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        deliverIntent(intent, true);
    }

    private void deliverIntent(Intent intent, boolean fresh) {
        if (intent != null && "tunvi".equals(intent.getScheme())) {
            if (fresh) AndroidHost.receiveInvite(this, intent);
            // Don't retain a credential-bearing URI in this Activity's current Intent
            // or send it through Gio a second time.
            setIntent(new Intent(Intent.ACTION_MAIN).setComponent(getComponentName()));
        } else {
            view.onIntentEvent(intent);
        }
    }

    @Override protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        AndroidHost.activityResult(this, requestCode, resultCode, data);
    }

    @Override public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grantResults) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
        AndroidHost.permissionsResult(this, requestCode);
    }

    @Override public void onStart() {
        super.onStart();
        view.start();
    }

    @Override public void onResume() {
        super.onResume();
        AndroidHost.resumed(this);
        view.resume();
    }

    @Override public void onPause() {
        AndroidHost.paused(this);
        super.onPause();
        view.pause();
    }

    @Override public void onStop() {
        view.stop();
        super.onStop();
    }

    @Override public void onDestroy() {
        AndroidHost.detach(this);
        view.destroy();
        super.onDestroy();
    }

    @Override public void onConfigurationChanged(Configuration configuration) {
        super.onConfigurationChanged(configuration);
        view.configurationChanged();
    }

    @Override public void onLowMemory() {
        super.onLowMemory();
        GioView.onLowMemory();
    }

}

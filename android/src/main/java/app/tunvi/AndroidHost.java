package app.tunvi;

import static app.tunvi.VpnStatus.*;

import android.Manifest;
import android.app.Activity;
import android.app.Application;
import android.content.ClipData;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.net.VpnService;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.provider.MediaStore;

import androidx.core.content.FileProvider;

import java.io.File;
import java.io.IOException;
import java.lang.ref.WeakReference;
import java.util.UUID;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Executors;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.FutureTask;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicReference;

/** Java entry points used by the Gio Android driver. Commands return vpn.Code. */
public final class AndroidHost {
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final ExecutorService FILES = Executors.newSingleThreadExecutor();
    private static final AtomicReference<String> IMPORTED = new AtomicReference<>();
    private static final int NOTIFICATION = 21001;
    private static int consentCode = 21003, importCode = 10001;
    private static volatile Application context;
    private static WeakReference<Activity> activity = new WeakReference<>(null);
    private static boolean visible, notificationsAsked;
    private static PendingConsent consent;
    private static PendingImport importing;

    private AndroidHost() {}

    public static void attach(Activity host) {
        context = host.getApplication();
        activity = new WeakReference<>(host);
    }

    public static void detach(Activity host) {
        if (host != activity.get()) return;
        if (consent != null) VpnControl.request(context, VpnControl.ABANDON, consent.token);
        consent = null;
        if (importing != null) completeImport(importing, "");
        visible = false;
        activity.clear();
    }

    public static void resumed(Activity host) {
        if (host == activity.get()) visible = true;
    }

    public static void paused(Activity host) {
        if (host == activity.get()) visible = false;
    }

    /** Snapshot is State << 8 | Code. Connected always has a verified probe. */
    public static int query() {
        Context ctx = context;
        return ctx == null ? packed(FAILED, UNAVAILABLE) : VpnControl.request(ctx, VpnControl.QUERY, null);
    }

    // The Go caller validates the complete profile before passing its original link and host.
    public static int connect(String link, String host, int policy) {
        if (policy != 0) return UNSUPPORTED;
        if (!validInput(link, host)) return INVALID_PROFILE;
        return onMain(() -> {
            Activity owner = activity.get();
            if (owner == null || !visible || owner.isFinishing()) return UNAVAILABLE;
            if (consent != null) return BUSY;
            String token = UUID.randomUUID().toString();
            int reserved = VpnControl.request(context, VpnControl.RESERVE, token);
            if (reserved != OK) return reserved;
            try {
                Intent prompt = VpnService.prepare(owner);
                PendingConsent pending = new PendingConsent(token, link, host, nextConsentCode());
                if (prompt == null) return submit(pending);
                consent = pending;
                owner.startActivityForResult(prompt, pending.requestCode);
                int request = pending.requestCode;
                MAIN.postDelayed(() -> {
                    if (consent != null && consent.requestCode == request && consent.token.equals(token)) {
                        consent = null;
                        VpnControl.request(context, VpnControl.ABANDON, token);
                    }
                }, 45_000);
                return OK;
            } catch (RuntimeException ignored) {
                consent = null;
                VpnControl.request(context, VpnControl.FAIL, token);
                return CONNECT_FAILED;
            }
        });
    }

    public static int disconnect() {
        return onMain(() -> {
            if (context == null) return UNAVAILABLE;
            consent = null;
            return VpnControl.request(context, VpnControl.STOP, null);
        });
    }

    public static int cancel() { return disconnect(); }

    public static void activityResult(Activity sender, int request, int result, Intent data) {
        if (sender != activity.get()) return;
        PendingConsent pending = consent;
        if (pending != null && request == pending.requestCode) {
            consent = null;
            if (result == Activity.RESULT_OK && !sender.isFinishing()) {
                submit(pending);
            } else {
                VpnControl.request(context, VpnControl.ABANDON, pending.token);
            }
        } else if (importing != null && request == importing.requestCode) {
            PendingImport input = importing;
            if (result != Activity.RESULT_OK) {
                completeImport(input, "");
                return;
            }
            Uri document = data == null ? null : data.getData();
            if (input.capture == null && (document == null || !"content".equals(document.getScheme()))) {
                completeImport(input, ProfileImport.FAILED);
                return;
            }
            revokeCapture(input);
            Context ctx = context;
            FILES.execute(() -> {
                String candidate = input.capture != null
                        ? ProfileImport.capture(ctx, input.capture) : ProfileImport.document(ctx, document);
                MAIN.post(() -> completeImport(input, candidate));
            });
        }
    }

    private static int submit(PendingConsent pending) {
        if (VpnControl.request(context, VpnControl.HANDOFF, pending.token) != OK) return UNAVAILABLE;
        Intent intent = new Intent(context, TunviVpnService.class).setAction(TunviVpnService.START)
                .putExtra(TunviVpnService.TOKEN, pending.token)
                .putExtra(TunviVpnService.LINK, pending.link)
                .putExtra(TunviVpnService.HOST, pending.host);
        try {
            if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(intent);
            else context.startService(intent);
        } catch (RuntimeException ignored) {
            VpnControl.request(context, VpnControl.FAIL, pending.token);
            return CONNECT_FAILED;
        }
        Activity owner = activity.get();
        if (Build.VERSION.SDK_INT >= 33 && !notificationsAsked && owner != null &&
                owner.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            notificationsAsked = true;
            try {
                owner.requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, NOTIFICATION);
            } catch (RuntimeException ignored) {
                // Notification permission is optional for an already submitted FGS.
            }
        }
        return OK;
    }

    public static String loadProfile() {
        Context ctx = context;
        return ctx == null ? null : ProfileStore.load(ctx);
    }

    public static int saveProfile(String link) {
        Context ctx = context;
        if (ctx == null) return UNAVAILABLE;
        return ProfileStore.save(ctx, link);
    }

    public static int deleteProfile() {
        Context ctx = context;
        return ctx == null ? UNAVAILABLE : ProfileStore.delete(ctx);
    }

    /** Opens the system picker for UTF-8 text or an image containing a QR code. */
    public static int importFile() {
        return startImport(false);
    }

    /** Delegates one photo to the system camera. Tunvi itself does not have camera permission. */
    public static int scanCamera() {
        return startImport(true);
    }

    private static int startImport(boolean camera) {
        return onMain(() -> {
            Activity owner = activity.get();
            if (owner == null || !visible || owner.isFinishing()) return UNAVAILABLE;
            if (importing != null) return BUSY;
            if (importCode == 20000) importCode = 10001;
            int request = importCode++;
            File capture = null;
            Uri output = null;
            try {
                Intent launch;
                if (camera) {
                    File dir = new File(context.getCacheDir(), "qr-capture");
                    if (!dir.isDirectory() && !dir.mkdir()) return UNAVAILABLE;
                    pruneCaptures(dir);
                    capture = File.createTempFile("capture-", ".jpg", dir);
                    output = FileProvider.getUriForFile(context, context.getPackageName() + ".qr-capture", capture);
                    launch = new Intent(MediaStore.ACTION_IMAGE_CAPTURE).putExtra(MediaStore.EXTRA_OUTPUT, output)
                            .addFlags(Intent.FLAG_GRANT_WRITE_URI_PERMISSION | Intent.FLAG_GRANT_READ_URI_PERMISSION);
                    launch.setClipData(ClipData.newRawUri("", output));
                } else {
                    launch = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                            .setType("*/*").putExtra(Intent.EXTRA_MIME_TYPES, new String[]{"text/*", "image/*"});
                }
                IMPORTED.set(null);
                importing = new PendingImport(request, capture, output);
                owner.startActivityForResult(launch, request);
                return OK;
            } catch (IOException ignored) {
                if (capture != null) capture.delete();
                return UNAVAILABLE;
            } catch (RuntimeException ignored) {
                if (importing != null && importing.requestCode == request) {
                    discardImport(importing);
                    importing = null;
                } else if (capture != null) {
                    capture.delete();
                }
                return UNSUPPORTED;
            }
        });
    }

    private static void completeImport(PendingImport input, String result) {
        discardImport(input);
        if (importing == input) {
            importing = null;
            IMPORTED.set(result);
        }
    }

    private static void discardImport(PendingImport input) {
        revokeCapture(input);
        if (input.capture != null) input.capture.delete();
    }

    private static void revokeCapture(PendingImport input) {
        if (input.output != null) {
            try {
                context.revokeUriPermission(input.output,
                        Intent.FLAG_GRANT_WRITE_URI_PERMISSION | Intent.FLAG_GRANT_READ_URI_PERMISSION);
            } catch (SecurityException ignored) {
                // Losing a URI grant must not keep the private file on disk.
            }
        }
    }

    private static void pruneCaptures(File dir) {
        File[] files = dir.listFiles();
        if (files == null) return;
        long cutoff = System.currentTimeMillis() - TimeUnit.DAYS.toMillis(1);
        for (File file : files) {
            if (file.getName().startsWith("capture-") && file.lastModified() < cutoff) file.delete();
        }
    }

    /** Null: no result. Empty: canceled. "!": import failed. Otherwise: unvalidated link. */
    public static String takeImportedProfile() { return IMPORTED.getAndSet(null); }

    static boolean validInput(String link, String host) {
        return link != null && link.length() <= ProfileStore.LINK_LIMIT && link.startsWith("vless://")
                && host != null && host.length() <= 253
                && host.matches("[A-Za-z0-9-]+(?:\\.[A-Za-z0-9-]+)+");
    }

    private static int nextConsentCode() {
        if (consentCode == 60000) consentCode = 21003;
        return consentCode++;
    }

    private static int onMain(Callable<Integer> call) {
        FutureTask<Integer> task = new FutureTask<>(call);
        if (Looper.myLooper() == Looper.getMainLooper()) task.run();
        else MAIN.post(task);
        try {
            return task.get(3, TimeUnit.SECONDS);
        } catch (InterruptedException ignored) {
            task.cancel(false);
            Thread.currentThread().interrupt();
            return UNAVAILABLE;
        } catch (ExecutionException | TimeoutException ignored) {
            task.cancel(false);
            return UNAVAILABLE;
        }
    }

    private static final class PendingConsent {
        final String token, link, host;
        final int requestCode;

        PendingConsent(String token, String link, String host, int requestCode) {
            this.token = token;
            this.link = link;
            this.host = host;
            this.requestCode = requestCode;
        }
    }

    private static final class PendingImport {
        final int requestCode;
        final File capture;
        final Uri output;

        PendingImport(int requestCode, File capture, Uri output) {
            this.requestCode = requestCode;
            this.capture = capture;
            this.output = output;
        }
    }
}

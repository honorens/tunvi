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
import android.os.CancellationSignal;
import android.os.Handler;
import android.os.Looper;
import android.provider.MediaStore;

import androidx.core.content.FileProvider;

import java.io.File;
import java.io.IOException;
import java.lang.ref.WeakReference;
import java.nio.charset.StandardCharsets;
import java.util.Locale;
import java.util.UUID;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.FutureTask;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.SynchronousQueue;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicReference;

/** Java entry points used by the Gio Android driver. Commands return vpn.Code. */
public final class AndroidHost {
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    // A provider can ignore cancellation during a read. Permit another
    // import without allowing an unresponsive provider to grow a work queue.
    private static final ThreadPoolExecutor FILES =
            new ThreadPoolExecutor(0, 2, 30, TimeUnit.SECONDS, new SynchronousQueue<>());
    private static final AtomicReference<PendingImport> IMPORT = new AtomicReference<>();
    private static final int NOTIFICATION = 21001;
    private static int consentCode = 21003, importCode = 10001;
    private static volatile Application context;
    private static WeakReference<Activity> activity = new WeakReference<>(null);
    private static boolean visible, notificationsAsked;
    private static PendingConsent consent;

    private AndroidHost() {}

    public static void attach(Activity host) {
        Activity previous = activity.get();
        if (previous != null && previous != host) detach(previous);
        // Any capture surviving UI process death no longer has a recipient.
        if (context == null) pruneCaptures(new File(host.getCacheDir(), "qr-capture"));
        context = host.getApplication();
        activity = new WeakReference<>(host);
    }

    public static void detach(Activity host) {
        if (host != activity.get()) return;
        if (consent != null) VpnControl.request(context, VpnControl.ABANDON, consent.token);
        consent = null;
        PendingImport input = IMPORT.get();
        if (input != null && input.owner.get() == host && input.result == null) {
            completeImport(input, "");
        }
        visible = false;
        activity.clear();
    }

    public static void resumed(Activity host) {
        if (host != activity.get()) return;
        visible = true;
        submitApprovedConsent();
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
                        finishActivity(owner, request);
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
            PendingConsent pending = consent;
            consent = null;
            int result = VpnControl.request(context, VpnControl.STOP, null);
            Activity owner = activity.get();
            if (pending != null && !pending.approved && owner != null) {
                finishActivity(owner, pending.requestCode);
            }
            return result;
        });
    }

    public static int cancel() { return disconnect(); }

    public static void activityResult(Activity sender, int request, int result, Intent data) {
        if (sender != activity.get()) return;
        PendingConsent pending = consent;
        if (pending != null && request == pending.requestCode) {
            if (result == Activity.RESULT_OK && !sender.isFinishing()) {
                pending.approved = true;
                submitApprovedConsent(); // Wait for foreground eligibility if not resumed.
            } else {
                consent = null;
                VpnControl.request(context, VpnControl.ABANDON, pending.token);
            }
        } else {
            PendingImport input = IMPORT.get();
            if (input == null || input.owner.get() != sender || request != input.requestCode ||
                    input.returned || input.result != null) return;
            input.returned = true;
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
            try {
                input.work = FILES.submit(() -> {
                    String candidate = input.capture != null
                            ? ProfileImport.capture(ctx, input.capture, input.cancellation)
                            : ProfileImport.document(ctx, document, input.cancellation);
                    MAIN.post(() -> completeImport(input, candidate));
                });
            } catch (RejectedExecutionException ignored) {
                completeImport(input, ProfileImport.FAILED);
            }
        }
    }

    private static void submitApprovedConsent() {
        PendingConsent pending = consent;
        if (visible && pending != null && pending.approved) {
            consent = null;
            submit(pending);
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

    public static byte[] loadProfile() {
        Context ctx = context;
        String link = ctx == null ? null : ProfileStore.load(ctx);
        return link == null ? null : link.getBytes(StandardCharsets.UTF_8);
    }

    public static byte[] languageTag() {
        return Locale.getDefault().toLanguageTag().getBytes(StandardCharsets.UTF_8);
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

    /** Opens the system photo/document picker. Returns a request ID or negative vpn.Code. */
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
            if (owner == null || !visible || owner.isFinishing()) return -UNAVAILABLE;
            if (IMPORT.get() != null) return -BUSY;
            if (importCode == 20000) importCode = 10001;
            int request = importCode++;
            File capture = null;
            Uri output = null;
            PendingImport input = null;
            try {
                Intent launch;
                if (camera) {
                    File dir = new File(context.getCacheDir(), "qr-capture");
                    if (!dir.isDirectory() && !dir.mkdir()) return -UNAVAILABLE;
                    capture = File.createTempFile("capture-", ".jpg", dir);
                    output = FileProvider.getUriForFile(context, context.getPackageName() + ".qr-capture", capture);
                    launch = new Intent(MediaStore.ACTION_IMAGE_CAPTURE).putExtra(MediaStore.EXTRA_OUTPUT, output)
                            .addFlags(Intent.FLAG_GRANT_WRITE_URI_PERMISSION | Intent.FLAG_GRANT_READ_URI_PERMISSION);
                    launch.setClipData(ClipData.newRawUri("", output));
                } else {
                    launch = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                            .setType("*/*").putExtra(Intent.EXTRA_MIME_TYPES, new String[]{"text/*", "image/*"});
                }
                input = new PendingImport(owner, request, capture, output);
                IMPORT.set(input);
                owner.startActivityForResult(launch, request);
                return request;
            } catch (IOException ignored) {
                if (capture != null) capture.delete();
                return -UNAVAILABLE;
            } catch (RuntimeException ignored) {
                if (input != null) {
                    IMPORT.compareAndSet(input, null);
                    discardImport(input);
                } else {
                    if (capture != null) capture.delete();
                }
                return -UNSUPPORTED;
            }
        }, -UNAVAILABLE);
    }

    private static void completeImport(PendingImport input, String result) {
        if (IMPORT.get() != input || input.result != null) return;
        discardImport(input);
        input.result = result.getBytes(StandardCharsets.UTF_8);
    }

    private static void discardImport(PendingImport input) {
        try {
            input.cancellation.cancel();
        } catch (RuntimeException ignored) {
            // An external provider must not prevent capture cleanup.
        }
        if (input.work != null) input.work.cancel(true);
        revokeCapture(input);
        if (input.capture != null) input.capture.delete();
    }

    private static void finishActivity(Activity owner, int request) {
        try {
            owner.finishActivity(request);
        } catch (RuntimeException ignored) {
            // The external Activity may already be gone.
        }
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
        for (File file : files) {
            if (file.getName().startsWith("capture-")) file.delete();
        }
    }

    /** Null: no result. Empty: canceled. "!": import failed. Otherwise: unvalidated UTF-8 link. */
    public static byte[] takeImportedProfile(int request) {
        PendingImport input = IMPORT.get();
        if (input == null || input.requestCode != request) return null;
        byte[] result = input.result;
        return result != null && IMPORT.compareAndSet(input, null) ? result : null;
    }

    public static int cancelImport(int request) {
        PendingImport pending = IMPORT.get();
        if (pending == null || pending.requestCode != request) return OK;
        MAIN.post(() -> {
            if (!IMPORT.compareAndSet(pending, null)) return;
            discardImport(pending);
            Activity owner = pending.owner.get();
            if (owner != null && !pending.returned && !owner.isFinishing()) {
                finishActivity(owner, request);
            }
        });
        return OK;
    }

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
        return onMain(call, UNAVAILABLE);
    }

    private static int onMain(Callable<Integer> call, int unavailable) {
        FutureTask<Integer> task = new FutureTask<>(call);
        if (Looper.myLooper() == Looper.getMainLooper()) task.run();
        else MAIN.post(task);
        try {
            return task.get(3, TimeUnit.SECONDS);
        } catch (InterruptedException ignored) {
            task.cancel(false);
            Thread.currentThread().interrupt();
            return unavailable;
        } catch (ExecutionException | TimeoutException ignored) {
            task.cancel(false);
            return unavailable;
        }
    }

    private static final class PendingConsent {
        final String token, link, host;
        final int requestCode;
        boolean approved;

        PendingConsent(String token, String link, String host, int requestCode) {
            this.token = token;
            this.link = link;
            this.host = host;
            this.requestCode = requestCode;
        }
    }

    private static final class PendingImport {
        final WeakReference<Activity> owner;
        final int requestCode;
        final File capture;
        final Uri output;
        final CancellationSignal cancellation = new CancellationSignal();
        Future<?> work;
        boolean returned;
        volatile byte[] result;

        PendingImport(Activity owner, int requestCode, File capture, Uri output) {
            this.owner = new WeakReference<>(owner);
            this.requestCode = requestCode;
            this.capture = capture;
            this.output = output;
        }
    }
}

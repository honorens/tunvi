package app.tunvi;

import static app.tunvi.VpnStatus.*;

import android.Manifest;
import android.app.Activity;
import android.app.Application;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.net.VpnService;
import android.os.Build;
import android.os.CancellationSignal;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;

import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.lang.ref.WeakReference;
import java.net.Inet4Address;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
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
    // A provider can ignore cancellation. Permit another operation without
    // allowing an unresponsive provider to grow a work queue.
    private static final ThreadPoolExecutor FILES =
            new ThreadPoolExecutor(0, 2, 30, TimeUnit.SECONDS, new SynchronousQueue<>());
    private static final AtomicReference<PendingDocument> DOCUMENT = new AtomicReference<>();
    private static final byte[] CANCELED = {0}, DOCUMENT_FAILED = {'!'}, SAVED = {1};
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
        // Remove any photo left by an older release's external camera flow.
        if (context == null) pruneLegacyCaptures(new File(host.getCacheDir(), "qr-capture"));
        context = host.getApplication();
        activity = new WeakReference<>(host);
    }

    public static void detach(Activity host) {
        if (host != activity.get()) return;
        CameraPreview.detached(host);
        InviteAudio.detached(host);
        if (consent != null) VpnControl.request(context, VpnControl.ABANDON, consent.token);
        consent = null;
        PendingDocument document = DOCUMENT.get();
        if (document != null && document.owner.get() == host && document.result == null) {
            completeDocument(document, CANCELED);
        }
        visible = false;
        activity.clear();
    }

    public static void resumed(Activity host) {
        if (host != activity.get()) return;
        visible = true;
        CameraPreview.resumed(host);
        InviteAudio.resumed(host);
        submitApprovedConsent();
    }

    public static void paused(Activity host) {
        if (host == activity.get()) {
            visible = false;
            CameraPreview.paused();
            InviteAudio.paused();
        }
    }

    public static void permissionsResult(Activity host, int request) {
        if (host != activity.get()) return;
        CameraPreview.permissionsResult(host, request);
        InviteAudio.permissionsResult(host, request);
    }

    public static void receiveInvite(Activity host, Intent intent) {
        if (host != activity.get() || !Intent.ACTION_VIEW.equals(intent.getAction())) return;
        String url = intent.getDataString();
        // Validate the complete URL in Go; bound memory and forward the exact bytes.
        if (url != null && url.length() <= 8192 && url.startsWith("tunvi://open/#")) {
            dispatchInvite(url);
        }
    }

    private static native void dispatchInvite(String url);

    static Activity foregroundActivity() {
        return visible ? activity.get() : null;
    }

    public static InviteAudio.Capture startListening(int sampleRate) {
        var capture = new InviteAudio.Capture();
        MAIN.post(() -> InviteAudio.listen(activity.get(), capture, sampleRate));
        return capture;
    }

    public static byte[] takeAudio(InviteAudio.Capture capture) {
        return capture.take();
    }

    public static int stopListening(InviteAudio.Capture capture) {
        capture.canceled = true;
        MAIN.post(() -> InviteAudio.stop(capture));
        return OK;
    }

    public static InviteAudio.Playback startPlayback(byte[] wave) {
        var playback = new InviteAudio.Playback();
        MAIN.post(() -> InviteAudio.play(playback, wave));
        return playback;
    }

    public static int playbackStatus(InviteAudio.Playback playback) {
        return playback.status;
    }

    public static int stopPlayback(InviteAudio.Playback playback) {
        playback.canceled = true;
        MAIN.post(() -> InviteAudio.stop(playback));
        return OK;
    }

    public static CameraPreview.Stream startCamera(int request) {
        CameraPreview.Stream stream = new CameraPreview.Stream();
        MAIN.post(() -> CameraPreview.begin(activity.get(), stream, request != 0));
        return stream;
    }

    public static byte[] takeCameraFrame(CameraPreview.Stream stream) {
        return stream.takeFrame();
    }

    public static int stopCamera(CameraPreview.Stream stream) {
        stream.canceled = true;
        MAIN.post(() -> CameraPreview.end(stream));
        return OK;
    }

    /** Snapshot is State << 8 | Code. Connected always has a verified probe. */
    public static int query() {
        Context ctx = context;
        return ctx == null ? packed(FAILED, UNAVAILABLE) : VpnControl.request(ctx, VpnControl.QUERY, null);
    }

    // The Go caller validates the complete profile before passing its original link and host.
    public static int connect(String link, String host, int policy, int killSwitch) {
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
                PendingConsent pending = new PendingConsent(token, link, host, killSwitch != 0, nextConsentCode());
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
            PendingDocument pendingDocument = DOCUMENT.get();
            if (pendingDocument == null || pendingDocument.owner.get() != sender ||
                    request != pendingDocument.requestCode || pendingDocument.returned ||
                    pendingDocument.result != null) return;
            pendingDocument.returned = true;
            if (result != Activity.RESULT_OK) {
                completeDocument(pendingDocument, CANCELED);
                return;
            }
            Uri document = data == null ? null : data.getData();
            if (document == null || !"content".equals(document.getScheme())) {
                completeDocument(pendingDocument, DOCUMENT_FAILED);
                return;
            }
            Context ctx = context;
            byte[] export = pendingDocument.export;
            pendingDocument.export = null;
            try {
                pendingDocument.work = FILES.submit(() -> {
                    byte[] contents = export == null
                            ? ProfileImport.document(ctx, document, pendingDocument.cancellation)
                            : writeDocument(ctx, document, pendingDocument.cancellation, export);
                    MAIN.post(() -> completeDocument(pendingDocument,
                            contents == null ? DOCUMENT_FAILED : contents));
                });
            } catch (RejectedExecutionException ignored) {
                completeDocument(pendingDocument, DOCUMENT_FAILED);
            }
        }
    }

    private static byte[] writeDocument(Context ctx, Uri document, CancellationSignal cancellation, byte[] data) {
        try (var asset = ctx.getContentResolver().openAssetFileDescriptor(document, "wt", cancellation)) {
            if (asset == null) return DOCUMENT_FAILED;
            try (OutputStream output = asset.createOutputStream()) {
                for (int offset = 0; offset < data.length;) {
                    cancellation.throwIfCanceled();
                    int length = Math.min(8192, data.length - offset);
                    output.write(data, offset, length);
                    offset += length;
                }
            }
        } catch (IOException | RuntimeException ignored) {
            return DOCUMENT_FAILED;
        }
        return SAVED;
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
                .putExtra(TunviVpnService.HOST, pending.host)
                .putExtra(TunviVpnService.KILL_SWITCH, pending.killSwitch);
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

    /** Null: the storage does not work. Empty: nothing is saved. */
    public static byte[] loadServers() {
        Context ctx = context;
        return ctx == null ? null : ServerStore.load(ctx);
    }

    public static byte[] languageTag() {
        return Locale.getDefault().toLanguageTag().getBytes(StandardCharsets.UTF_8);
    }

    /** IPv4 addresses with prefix lengths, one per line. Go cannot list interfaces on Android 11 and newer. */
    public static byte[] localNetworks() {
        StringBuilder networks = new StringBuilder();
        try {
            for (NetworkInterface device : Collections.list(NetworkInterface.getNetworkInterfaces())) {
                if (!device.isUp() || device.isLoopback() || device.isPointToPoint()) continue;
                for (InterfaceAddress address : device.getInterfaceAddresses()) {
                    if (address.getAddress() instanceof Inet4Address) {
                        networks.append(address.getAddress().getHostAddress()).append('/')
                                .append(address.getNetworkPrefixLength()).append('\n');
                    }
                }
            }
        } catch (IOException | RuntimeException ignored) {
            // Without a list the app offers the other ways to share.
        }
        return networks.toString().getBytes(StandardCharsets.US_ASCII);
    }

    /** Flags of VpnProtection. The owner applies them to tunnels that start without the app. */
    public static int protect(int flags) {
        Context ctx = context;
        return ctx == null ? UNAVAILABLE : VpnControl.request(ctx, VpnControl.PROTECT, Integer.toString(flags));
    }

    /** Android can keep the VPN on and block everything else, even before the app starts. */
    public static int openVpnSettings() {
        return onMain(() -> {
            Activity owner = activity.get();
            if (owner == null || !visible) return UNAVAILABLE;
            owner.startActivity(new Intent(Settings.ACTION_VPN_SETTINGS));
            return OK;
        });
    }

    public static int saveServers(byte[] servers) {
        Context ctx = context;
        return ctx == null ? UNAVAILABLE : ServerStore.save(ctx, servers);
    }

    /** Opens the system photo/document picker. Returns a request ID or negative vpn.Code. */
    public static int importFile() {
        return pickDocument(null, null, null);
    }

    public static int saveFile(byte[] data, String name, String type) {
        if (data == null || data.length == 0 || data.length > ProfileImport.FILE_LIMIT) return -UNAVAILABLE;
        return pickDocument(data, name, type);
    }

    private static int pickDocument(byte[] export, String name, String type) {
        return onMain(() -> {
            Activity owner = activity.get();
            if (owner == null || !visible || owner.isFinishing()) return -UNAVAILABLE;
            if (DOCUMENT.get() != null) return -BUSY;
            if (importCode == 20000) importCode = 10001;
            int request = importCode++;
            PendingDocument document = new PendingDocument(owner, request, export);
            try {
                Intent launch = export == null
                        ? new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*")
                                .putExtra(Intent.EXTRA_MIME_TYPES, new String[]{"image/*", "text/*",
                                        "audio/*", "application/octet-stream"})
                        : new Intent(Intent.ACTION_CREATE_DOCUMENT).setType(type)
                                .putExtra(Intent.EXTRA_TITLE, name);
                launch.addCategory(Intent.CATEGORY_OPENABLE);
                DOCUMENT.set(document);
                owner.startActivityForResult(launch, request);
                return request;
            } catch (RuntimeException ignored) {
                DOCUMENT.compareAndSet(document, null);
                discardDocument(document);
                return -UNSUPPORTED;
            }
        }, -UNAVAILABLE);
    }

    private static void completeDocument(PendingDocument document, byte[] result) {
        if (DOCUMENT.get() != document || document.result != null) return;
        discardDocument(document);
        document.result = result;
    }

    private static void discardDocument(PendingDocument document) {
        document.export = null;
        try {
            document.cancellation.cancel();
        } catch (RuntimeException ignored) {
            // An external provider must not prevent import cleanup.
        }
        if (document.work != null) document.work.cancel(true);
    }

    private static void finishActivity(Activity owner, int request) {
        try {
            owner.finishActivity(request);
        } catch (RuntimeException ignored) {
            // The external Activity may already be gone.
        }
    }

    private static void pruneLegacyCaptures(File dir) {
        File[] files = dir.listFiles();
        if (files == null) return;
        for (File file : files) {
            if (file.getName().startsWith("capture-")) file.delete();
        }
    }

    /** Null: pending. A single zero: canceled. "!": failed. Otherwise: document data or save acknowledgement. */
    public static byte[] takeDocument(int request) {
        PendingDocument document = DOCUMENT.get();
        if (document == null || document.requestCode != request) return null;
        byte[] result = document.result;
        return result != null && DOCUMENT.compareAndSet(document, null) ? result : null;
    }

    public static int cancelDocument(int request) {
        PendingDocument pending = DOCUMENT.get();
        if (pending == null || pending.requestCode != request) return OK;
        MAIN.post(() -> {
            if (!DOCUMENT.compareAndSet(pending, null)) return;
            discardDocument(pending);
            Activity owner = pending.owner.get();
            if (owner != null && !pending.returned && !owner.isFinishing()) {
                finishActivity(owner, request);
            }
        });
        return OK;
    }

    static boolean validInput(String link, String host) {
        return link != null && link.length() <= ProfileImport.LINK_LIMIT && link.startsWith("vless://")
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
        final boolean killSwitch;
        final int requestCode;
        boolean approved;

        PendingConsent(String token, String link, String host, boolean killSwitch, int requestCode) {
            this.token = token;
            this.link = link;
            this.host = host;
            this.killSwitch = killSwitch;
            this.requestCode = requestCode;
        }
    }

    private static final class PendingDocument {
        final WeakReference<Activity> owner;
        final int requestCode;
        final CancellationSignal cancellation = new CancellationSignal();
        Future<?> work;
        byte[] export;
        boolean returned;
        volatile byte[] result;

        PendingDocument(Activity owner, int requestCode, byte[] export) {
            this.owner = new WeakReference<>(owner);
            this.requestCode = requestCode;
            this.export = export;
        }
    }
}

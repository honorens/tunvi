package app.tunvi;

import android.Manifest;
import android.app.Activity;
import android.content.Context;
import android.content.pm.PackageManager;
import android.graphics.ImageFormat;
import android.graphics.Rect;
import android.hardware.camera2.CameraAccessException;
import android.hardware.camera2.CameraCaptureSession;
import android.hardware.camera2.CameraCharacteristics;
import android.hardware.camera2.CameraDevice;
import android.hardware.camera2.CameraManager;
import android.hardware.camera2.CaptureRequest;
import android.hardware.camera2.params.StreamConfigurationMap;
import android.media.Image;
import android.media.ImageReader;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.SystemClock;
import android.util.Size;
import android.view.Display;
import android.view.Surface;

import java.nio.ByteBuffer;
import java.util.Collections;
import java.util.concurrent.atomic.AtomicReference;

/** Camera2 luma source. Gio owns the viewfinder and receives at most one pending frame. */
final class CameraPreview {
    private static final int CAMERA_PERMISSION_REQUEST = 21002;
    private static final byte[] PERMISSION = {1}, UNAVAILABLE = {2};
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static Stream active;
    private static Capture running;
    private static Activity permissionOwner;
    private static boolean foreground;

    private CameraPreview() {}

    // The main looper owns permission, stream selection and transitions. JNI polls this
    // handle from Go, and the camera thread publishes to the current Capture's mailbox.
    static final class Stream {
        volatile boolean canceled;
        volatile byte[] failure;
        volatile Capture preview;

        byte[] takeFrame() {
            if (canceled) return null;
            byte[] error = failure;
            if (error != null) return error;
            Capture capture = preview;
            if (capture == null) return null;
            byte[] latest = capture.frame.getAndSet(null);
            return canceled || preview != capture ? null : latest;
        }
    }

    static void begin(Activity host, Stream stream, boolean request) {
        if (stream.canceled) return;
        if (host == null || host.isFinishing() || (!foreground && permissionOwner != host) ||
                !host.getPackageManager().hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)) {
            stream.failure = UNAVAILABLE;
            return;
        }
        if (active != null) fail(active, UNAVAILABLE);
        active = stream;
        if (hasPermission(host)) {
            if (foreground) preview(host);
        } else if (!request) {
            fail(stream, PERMISSION);
        } else if (permissionOwner != host) {
            permissionOwner = host;
            try {
                host.requestPermissions(new String[]{Manifest.permission.CAMERA}, CAMERA_PERMISSION_REQUEST);
            } catch (RuntimeException ignored) {
                permissionOwner = null;
                fail(stream, PERMISSION);
            }
        }
    }

    static void permissionsResult(Activity host, int request) {
        if (request != CAMERA_PERMISSION_REQUEST || permissionOwner != host) return;
        permissionOwner = null;
        if (active == null) return;
        if (!hasPermission(host)) fail(active, PERMISSION);
        else if (foreground) preview(host);
    }

    static void resumed(Activity host) {
        foreground = true;
        if (active == null) return;
        if (hasPermission(host)) preview(host);
        else if (permissionOwner != host) fail(active, PERMISSION);
    }

    static void paused() {
        foreground = false;
        if (active != null) suspend(active);
    }

    static void detached(Activity host) {
        foreground = false;
        if (permissionOwner == host) permissionOwner = null;
        if (active != null) fail(active, UNAVAILABLE);
    }

    static void end(Stream stream) {
        if (active != stream) return;
        active = null;
        suspend(stream);
    }

    private static void fail(Stream stream, byte[] error) {
        stream.failure = error;
        end(stream);
    }

    private static void suspend(Stream stream) {
        Capture previous = stream.preview;
        stream.preview = null;
        if (previous != null && previous == running) previous.stop();
    }

    private static boolean hasPermission(Activity host) {
        return host.checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED;
    }

    @SuppressWarnings("deprecation") // API 24; read display rotation even for 180° flips without config events.
    private static void preview(Activity host) {
        if (active.canceled || active.preview != null) return;
        active.preview = new Capture(active, host.getApplicationContext(), host.getWindowManager().getDefaultDisplay());
        startDesiredCapture();
    }

    private static void startDesiredCapture() {
        if (running != null || active == null || active.canceled || active.preview == null) return;
        running = active.preview;
        running.start();
    }

    private static final class Capture {
        private static final long FRAME_PERIOD_NS = 95_000_000L;
        private static final long FRAME_TIMEOUT_MS = 8_000;
        private static final int HEADER_BYTES = 12;

        final Stream stream;
        final Context context;
        final Display display;
        final AtomicReference<byte[]> frame = new AtomicReference<>();
        private HandlerThread thread;
        private Handler handler;

        // These resources and callbacks belong to the camera thread.
        private CameraDevice device;
        private CameraCaptureSession session;
        private ImageReader reader;
        private boolean opening, closing, released;
        private int sensorOrientation, autofocus = CaptureRequest.CONTROL_AF_MODE_OFF;
        private boolean front;
        private long lastImageAt, lastSampleAt;

        Capture(Stream stream, Context context, Display display) {
            this.stream = stream;
            this.context = context;
            this.display = display;
        }

        void start() {
            thread = new HandlerThread("Tunvi camera");
            thread.start();
            handler = new Handler(thread.getLooper());
            handler.post(this::open);
        }

        void stop() {
            frame.set(null);
            handler.post(this::close);
        }

        private boolean obsolete() {
            return stream.canceled || stream.preview != this;
        }

        private void open() {
            if (obsolete()) {
                close();
                return;
            }
            try {
                CameraManager manager = context.getSystemService(CameraManager.class);
                String selected = null;
                CameraCharacteristics info = null;
                Size size = null;
                if (manager != null) {
                    for (String id : manager.getCameraIdList()) {
                        CameraCharacteristics candidate = manager.getCameraCharacteristics(id);
                        Size output = previewSize(candidate.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP));
                        if (output == null) continue;
                        boolean back = Integer.valueOf(CameraCharacteristics.LENS_FACING_BACK)
                                .equals(candidate.get(CameraCharacteristics.LENS_FACING));
                        if (selected == null || back) {
                            selected = id;
                            info = candidate;
                            size = output;
                        }
                        if (back) break;
                    }
                }
                if (selected == null) {
                    failCapture(UNAVAILABLE);
                    return;
                }
                Integer orientation = info.get(CameraCharacteristics.SENSOR_ORIENTATION);
                sensorOrientation = orientation == null ? 0 : orientation;
                front = Integer.valueOf(CameraCharacteristics.LENS_FACING_FRONT)
                        .equals(info.get(CameraCharacteristics.LENS_FACING));
                autofocus = focusMode(info.get(CameraCharacteristics.CONTROL_AF_AVAILABLE_MODES));
                reader = ImageReader.newInstance(size.getWidth(), size.getHeight(), ImageFormat.YUV_420_888, 2);
                reader.setOnImageAvailableListener(this::onImage, handler);
                lastImageAt = SystemClock.uptimeMillis();
                handler.postDelayed(watchdog, FRAME_TIMEOUT_MS);
                opening = true;
                manager.openCamera(selected, callbacks, handler);
            } catch (SecurityException denied) {
                opening = false;
                failCapture(PERMISSION);
            } catch (CameraAccessException | RuntimeException unavailable) {
                opening = false;
                failCapture(UNAVAILABLE);
            }
        }

        private final CameraDevice.StateCallback callbacks = new CameraDevice.StateCallback() {
            @Override public void onOpened(CameraDevice camera) {
                opening = false;
                device = camera;
                if (closing) camera.close(); // Canceled while openCamera was in flight.
                else if (obsolete()) close();
                else configure(camera);
            }

            @Override public void onDisconnected(CameraDevice camera) { deviceLost(camera); }
            @Override public void onError(CameraDevice camera, int error) { deviceLost(camera); }

            @Override public void onClosed(CameraDevice camera) {
                device = null;
                release();
            }
        };

        private void deviceLost(CameraDevice camera) {
            opening = false;
            device = camera;
            if (closing) camera.close();
            else failCapture(UNAVAILABLE);
        }

        @SuppressWarnings("deprecation") // Handler-based Camera2 sessions are supported on API 24.
        private void configure(CameraDevice camera) {
            try {
                Surface output = reader.getSurface();
                CaptureRequest.Builder request = camera.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW);
                request.addTarget(output);
                request.set(CaptureRequest.CONTROL_AF_MODE, autofocus);
                camera.createCaptureSession(Collections.singletonList(output), new CameraCaptureSession.StateCallback() {
                    @Override public void onConfigured(CameraCaptureSession configured) {
                        if (closing || obsolete()) {
                            configured.close();
                            close();
                            return;
                        }
                        session = configured;
                        try {
                            session.setRepeatingRequest(request.build(), null, handler);
                            if (autofocus == CaptureRequest.CONTROL_AF_MODE_AUTO) {
                                request.set(CaptureRequest.CONTROL_AF_TRIGGER, CaptureRequest.CONTROL_AF_TRIGGER_START);
                                session.capture(request.build(), null, handler);
                            }
                        } catch (SecurityException denied) {
                            failCapture(PERMISSION);
                        } catch (CameraAccessException | RuntimeException unavailable) {
                            failCapture(UNAVAILABLE);
                        }
                    }

                    @Override public void onConfigureFailed(CameraCaptureSession failed) {
                        failed.close();
                        failCapture(UNAVAILABLE);
                    }
                }, handler);
            } catch (SecurityException denied) {
                failCapture(PERMISSION);
            } catch (CameraAccessException | RuntimeException unavailable) {
                failCapture(UNAVAILABLE);
            }
        }

        private final Runnable watchdog = new Runnable() {
            @Override public void run() {
                if (closing || obsolete()) return;
                long remaining = FRAME_TIMEOUT_MS - (SystemClock.uptimeMillis() - lastImageAt);
                if (remaining <= 0) failCapture(UNAVAILABLE);
                else handler.postDelayed(this, remaining);
            }
        };

        private void onImage(ImageReader source) {
            if (closing || obsolete()) return;
            try (Image image = source.acquireLatestImage()) {
                if (image == null) return;
                lastImageAt = SystemClock.uptimeMillis();
                long now = SystemClock.elapsedRealtimeNanos();
                if (now - lastSampleAt < FRAME_PERIOD_NS || frame.get() != null) return;
                lastSampleAt = now;
                frame.set(luma(image));
            } catch (RuntimeException unavailable) {
                failCapture(UNAVAILABLE);
            }
        }

        private byte[] luma(Image image) {
            Rect crop = image.getCropRect();
            int width = crop.width(), height = crop.height();
            ByteBuffer data = ByteBuffer.allocate(HEADER_BYTES + width * height);
            data.putInt(width).putInt(height).putInt(rotation());
            Image.Plane plane = image.getPlanes()[0];
            // YUV_420_888 guarantees unit pixel stride for Y, but rows can have padding.
            ByteBuffer y = plane.getBuffer();
            int stride = plane.getRowStride();
            int start = y.position() + crop.top * stride + crop.left;
            if (stride == width) {
                y.position(start);
                y.get(data.array(), HEADER_BYTES, width * height);
            } else {
                for (int row = 0; row < height; row++) {
                    y.position(start + row * stride);
                    y.get(data.array(), HEADER_BYTES + row * width, width);
                }
            }
            return data.array();
        }

        private int rotation() {
            int degrees = switch (display.getRotation()) {
                case Surface.ROTATION_90 -> 90;
                case Surface.ROTATION_180 -> 180;
                case Surface.ROTATION_270 -> 270;
                default -> 0;
            };
            // Front-camera luma stays unmirrored so a QR code reads as printed.
            return (sensorOrientation + (front ? degrees : -degrees) + 360) % 360;
        }

        private void failCapture(byte[] error) {
            if (closing) return;
            MAIN.post(() -> {
                if (active == stream && stream.preview == this && !stream.canceled) fail(stream, error);
            });
            close();
        }

        private void close() {
            if (closing) return;
            closing = true;
            handler.removeCallbacks(watchdog);
            frame.set(null);
            if (session != null) session.close();
            if (device != null) device.close();
            if (reader != null) reader.close();
            if (!opening && device == null) release();
        }

        private void release() {
            if (released) return;
            released = true;
            thread.quitSafely();
            // Wait for onClosed before opening again so rapid restart cannot race the old device.
            MAIN.post(() -> {
                running = null;
                startDesiredCapture();
            });
        }
    }

    private static Size previewSize(StreamConfigurationMap outputs) {
        if (outputs == null) return null;
        Size[] sizes = outputs.getOutputSizes(ImageFormat.YUV_420_888);
        if (sizes == null) return null;
        Size best = null;
        int bestDistance = Integer.MAX_VALUE;
        for (Size size : sizes) {
            int longEdge = Math.max(size.getWidth(), size.getHeight());
            int shortEdge = Math.min(size.getWidth(), size.getHeight());
            if (longEdge > 1920 || shortEdge > 1080) continue;
            int distance = Math.abs(longEdge - 1280) + Math.abs(shortEdge - 720);
            if (distance < bestDistance) {
                bestDistance = distance;
                best = size;
            }
        }
        return best;
    }

    private static int focusMode(int[] modes) {
        if (modes == null) return CaptureRequest.CONTROL_AF_MODE_OFF;
        int fallback = CaptureRequest.CONTROL_AF_MODE_OFF;
        for (int mode : modes) {
            if (mode == CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE) return mode;
            if (mode == CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_VIDEO ||
                    (mode == CaptureRequest.CONTROL_AF_MODE_AUTO && fallback == CaptureRequest.CONTROL_AF_MODE_OFF)) {
                fallback = mode;
            }
        }
        return fallback;
    }
}

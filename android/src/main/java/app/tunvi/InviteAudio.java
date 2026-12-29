package app.tunvi;

import android.Manifest;
import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.Context;
import android.content.pm.PackageManager;
import android.media.AudioAttributes;
import android.media.AudioFocusRequest;
import android.media.AudioFormat;
import android.media.AudioManager;
import android.media.AudioRecord;
import android.media.MediaDataSource;
import android.media.MediaPlayer;
import android.media.MediaRecorder;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;

import java.util.concurrent.ArrayBlockingQueue;

/** Foreground-only microphone and player. The main looper owns session transitions. */
final class InviteAudio {
    private static final int MICROPHONE_REQUEST = 21000;
    private static final byte[] PERMISSION = {1}, FAILED = {2}, CANCELED = {3};
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final AudioAttributes ATTRIBUTES = new AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION).build();
    private static Activity permissionOwner;
    private static boolean foreground;
    private static Capture capture, recording;
    private static Playback playback;

    private InviteAudio() {}

    static final class Capture {
        // At most about one second of PCM. Never silently drop parts of a transmission.
        private final ArrayBlockingQueue<byte[]> pcm = new ArrayBlockingQueue<>(64);
        private volatile byte[] failure;
        volatile boolean canceled;
        private int sampleRate;

        byte[] take() {
            byte[] error = failure;
            return error != null ? error : pcm.poll();
        }
    }

    static final class Playback {
        // 0: preparing/playing, 1: completed, -1: failed, -2: canceled.
        volatile int status;
        volatile boolean canceled;
        private MediaPlayer player;
        private AudioManager manager;
        private AudioManager.OnAudioFocusChangeListener focusListener;
        private AudioFocusRequest focusRequest;
        private boolean hasFocus;
    }

    static void listen(Activity host, Capture input, int sampleRate) {
        if (input.canceled) return;
        if (!foreground || host == null || host.isFinishing() || capture != null ||
                sampleRate != 48000) {
            input.failure = FAILED;
            return;
        }
        input.sampleRate = sampleRate;
        capture = input;
        if (hasPermission(host)) {
            startIfReady(host);
        } else if (permissionOwner != host) {
            permissionOwner = host;
            try {
                host.requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO}, MICROPHONE_REQUEST);
            } catch (RuntimeException ignored) {
                permissionOwner = null;
                fail(input, PERMISSION);
            }
        }
    }

    static void permissionsResult(Activity host, int request) {
        if (request != MICROPHONE_REQUEST || permissionOwner != host) return;
        permissionOwner = null;
        if (capture == null) return;
        if (hasPermission(host)) startIfReady(host);
        else fail(capture, PERMISSION);
    }

    static void resumed(Activity host) {
        foreground = true;
        if (capture == null) return;
        if (hasPermission(host)) startIfReady(host);
        else if (permissionOwner != host) fail(capture, PERMISSION);
    }

    static void paused() {
        foreground = false;
        if (capture != null && permissionOwner == null) fail(capture, CANCELED);
        if (playback != null) complete(playback, -2);
    }

    static void detached(Activity host) {
        paused();
        if (permissionOwner == host) permissionOwner = null;
        if (capture != null) fail(capture, CANCELED);
    }

    static void stop(Capture input) {
        input.canceled = true;
        if (capture == input) capture = null;
        input.pcm.clear();
    }

    private static void fail(Capture input, byte[] error) {
        input.failure = error;
        stop(input);
    }

    private static boolean hasPermission(Activity host) {
        return host.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED;
    }

    private static void startIfReady(Activity host) {
        Capture input = capture;
        if (input == null || input.canceled || !foreground || recording != null
                || permissionOwner != null) return;
        if (!hasPermission(host)) {
            fail(input, PERMISSION);
            return;
        }
        recording = input;
        Context context = host.getApplicationContext();
        new Thread(() -> record(context, input), "tunvi-invite-mic").start();
    }

    @SuppressLint("MissingPermission") // Rechecked by the main looper before the worker starts.
    private static void record(Context context, Capture input) {
        AudioRecord recorder = null;
        byte[] error = FAILED;
        try {
            if (input.canceled) return;
            int minBuffer = AudioRecord.getMinBufferSize(input.sampleRate,
                    AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
            if (minBuffer <= 0) return;
            // 20 ms of samples; read into shorts so the Go byte order is always explicit.
            short[] samples = new short[input.sampleRate / 50];
            AudioManager manager = context.getSystemService(AudioManager.class);
            int source = manager != null && "true".equals(
                    manager.getProperty(AudioManager.PROPERTY_SUPPORT_AUDIO_SOURCE_UNPROCESSED))
                            ? MediaRecorder.AudioSource.UNPROCESSED : MediaRecorder.AudioSource.VOICE_RECOGNITION;
            recorder = new AudioRecord(source, input.sampleRate,
                    AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT,
                    // Half a second: a late read must not lose samples.
                    Math.max(minBuffer, input.sampleRate));
            if (recorder.getState() != AudioRecord.STATE_INITIALIZED || input.canceled) return;
            recorder.startRecording();
            if (recorder.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) return;
            int filled = 0;
            while (!input.canceled) {
                int n = recorder.read(samples, filled, samples.length - filled, AudioRecord.READ_NON_BLOCKING);
                if (n < 0) return;
                filled += n;
                if (filled == samples.length) {
                    byte[] pcm = new byte[samples.length * 2];
                    for (int i = 0; i < samples.length; i++) {
                        pcm[2 * i] = (byte) samples[i];
                        pcm[2 * i + 1] = (byte) (samples[i] >> 8);
                    }
                    if (input.canceled || !input.pcm.offer(pcm)) return;
                    filled = 0;
                }
                if (n == 0) Thread.sleep(5);
            }
        } catch (SecurityException ignored) {
            error = PERMISSION;
        } catch (InterruptedException ignored) {
            Thread.currentThread().interrupt();
        } catch (RuntimeException ignored) {
            // Recorder initialization or capture failed.
        } finally {
            if (recorder != null) {
                try {
                    if (recorder.getRecordingState() == AudioRecord.RECORDSTATE_RECORDING) recorder.stop();
                } catch (RuntimeException ignored) {
                    // Release the native recorder even if it was already stopped.
                }
                recorder.release();
            }
            byte[] result = error;
            MAIN.post(() -> {
                recording = null;
                if (capture == input && !input.canceled) fail(input, result);
                // If the old Activity was detached, only its replacement may start recording.
                Activity current = AndroidHost.foregroundActivity();
                if (current != null) startIfReady(current);
            });
        }
    }

    static void play(Playback output, byte[] wave) {
        if (output.canceled) return;
        Activity host = AndroidHost.foregroundActivity();
        if (host == null || host.isFinishing() || playback != null || wave == null || wave.length == 0
                || wave.length > ProfileImport.FILE_LIMIT) {
            output.status = -1;
            return;
        }
        playback = output;
        try {
            output.manager = host.getSystemService(AudioManager.class);
            MediaPlayer player = output.player = new MediaPlayer();
            player.setAudioAttributes(ATTRIBUTES);
            player.setOnPreparedListener(ready -> {
                if (playback != output || output.canceled) return;
                try {
                    if (takeFocus(output)) ready.start();
                    else complete(output, -1);
                } catch (RuntimeException ignored) {
                    complete(output, -1);
                }
            });
            player.setOnCompletionListener(done -> complete(output, 1));
            player.setOnErrorListener((failed, what, extra) -> {
                complete(output, -1);
                return true;
            });
            // Keep credential-bearing audio out of the app cache and shared storage.
            player.setDataSource(new MediaDataSource() {
                @Override public int readAt(long position, byte[] buffer, int offset, int size) {
                    if (size == 0) return 0;
                    if (position < 0 || position >= wave.length) return -1;
                    int count = Math.min(size, wave.length - (int) position);
                    System.arraycopy(wave, (int) position, buffer, offset, count);
                    return count;
                }
                @Override public long getSize() { return wave.length; }
                @Override public void close() {}
            });
            player.prepareAsync();
        } catch (RuntimeException ignored) {
            complete(output, -1);
        }
    }

    static void stop(Playback output) { complete(output, -2); }

    @SuppressWarnings("deprecation") // Android 7 still uses the listener-based audio-focus API.
    private static boolean takeFocus(Playback output) {
        if (output.manager == null) return false;
        output.focusListener = change -> {
            if (change < 0) MAIN.post(() -> complete(output, -2));
        };
        int result;
        if (Build.VERSION.SDK_INT >= 26) {
            output.focusRequest = new AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT)
                    .setAudioAttributes(ATTRIBUTES).setWillPauseWhenDucked(true)
                    .setOnAudioFocusChangeListener(output.focusListener, MAIN).build();
            result = output.manager.requestAudioFocus(output.focusRequest);
        } else {
            result = output.manager.requestAudioFocus(output.focusListener, AudioManager.STREAM_MUSIC,
                    AudioManager.AUDIOFOCUS_GAIN_TRANSIENT);
        }
        output.hasFocus = result == AudioManager.AUDIOFOCUS_REQUEST_GRANTED;
        return output.hasFocus;
    }

    @SuppressWarnings("deprecation")
    private static void complete(Playback output, int status) {
        if (playback != output) return;
        playback = null;
        if (output.player != null) {
            output.player.release();
            output.player = null;
        }
        if (output.hasFocus) {
            if (Build.VERSION.SDK_INT >= 26) output.manager.abandonAudioFocusRequest(output.focusRequest);
            else output.manager.abandonAudioFocus(output.focusListener);
        }
        output.status = status;
    }
}

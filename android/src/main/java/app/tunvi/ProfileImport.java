package app.tunvi;

import android.content.Context;
import android.content.res.AssetFileDescriptor;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.net.Uri;
import android.os.CancellationSignal;

import com.google.zxing.BinaryBitmap;
import com.google.zxing.DecodeHintType;
import com.google.zxing.RGBLuminanceSource;
import com.google.zxing.ReaderException;
import com.google.zxing.common.HybridBinarizer;
import com.google.zxing.qrcode.QRCodeReader;

import java.io.File;
import java.io.FileDescriptor;
import java.io.IOException;
import java.io.InputStream;
import java.io.RandomAccessFile;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.util.Collections;

final class ProfileImport {
    static final String FAILED = "!";
    static final int LINK_LIMIT = 4096;
    static final int FILE_LIMIT = 16 * 1024 * 1024;
    private static final int MAX_EDGE = 2048;
    private static final int MAX_SOURCE_EDGE = 32768;

    private ProfileImport() {}

    static byte[] document(Context context, Uri source, CancellationSignal cancellation) {
        try (AssetFileDescriptor asset = context.getContentResolver()
                .openAssetFileDescriptor(source, "r", cancellation)) {
            if (asset == null || asset.getLength() > FILE_LIMIT) return null;
            cancellation.throwIfCanceled();
            try (InputStream input = asset.createInputStream()) {
                return read(context, input, cancellation);
            }
        } catch (IOException | RuntimeException ignored) {
            return null;
        }
    }

    private static byte[] read(Context context, InputStream input,
                               CancellationSignal cancellation) throws IOException {
        // Decode from an unshared, unlinked snapshot, not a mutable provider
        // stream. A killed process leaves no named copy of the imported bytes.
        File copy = File.createTempFile("qr-input-", ".tmp", context.getCacheDir());
        try (RandomAccessFile snapshot = new RandomAccessFile(copy, "rw")) {
            if (!copy.delete()) throw new IOException("Could not unlink import snapshot");
            int size = copy(input, snapshot, cancellation);
            cancellation.throwIfCanceled();
            if (size >= 12) {
                snapshot.seek(0);
                if (snapshot.readInt() == 0x52494646) { // RIFF
                    snapshot.skipBytes(4);
                    if (snapshot.readInt() == 0x57415645) { // WAVE
                        byte[] wave = new byte[size];
                        snapshot.seek(0);
                        snapshot.readFully(wave);
                        return wave; // The Go invite codec validates the actual WAV.
                    }
                }
            }
            if (size > 0 && size <= 8192) {
                snapshot.seek(0);
                byte[] bytes = new byte[size];
                snapshot.readFully(bytes);
                try {
                    String text = StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(bytes)).toString();
                    if (text.startsWith("\ufeff")) text = text.substring(1);
                    String link = candidate(text);
                    if (!FAILED.equals(link)) return link.getBytes(StandardCharsets.UTF_8);
                } catch (IOException ignored) {
                    // A small input may still be a QR image rather than text.
                }
            }
            snapshot.seek(0);
            cancellation.throwIfCanceled();
            String link = readQr(snapshot.getFD());
            return FAILED.equals(link) ? null : link.getBytes(StandardCharsets.UTF_8);
        } finally {
            copy.delete();
        }
    }

    private static int copy(InputStream input, RandomAccessFile destination,
                            CancellationSignal cancellation) throws IOException {
        byte[] buffer = new byte[8192];
        int total = 0;
        while (true) {
            cancellation.throwIfCanceled();
            int n = input.read(buffer);
            if (n == -1) return total;
            if (n == 0) throw new IOException("Import read made no progress");
            if (n > FILE_LIMIT - total) throw new IOException("Import is too large");
            destination.write(buffer, 0, n);
            total += n;
        }
    }

    private static String readQr(FileDescriptor file) {
        BitmapFactory.Options decode = new BitmapFactory.Options();
        decode.inJustDecodeBounds = true;
        BitmapFactory.decodeFileDescriptor(file, null, decode);
        int sample = sampling(decode.outWidth, decode.outHeight);
        if (sample == 0) return FAILED;
        decode.inJustDecodeBounds = false;
        decode.inSampleSize = sample;
        decode.inScaled = false;
        decode.inPreferredConfig = Bitmap.Config.ARGB_8888;
        Bitmap image = BitmapFactory.decodeFileDescriptor(file, null, decode);
        if (image == null) return FAILED;
        try {
            int width = image.getWidth(), height = image.getHeight();
            if (width <= 0 || width > MAX_EDGE || height <= 0 || height > MAX_EDGE) return FAILED;
            int[] pixels = new int[width * height];
            image.getPixels(pixels, 0, width, 0, 0, width, height);
            return decodePixels(width, height, pixels);
        } finally {
            image.recycle();
        }
    }

    static String decodePixels(int width, int height, int[] pixels) {
        RGBLuminanceSource source = new RGBLuminanceSource(width, height, pixels);
        QRCodeReader reader = new QRCodeReader();
        var hints = Collections.singletonMap(DecodeHintType.TRY_HARDER, Boolean.TRUE);
        try {
            return candidate(reader.decode(new BinaryBitmap(new HybridBinarizer(source)), hints).getText());
        } catch (ReaderException ignored) {
            try {
                return candidate(reader.decode(new BinaryBitmap(new HybridBinarizer(source.invert())), hints).getText());
            } catch (ReaderException noCode) {
                return FAILED;
            }
        }
    }

    static int sampling(int width, int height) {
        if (width <= 0 || height <= 0 || width > MAX_SOURCE_EDGE || height > MAX_SOURCE_EDGE) return 0;
        int sample = 1;
        while ((Math.max(width, height) + sample - 1) / sample > MAX_EDGE) sample *= 2;
        return sample;
    }

    static String candidate(String text) {
        String link = text.trim();
        if (text.length() > 8192) return FAILED;
        if (link.startsWith("tunvi://open/#") || link.startsWith("https://honorens.github.io/tunvi/open/#")) {
            return link;
        }
        return link.startsWith("vless://") && text.getBytes(StandardCharsets.UTF_8).length <= LINK_LIMIT
                ? link : FAILED;
    }
}

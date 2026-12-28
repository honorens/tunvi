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
import java.io.FileInputStream;
import java.io.FileDescriptor;
import java.io.IOException;
import java.io.InputStream;
import java.io.RandomAccessFile;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.util.Collections;

final class ProfileImport {
    static final String FAILED = "!";
    private static final int FILE_LIMIT = 16 * 1024 * 1024;
    private static final int MAX_EDGE = 2048;
    private static final int MAX_SOURCE_EDGE = 32768;

    private ProfileImport() {}

    static String document(Context context, Uri source, CancellationSignal cancellation) {
        try (AssetFileDescriptor asset = context.getContentResolver()
                .openAssetFileDescriptor(source, "r", cancellation)) {
            if (asset == null || asset.getLength() > FILE_LIMIT) return FAILED;
            try (InputStream input = asset.createInputStream()) {
                return read(context, input, true, cancellation);
            }
        } catch (IOException | RuntimeException ignored) {
            return FAILED;
        }
    }

    static String capture(Context context, File source, CancellationSignal cancellation) {
        try (InputStream input = new FileInputStream(source)) {
            return read(context, input, false, cancellation);
        } catch (IOException | RuntimeException ignored) {
            return FAILED;
        }
    }

    private static String read(Context context, InputStream input, boolean acceptText,
                               CancellationSignal cancellation) throws IOException {
        // Decode from an unshared, unlinked snapshot, not a mutable provider
        // stream. A killed process leaves no named copy of the imported bytes.
        File copy = File.createTempFile("qr-input-", ".tmp", context.getCacheDir());
        try (RandomAccessFile snapshot = new RandomAccessFile(copy, "rw")) {
            if (!copy.delete()) throw new IOException("Could not unlink import snapshot");
            int size = copy(input, snapshot, cancellation);
            if (acceptText && size > 0 && size <= ProfileStore.LINK_LIMIT) {
                snapshot.seek(0);
                byte[] bytes = new byte[size];
                snapshot.readFully(bytes);
                try {
                    String text = StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(bytes)).toString();
                    if (text.startsWith("\ufeff")) text = text.substring(1);
                    String link = candidate(text);
                    if (!FAILED.equals(link)) return link;
                } catch (IOException ignored) {
                    // A small input may still be a QR image rather than text.
                }
            }
            snapshot.seek(0);
            cancellation.throwIfCanceled();
            return readQr(snapshot.getFD());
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
        if (text.length() > ProfileStore.LINK_LIMIT
                || text.getBytes(StandardCharsets.UTF_8).length > ProfileStore.LINK_LIMIT) return FAILED;
        String link = text.trim();
        return link.startsWith("vless://") ? link : FAILED;
    }
}

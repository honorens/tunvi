package app.tunvi;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.net.Uri;

import com.google.zxing.BinaryBitmap;
import com.google.zxing.DecodeHintType;
import com.google.zxing.RGBLuminanceSource;
import com.google.zxing.ReaderException;
import com.google.zxing.common.HybridBinarizer;
import com.google.zxing.qrcode.QRCodeReader;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.util.Collections;

final class ProfileImport {
    static final String FAILED = "!";
    private static final int FILE_LIMIT = 16 * 1024 * 1024;
    private static final int MAX_EDGE = 2048;
    private static final int MAX_SOURCE_EDGE = 32768;

    private ProfileImport() {}

    static String document(Context context, Uri source) {
        try (InputStream input = context.getContentResolver().openInputStream(source)) {
            return input == null ? FAILED : read(context, input, true);
        } catch (IOException | RuntimeException ignored) {
            return FAILED;
        }
    }

    static String capture(Context context, File source) {
        try (InputStream input = new FileInputStream(source)) {
            return read(context, input, false);
        } catch (IOException | RuntimeException ignored) {
            return FAILED;
        }
    }

    private static String read(Context context, InputStream input, boolean acceptText) throws IOException {
        // Decode from an unshared snapshot, not a mutable provider stream.
        File copy = File.createTempFile("qr-input-", ".tmp", context.getCacheDir());
        try {
            int size = copy(input, copy);
            if (acceptText && size <= ProfileStore.LINK_LIMIT) {
                try (InputStream file = new FileInputStream(copy)) {
                    byte[] bytes = ProfileStore.readLimited(file, ProfileStore.LINK_LIMIT);
                    String text = StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(bytes)).toString();
                    String link = candidate(text);
                    if (!FAILED.equals(link)) return link;
                } catch (IOException ignored) {
                    // A small input may still be a QR image rather than text.
                }
            }
            return readQr(copy);
        } finally {
            copy.delete();
        }
    }

    private static int copy(InputStream input, File destination) throws IOException {
        try (FileOutputStream file = new FileOutputStream(destination)) {
            byte[] buffer = new byte[8192];
            int total = 0, n;
            while ((n = input.read(buffer)) != -1) {
                if (n > FILE_LIMIT - total) throw new IOException("Import is too large");
                file.write(buffer, 0, n);
                total += n;
            }
            return total;
        }
    }

    private static String readQr(File file) {
        BitmapFactory.Options decode = new BitmapFactory.Options();
        decode.inJustDecodeBounds = true;
        BitmapFactory.decodeFile(file.getAbsolutePath(), decode);
        int sample = sampling(decode.outWidth, decode.outHeight);
        if (sample == 0) return FAILED;
        decode.inJustDecodeBounds = false;
        decode.inSampleSize = sample;
        decode.inScaled = false;
        decode.inPreferredConfig = Bitmap.Config.ARGB_8888;
        Bitmap image = BitmapFactory.decodeFile(file.getAbsolutePath(), decode);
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

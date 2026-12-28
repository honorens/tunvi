package app.tunvi;

import static org.junit.Assert.assertArrayEquals;
import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import android.content.Context;
import android.graphics.Bitmap;
import android.net.Uri;
import android.os.CancellationSignal;

import androidx.test.platform.app.InstrumentationRegistry;

import com.google.zxing.BarcodeFormat;
import com.google.zxing.common.BitMatrix;
import com.google.zxing.qrcode.QRCodeWriter;

import org.junit.Test;

import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;

public final class ProfileImportDeviceTest {
    private static final String LINK = "vless://profile@tunvi.example:443#fixture";

    @SuppressWarnings("deprecation") // WEBP is also supported on API 24.
    @Test public void readsPhotosTextAndWaveDocuments() throws Exception {
        Context context = InstrumentationRegistry.getInstrumentation().getTargetContext();
        File image = File.createTempFile("test-qr-", ".png", context.getCacheDir());
        try {
            int edge = 512;
            BitMatrix qr = new QRCodeWriter().encode(LINK, BarcodeFormat.QR_CODE, edge, edge);
            int[] pixels = new int[edge * edge];
            for (int y = 0; y < edge; y++) {
                for (int x = 0; x < edge; x++) {
                    // Rotate the image like a sideways camera photo.
                    pixels[y * edge + x] = qr.get(y, edge - x - 1) ? 0xff000000 : 0xffffffff;
                }
            }
            Bitmap bitmap = Bitmap.createBitmap(pixels, edge, edge, Bitmap.Config.ARGB_8888);
            Uri document = Uri.fromFile(image);
            try {
                for (Bitmap.CompressFormat format : new Bitmap.CompressFormat[]{
                        Bitmap.CompressFormat.PNG, Bitmap.CompressFormat.JPEG, Bitmap.CompressFormat.WEBP}) {
                    try (FileOutputStream output = new FileOutputStream(image)) {
                        assertTrue(bitmap.compress(format, 100, output));
                    }
                    assertEquals(LINK, new String(ProfileImport.document(context, document, new CancellationSignal()),
                            StandardCharsets.UTF_8));
                }
            } finally {
                bitmap.recycle();
            }

            CancellationSignal canceled = new CancellationSignal();
            canceled.cancel();
            assertNull(ProfileImport.document(context, document, canceled));

            try (FileOutputStream output = new FileOutputStream(image)) {
                output.write(("\ufeff" + LINK + "\n").getBytes(StandardCharsets.UTF_8));
            }
            assertEquals(LINK, new String(ProfileImport.document(context, document, new CancellationSignal()),
                    StandardCharsets.UTF_8));

            byte[] wave = { 'R', 'I', 'F', 'F', 4, 0, 0, 0, 'W', 'A', 'V', 'E' };
            try (FileOutputStream output = new FileOutputStream(image)) {
                output.write(wave);
            }
            assertArrayEquals(wave, ProfileImport.document(context, document, new CancellationSignal()));
        } finally {
            image.delete();
        }
    }
}

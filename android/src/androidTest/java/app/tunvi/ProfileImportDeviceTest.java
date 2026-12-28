package app.tunvi;

import static org.junit.Assert.assertEquals;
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

    @Test public void readsPhotosAndTextDocuments() throws Exception {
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
            try (FileOutputStream output = new FileOutputStream(image)) {
                assertTrue(bitmap.compress(Bitmap.CompressFormat.PNG, 100, output));
            } finally {
                bitmap.recycle();
            }
            Uri document = Uri.fromFile(image);
            assertEquals(LINK, ProfileImport.document(context, document, new CancellationSignal()));

            CancellationSignal canceled = new CancellationSignal();
            canceled.cancel();
            assertEquals(ProfileImport.FAILED, ProfileImport.document(context, document, canceled));

            try (FileOutputStream output = new FileOutputStream(image)) {
                output.write(("\ufeff" + LINK + "\n").getBytes(StandardCharsets.UTF_8));
            }
            assertEquals(LINK, ProfileImport.document(context, document, new CancellationSignal()));
        } finally {
            image.delete();
        }
    }
}

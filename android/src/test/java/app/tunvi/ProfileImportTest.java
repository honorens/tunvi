package app.tunvi;

import static org.junit.Assert.*;

import com.google.zxing.BarcodeFormat;
import com.google.zxing.common.BitMatrix;
import com.google.zxing.qrcode.QRCodeWriter;

import org.junit.Test;

public class ProfileImportTest {
    @Test public void rejectsInvalidSizesAndDownsamplesToBoundedDimensions() {
        assertEquals(0, ProfileImport.sampling(-1, 1));
        assertEquals(0, ProfileImport.sampling(1, Integer.MAX_VALUE));
        assertEquals(1, ProfileImport.sampling(2048, 100));
        assertEquals(2, ProfileImport.sampling(2049, 100));
        assertEquals(16, ProfileImport.sampling(32768, 32768));
    }

    @Test public void readsQrCandidateInNormalAndInvertedColors() throws Exception {
        String link = "vless://example@tunvi.example:443#test";
        assertEquals(link, decode(link, false));
        assertEquals(link, decode(link, true));
    }

    @Test public void rejectsNonVlessQrAndOversizedText() throws Exception {
        assertEquals(ProfileImport.FAILED, decode("https://tunvi.example", false));
        assertEquals(ProfileImport.FAILED,
                ProfileImport.candidate("vless://" + "ä".repeat(ProfileImport.LINK_LIMIT / 2)));
    }

    @Test public void acceptsTunviInviteUrlsWithoutAcceptingOtherWebLinks() throws Exception {
        for (String url : new String[]{"tunvi://open/#YWJj", "https://honorens.github.io/tunvi/open/#YWJj"}) {
            assertEquals(url, decode(url, false));
        }
        assertEquals(ProfileImport.FAILED, decode("https://example.com/tunvi/open/#YWJj", false));
    }

    private static String decode(String content, boolean inverted) throws Exception {
        BitMatrix qr = new QRCodeWriter().encode(content, BarcodeFormat.QR_CODE, 256, 256);
        int[] pixels = new int[qr.getHeight() * qr.getWidth()];
        for (int y = 0; y < qr.getHeight(); y++) {
            for (int x = 0; x < qr.getWidth(); x++) {
                pixels[y * qr.getWidth() + x] = qr.get(x, y) != inverted ? 0xff000000 : 0xffffffff;
            }
        }
        return ProfileImport.decodePixels(qr.getWidth(), qr.getHeight(), pixels);
    }
}

package app.tunvi;

import static app.tunvi.VpnStatus.*;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.AtomicFile;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.security.Key;
import java.security.KeyStore;
import java.util.Arrays;

import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.spec.GCMParameterSpec;

/** Stores a single validated profile encrypted under a non-exportable app key. */
final class ProfileStore {
    static final int LINK_LIMIT = 4096;
    private static final String ALIAS = "tunvi.profile.v1";
    private static final int NONCE = 12, TAG = 16;
    private static final byte[] AAD = "Tunvi Android profile v1".getBytes(StandardCharsets.US_ASCII);

    private ProfileStore() {}

    static synchronized String load(Context context) {
        try (FileInputStream input = file(context).openRead()) {
            byte[] record = readLimited(input, 1 + NONCE + LINK_LIMIT + TAG);
            if (record.length <= 1 + NONCE + TAG || record[0] != 1) return null;
            Key key = key(false);
            if (key == null) return null;
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(TAG * 8, record, 1, NONCE));
            cipher.updateAAD(AAD);
            byte[] clear = cipher.doFinal(record, 1 + NONCE, record.length - 1 - NONCE);
            try {
                return new String(clear, StandardCharsets.UTF_8);
            } finally {
                Arrays.fill(clear, (byte) 0);
            }
        } catch (Exception ignored) {
            return null;
        }
    }

    static synchronized int save(Context context, String link) {
        if (link == null || link.length() > LINK_LIMIT || !link.startsWith("vless://")) return INVALID_PROFILE;
        byte[] clear = link.getBytes(StandardCharsets.UTF_8);
        AtomicFile file = file(context);
        FileOutputStream output = null;
        try {
            if (clear.length > LINK_LIMIT) return INVALID_PROFILE;
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, key(true));
            byte[] nonce = cipher.getIV();
            if (nonce.length != NONCE) return UNAVAILABLE;
            cipher.updateAAD(AAD);
            byte[] encrypted = cipher.doFinal(clear);
            output = file.startWrite();
            output.write(1);
            output.write(nonce);
            output.write(encrypted);
            output.getFD().sync();
            file.finishWrite(output);
            return OK;
        } catch (Exception ignored) {
            if (output != null) file.failWrite(output);
            return UNAVAILABLE;
        } finally {
            Arrays.fill(clear, (byte) 0);
        }
    }

    static synchronized int delete(Context context) {
        try {
            KeyStore store = keyStore();
            store.deleteEntry(ALIAS);
            AtomicFile file = file(context);
            file.delete();
            return file.getBaseFile().exists() ? UNAVAILABLE : OK;
        } catch (Exception ignored) {
            return UNAVAILABLE;
        }
    }

    static byte[] readLimited(InputStream input, int limit) throws IOException {
        ByteArrayOutputStream output = new ByteArrayOutputStream();
        byte[] buffer = new byte[512];
        try {
            int n;
            while ((n = input.read(buffer)) != -1) {
                if (n > limit - output.size()) throw new IOException("Profile is too large");
                output.write(buffer, 0, n);
            }
            return output.toByteArray();
        } finally {
            Arrays.fill(buffer, (byte) 0);
        }
    }

    private static AtomicFile file(Context context) {
        return new AtomicFile(new File(context.getNoBackupFilesDir(), "vpn-profile"));
    }

    private static KeyStore keyStore() throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        return store;
    }

    private static Key key(boolean create) throws Exception {
        Key key = keyStore().getKey(ALIAS, null);
        if (key != null || !create) return key;
        KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        generator.init(new KeyGenParameterSpec.Builder(ALIAS,
                KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .build());
        return generator.generateKey();
    }
}

package app.tunvi;

import static app.tunvi.VpnStatus.*;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.AtomicFile;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileNotFoundException;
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

/** Stores the server list encrypted under a non-exportable app key. */
final class ServerStore {
    static final int LIMIT = 1024 * 1024;
    private static final String ALIAS = "tunvi.servers";
    private static final int NONCE = 12, TAG = 16;
    private static final byte[] AAD = "Tunvi server list".getBytes(StandardCharsets.US_ASCII);

    private ServerStore() {}

    /** Null if the list cannot be read, empty if there is none. */
    static synchronized byte[] load(Context context) {
        AtomicFile file = file(context);
        try (FileInputStream input = file.openRead()) {
            byte[] record = readLimited(input, NONCE + LIMIT + TAG);
            Key key = key(false);
            if (key == null) return new byte[0]; // without its key the file is worthless
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(TAG * 8, record, 0, NONCE));
            cipher.updateAAD(AAD);
            return cipher.doFinal(record, NONCE, record.length - NONCE);
        } catch (FileNotFoundException none) {
            return new byte[0];
        } catch (Exception ignored) {
            return null;
        }
    }

    /** Replaces the list. An empty one is erased together with its key. */
    static synchronized int save(Context context, String servers) {
        if (servers == null) return UNAVAILABLE;
        if (servers.isEmpty()) return erase(context);
        byte[] clear = servers.getBytes(StandardCharsets.UTF_8);
        AtomicFile file = file(context);
        FileOutputStream output = null;
        try {
            if (clear.length > LIMIT) return UNAVAILABLE;
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, key(true));
            byte[] nonce = cipher.getIV();
            if (nonce.length != NONCE) return UNAVAILABLE;
            cipher.updateAAD(AAD);
            byte[] encrypted = cipher.doFinal(clear);
            output = file.startWrite();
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

    private static int erase(Context context) {
        try {
            AtomicFile file = file(context);
            file.delete();
            keyStore().deleteEntry(ALIAS);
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
                if (n > limit - output.size()) throw new IOException("Server list is too large");
                output.write(buffer, 0, n);
            }
            return output.toByteArray();
        } finally {
            Arrays.fill(buffer, (byte) 0);
        }
    }

    private static AtomicFile file(Context context) {
        return new AtomicFile(new File(context.getNoBackupFilesDir(), "servers"));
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

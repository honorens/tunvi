package app.tunvi;

import static app.tunvi.VpnStatus.*;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.AtomicFile;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.Closeable;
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
        try (Lock ignored = new Lock(context)) {
            return read(context);
        } catch (IOException ignored) {
            return null;
        }
    }

    /** The link of the selected server, or null. */
    static String selected(Context context) {
        byte[] list = load(context);
        if (list == null || list.length == 0) return null;
        try {
            // The format is savedServers in internal/gui/servers.go.
            JSONObject saved = new JSONObject(new String(list, StandardCharsets.UTF_8));
            return saved.getJSONArray("links").getString(saved.getInt("selected"));
        } catch (JSONException ignored) {
            return null;
        } finally {
            Arrays.fill(list, (byte) 0);
        }
    }

    private static byte[] read(Context context) {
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
    static synchronized int save(Context context, byte[] servers) {
        try (Lock ignored = new Lock(context)) {
            return servers.length == 0 ? erase(context) : write(context, servers);
        } catch (IOException ignored) {
            return UNAVAILABLE;
        }
    }

    private static int write(Context context, byte[] clear) {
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

    /** The VPN process reads the list as well, and AtomicFile does not expect other processes. */
    private static final class Lock implements Closeable {
        private final FileOutputStream file;

        Lock(Context context) throws IOException {
            file = new FileOutputStream(new File(context.getNoBackupFilesDir(), "servers.lock"));
            try {
                file.getChannel().lock(); // held until the file is closed
            } catch (IOException | RuntimeException error) {
                file.close();
                throw error;
            }
        }

        @Override public void close() throws IOException { file.close(); }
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

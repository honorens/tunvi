package app.tunvi;

import static app.tunvi.VpnStatus.*;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;

/** Private, credential-free IPC. Its state lives with the actual VPN owner. */
public final class VpnControl extends ContentProvider {
    static final VpnLease LEASE = new VpnLease();
    static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static TunviVpnService service; // :vpn main thread only

    static final String QUERY = "query", RESERVE = "reserve", HANDOFF = "handoff",
            ABANDON = "abandon", STOP = "stop", FAIL = "fail", PROTECT = "protect";
    private static final String VALUE = "value";

    static int request(Context context, String method, String token) {
        int unavailable = QUERY.equals(method) ? packed(FAILED, UNAVAILABLE) : UNAVAILABLE;
        Uri address = Uri.parse("content://" + context.getPackageName() + ".vpn-control");
        try {
            Bundle result = context.getContentResolver().call(address, method, token, null);
            return result == null ? unavailable : result.getInt(VALUE, unavailable);
        } catch (RuntimeException ignored) {
            return unavailable;
        }
    }

    static void attach(TunviVpnService owner) {
        service = owner;
    }

    static void detach(TunviVpnService owner) {
        if (service == owner) service = null;
    }

    static void stop(String token) {
        String owned = LEASE.stop(token);
        if (owned == null) return;
        MAIN.post(() -> {
            if (service != null) service.stopFromControl(owned);
        });
    }

    /** The process is new. If the system killed the previous one, not every device restarts the service. */
    @Override public boolean onCreate() {
        if (VpnProtection.wanted(getContext())) MAIN.post(() -> VpnProtection.resume(getContext()));
        return true;
    }

    @Override public Bundle call(String method, String token, Bundle extras) {
        int result;
        switch (method) {
            case QUERY:
                result = LEASE.query();
                break;
            case RESERVE:
                if (token == null || token.length() != 36) {
                    result = UNAVAILABLE;
                    break;
                }
                result = LEASE.reserve(token);
                if (result == OK) {
                    MAIN.postDelayed(() -> LEASE.timeout(token, AWAITING_PERMISSION), 45_000);
                }
                break;
            case HANDOFF:
                result = LEASE.handoff(token) ? OK : UNAVAILABLE;
                if (result == OK) {
                    MAIN.postDelayed(() -> LEASE.timeout(token, CONNECTING), 8_000);
                }
                break;
            case ABANDON:
                LEASE.expireIfUnadopted(token, PERMISSION_DENIED);
                result = OK;
                break;
            case FAIL:
                LEASE.expireIfUnadopted(token, CONNECT_FAILED);
                result = OK;
                break;
            case STOP:
                stop(token);
                result = OK;
                break;
            case PROTECT:
                // The argument is a set of flags here.
                result = VpnProtection.save(getContext(), Integer.parseInt(token)) ? OK : UNAVAILABLE;
                break;
            default:
                result = UNSUPPORTED;
        }
        Bundle out = new Bundle();
        out.putInt(VALUE, result);
        return out;
    }

    @Override public Cursor query(Uri uri, String[] projection, String selection,
                                 String[] selectionArgs, String sortOrder) {
        throw new UnsupportedOperationException();
    }
    @Override public String getType(Uri uri) { return null; }
    @Override public Uri insert(Uri uri, ContentValues values) { throw new UnsupportedOperationException(); }
    @Override public int delete(Uri uri, String selection, String[] args) { throw new UnsupportedOperationException(); }
    @Override public int update(Uri uri, ContentValues values, String selection, String[] args) {
        throw new UnsupportedOperationException();
    }
}

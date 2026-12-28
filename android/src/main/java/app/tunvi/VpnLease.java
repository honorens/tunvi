package app.tunvi;

import static app.tunvi.VpnStatus.*;

/** Serializes permission/start/stop across the Activity and service Binder queues. */
final class VpnLease {
    private String token;
    private int state = IDLE;
    private int code = OK;
    private boolean adopted;

    synchronized int query() {
        return packed(state, code);
    }

    synchronized int reserve(String next) {
        if (token != null) return BUSY;
        token = next;
        state = AWAITING_PERMISSION;
        code = OK;
        return OK;
    }

    synchronized boolean handoff(String request) {
        if (!matches(request) || state != AWAITING_PERMISSION) return false;
        state = CONNECTING;
        return true;
    }

    synchronized boolean adopt(String request) {
        if (!matches(request) || state != CONNECTING || adopted) return false;
        adopted = true;
        return true;
    }

    synchronized void expireIfUnadopted(String request, int failure) {
        if (matches(request) && !adopted) finish(request, failure);
    }

    synchronized void timeout(String request, int phase) {
        if (state == phase) expireIfUnadopted(request, TIMEOUT);
    }

    synchronized boolean running(String request) {
        return matches(request) && adopted && state != DISCONNECTING;
    }

    synchronized boolean report(String request, int next) {
        if (!running(request)) return false;
        state = next;
        return true;
    }

    /** Null request means stop the currently owned operation. */
    synchronized String stop(String request) {
        if (token == null || (request != null && !matches(request))) return null;
        if (!adopted) {
            finish(token, OK);
            return null;
        }
        state = DISCONNECTING;
        return token;
    }

    synchronized void finish(String request, int failure) {
        if (!matches(request)) return;
        token = null;
        adopted = false;
        state = failure == OK ? IDLE : FAILED;
        code = failure;
    }

    private boolean matches(String request) {
        return token != null && token.equals(request);
    }
}

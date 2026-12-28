package app.tunvi;

import static app.tunvi.VpnStatus.*;
import static org.junit.Assert.*;

import org.junit.Test;

public class VpnLeaseTest {
    private final VpnLease lease = new VpnLease();

    @Test public void lateConsentCannotResurrectCanceledRequest() {
        assertEquals(OK, lease.reserve("old"));
        assertEquals(packed(AWAITING_PERMISSION, OK), lease.query());
        assertNull(lease.stop(null));
        assertEquals(OK, lease.reserve("new"));
        assertFalse(lease.handoff("old"));
        assertFalse(lease.adopt("old"));
        lease.expireIfUnadopted("old", TIMEOUT);
        assertEquals(packed(AWAITING_PERMISSION, OK), lease.query());
    }

    @Test public void staleDeliveryCannotAdoptAfterCancellation() {
        assertEquals(OK, lease.reserve("old"));
        assertTrue(lease.handoff("old"));
        assertNull(lease.stop(null));
        assertFalse(lease.adopt("old"));
        assertEquals(packed(IDLE, OK), lease.query());
    }

    @Test public void adoptedRequestRemainsOwnedUntilTeardown() {
        assertEquals(OK, lease.reserve("owned"));
        assertTrue(lease.handoff("owned"));
        assertTrue(lease.adopt("owned"));
        assertFalse(lease.adopt("owned"));
        assertEquals(BUSY, lease.reserve("other"));
        assertNull(lease.stop("other"));
        assertTrue(lease.report("owned", CONNECTED));
        assertEquals("owned", lease.stop("owned"));
        assertEquals(packed(DISCONNECTING, OK), lease.query());
        assertFalse(lease.report("owned", CONNECTED));
        assertEquals(BUSY, lease.reserve("other"));
        lease.finish("owned", OK);
        assertEquals(packed(IDLE, OK), lease.query());
        assertEquals(OK, lease.reserve("other"));
    }

    @Test public void permissionFailureIsTerminalButAdoptedStartIgnoresPermissionTimer() {
        assertEquals(OK, lease.reserve("denied"));
        lease.expireIfUnadopted("denied", PERMISSION_DENIED);
        assertEquals(packed(FAILED, PERMISSION_DENIED), lease.query());
        assertEquals(OK, lease.reserve("granted"));
        assertTrue(lease.handoff("granted"));
        assertTrue(lease.adopt("granted"));
        lease.expireIfUnadopted("granted", TIMEOUT);
        assertEquals(packed(CONNECTING, OK), lease.query());
        assertTrue(lease.report("granted", RECONNECTING));
        assertEquals(packed(RECONNECTING, OK), lease.query());
    }

    @Test public void latePermissionHandoffGetsItsOwnDeadline() {
        assertEquals(OK, lease.reserve("pending"));
        assertTrue(lease.handoff("pending"));
        lease.timeout("pending", AWAITING_PERMISSION);
        assertEquals(packed(CONNECTING, OK), lease.query());
        lease.timeout("pending", CONNECTING);
        assertEquals(packed(FAILED, TIMEOUT), lease.query());
        assertFalse(lease.adopt("pending"));
    }
}

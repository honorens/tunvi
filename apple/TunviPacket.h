#pragma once

#include <stdint.h>

// Implemented by the Go c-archive. Start borrows a NUL-terminated VLESS link
// and two NUL-terminated dotted-decimal IPv4 addresses (no ports): the pinned
// uplink endpoint and the resolver installed inside the tunnel. The provider
// resolves the uplink endpoint before installing tunnel DNS. Start copies
// anything it needs before returning (1 locally ready, 0 failed).
// Start/Stop are serialized by the provider on a worker queue and must both
// be bounded. Local readiness is not remote verification.
int32_t TunviPacketStart(char *link, char *endpointIPv4, char *dnsIPv4, int32_t policy);
void TunviPacketStop(void);

// Input borrows one raw datagram, must return promptly and never retain it.
// A full input queue may drop packets. Health returns 1 for a fresh,
// independent data-plane probe through this engine, 0 for no verified probe
// yet (or stale), and a negative value for a terminal engine failure.
int32_t TunviPacketInput(void *packet, int32_t len);
int32_t TunviPacketHealth(void);

// Native callbacks; no Apple/Go objects cross the ABI. Output copies one raw
// IP datagram before returning (1 accepted, 0 not accepted). Protect binds an
// IPv4 transport socket to the active physical interface (1 success, 0 deny).
int32_t TunviPacketOutput(void *packet, int32_t len);
int32_t TunviPacketProtect(int32_t fd);
// Binds an independent IPv4 probe socket to this tunnel, never the uplink.
// Returns 1 on success and 0 if the virtual interface is not available.
int32_t TunviPacketBindProbe(int32_t fd);

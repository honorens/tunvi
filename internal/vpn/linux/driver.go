// Package linux provides the Linux VPN platform boundary. Host VPN operation is
// explicitly unavailable until a packet data plane and privileged owner exist.
package linux

import (
	"context"

	"github.com/honorens/tunvi/internal/vpn"
)

// Driver reports that this build has no Linux system VPN owner. It is
// stateless and never invokes pkexec, opens a TUN, or changes the network.
type Driver struct{}

var _ vpn.Driver = Driver{}

func (Driver) Query(ctx context.Context) (vpn.SystemSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return vpn.SystemSnapshot{}, err
	}
	return vpn.SystemSnapshot{State: vpn.Failed, Code: vpn.CodeUnsupported}, nil
}

func (Driver) Connect(ctx context.Context, _ vpn.Request) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return vpn.CodeUnsupported
}

// There cannot be an owned or pending session in this build.
func (Driver) Cancel(ctx context.Context) error     { return ctx.Err() }
func (Driver) Disconnect(ctx context.Context) error { return ctx.Err() }

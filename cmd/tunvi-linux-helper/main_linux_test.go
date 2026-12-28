//go:build linux && !android && (amd64 || arm64)

package main

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/vpn/linux"
)

func TestInvokingUID(t *testing.T) {
	for _, s := range []string{"", "0", "01", "+1", "-1", " 1", "4294967295", "4294967296"} {
		if _, ok := invokingUID(s); ok {
			t.Errorf("admitted UID %q", s)
		}
	}
	if uid, ok := invokingUID("1000"); !ok || uid != 1000 {
		t.Fatalf("UID = %d, %t", uid, ok)
	}
}

func TestProtocolEntryRejectsWithoutASetup(t *testing.T) {
	for _, op := range []linux.ControlOp{linux.Start, linux.Dial, linux.Stop} {
		app, input, err := linux.NewControlPair()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { app.Close() })
		helper, err := linux.TakeHelperControl(input, uint32(os.Geteuid()))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { helper.Close() })
		if err := app.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		result := make(chan bool, 1)
		// An already-canceled owner never uses a real network, regardless of
		// whether the developer's system has installed the preview.
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		go func() { result <- linux.ServePrivileged(ctx, helper) }()
		if packet, fd, err := app.Receive(); packet.Op != linux.Ready || fd != nil || err != nil {
			t.Fatalf("Ready response: %+v, %v, %v", packet, fd, err)
		}
		request := linux.ControlPacket{Op: op}
		if op == linux.Start {
			request.Endpoint = netip.MustParseAddr("1.2.3.4")
		}
		if err := app.Send(request, nil); err != nil {
			t.Fatal(err)
		}
		if got, want := <-result, op == linux.Start; got != want {
			t.Fatalf("op %d: rejection sent = %t, want %t", op, got, want)
		}
		if op == linux.Start {
			packet, fd, err := app.Receive()
			if packet.Op != linux.RejectedUnsupported || fd != nil || err != nil {
				t.Fatalf("Start response: %+v, %v, %v", packet, fd, err)
			}
		}
		if _, _, err := app.Receive(); !errors.Is(err, io.EOF) {
			t.Fatalf("op %d: expected EOF: %v", op, err)
		}
	}
}

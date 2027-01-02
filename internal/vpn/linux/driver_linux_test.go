//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"context"
	"sync"
	"testing"
	"time"
)

// An unreachable server must not cost the channel: the helper would take it for
// the end of the app and remove the guard of the kill switch.
func TestDialsBehindAnUnreachableServerKeepTheChannel(t *testing.T) {
	app, helper := testControlPair(t)
	const answerTime = 300 * time.Millisecond
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			packet, _, err := helper.Receive()
			if err != nil {
				return
			}
			op := Healthy
			if packet.Op == Dial {
				op = DialFailed
				time.Sleep(answerTime)
			}
			if helper.Send(ControlPacket{Op: op}, nil) != nil {
				return
			}
		}
	}()
	pipe := helperPipe{channel: app, lock: make(chan struct{}, 1)}
	var dials sync.WaitGroup
	for range 3 {
		dials.Go(func() {
			// Ends while the request of the first caller is under way, and while
			// the others wait for their turn.
			ctx, cancel := context.WithTimeout(t.Context(), answerTime/2)
			defer cancel()
			if conn, err := pipe.dial(ctx); err == nil {
				conn.Close()
				t.Error("an unreachable server was dialed")
			}
		})
	}
	dials.Wait()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	packet, _, err := pipe.exchange(ctx, ControlPacket{Op: Check})
	if err != nil || packet.Op != Healthy || pipe.closed.Load() {
		t.Fatalf("the channel is gone: %+v, %v", packet, err)
	}
	app.Close()
	<-done
}

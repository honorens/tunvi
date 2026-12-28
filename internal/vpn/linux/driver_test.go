package linux

import (
	"context"
	"testing"

	"github.com/honorens/tunvi/internal/vpn"
)

func TestUnimplementedPlatformFailsClosed(t *testing.T) {
	driver := Driver{}
	ctx := t.Context()
	want := vpn.SystemSnapshot{State: vpn.Failed, Code: vpn.CodeUnsupported}
	for _, policy := range []vpn.Policy{vpn.Strict, vpn.RussiaBypass} {
		if err := driver.Connect(ctx, vpn.Request{Policy: policy}); err != vpn.CodeUnsupported {
			t.Errorf("Connect(%d) = %v", policy, err)
		}
	}
	if err := driver.Disconnect(ctx); err != nil {
		t.Errorf("Disconnect: %v", err)
	}
	if err := driver.Cancel(ctx); err != nil {
		t.Errorf("Cancel: %v", err)
	}
	if got, err := driver.Query(ctx); err != nil || got != want {
		t.Errorf("Query = (%+v, %v), want (%+v, nil)", got, err, want)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := driver.Query(canceled); err != context.Canceled {
		t.Errorf("canceled Query: %v", err)
	}
	if err := driver.Connect(canceled, vpn.Request{}); err != context.Canceled {
		t.Errorf("canceled Connect: %v", err)
	}
	if err := driver.Disconnect(canceled); err != context.Canceled {
		t.Errorf("canceled Disconnect: %v", err)
	}
	if err := driver.Cancel(canceled); err != context.Canceled {
		t.Errorf("canceled Cancel: %v", err)
	}
}

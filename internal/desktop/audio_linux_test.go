//go:build linux && !android && cgo

package desktop

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/invite"
)

func TestLinuxALSANullDevice(t *testing.T) {
	if os.Getenv("TUNVI_TEST_ALSA") != "1" {
		t.Skip("set TUNVI_TEST_ALSA=1 to test with the ALSA runtime")
	}
	// Test the system library and PCM operations without accessing the
	// desktop user's real microphone or playing sound through speakers.
	config := filepath.Join(t.TempDir(), "alsa.conf")
	if err := os.WriteFile(config, []byte("pcm.!default { type null }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALSA_CONFIG_PATH", config)
	p, err := invite.Parse(desktopLink)
	if err != nil {
		t.Fatal(err)
	}
	wav, err := invite.WAV(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := PlayAudio(ctx, wav); err != nil {
		t.Fatal(err)
	}
	pcm, err := openPCM(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer stopPCM(pcm)
	cancelListen, done := context.WithCancel(ctx)
	src := alsaInput{cancelListen, pcm}
	if n, err := io.ReadFull(src, make([]byte, 128)); n != 128 || err != nil {
		t.Errorf("capture = %d bytes, %v", n, err)
	}
	done()
	if _, err := src.Read(make([]byte, 128)); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled capture error = %v", err)
	}
}

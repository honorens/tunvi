//go:build (linux && !android) || windows

package desktop

import (
	"context"
	"errors"
	"testing"

	"github.com/honorens/tunvi/internal/invite"
)

func TestDesktopPlaybackFormat(t *testing.T) {
	p, err := invite.Parse(desktopLink)
	if err != nil {
		t.Fatal(err)
	}
	wav, err := invite.WAV(p)
	if err != nil {
		t.Fatal(err)
	}
	if pcm, err := playbackPCM(wav); err != nil || len(pcm) != len(wav)-44 {
		t.Fatal("rejected the generated audio")
	}
	if _, err := playbackPCM(wav[:len(wav)-1]); err == nil {
		t.Fatal("accepted truncated audio")
	}
	wav[24] = 0 // incompatible sample rate
	if _, err := playbackPCM(wav); err == nil {
		t.Fatal("accepted incompatible format")
	}
}

func TestDesktopAudioCanceledBeforeOpen(t *testing.T) {
	if !NativeAudio {
		t.Skip("this build has no native audio")
	}
	p, err := invite.Parse(desktopLink)
	if err != nil {
		t.Fatal(err)
	}
	wav, err := invite.WAV(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ListenAudio(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("listen error = %v", err)
	}
	if err := PlayAudio(ctx, wav); !errors.Is(err, context.Canceled) {
		t.Fatalf("play error = %v", err)
	}
}

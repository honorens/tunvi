//go:build (linux && !android) || windows

package main

import (
	"context"
	"errors"

	"github.com/honorens/tunvi/internal/desktop"
	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

func configureAudio(opts *gui.Options) {
	if !desktop.NativeAudio {
		return
	}
	// A new attempt can start while cancellation of the previous native
	// stream is still cleaning up. Take turns using the audio device.
	audio := make(chan struct{}, 1)
	acquire := func(ctx context.Context) error {
		select {
		case audio <- struct{}{}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	opts.ListenAudio = func(ctx context.Context) (profile.Profile, error) {
		if err := acquire(ctx); err != nil {
			return profile.Profile{}, err
		}
		defer func() { <-audio }()
		p, err := desktop.ListenAudio(ctx)
		if errors.Is(err, desktop.ErrAudioPermission) {
			return profile.Profile{}, gui.ErrAudioPermission
		}
		return p, err
	}
	opts.PlayAudio = func(ctx context.Context, wav []byte) error {
		if err := acquire(ctx); err != nil {
			return err
		}
		defer func() { <-audio }()
		return desktop.PlayAudio(ctx, wav)
	}
}

func registerOpenURL() error { return desktop.RegisterOpenURL() }

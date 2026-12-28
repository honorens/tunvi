//go:build linux && !android && !cgo

package desktop

import (
	"context"
	"errors"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

var errCGOAudio = errors.New("this build has no native ALSA support")

// NativeAudio reports whether this build includes desktop audio.
const NativeAudio = false

func ListenAudio(context.Context) (profile.Profile, error) { return profile.Profile{}, errCGOAudio }
func PlayAudio(context.Context, []byte) error              { return errCGOAudio }

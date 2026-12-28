//go:build !android && !ios

// Package desktop supplies native desktop integration for Gio.
package desktop

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ncruces/zenity"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

var errFile = errors.New("could not open the Tunvi invite file")

// PickInvite uses the native picker and detects QR pictures, text and WAV by
// content after selection. The all-files option also accepts extensionless
// invites or invites with a custom filename.
func PickInvite(ctx context.Context) (profile.Profile, error) {
	path, err := zenity.SelectFile(zenity.Context(ctx), zenity.FileFilters{
		{Name: "Tunvi", Patterns: []string{"*.txt", "*.png", "*.jpg", "*.jpeg", "*.webp", "*.wav"}, CaseFold: true},
		{Patterns: []string{"*"}},
	})
	if err := dialogError(ctx, err); err != nil {
		return profile.Profile{}, err
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return profile.Profile{}, errFile
	}
	f, err := os.Open(path)
	if err != nil {
		return profile.Profile{}, errFile
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return profile.Profile{}, errFile
	}
	return readInvite(ctx, f)
}

func readInvite(ctx context.Context, src io.Reader) (profile.Profile, error) {
	p, err := invite.Read(cancelReader{ctx, src})
	if ctx.Err() != nil {
		return profile.Profile{}, ctx.Err()
	}
	return p, err
}

type cancelReader struct {
	ctx context.Context
	src io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

// SaveAudio exports the complete generated WAV using the native save dialog.
// Files contain credentials, so use private permissions where supported.
func SaveAudio(ctx context.Context, wav []byte) error {
	path, err := zenity.SelectFileSave(zenity.Context(ctx), zenity.ConfirmOverwrite(),
		zenity.Filename("Tunvi.wav"), zenity.FileFilter{Name: "WAV", Patterns: []string{"*.wav"}, CaseFold: true})
	if err := dialogError(ctx, err); err != nil {
		return err
	}
	return replaceFile(ctx, path, wav, 0o600)
}

func dialogError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, zenity.ErrCanceled) {
		return context.Canceled
	}
	return err
}

func replaceFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tunvi-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if mode != 0o600 {
		err = f.Chmod(mode)
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

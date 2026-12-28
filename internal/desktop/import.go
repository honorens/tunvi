//go:build !android && !ios

// Package desktop supplies native file import and credential storage for Gio.
package desktop

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/multi/qrcode"
	"github.com/ncruces/zenity"
	_ "golang.org/x/image/webp"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

var errImage = errors.New("expected one Tunvi QR code")

// PickCode opens the system image chooser and imports a single profile.
func PickCode(ctx context.Context) (profile.Profile, error) {
	path, err := zenity.SelectFile(zenity.Context(ctx), zenity.FileFilter{
		Name: "QR", Patterns: []string{"*.png", "*.jpg", "*.jpeg", "*.webp"}, CaseFold: true,
	})
	if errors.Is(err, zenity.ErrCanceled) || ctx.Err() != nil {
		return profile.Profile{}, context.Canceled
	}
	if err != nil {
		return profile.Profile{}, errImage
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return profile.Profile{}, errImage
	}
	f, err := os.Open(path)
	if err != nil {
		return profile.Profile{}, errImage
	}
	defer f.Close()
	return decodeCode(ctx, f)
}

func decodeCode(ctx context.Context, src io.Reader) (profile.Profile, error) {
	if err := ctx.Err(); err != nil {
		return profile.Profile{}, err
	}
	// Decode the same bounded snapshot we inspected, even if the file changes.
	const maxBytes = 16 << 20
	data, err := io.ReadAll(io.LimitReader(src, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return profile.Profile{}, errImage
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 21 || cfg.Height < 21 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16<<20 {
		return profile.Profile{}, errImage
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return profile.Profile{}, errImage
	}
	if err := ctx.Err(); err != nil {
		return profile.Profile{}, err
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return profile.Profile{}, errImage
	}
	codes, err := qrcode.NewQRCodeMultiReader().DecodeMultiple(bitmap, map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true})
	if ctx.Err() != nil {
		return profile.Profile{}, ctx.Err()
	}
	if err != nil || len(codes) != 1 {
		return profile.Profile{}, errImage
	}
	return profile.Parse(codes[0].GetText())
}

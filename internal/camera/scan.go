package camera

import (
	"context"
	"errors"
	"image"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/multi/qrcode"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

// Scan decodes only the square shown in the viewfinder. A bounded hand-off
// keeps slow decoders off both the native camera queue and the UI thread.
func Scan(ctx context.Context, stream Stream, request bool, preview func(*image.Gray)) (profile.Profile, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	frames := make(chan *image.Gray, 1)
	stopped := make(chan error, 1)
	go func() {
		stopped <- stream(ctx, request, func(frame *image.Gray) {
			select {
			case frames <- frame:
			default:
			}
		})
	}()
	reader := qrcode.NewQRCodeMultiReader()
	hints := map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true}
	for {
		select {
		case <-ctx.Done():
			return profile.Profile{}, ctx.Err()
		case err := <-stopped:
			if err == nil {
				err = ErrUnavailable
			}
			return profile.Profile{}, err
		case frame := <-frames:
			if frame == nil || ctx.Err() != nil {
				continue
			}
			r := frame.Bounds()
			side := min(r.Dx(), r.Dy())
			if side < 21 {
				continue
			}
			origin := r.Min.Add(image.Pt((r.Dx()-side)/2, (r.Dy()-side)/2))
			square := frame.SubImage(image.Rectangle{Min: origin, Max: origin.Add(image.Pt(side, side))}).(*image.Gray)
			preview(square)
			// Use the Y plane directly, including any native row padding.
			luma, err := gozxing.NewPlanarYUVLuminanceSource(square.Pix, square.Stride, side, 0, 0, side, side, false)
			if err != nil {
				continue
			}
			bitmap, err := gozxing.NewBinaryBitmap(gozxing.NewHybridBinarizer(luma))
			if err != nil {
				continue
			}
			codes, err := reader.DecodeMultiple(bitmap, hints)
			if err != nil || len(codes) == 0 {
				continue
			}
			if len(codes) != 1 {
				return profile.Profile{}, errors.New("multiple QR codes in view")
			}
			return profile.Parse(codes[0].GetText())
		}
	}
}

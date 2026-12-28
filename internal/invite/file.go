package invite

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/multi/qrcode"
	_ "golang.org/x/image/webp"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

const maxFileBytes = 16 << 20

var errFile = errors.New("expected a valid Tunvi invite file")

// Read imports one profile from a WAV invite, PNG/JPEG/WebP QR image, or text
// file. Files are detected by content rather than by their names.
func Read(r io.Reader) (profile.Profile, error) {
	src := bufio.NewReader(&progressReader{r: r})
	header, err := src.Peek(12)
	if err != nil && err != io.EOF {
		return profile.Profile{}, errFile
	}
	wav := len(header) >= 12 && string(header[:4]) == "RIFF" && string(header[8:12]) == "WAVE"
	picture := bytes.HasPrefix(header, []byte("\x89PNG\r\n\x1a\n")) ||
		bytes.HasPrefix(header, []byte("\xff\xd8")) ||
		(len(header) >= 12 && string(header[:4]) == "RIFF" && string(header[8:12]) == "WEBP")
	limit := maxTextBytes
	if wav || picture {
		limit = maxFileBytes
	}
	data, err := io.ReadAll(io.LimitReader(src, int64(limit)+1))
	if err != nil || len(data) > limit {
		return profile.Profile{}, errFile
	}
	switch {
	case wav:
		pcm, ok := wavSamples(data)
		if !ok {
			return profile.Profile{}, errFile
		}
		return Listen(context.Background(), bytes.NewReader(pcm))
	case picture:
		return readQR(data)
	default:
		return Parse(string(data))
	}
}

func readQR(data []byte) (profile.Profile, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "webp") ||
		cfg.Width < 21 || cfg.Height < 21 || cfg.Width > 8192 || cfg.Height > 8192 ||
		cfg.Width*cfg.Height > 16<<20 {
		return profile.Profile{}, errFile
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return profile.Profile{}, errFile
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return profile.Profile{}, errFile
	}
	codes, err := qrcode.NewQRCodeMultiReader().DecodeMultiple(bitmap, map[gozxing.DecodeHintType]any{
		gozxing.DecodeHintType_TRY_HARDER: true,
	})
	if err != nil || len(codes) != 1 {
		return profile.Profile{}, errFile
	}
	return Parse(codes[0].GetText())
}

// wavSamples validates the RIFF envelope and walks its word-aligned chunks.
// Unknown chunks are allowed, but duplicate or incompatible audio is not.
func wavSamples(data []byte) ([]byte, bool) {
	le := binary.LittleEndian
	if uint64(le.Uint32(data[4:8]))+8 != uint64(len(data)) {
		return nil, false
	}
	var pcm []byte
	format := false
	for rest := data[12:]; len(rest) != 0; {
		if len(rest) < 8 {
			return nil, false
		}
		size := uint64(le.Uint32(rest[4:8]))
		padded := size + size%2
		if padded > uint64(len(rest)-8) {
			return nil, false
		}
		chunk := rest[8 : 8+int(size)]
		switch string(rest[:4]) {
		case "fmt ":
			if format || len(chunk) < 16 ||
				(len(chunk) != 16 && (len(chunk) < 18 || int(le.Uint16(chunk[16:18])) != len(chunk)-18)) ||
				le.Uint16(chunk[0:2]) != 1 || le.Uint16(chunk[2:4]) != 1 ||
				le.Uint32(chunk[4:8]) != SampleRate || le.Uint32(chunk[8:12]) != SampleRate*2 ||
				le.Uint16(chunk[12:14]) != 2 || le.Uint16(chunk[14:16]) != 16 {
				return nil, false
			}
			format = true
		case "data":
			if !format || pcm != nil || len(chunk) == 0 || len(chunk)%2 != 0 {
				return nil, false
			}
			pcm = chunk
		}
		rest = rest[8+int(padded):]
	}
	return pcm, pcm != nil
}

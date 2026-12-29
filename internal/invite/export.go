package invite

import (
	"github.com/skip2/go-qrcode"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

// File is a confidential document that Read accepts on another device.
type File struct {
	Name string // suggested to the person who saves it
	Type string // MIME type
	Data []byte
}

// SoundFile holds the sound for a nearby microphone.
func SoundFile(p profile.Profile) (File, error) {
	wav, err := WAV(p)
	return File{"Tunvi-invite.wav", "audio/wav", wav}, err
}

// TextFile holds the invitation link.
func TextFile(p profile.Profile) (File, error) {
	link := Link(p)
	if link == "" {
		return File{}, errLink
	}
	return File{"Tunvi-invite.txt", "text/plain", []byte(link + "\n")}, nil
}

// PictureFile holds the QR code that the app shows, with its quiet zone. It
// contains the raw link, which other VPN clients can scan as well.
func PictureFile(p profile.Profile) (File, error) {
	if !p.IsValid() {
		return File{}, errLink
	}
	const pixelsPerModule = 12
	png, err := qrcode.Encode(p.Link(), qrcode.Low, -pixelsPerModule)
	return File{"Tunvi-invite.png", "image/png", png}, err
}

//go:build !android && !ios

package desktop

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/skip2/go-qrcode"
)

const desktopLink = "vless://00000000-0000-4000-8000-000000000000@vpn.example.com:443" +
	"?encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F" +
	"&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1&host=vpn.example.com#tunvi-test"

func TestImportDesktopQR(t *testing.T) {
	qr, err := qrcode.New(desktopLink, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	img := qr.Image(512)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p, err := readInvite(t.Context(), &buf)
	if err != nil || p.Link() != desktopLink {
		t.Fatal("could not import the generated code")
	}
	two := image.NewRGBA(image.Rect(0, 0, 1024, 512))
	for _, x := range []int{0, 512} {
		draw.Draw(two, img.Bounds().Add(image.Pt(x, 0)), img, image.Point{}, draw.Src)
	}
	if err := png.Encode(&buf, two); err != nil {
		t.Fatal(err)
	}
	if _, err := readInvite(t.Context(), &buf); err == nil {
		t.Fatal("accepted ambiguous QR image")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readInvite(ctx, &buf); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

func TestImportDesktopTextAndAudio(t *testing.T) {
	p, err := readInvite(t.Context(), strings.NewReader(desktopLink))
	if err != nil || p.Link() != desktopLink {
		t.Fatal("could not import plain text")
	}
	wav, err := invite.WAV(p)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "invite.wav")
	if err := replaceFile(t.Context(), path, wav, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := replaceFile(ctx, path, nil, 0o600); !errors.Is(err, context.Canceled) {
		t.Fatal("did not cancel writing")
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, wav) {
		t.Fatal("did not preserve the complete WAV")
	}
	p, err = readInvite(t.Context(), bytes.NewReader(data))
	if err != nil || p.Link() != desktopLink {
		t.Fatal("could not import the saved WAV")
	}
}

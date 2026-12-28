//go:build !android && !ios

package desktop

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"strings"
	"testing"

	"github.com/skip2/go-qrcode"
	"github.com/zalando/go-keyring"

	"github.com/honorens/tunvi/internal/vpn/profile"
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
	p, err := decodeCode(t.Context(), &buf)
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
	if _, err := decodeCode(t.Context(), &buf); !errors.Is(err, errImage) {
		t.Fatal("accepted ambiguous QR image")
	}
	if _, err := decodeCode(t.Context(), strings.NewReader(desktopLink)); !errors.Is(err, errImage) {
		t.Fatal("accepted plain text")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := decodeCode(ctx, &buf); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

func TestRememberDesktopProfile(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	v := Vault{}
	ctx := t.Context()
	p, err := profile.Parse(desktopLink)
	if err != nil || v.Save(ctx, p) != nil {
		t.Fatal("save failed")
	}
	got, err := v.Load(ctx)
	if err != nil || got.Link() != desktopLink {
		t.Fatal("incorrect profile")
	}
	for range 2 {
		if err := v.Delete(ctx); err != nil {
			t.Fatalf("delete must be idempotent: %v", err)
		}
	}
	if got, err := v.Load(ctx); err != nil || got.IsValid() {
		t.Fatal("profile not deleted")
	}
	if v.Save(ctx, profile.Profile{}) == nil {
		t.Fatal("stored invalid profile")
	}
}

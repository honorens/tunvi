package invite

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/skip2/go-qrcode"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

const testLink = "vless://00000000-0000-4000-8000-000000000000@vpn.example.com:443" +
	"?encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F" +
	"&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1&host=vpn.example.com#tunvi-test"

func testProfile(t *testing.T) profile.Profile {
	t.Helper()
	p, err := profile.Parse(testLink)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func requireProfile(t *testing.T, p profile.Profile, err error) {
	t.Helper()
	if err != nil || p.Link() != testLink {
		t.Fatalf("could not recover the profile: %v", err)
	}
}

func TestLinks(t *testing.T) {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(testLink))
	https := "https://honorens.github.io/tunvi/open/#" + encoded
	app := "tunvi://open/#" + encoded
	if Link(testProfile(t)) != https || Link(profile.Profile{}) != "" {
		t.Fatal("wrong link export")
	}
	for name, input := range map[string]string{
		"raw": testLink, "HTTPS": https, "app": app, "text": " \ufeff\t" + app + " \r\n",
	} {
		t.Run(name, func(t *testing.T) {
			p, err := Parse(input)
			requireProfile(t, p, err)
		})
	}
	raw := func(s string) string { return appPrefix + base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, input := range map[string]string{
		"host":          "https://example.net/tunvi/open/#" + encoded,
		"scheme":        "http://honorens.github.io/tunvi/open/#" + encoded,
		"user":          "https://user@honorens.github.io/tunvi/open/#" + encoded,
		"port":          "https://honorens.github.io:443/tunvi/open/#" + encoded,
		"case":          "HTTPS://honorens.github.io/tunvi/open/#" + encoded,
		"path":          "https://honorens.github.io/tunvi/open#" + encoded,
		"escaped path":  "https://honorens.github.io/tunvi/%6fpen/#" + encoded,
		"query":         "tunvi://open/?#" + encoded,
		"app user":      "tunvi://user@open/#" + encoded,
		"app host":      "tunvi:///open/#" + encoded,
		"app port":      "tunvi://open:80/#" + encoded,
		"app path":      "tunvi://open/no/#" + encoded,
		"padding":       app + "=",
		"extra hash":    app + "#",
		"escapes":       appPrefix + "%64" + encoded[1:],
		"newline":       appPrefix + encoded[:10] + "\n" + encoded[10:],
		"nested invite": raw(https),
		"noncanonical":  raw(" " + testLink),
		"overlong raw":  raw(strings.Repeat("a", profile.MaxLinkBytes+1)),
		"overlong text": strings.Repeat(" ", maxTextBytes) + testLink,
		"broken raw":    testLink + "#private",
		"empty":         appPrefix,
	} {
		t.Run(name, func(t *testing.T) {
			p, err := Parse(input)
			if p.IsValid() || !errors.Is(err, errLink) || strings.Contains(err.Error(), "00000000") {
				t.Fatal("accepted invalid input or returned a non-redacted error")
			}
		})
	}
}

func TestReadTextAndQR(t *testing.T) {
	qr := func(text string) image.Image {
		code, err := qrcode.New(text, qrcode.Medium)
		if err != nil {
			t.Fatal(err)
		}
		return code.Image(512)
	}
	var pngCode, jpgCode bytes.Buffer
	raw := qr(testLink)
	if err := png.Encode(&pngCode, raw); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpgCode, qr(Link(testProfile(t))), nil); err != nil {
		t.Fatal(err)
	}
	// The lossless WebP fixture is a QR of the synthetic testLink.
	webpCode, err := os.ReadFile("testdata/profile.webp")
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]io.Reader{
		"text": strings.NewReader("\ufeff" + testLink + "\r\n"),
		"PNG":  &pngCode,
		"JPEG": &jpgCode,
		"WebP": bytes.NewReader(webpCode),
	} {
		t.Run(name, func(t *testing.T) {
			p, err := Read(iotest.OneByteReader(r))
			requireProfile(t, p, err)
		})
	}
	two := image.NewRGBA(image.Rect(0, 0, 1024, 512))
	for _, x := range []int{0, 512} {
		draw.Draw(two, raw.Bounds().Add(image.Pt(x, 0)), raw, image.Point{}, draw.Src)
	}
	if err := png.Encode(&pngCode, two); err != nil {
		t.Fatal(err)
	}
	if p, err := Read(&pngCode); p.IsValid() || !errors.Is(err, errFile) {
		t.Fatal("accepted multiple QR codes")
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestExportedFilesCanBeRead(t *testing.T) {
	names := map[string]bool{}
	for _, export := range []func(profile.Profile) (File, error){SoundFile, TextFile, PictureFile} {
		file, err := export(testProfile(t))
		if err != nil {
			t.Fatal(err)
		}
		if names[file.Name] || file.Type == "" {
			t.Errorf("unusable name or type: %q, %q", file.Name, file.Type)
		}
		names[file.Name] = true
		p, err := Read(bytes.NewReader(file.Data))
		requireProfile(t, p, err)
		if _, err := export(profile.Profile{}); err == nil {
			t.Errorf("%s was made from an invalid profile", file.Name)
		}
	}
}

func TestFileBoundsAndErrors(t *testing.T) {
	// Rewrite only the IHDR dimensions and checksum; the body should not
	// be touched because the dimensions are rejected by DecodeConfig.
	var oversized bytes.Buffer
	if err := png.Encode(&oversized, image.NewGray(image.Rect(0, 0, 21, 21))); err != nil {
		t.Fatal(err)
	}
	data := oversized.Bytes()
	binary.BigEndian.PutUint32(data[16:20], 8192)
	binary.BigEndian.PutUint32(data[20:24], 8192)
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))

	for name, r := range map[string]io.Reader{
		"dimensions": &oversized,
		"image bytes": io.MultiReader(strings.NewReader("\x89PNG\r\n\x1a\n"), readFunc(func(p []byte) (int, error) {
			clear(p)
			return len(p), nil
		})),
		"text bytes": strings.NewReader(testLink + strings.Repeat(" ", maxTextBytes)),
		"empty":      readFunc(func([]byte) (int, error) { return 0, nil }),
		"I/O error":  readFunc(func([]byte) (int, error) { return 0, errors.New(testLink) }),
	} {
		t.Run(name, func(t *testing.T) {
			if p, err := Read(r); p.IsValid() || !errors.Is(err, errFile) {
				t.Fatal("accepted bad file or returned a non-redacted error")
			}
		})
	}
}

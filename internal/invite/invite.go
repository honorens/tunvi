// Package invite transfers confidential Tunvi connection profiles as links,
// files, or acoustic data. The transfer formats do not encrypt the profile.
package invite

import (
	"encoding/base64"
	"errors"
	"strings"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

const (
	httpsPrefix = "https://honorens.github.io/tunvi/open/#"
	appPrefix   = "tunvi://open/#"
	// Unpadded base64 needs ceil(4*n/3) bytes. Allow a little extra room
	// for surrounding whitespace and the optional UTF-8 BOM.
	maxTextBytes = len(httpsPrefix) + (4*profile.MaxLinkBytes+2)/3 + 64
)

var errLink = errors.New("expected a valid Tunvi access link")

// Link returns the confidential HTTPS invite, or an empty string for an
// invalid profile.
func Link(p profile.Profile) string {
	if !p.IsValid() {
		return ""
	}
	return httpsPrefix + base64.RawURLEncoding.EncodeToString([]byte(p.Link()))
}

// Parse accepts a raw VLESS link or an exact Tunvi invite URL. The fragment
// of an invite is an unpadded base64url encoding of the raw profile link.
func Parse(text string) (profile.Profile, error) {
	if len(text) > maxTextBytes {
		return profile.Profile{}, errLink
	}
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "\ufeff"))
	raw := text
	if !strings.HasPrefix(text, "vless://") {
		encoded, ok := strings.CutPrefix(text, httpsPrefix)
		if !ok {
			encoded, ok = strings.CutPrefix(text, appPrefix)
		}
		if !ok || len(encoded) > base64.RawURLEncoding.EncodedLen(profile.MaxLinkBytes) ||
			strings.ContainsAny(encoded, "\r\n") {
			return profile.Profile{}, errLink
		}
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err != nil {
			return profile.Profile{}, errLink
		}
		raw = string(decoded)
	}
	return parseRaw(raw)
}

func parseRaw(raw string) (profile.Profile, error) {
	p, err := profile.Parse(raw)
	if err != nil || p.Link() != raw {
		return profile.Profile{}, errLink
	}
	return p, nil
}

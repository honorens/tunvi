package profile_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

const (
	id         = "00112233-4455-4677-8899-aabbccddeeff"
	host       = "vpn.example.com"
	authKey    = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE"
	publicKey  = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI"
	shortID    = "deadbeef01234567"
	encryption = "mlkem768x25519plus.native.0rtt." + authKey
	path       = "/0123456789abcdef0123456789abcdef/"
	commonLink = "vless://" + id + "@" + host + ":443?encryption=" + encryption +
		"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F"
	tlsLink = commonLink + "&mode=packet-up&security=tls&sni=" + host +
		"&fp=firefox&alpn=h2%2Chttp%2F1.1&host=" + host + "#tunvi-" + host
	realityLink = commonLink + "&mode=auto&security=reality&sni=" + host +
		"&fp=firefox&pbk=" + publicKey + "&sid=" + shortID + "&spx=%2F#tunvi-" + host
)

func TestParseSetupLinks(t *testing.T) {
	tls := profile.Connection{
		ID: id, Encryption: encryption, Security: "tls", SNI: host,
		HTTPHost: host, Path: path, Mode: "packet-up",
	}
	reality := profile.Connection{
		ID: id, Encryption: encryption, Security: "reality", SNI: host,
		Path: path, Mode: "auto", PublicKey: publicKey, ShortID: shortID,
	}
	distinctHosts := tls
	distinctHosts.SNI = "cert.example.com"
	distinctHosts.HTTPHost = "proxy.example.com"
	distinctLink := strings.NewReplacer("sni="+host, "sni="+distinctHosts.SNI, "host="+host, "host="+distinctHosts.HTTPHost).Replace(tlsLink)

	tests := []struct {
		name, link, label string
		want              profile.Connection
	}{
		{"tls and proxy", tlsLink, "tunvi-" + host, tls},
		{"reality", realityLink, "tunvi-" + host, reality},
		{"older release", strings.Replace(tlsLink, "#tunvi-", "#tunnelvision-", 1), "tunnelvision-" + host, tls},
		{"independent names", distinctLink, "tunvi-" + host, distinctHosts},
		{"encoded display name", strings.Replace(tlsLink, "#tunvi-"+host, "#D%C3%A9mo%20VPN", 1), "Démo VPN", tls},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := profile.Parse(" \r\n" + tt.link + "\t\n")
			if err != nil {
				t.Fatal(err)
			}
			if !p.IsValid() || p.Label() != tt.label || p.Host() != host || p.Port() != 443 || p.Link() != tt.link {
				t.Fatal("unexpected profile metadata")
			}
			settings := p.Connection()
			if settings != tt.want {
				t.Fatal("unexpected outbound connection settings")
			}
			settings.ID = "changed"
			copyOfProfile := p
			if copyOfProfile.Connection() != tt.want || p.Link() != tt.link {
				t.Fatal("changing the settings copy mutated the profile")
			}
		})
	}
}

func TestParseRejectsInvalidLinks(t *testing.T) {
	swap := func(from, to string) string { return strings.Replace(tlsLink, from, to, 1) }
	swapReality := func(from, to string) string { return strings.Replace(realityLink, from, to, 1) }
	tests := map[string]string{
		"empty":                    "",
		"oversized raw input":      strings.Repeat(" ", profile.MaxLinkBytes-len(tlsLink)+1) + tlsLink,
		"two lines":                tlsLink + "\n" + tlsLink,
		"leading line":             "link:\n" + tlsLink,
		"wrong scheme":             swap("vless", "https"),
		"opaque":                   swap("vless://", "vless:"),
		"no user":                  swap(id+"@", ""),
		"non-UUID user":            swap(id, "user"),
		"non-v4 UUID":              swap(id, "00112233-4455-5677-8899-aabbccddeeff"),
		"bad UUID variant":         swap(id, "00112233-4455-4677-7899-aabbccddeeff"),
		"bad UUID escape":          swap(id, id+"%Q5"),
		"password":                 swap(id+"@", id+":private@"),
		"empty password":           swap(id+"@", id+":@"),
		"absent port":              swap(":443?", "?"),
		"invalid port":             swap(":443?", ":x?"),
		"unexpected port":          swap(":443?", ":8443?"),
		"IPv4 authority":           swap("@"+host, "@192.0.2.10"),
		"IPv6 authority":           swap("@"+host, "@[2001:db8::1]"),
		"bad DNS label":            swap("@"+host, "@-vpn.example.com"),
		"invalid authority escape": swap("@"+host, "@vpn.ex%ZZ.com"),
		"URL path":                 swap(":443?", ":443/config.json?"),
		"newline before fragment":  swap("#", "\n#"),
		"unknown parameter":        swap("#", "&extra=true#"),
		"insecure":                 swap("#", "&allowInsecure=1#"),
		"duplicate mode":           swap("#", "&mode=packet-up#"),
		"escaped duplicate mode":   swap("#", "&%6dode=packet-up#"),
		"trailing separator":       swap("#", "&#"),
		"bare parameter":           swap("#", "&unused#"),
		"bad escape in query":      swap("fp=firefox", "fp=firefox%"),
		"empty required parameter": swap("fp=firefox", "fp="),
		"wrong fingerprint":        swap("fp=firefox", "fp=unsafe"),
		"wrong ALPN":               swap("h2%2Chttp%2F1.1", "h3"),
		"missing HTTP host":        swap("&host="+host, ""),
		"unsafe HTTP host":         swap("&host="+host, "&host="+host+"%0d%0a"),
		"unsafe SNI":               swap("sni="+host, "sni=127.0.0.1"),
		"none encryption":          swap(encryption, "none"),
		"injected encryption":      swap(encryption, encryption+"%22%7D"),
		"noncanonical encoding":    swap(authKey, authKey[:len(authKey)-1]+"F"),
		"wrong encryption mode":    swap(".native.", ".random."),
		"another transport":        swap("type=xhttp", "type=tcp"),
		"another flow":             swap("flow=xtls-rprx-vision", "flow=xtls-rprx-vision-udp443"),
		"wrong path":               swap("0123456789abcdef0123456789abcdef", "other"),
		"wrong TLS mode":           swap("mode=packet-up", "mode=auto"),
		"wrong security":           swap("security=tls", "security=none"),
		"TLS with Reality setting": swap("#", "&pbk="+publicKey+"#"),
		"Reality with TLS field":   swapReality("#", "&host="+host+"#"),
		"bad Reality key":          swapReality(publicKey, publicKey+"="),
		"bad Reality short ID":     swapReality(shortID, "xyz"),
		"wrong SpiderX":            swapReality("spx=%2F", "spx=%2Fother"),
		"missing label":            swap("#tunvi-"+host, ""),
		"second fragment":          tlsLink + "#also",
		"blank label":              swap("#tunvi-"+host, "#%20"),
		"oversized label":          swap("#tunvi-"+host, "#"+strings.Repeat("a", 267)),
		"bad escape in label":      tlsLink + "%",
		"invalid UTF-8 label":      tlsLink + "%FF",
		"encoded line break":       tlsLink + "%0A",
		"bidi override label":      tlsLink + "%E2%80%AE",
		"bidi isolate label":       tlsLink + "%E2%81%A6",
		"line separator in label":  tlsLink + "\u2028x",
	}
	for name, link := range tests {
		t.Run(name, func(t *testing.T) {
			p, err := profile.Parse(link)
			if err == nil || p.IsValid() || p.Link() != "" || p.Connection() != (profile.Connection{}) {
				t.Fatal("invalid input did not return an error and the zero profile")
			}
			assertNoSecrets(t, err.Error())
		})
	}
}

func TestMaxLinkBytesAndLegacyLabel(t *testing.T) {
	domain := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." +
		strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	link := strings.NewReplacer(host, domain, "#tunvi-", "#tunnelvision-").Replace(tlsLink)
	p, err := profile.Parse(strings.Repeat(" ", profile.MaxLinkBytes-len(link)) + link)
	if err != nil || p.Link() != link || p.Host() != domain || p.Label() != "tunnelvision-"+domain {
		t.Fatal("maximum-length legacy domain or raw input was rejected")
	}
}

func TestFormattingRedactsProfileAndConnection(t *testing.T) {
	// Formatting must not show even an untrusted display name.
	p, err := profile.Parse(strings.Replace(realityLink, "#tunvi-"+host, "#"+id, 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{p.String(), p.GoString(), p.Connection().String(), p.Connection().GoString()} {
		assertNoSecrets(t, text)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		assertNoSecrets(t, fmt.Sprintf(verb, p))
		assertNoSecrets(t, fmt.Sprintf(verb, p.Connection()))
		assertNoSecrets(t, fmt.Sprintf(verb, struct{ Profile profile.Profile }{p}))
	}
}

func TestZeroProfile(t *testing.T) {
	var p profile.Profile
	if p.IsValid() || p.Link() != "" || p.Label() != "" || p.Host() != "" || p.Port() != 0 ||
		p.Connection() != (profile.Connection{}) {
		t.Fatal("unexpected data from zero profile")
	}
}

func assertNoSecrets(t *testing.T, text string) {
	t.Helper()
	for _, secret := range []string{"vless://", id, authKey, publicKey, shortID, path, host} {
		if strings.Contains(text, secret) {
			t.Fatal("diagnostic exposed profile data")
		}
	}
}

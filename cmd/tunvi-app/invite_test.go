package main

import (
	"strings"
	"testing"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

func TestNativeInviteActivation(t *testing.T) {
	const raw = "vless://00000000-0000-4000-8000-000000000000@vpn.example.com:443" +
		"?encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
		"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F" +
		"&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1&host=vpn.example.com#example"
	p, err := profile.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	web := invite.Link(p)
	_, fragment, ok := strings.Cut(web, "#")
	if !ok {
		t.Fatal("invitation has no fragment")
	}

	receiveInviteURL(raw)
	receiveInviteURL(web)
	receiveInviteURL("tunvi://open/#invalid")
	select {
	case <-incomingInvites:
		t.Fatal("invalid or non-native URL was accepted")
	default:
	}
	receiveInviteURL("tunvi://open/#" + fragment)
	select {
	case p := <-incomingInvites:
		if p.Link() != raw {
			t.Fatal("activation accepted the wrong profile")
		}
	default:
		t.Fatal("native URL did not queue the profile for the window")
	}
}

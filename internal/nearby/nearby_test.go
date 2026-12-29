package nearby

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

const testLink = "vless://00000000-0000-4000-8000-000000000000@vpn.example.com:443" +
	"?encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F" +
	"&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1&host=vpn.example.com#tunvi-test"

type sender struct {
	target string
	codes  chan string
	done   chan error
}

func startSender(t *testing.T) sender {
	t.Helper()
	p, err := profile.Parse(testLink)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := sender{listener.Addr().String(), make(chan string, maxCodes), make(chan error, 1)}
	listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	listen := func() (net.Listener, error) { return net.Listen("tcp4", s.target) }
	go func() { s.done <- serve(ctx, listen, p, func(code string) { s.codes <- code }) }()
	return s
}

func wrongCode(code string) string {
	last := '0' + (code[len(code)-1]-'0'+1)%10
	return code[:len(code)-1] + string(rune(last))
}

func (s sender) search(t *testing.T, code string) (profile.Profile, error) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	return search(ctx, []string{"127.0.0.1:1", s.target}, code)
}

func TestTransfer(t *testing.T) {
	s := startSender(t)
	code := <-s.codes
	if len(code) != CodeDigits {
		t.Fatalf("code %q", code)
	}
	if _, err := s.search(t, wrongCode(code)); !errors.Is(err, ErrCode) {
		t.Fatalf("a wrong code returned %v", err)
	}
	p, err := s.search(t, code)
	if err != nil || p.Link() != testLink {
		t.Fatalf("the profile was not received: %v", err)
	}
	if err := <-s.done; err != nil {
		t.Fatalf("the sender did not finish: %v", err)
	}
}

func TestWrongCodesReplaceTheCode(t *testing.T) {
	s := startSender(t)
	for range maxCodes {
		code := <-s.codes
		var guesses sync.WaitGroup
		for range maxGuesses {
			guesses.Go(func() {
				if _, err := s.search(t, wrongCode(code)); err == nil {
					t.Error("a wrong code returned a profile")
				}
			})
		}
		guesses.Wait()
	}
	select {
	case err := <-s.done:
		if !errors.Is(err, errGuesses) {
			t.Fatalf("the sender returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the sender still accepts guesses")
	}
}

// Anything that never proves a code, such as a port scan, must not use up guesses.
func TestStrayConnectionsAreFree(t *testing.T) {
	s := startSender(t)
	code := <-s.codes
	for i := range 2 * maxGuesses {
		var conn net.Conn
		var err error
		for range 50 {
			if conn, err = net.Dial("tcp4", s.target); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			_, _ = conn.Write(bytes.Repeat([]byte("GET / HTTP/1.1\r\n"), 8))
			_, _ = io.Copy(io.Discard, conn)
		}
		conn.Close()
	}
	if p, err := s.search(t, code); err != nil || p.Link() != testLink {
		t.Fatalf("the profile was not received: %v", err)
	}
}

func TestWrongCodeIsReportedSoon(t *testing.T) {
	s := startSender(t)
	code := <-s.codes
	targets := []string{s.target}
	for i := range 2000 { // reserved addresses, most of which never answer
		targets = append(targets, netip.AddrPortFrom(netip.AddrFrom4([4]byte{240, 0, byte(i >> 8), byte(i)}), 1).String())
	}
	start := time.Now()
	if _, err := search(t.Context(), targets, wrongCode(code)); !errors.Is(err, ErrCode) {
		t.Fatalf("a wrong code returned %v", err)
	}
	if took := time.Since(start); took > 2*wrongPause {
		t.Fatalf("the person waits %v", took)
	}
}

func TestSearchEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := search(ctx, []string{"127.0.0.1:1"}, "000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("nobody is sending: %v", err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	if _, err := search(ctx, []string{"127.0.0.1:1"}, "000000"); !errors.Is(err, context.Canceled) {
		t.Errorf("the search was canceled: %v", err)
	}
	none := func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("203.0.113.7/24")} }
	if _, err := Receive(t.Context(), none, "000000"); !errors.Is(err, ErrNoNetwork) {
		t.Errorf("a public address is not a local network: %v", err)
	}
}

func TestHosts(t *testing.T) {
	home := hosts(local([]netip.Prefix{netip.MustParsePrefix("192.168.1.20/24"), netip.MustParsePrefix("fe80::1/64")}))
	if len(home) != 253 || home[0].String() != "192.168.1.19" || home[1].String() != "192.168.1.21" {
		t.Errorf("home network: %d hosts, first %v", len(home), home[:2])
	}
	hotspot := hosts(local([]netip.Prefix{netip.MustParsePrefix("172.20.10.2/28")}))
	if len(hotspot) != 13 {
		t.Errorf("iPhone hotspot: %v", hotspot)
	}
	if large := hosts(local([]netip.Prefix{netip.MustParsePrefix("10.1.2.3/8")})); len(large) != 1021 {
		t.Errorf("a large network is not limited: %d hosts", len(large))
	}
}

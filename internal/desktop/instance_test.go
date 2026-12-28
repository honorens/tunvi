//go:build !android && !ios

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSecondInstanceOpensTheFirst(t *testing.T) {
	dir, err := os.MkdirTemp("", "tunvi") // t.TempDir can exceed the length of a socket path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "app.sock")
	opened := make(chan string, 1)
	first, err := Claim(socket, "", func(url string) { opened <- url })
	if err != nil || first == nil {
		t.Fatalf("could not start: %v", err)
	}
	for _, url := range []string{"", "tunvi://open/#YWJj"} {
		if second, err := Claim(socket, url, func(string) {}); second != nil || err != nil {
			t.Fatalf("a second instance started: %v", err)
		}
		select {
		case got := <-opened:
			if got != url {
				t.Fatal("the requested URL was not forwarded unchanged")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the running instance was not asked to open")
		}
	}
	first.Close()
	// A crashed instance leaves its file behind.
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	next, err := Claim(socket, "", func(string) {})
	if err != nil || next == nil {
		t.Fatalf("could not start again: %v", err)
	}
	next.Close()
}

func TestLaunchURL(t *testing.T) {
	const url = "tunvi://open/#YWJj"
	if got := LaunchURL([]string{"--", "vless://other", "TUNVI://open/#YWJj"}); got != url {
		t.Fatalf("LaunchURL = %q", got)
	}
	if got := LaunchURL([]string{"https://example.com/tunvi://", "tunvi:"}); got != "" {
		t.Fatalf("unsupported argument returned: %q", got)
	}
}

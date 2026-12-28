//go:build linux && !android

package desktop

import (
	"strings"
	"testing"
)

func TestDesktopProtocolEntry(t *testing.T) {
	entry, err := desktopEntry(`/opt/Tunvi 100%/$demo"test\more/tunvi-app`)
	const command = `Exec="/opt/Tunvi 100%%/\\$demo\\"test\\\\more/tunvi-app" %u`
	if err != nil || !strings.Contains(string(entry), command+"\n") {
		t.Fatalf("desktop entry = %s, %v", entry, err)
	}
	if _, err := desktopEntry("/opt/tunvi\nExec=other"); err == nil {
		t.Fatal("accepted a line break in an executable path")
	}
}

//go:build linux && !android

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutostart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "autostart", tunviDesktopID)
	for range 2 { // both changes can be repeated
		if err := SetAutostart(t.Context(), true); err != nil {
			t.Fatal(err)
		}
	}
	entry, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(entry), `" `+BackgroundArgument+"\n") || strings.Contains(string(entry), "%u") {
		t.Fatalf("entry: %v\n%s", err, entry)
	}
	for range 2 {
		if err := SetAutostart(t.Context(), false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the entry is still there")
	}
	if !InBackground([]string{BackgroundArgument}) || InBackground([]string{"tunvi://open/#x"}) {
		t.Fatal("wrong start mode")
	}
}

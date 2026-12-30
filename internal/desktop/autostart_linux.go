//go:build linux && !android

package desktop

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// SetAutostart adds the app to the programs that the desktop starts after the
// sign-in, or removes it.
func SetAutostart(ctx context.Context, on bool) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "autostart", tunviDesktopID)
	if !on {
		if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	entry, err := autostartEntry(exe)
	if err != nil {
		return err
	}
	if old, _ := os.ReadFile(path); bytes.Equal(old, entry) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return replaceFile(ctx, path, entry, 0o644)
}

func autostartEntry(exe string) ([]byte, error) {
	entry, err := desktopEntry(exe)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(entry), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "Exec=") {
			lines[i] = strings.TrimSuffix(line, "%u") + BackgroundArgument
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

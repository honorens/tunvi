//go:build linux && !android

package desktop

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed app.tunvi.desktop
var tunviDesktopEntry string

const tunviDesktopID = "app.tunvi.desktop"
const tunviProtocolMIME = "x-scheme-handler/tunvi"

// RegisterOpenURL integrates the extracted Linux app with the user's desktop.
// A distro can instead install app.tunvi.desktop with tunvi-app on PATH.
func RegisterOpenURL() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// go run uses a disposable executable; never register that path.
	if tmp := os.TempDir() + string(os.PathSeparator) + "go-build"; strings.HasPrefix(exe, tmp) {
		return nil
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		data = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(data, "applications")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	entry, err := desktopEntry(exe)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, tunviDesktopID)
	if old, _ := os.ReadFile(path); !bytes.Equal(entry, old) {
		if err := replaceFile(context.Background(), path, entry, 0o644); err != nil {
			return err
		}
	}
	// Don't override a user's explicit choice of a different handler.
	xdg, err := exec.LookPath("xdg-mime")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	current, err := exec.CommandContext(ctx, xdg, "query", "default", tunviProtocolMIME).Output()
	if err != nil || len(bytes.TrimSpace(current)) != 0 {
		return err
	}
	return exec.CommandContext(ctx, xdg, "default", tunviDesktopID, tunviProtocolMIME).Run()
}

func desktopEntry(exe string) ([]byte, error) {
	if !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\n\r\x00") {
		return nil, errors.New("unsupported executable path in desktop entry")
	}
	// Exec is parsed twice: first as a desktop entry string, then as a
	// command line. The latter also expands field codes such as %u.
	arg := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, `$`, `\\$`, "`", "\\\\`", "%", "%%").Replace(exe)
	entry := strings.Replace(tunviDesktopEntry, "Exec=tunvi-app %u", `Exec="`+arg+`" %u`, 1)
	icon := filepath.Join(filepath.Dir(exe), "tunvi.png")
	if fi, err := os.Stat(icon); err == nil && fi.Mode().IsRegular() {
		entry = strings.Replace(entry, "Icon=tunvi", "Icon="+strings.ReplaceAll(icon, `\`, `\\`), 1)
	}
	return []byte(entry), nil
}

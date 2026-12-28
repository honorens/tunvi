package desktop

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// RegisterOpenURL sets up the portable and installed GUI in HKCU only.
// The installed preview performs this on the desktop owner's first launch,
// not in its elevated installer (which may be a different account).
func RegisterOpenURL() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	tmp := strings.TrimRight(os.TempDir(), `/\`) + `\go-build`
	if strings.HasPrefix(strings.ToLower(exe), strings.ToLower(tmp)) {
		return nil
	}
	root, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\tunvi`, registry.SET_VALUE|registry.CREATE_SUB_KEY)
	if err != nil {
		return err
	}
	defer root.Close()
	command, _, err := registry.CreateKey(root, `shell\open\command`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer command.Close()
	want := `"` + exe + `" "%1"`
	old, _, _ := command.GetStringValue("")
	if old != want {
		if err := command.SetStringValue("", want); err != nil {
			return err
		}
	}
	if err := root.SetStringValue("", "URL:Tunvi Invite"); err != nil {
		return err
	}
	if err := root.SetStringValue("URL Protocol", ""); err != nil {
		return err
	}
	if old != want {
		windows.NewLazySystemDLL("shell32.dll").NewProc("SHChangeNotify").Call(0x08000000, 0, 0, 0) // SHCNE_ASSOCCHANGED
	}
	return nil
}

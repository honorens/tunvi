package desktop

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/windows/registry"
)

const runKey, runName = `Software\Microsoft\Windows\CurrentVersion\Run`, "Tunvi"

// SetAutostart adds the app to the programs that Windows starts after the
// sign-in of this user, or removes it. Task Manager can also turn it off.
func SetAutostart(_ context.Context, on bool) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if !on {
		if err := key.DeleteValue(runName); !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return key.SetStringValue(runName, `"`+exe+`" `+BackgroundArgument)
}

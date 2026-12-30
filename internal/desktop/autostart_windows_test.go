package desktop

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestAutostart(t *testing.T) {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	if _, _, err := key.GetStringValue(runName); !errors.Is(err, registry.ErrNotExist) {
		t.Skip("Tunvi already starts with this computer")
	}
	defer SetAutostart(t.Context(), false)
	if err := SetAutostart(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if value, _, err := key.GetStringValue(runName); err != nil || !strings.HasSuffix(value, `.exe" `+BackgroundArgument) {
		t.Fatalf("value %q, %v", value, err)
	}
	for range 2 {
		if err := SetAutostart(t.Context(), false); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := key.GetStringValue(runName); !errors.Is(err, registry.ErrNotExist) {
		t.Fatal("the value is still there")
	}
}

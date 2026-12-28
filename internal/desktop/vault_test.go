//go:build !android && !ios

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestVaultEncryptsServerList(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	v := Vault{File: filepath.Join(t.TempDir(), "tunvi", "servers")}
	ctx := t.Context()
	if got, err := v.Load(ctx); err != nil || got != "" {
		t.Fatalf("a new vault is not empty: %v", err)
	}
	list := strings.Repeat(desktopLink+"\n", 32) // more than a credential store takes
	for range 2 {
		if err := v.Save(ctx, list); err != nil {
			t.Fatal(err)
		}
	}
	sealed, err := os.ReadFile(v.File)
	if err != nil || strings.Contains(string(sealed), "vless") {
		t.Fatalf("the list is not encrypted: %v", err)
	}
	if got, err := v.Load(ctx); err != nil || got != list {
		t.Fatalf("the list did not survive: %v", err)
	}
	sealed[len(sealed)-1] ^= 1
	if err := os.WriteFile(v.File, sealed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Load(ctx); err == nil {
		t.Fatal("a damaged file was accepted")
	}
	for range 2 {
		if err := v.Save(ctx, ""); err != nil {
			t.Fatalf("erasing must be idempotent: %v", err)
		}
	}
	if got, err := v.Load(ctx); err != nil || got != "" {
		t.Fatal("the list was not erased")
	}
}

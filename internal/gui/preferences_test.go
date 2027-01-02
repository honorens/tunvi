package gui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/honorens/tunvi/internal/vpn"
)

func TestPreferencesFollowDeviceAndPersistOverrides(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	path := filepath.Join(t.TempDir(), "tunvi", "preferences.json")
	h.opts.PreferencesPath, h.opts.Language = path, "ru-RU"
	h.applyPreferences()
	if h.tr("New VPN") != "Новый VPN" || h.Background() != darkColors.bg {
		t.Fatal("automatic preferences did not select Russian and the default theme")
	}
	h.show(screenPreferences)
	h.frame()
	h.languageChoices[languageIndex("en")].Click()
	h.themeChoices[1].Click()
	h.frame()
	a, err := New(nil, h.opts)
	if err != nil {
		t.Fatal(err)
	}
	if a.prefs.Language != "en" || a.tr("New VPN") != "New VPN" || a.Background() != lightColors.bg {
		t.Fatalf("relaunch did not restore explicit choices: %+v", a.prefs)
	}
	a.show(screenPreferences)
	h.App = a
	h.frame()
	h.deviceLanguage.Click()
	h.frame()
	if h.tr("New VPN") != "Новый VPN" {
		t.Fatal("automatic did not return to the device language")
	}
}

func TestPreferencesReadFallbackAndFailedWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", maxPrefSize+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(nil, Options{PreferencesPath: path, Language: "xx-XX"})
	if err != nil || !a.prefErr || a.lang != "en" || a.Background() != darkColors.bg {
		t.Fatalf("invalid preferences did not fall back: %v", err)
	}
	h := newHarness(t, &fakeBackend{})
	h.opts.PreferencesPath = dir // cannot replace a directory with a preferences file
	h.show(screenPreferences)
	h.frame()
	h.themeChoices[1].Click()
	h.frame()
	if !h.prefErr || h.Background() != lightColors.bg {
		t.Fatal("failed persistence should still apply the preference and show a warning")
	}
}

func TestProtectionSettings(t *testing.T) {
	h, requests := newVPNHarness(t)
	t.Cleanup(h.Close)
	path := filepath.Join(t.TempDir(), "preferences.json")
	if err := os.WriteFile(path, []byte(`{"language":"en","theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := readPreferences(path); err != nil || !p.KillSwitch || p.AutoConnect || p.Autostart {
		t.Fatalf("a partial file gives %+v, %v", p, err)
	}
	h.opts.PreferencesPath = path
	applied := make(chan vpn.Protection, 4)
	h.opts.SetProtection = func(_ context.Context, p vpn.Protection) error {
		applied <- p
		return nil
	}
	h.show(screenPreferences)
	h.frame()
	h.killSwitch.Value = false // as a tap does
	h.prefs.KillSwitch = false
	h.autostart.Value, h.prefs.Autostart = true, true
	h.protect()
	if got := <-applied; got != (vpn.Protection{Autostart: true}) {
		t.Fatalf("the system got %+v", got)
	}
	h.vpn.add(parsedProfile(sampleVPLink), true)
	h.connectSelected()
	if (<-requests).KillSwitch {
		t.Fatal("the kill switch is on")
	}
}

func TestAutoConnectWaitsForServers(t *testing.T) {
	h, requests := newVPNHarness(t)
	t.Cleanup(h.Close)
	h.opts.Vault = &memoryVault{}
	h.vpn.auto = true
	h.vpn.add(parsedProfile(sampleVPLink), true)
	h.settle()
	select {
	case <-requests:
		t.Fatal("connected before the saved servers were read")
	default:
	}
	h.show(screenServers)
	h.until("the list was not loaded", func() bool { return h.vpn.loaded })
	checkConnect(t, requests)
	if h.vpn.auto {
		t.Fatal("the app would connect again after a disconnection")
	}
}

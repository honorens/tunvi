package gui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type memoryVault struct {
	mu     sync.Mutex
	text   string
	broken bool
	saves  int
}

func (v *memoryVault) Load(context.Context) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.broken {
		return "", errors.New("locked")
	}
	return v.text, nil
}

func (v *memoryVault) Save(_ context.Context, text string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.text = text
	v.saves++
	return nil
}

func (h *harness) until(what string, ok func() bool) {
	h.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); h.frame() {
		if time.Now().After(deadline) {
			h.t.Fatal(what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestServersSurviveRestart(t *testing.T) {
	vault := &memoryVault{}
	start := func() *harness {
		h := newHarness(t, &fakeBackend{})
		h.opts.Vault = vault
		h.show(screenServers)
		h.until("the list was not loaded", func() bool { return h.vpn.loaded })
		return h
	}
	h := start()
	h.vpn.add(parsedProfile(sampleVPLink), true)
	h.vpn.add(parsedProfile(secondLink), true)
	h.saveServers()
	h.saveServers() // while the first one is running
	h.until("the list was not saved", func() bool { return !h.vpn.saving })

	h = start()
	if len(h.vpn.servers) != 2 || h.vpn.selected != h.vpn.servers[1] {
		t.Fatalf("restored %d servers", len(h.vpn.servers))
	}
	h.vpn.remove.Click()
	h.frame()
	if len(h.vpn.servers) != 2 {
		t.Fatal("one tap removed a server")
	}
	h.vpn.remove.Click()
	h.frame()
	h.until("the removal was not saved", func() bool { return !h.vpn.saving })
	if h = start(); len(h.vpn.servers) != 1 || h.vpn.selected.profile.Link() != sampleVPLink {
		t.Fatal("the removed server came back")
	}
	h.vpn.removeSelected()
	h.saveServers()
	h.until("the empty list was not saved", func() bool { return !h.vpn.saving })
	if vault.text != "" {
		t.Fatal("secrets were left behind")
	}
}

func TestUnreadableVaultIsNotOverwritten(t *testing.T) {
	vault := &memoryVault{text: "kept", broken: true}
	h := newHarness(t, &fakeBackend{})
	h.opts.Vault = vault
	h.show(screenServers)
	h.until("no warning", func() bool { return h.vpn.unsaved })
	h.vpn.add(parsedProfile(sampleVPLink), true)
	h.saveServers()
	if vault.saves != 0 || h.vpn.saving {
		t.Fatal("a list that could not be read was replaced")
	}
}

func namedLink(host, name string) string {
	return strings.NewReplacer("vpn.example.com", host, "#tunvi-test", "#"+name).Replace(sampleVPLink)
}

func TestServersOfACountryAreGrouped(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	h.setLanguage("ru")
	for _, link := range []string{
		namedLink("a.example.com", "NL-2"), namedLink("b.example.com", "Home"),
		namedLink("c.example.com", "Germany"), namedLink("d.example.com", "Netherlands"),
	} {
		if !h.vpn.add(parsedProfile(link), true) {
			t.Fatal(h.vpn.problem)
		}
	}
	var got []string
	for _, group := range h.vpn.groups() {
		names := group.country + ":"
		for _, row := range group.rows {
			names += " " + h.serverLabel(row)
		}
		got = append(got, names)
	}
	want := []string{"NL: Нидерланды Нидерланды 2", ": Home", "DE: Германия"}
	if !slices.Equal(got, want) {
		t.Fatalf("groups are %q, want %q", got, want)
	}
	h.show(screenServers)
	h.frame()
}

func TestImportRenamesKnownServer(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	h.vpn.add(parsedProfile(sampleVPLink), true)
	h.vpn.add(parsedProfile(namedLink("vpn.example.com", "NL")), true)
	if len(h.vpn.servers) != 1 || h.serverLabel(h.vpn.servers[0]) != "Netherlands" {
		t.Fatal("the same server with a new name was not renamed")
	}
}

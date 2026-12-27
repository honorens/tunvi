package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/honorens/tunvi/internal/deploy"
)

func TestGuidedAlias(t *testing.T) {
	for _, input := range []string{"vps\n", "ssh vps\n"} {
		var out bytes.Buffer
		c := cli{ui: newUI(os.Stdin, &out, &out), request: deploy.Request{OpenSSHAliases: true}}
		c.interactive = true
		c.lines.Reset(strings.NewReader(input + "vpn.example.com\n"))
		if err := c.askServer("install"); err != nil {
			t.Fatal(err)
		}
		if c.request.User != "" || c.request.Domain != "vpn.example.com" || strings.Contains(out.String(), "User name") {
			t.Fatalf("guided alias did not preserve SSH config user: %+v, %s", c.request, &out)
		}
	}
}

func TestAliasCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake OpenSSH uses a POSIX shell")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TUNVI_PASSWORD", "")
	if err := os.Unsetenv("TUNVI_PASSWORD"); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
while [ "$1" != -- ] && [ "$#" -gt 0 ]; do shift; done
[ "$#" -eq 3 ] && [ "$2" = vps ] || exit 255
cat >/dev/null
case "$3" in
  *--check*--mode*proxy*vpn.example.com*) printf '%s\n' '@tv step check' '@tv plan proxy on vpn.example.com';;
  *--uninstall*) printf '%s\n' '@tv step remove';;
  *--link*|*vpn.example.com*) printf '%s\n' '@tv link vless://secret' '@tv warn test skipped-probe';;
  *) exit 255;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"install", "-domain", "vpn.example.com", "vps"}, "vless://secret\n"},
		{[]string{"check", "-mode", "proxy", "-domain", "vpn.example.com", "vps"}, "proxy on vpn.example.com\n"},
		{[]string{"link", "vps"}, "vless://secret\n"},
		{[]string{"uninstall", "vps"}, ""},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := run(t.Context(), tc.args, os.Stdin, &stdout, &stderr)
			if err != nil || stdout.String() != tc.want || strings.Contains(stderr.String(), "vless://") {
				t.Fatalf("stdout %q, stderr %q, err %v", &stdout, &stderr, err)
			}
			if tc.args[0] == "uninstall" && !strings.Contains(stderr.String(), "tunvi was removed from the server.") {
				t.Errorf("missing uninstall confirmation: %s", &stderr)
			}
		})
	}
}

func TestAliasOverrides(t *testing.T) {
	for _, tc := range []struct {
		name, password string
		flags          []string
	}{
		{name: "key", flags: []string{"-key", "missing-private-key"}},
		{name: "fingerprint", flags: []string{"-fingerprint", "SHA256:pin"}},
		{name: "password", password: "secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TUNVI_PASSWORD", tc.password)
			if tc.password == "" {
				if err := os.Unsetenv("TUNVI_PASSWORD"); err != nil {
					t.Fatal(err)
				}
			}
			var stdout, stderr bytes.Buffer
			args := append(append([]string{"install"}, tc.flags...), "vps")
			if err := run(t.Context(), args, os.Stdin, &stdout, &stderr); err == nil ||
				!strings.Contains(stderr.String(), "cannot use -fingerprint, -key or TUNVI_PASSWORD") {
				t.Fatalf("stdout %q, stderr %q, err %v", &stdout, &stderr, err)
			}
		})
	}
}

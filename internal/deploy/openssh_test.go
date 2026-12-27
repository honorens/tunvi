package deploy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOpenSSHArgs(t *testing.T) {
	for _, tc := range []struct {
		server string
		tail   []string
	}{
		{"ssh VPS", []string{"--", "VPS", "sh -c 'test'"}},
		{"ubuntu@vps:2222", []string{"-l", "ubuntu", "-p", "2222", "--", "vps", "sh -c 'test'"}},
		{"vps:22", []string{"-p", "22", "--", "vps", "sh -c 'test'"}},
	} {
		r, err := (Request{Server: tc.server, OpenSSHAliases: true}).Normalize()
		if err != nil {
			t.Fatal(err)
		}
		args := openSSHArgs(r, "test")
		if !slices.Equal(args[len(args)-len(tc.tail):], tc.tail) {
			t.Errorf("args = %q, want suffix %q", args, tc.tail)
		}
		for _, want := range []string{"BatchMode=yes", "StrictHostKeyChecking=yes", "ClearAllForwardings=yes", "Tunnel=no", "-a", "-x", "-T"} {
			if !slices.Contains(args, want) {
				t.Errorf("missing protection %q in %q", want, args)
			}
		}
	}
}

func TestPrepareOpenSSH(t *testing.T) {
	in := newInstaller(t)
	r := Request{Server: "vps", OpenSSHAliases: true}
	i, err := in.PrepareOpenSSH(t.Context(), r)
	if err != nil || i.Domain != "" {
		t.Fatalf("no domain should be derived from an alias: %+v, %v", i, err)
	}
	r.Domain = "vpn.example.com"
	i, err = in.PrepareOpenSSH(t.Context(), r)
	if err != nil || i.Domain != r.Domain || i.DNS != nil {
		t.Fatalf("explicit domain should be preserved without a local DNS check: %+v, %v", i, err)
	}
	for _, tc := range []Request{
		{Server: "vps", OpenSSHAliases: true, Key: []byte("pem")},
		{Server: "vps", OpenSSHAliases: true, Password: secret},
	} {
		if _, err := in.PrepareOpenSSH(t.Context(), tc); problemCode(err) != "openssh_options" {
			t.Errorf("unexpected error: %v", err)
		}
	}
}

func TestOpenSSHFailureAndCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake OpenSSH uses a POSIX shell")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ssh := filepath.Join(dir, "ssh")
	in := newInstaller(t)
	i, err := in.PrepareOpenSSH(t.Context(), Request{Server: "vps", OpenSSHAliases: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nprintf '%s\\n' 'Host key verification failed.' >&2\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Link(t.Context(), i, func(Progress) {}); problemCode(err) != "openssh" || !strings.Contains(err.Error(), "Host key verification failed") {
		t.Fatalf("unexpected verification failure: %v", err)
	}
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nprintf '%s\\n' '@tv step check'\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if _, err := in.Link(ctx, i, func(p Progress) {
		if p.Step == StepCheck {
			stop()
		}
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation error: %v", err)
	}
}

func TestOpenSSHRemoteScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("remote script needs a POSIX shell")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SSH_CONNECTION", "192.0.2.1 12345 192.0.2.2 22")
	for name, script := range map[string]string{
		"uname":  "echo Linux",
		"id":     `echo "$FAKE_UID"`,
		"mktemp": `mkdir "$UPLOAD_DIR" && echo "$UPLOAD_DIR"`,
		"tar":    `[ "$1 $2 $3" = '-xzf - -C' ] && cat >"$4/install.sh" && [ "$UPLOAD_OK" = yes ]`,
		"sudo":   `[ "$1" = -n ] && [ "$SUDO_OK" = yes ] || exit 1; shift; exec "$@"`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, uid, sudo, upload, code, want string }{
		{"root", "0", "no", "yes", "0", "@tv plan test"},
		{"sudo", "1000", "yes", "yes", "0", "@tv plan test"},
		{"sudo refused", "1000", "no", "yes", "0", "@tv error openssh_sudo"},
		{"upload fails", "0", "no", "no", "0", "@tv error upload"},
		{"installer fails", "0", "no", "yes", "1", "@tv plan test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "upload with spaces")
			t.Setenv("UPLOAD_DIR", dir)
			t.Setenv("FAKE_UID", tc.uid)
			t.Setenv("SUDO_OK", tc.sudo)
			t.Setenv("UPLOAD_OK", tc.upload)
			t.Setenv("SCRIPT_CODE", tc.code)
			cmd := exec.CommandContext(t.Context(), "sh", "-c", openSSHScript(
				[]string{"--check", "--mode", "proxy", "vpn.example.com"}, map[string]string{"BLOCK_RU": "0"}))
			cmd.Stdin = strings.NewReader(`[ "$*" = "--events --check --mode proxy vpn.example.com" ] &&
[ "$BLOCK_RU" = 0 ] && [ "$SSH_CONNECTION" = "192.0.2.1 12345 192.0.2.2 22" ] || exit 99
echo '@tv plan test'
exit "$SCRIPT_CODE"
`)
			out, err := cmd.CombinedOutput()
			success := tc.code == "0" && tc.name != "sudo refused" && tc.name != "upload fails"
			if !strings.HasPrefix(string(out), tc.want) || (err == nil) != success {
				t.Errorf("output %q, error %v", out, err)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("upload directory was not cleaned up: %v", err)
			}
		})
	}
}

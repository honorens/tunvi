package windows

import (
	"archive/zip"
	"bytes"
	"testing"
)

func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPayload(t *testing.T) {
	complete := map[string]string{serviceExe: "service", dllName: "driver", noticesName: "notices"}
	files, err := readPayload(archive(t, complete))
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range complete {
		if !files.matches(name, bytes.NewReader([]byte(content))) {
			t.Errorf("%s is not recognized after its installation", name)
		}
		if files.matches(name, bytes.NewReader([]byte("older"))) {
			t.Errorf("another %s passes for the current one", name)
		}
	}
	if files.matches("other.exe", bytes.NewReader(nil)) {
		t.Error("an unknown file is accepted")
	}
	for name := range complete {
		partial := map[string]string{serviceExe: "service", dllName: "driver", noticesName: "notices"}
		delete(partial, name)
		if _, err := readPayload(archive(t, partial)); err == nil {
			t.Errorf("a package without %s is accepted", name)
		}
	}
	if _, err := readPayload(nil); err == nil {
		t.Error("a build without the service offers a VPN")
	}
}

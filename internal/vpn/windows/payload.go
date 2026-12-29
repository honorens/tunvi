package windows

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
)

// The app carries the service and the driver library. An administrator
// installs exactly these files; nothing is downloaded.
const (
	serviceExe  = "tunvi-windows-service.exe"
	dllName     = "wintun.dll"
	noticesName = "LICENSES.txt"

	maxPayloadFile = 128 << 20
)

var errPayload = errors.New("this build does not contain the VPN service")

type payload map[string][]byte

// installedFiles are all files of the package, the service last: it is the
// one that shows whether an installation is complete.
var installedFiles = [...]string{noticesName, dllName, serviceExe}

func readPayload(archive []byte) (payload, error) {
	if len(archive) == 0 {
		return nil, errPayload
	}
	r, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	files := make(payload)
	for _, name := range installedFiles {
		f, err := r.Open(name)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, maxPayloadFile+1))
		if err = errors.Join(err, f.Close()); err != nil {
			return nil, err
		}
		if len(data) == 0 || len(data) > maxPayloadFile {
			return nil, errPayload
		}
		files[name] = data
	}
	return files, nil
}

func (p payload) matches(name string, installed io.Reader) bool {
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(installed, maxPayloadFile+1)); err != nil {
		return false
	}
	want := sha256.Sum256(p[name])
	return len(p[name]) > 0 && bytes.Equal(hash.Sum(nil), want[:])
}

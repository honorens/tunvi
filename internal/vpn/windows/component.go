package windows

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

const maxWintunDLLSize = 4 << 20

// SHA-256 of the unmodified DLLs from the pinned Wintun 0.14.1 release ZIP.
func wintunSHA256(arch string) string {
	switch arch {
	case "amd64":
		return "e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce"
	case "arm64":
		return "f7ba89005544be9d85231a9e0d5f23b2d15b3311667e2dad0debd344918a3f80"
	default:
		return ""
	}
}

func verifyComponent(file io.Reader, digest string) error {
	if digest == "" {
		return errors.New("no approved Wintun component for this architecture")
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, maxWintunDLLSize+1))
	if err != nil {
		return err
	}
	if n > maxWintunDLLSize || hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("the Wintun component does not match the approved release")
	}
	return nil
}

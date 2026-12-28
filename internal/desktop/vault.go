//go:build !android && !ios

package desktop

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/zalando/go-keyring"
)

const (
	service      = "io.github.honorens.tunvi"
	account      = "server-list-key"
	maxVaultSize = 1 << 20
)

var errVault = errors.New("the server list cannot be decrypted")

// Vault keeps the server list in File, encrypted with a random key that only
// the credential store of the system holds. Credential stores limit an entry
// to a few kilobytes, which is less than a list of links needs.
type Vault struct{ File string }

func (v Vault) Load(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	sealed, err := v.read()
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	box, err := vaultBox(false)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil // without its key the file is worthless
	}
	if err != nil {
		return "", err
	}
	plain, err := box.Open(nil, nil, sealed, []byte(service))
	if err != nil {
		return "", errVault
	}
	return string(plain), nil
}

func (v Vault) read() ([]byte, error) {
	f, err := os.Open(v.File)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sealed, err := io.ReadAll(io.LimitReader(f, maxVaultSize+1))
	if err == nil && len(sealed) > maxVaultSize {
		err = errVault
	}
	return sealed, err
}

// Save replaces the file atomically. An empty list removes it and its key.
func (v Vault) Save(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if text == "" {
		if err := os.Remove(v.File); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := keyring.Delete(service, account); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return err
		}
		return nil
	}
	box, err := vaultBox(true)
	if err != nil {
		return err
	}
	dir := filepath.Dir(v.File)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".servers-*") // readable by this user only
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(box.Seal(nil, nil, []byte(text), []byte(service)))
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), v.File)
}

func vaultBox(create bool) (cipher.AEAD, error) {
	encoded, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) && create {
		key := make([]byte, 32)
		_, _ = rand.Read(key) // never fails
		encoded = base64.StdEncoding.EncodeToString(key)
		err = keyring.Set(service, account, encoded)
	}
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errVault
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errVault
	}
	return cipher.NewGCMWithRandomNonce(block)
}

package app

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// The vault seals what the hub keeps for each Reader so it can act as them
// in a Service (ADR 0020). The database holds only sealed blobs; the key
// comes from HUB_SECRET_KEY and is never stored or logged.

const (
	vaultKeyBytes   = 32
	vaultVersion    = 0x01
	vaultNonceBytes = 12

	vaultCredentialInfo = "book-hoard reader-credentials v1"
	vaultCSRFInfo       = "book-hoard csrf v1"
)

var (
	errVaultKey    = errors.New("HUB_SECRET_KEY must be 32 bytes in base64 (openssl rand -base64 32)")
	errVaultSealed = errors.New("sealed credential does not open")
)

type vault struct {
	aead cipher.AEAD
	csrf [32]byte
}

// newVault reads the secret from the stack environment. An empty secret
// returns no vault and no error: Listen is then off.
func newVault(secret string) (*vault, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return nil, nil
	}
	master, err := base64.StdEncoding.DecodeString(secret)
	if err != nil {
		master, err = base64.RawStdEncoding.DecodeString(secret)
	}
	if err != nil || len(master) != vaultKeyBytes {
		return nil, errVaultKey
	}
	key, err := hkdf.Key(sha256.New, master, nil, vaultCredentialInfo, vaultKeyBytes)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	csrf, err := hkdf.Key(sha256.New, master, nil, vaultCSRFInfo, len(vault{}.csrf))
	if err != nil {
		return nil, err
	}
	v := &vault{aead: aead}
	copy(v.csrf[:], csrf)
	return v, nil
}

// CheckSecretKey reports whether a HUB_SECRET_KEY value can be used. An empty
// value can: it leaves Listen off.
func CheckSecretKey(secret string) error {
	_, err := newVault(secret)
	return err
}

// seal returns a version byte, a fresh nonce and the ciphertext. The
// additional data is checked on open and is not part of the blob.
func (v *vault) seal(aad, plain []byte) ([]byte, error) {
	sealed := make([]byte, 1+vaultNonceBytes, 1+vaultNonceBytes+len(plain)+v.aead.Overhead())
	sealed[0] = vaultVersion
	if _, err := rand.Read(sealed[1:]); err != nil {
		return nil, err
	}
	return v.aead.Seal(sealed, sealed[1:], plain, aad), nil
}

func (v *vault) open(aad, sealed []byte) ([]byte, error) {
	if len(sealed) < 1+vaultNonceBytes+v.aead.Overhead() || sealed[0] != vaultVersion {
		return nil, errVaultSealed
	}
	plain, err := v.aead.Open(nil, sealed[1:1+vaultNonceBytes], sealed[1+vaultNonceBytes:], aad)
	if err != nil {
		return nil, errVaultSealed
	}
	return plain, nil
}

// credentialAAD binds a sealed credential to its row, so a blob copied to
// another Reader, Service or account does not open.
func credentialAAD(reader, service, account string) []byte {
	return []byte(reader + "\x00" + service + "\x00" + account)
}

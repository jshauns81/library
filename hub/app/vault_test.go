package app

import (
	"bytes"
	"encoding/base64"
	"testing"
)

// testSecret is a synthetic HUB_SECRET_KEY: 32 bytes of one value.
func testSecret(fill byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, vaultKeyBytes))
}

func TestVaultSealsAndOpens(t *testing.T) {
	v, err := newVault(testSecret(1))
	if err != nil || v == nil {
		t.Fatalf("vault = %v, error = %v", v, err)
	}
	aad := credentialAAD("reader-one", "abs", "account-1")
	plain := []byte("synthetic-key")
	sealed, err := v.seal(aad, plain)
	if err != nil {
		t.Fatal(err)
	}
	if sealed[0] != vaultVersion || len(sealed) != 1+vaultNonceBytes+len(plain)+16 || bytes.Contains(sealed, plain) {
		t.Fatalf("sealed blob has the wrong shape: %d bytes", len(sealed))
	}
	if got, err := v.open(aad, sealed); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("round trip = %q, %v", got, err)
	}
	again, err := v.seal(aad, plain)
	if err != nil || bytes.Equal(again, sealed) {
		t.Error("two seals of one value were identical")
	}

	t.Run("tampered blob", func(t *testing.T) {
		for _, at := range []int{0, 1, len(sealed) - 1} {
			changed := bytes.Clone(sealed)
			changed[at] ^= 0x40
			if _, err := v.open(aad, changed); err == nil {
				t.Errorf("a blob changed at byte %d opened", at)
			}
		}
		for _, short := range [][]byte{nil, {vaultVersion}, sealed[:1+vaultNonceBytes+15]} {
			if _, err := v.open(aad, short); err == nil {
				t.Errorf("a %d-byte blob opened", len(short))
			}
		}
	})
	t.Run("wrong additional data", func(t *testing.T) {
		for _, other := range [][]byte{
			credentialAAD("reader-two", "abs", "account-1"),
			credentialAAD("reader-one", "grimmory", "account-1"),
			credentialAAD("reader-one", "abs", "account-2"),
			nil,
		} {
			if _, err := v.open(other, sealed); err == nil {
				t.Errorf("a blob opened for %q", other)
			}
		}
	})
	t.Run("another secret", func(t *testing.T) {
		other, err := newVault(testSecret(2))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.open(aad, sealed); err == nil {
			t.Error("a blob opened under another secret")
		}
		if other.csrf == v.csrf {
			t.Error("two secrets gave one token key")
		}
	})
}

func TestVaultKeyLength(t *testing.T) {
	if v, err := newVault("  "); v != nil || err != nil {
		t.Errorf("an empty secret gave %v, %v", v, err)
	}
	for name, secret := range map[string]string{
		"short":      base64.StdEncoding.EncodeToString(make([]byte, 31)),
		"long":       base64.StdEncoding.EncodeToString(make([]byte, 33)),
		"not base64": "not base64 at all!",
	} {
		if v, err := newVault(secret); v != nil || err == nil {
			t.Errorf("%s secret was accepted", name)
		}
	}
	// The same secret always gives the same keys, so tokens and rows survive a restart.
	first, _ := newVault(testSecret(3))
	second, _ := newVault(" " + testSecret(3) + "\n")
	sealed, err := first.seal(nil, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.open(nil, sealed); err != nil || first.csrf != second.csrf {
		t.Error("one secret gave two different keys")
	}
}

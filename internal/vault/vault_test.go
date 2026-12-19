package vault

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateMasterKeyAndPermissions(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "master.key")

	k1, err := LoadOrCreateMasterKey("", keyFile)
	if err != nil {
		t.Fatalf("create key error: %v", err)
	}
	if len(k1) != KeySize {
		t.Fatalf("key len = %d, want %d", len(k1), KeySize)
	}

	info, err := os.Stat(keyFile)
	if err != nil {
		t.Fatalf("stat keyFile error: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("keyFile perm = %o, want 0600", perm)
	}

	k2, err := LoadOrCreateMasterKey("", keyFile)
	if err != nil {
		t.Fatalf("reload key error: %v", err)
	}
	if !bytes.Equal(k1, k2) {
		t.Fatal("reloaded master key does not match generated key")
	}

	// Hex env key takes precedence.
	hexKey := hex.EncodeToString(bytes.Repeat([]byte{0xab}, KeySize))
	k3, err := LoadOrCreateMasterKey(hexKey, keyFile)
	if err != nil {
		t.Fatalf("env hex key error: %v", err)
	}
	if !bytes.Equal(k3, bytes.Repeat([]byte{0xab}, KeySize)) {
		t.Fatal("env key did not override key file")
	}
}

func TestEncryptDecryptAndAADTamperRejection(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, KeySize)
	v, err := New(key)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	secret := []byte("session=super-secret-cookie-value")
	env, err := v.Encrypt("user-1", "publisher", "publisher.nyt.cookie", 1, secret)
	if err != nil {
		t.Fatalf("Encrypt() error: %v", err)
	}
	if bytes.Equal(env.Ciphertext, secret) {
		t.Fatal("ciphertext must not equal plaintext")
	}

	pt, err := v.Decrypt("user-1", "publisher", "publisher.nyt.cookie", env)
	if err != nil {
		t.Fatalf("Decrypt() error: %v", err)
	}
	if !bytes.Equal(pt, secret) {
		t.Fatalf("decrypted = %q, want %q", pt, secret)
	}

	// Swapping user, scope, key_name, or key_version must fail GCM authentication.
	if _, err := v.Decrypt("user-2", "publisher", "publisher.nyt.cookie", env); err == nil {
		t.Fatal("expected error for wrong user_id")
	}
	if _, err := v.Decrypt("user-1", "smtp", "publisher.nyt.cookie", env); err == nil {
		t.Fatal("expected error for wrong scope")
	}
	if _, err := v.Decrypt("user-1", "publisher", "publisher.wsj.cookie", env); err == nil {
		t.Fatal("expected error for wrong key_name")
	}
	wrongVer := env
	wrongVer.KeyVersion = 2
	if _, err := v.Decrypt("user-1", "publisher", "publisher.nyt.cookie", wrongVer); err == nil {
		t.Fatal("expected error for wrong key_version")
	}
}

func TestRejectsInvalidKey(t *testing.T) {
	if _, err := New([]byte("too-short")); err == nil {
		t.Fatal("expected error for short key")
	}
	if _, err := LoadOrCreateMasterKey("not-valid-key", ""); err == nil {
		t.Fatal("expected error for invalid env key")
	}
}

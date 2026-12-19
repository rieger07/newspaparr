package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// KeySize is the required AES-256 master key length in bytes.
	KeySize = 32
	// NonceSize is the AES-GCM standard 96-bit nonce length in bytes.
	NonceSize = 12
)

// Envelope holds an AES-256-GCM encrypted secret and its metadata.
type Envelope struct {
	Nonce      []byte
	Ciphertext []byte
	KeyVersion int
}

// Vault encrypts and decrypts user-scoped secrets using AES-256-GCM.
type Vault struct {
	key []byte
}

// New creates a Vault from a 32-byte master key.
func New(masterKey []byte) (*Vault, error) {
	if len(masterKey) != KeySize {
		return nil, fmt.Errorf("master key must be %d bytes, got %d", KeySize, len(masterKey))
	}
	cp := make([]byte, KeySize)
	copy(cp, masterKey)
	return &Vault{key: cp}, nil
}

// LoadOrCreateMasterKey resolves the 32-byte master key from:
//  1. envKey (raw base64 or hex string)
//  2. keyFilePath (if present)
//  3. newly generated random key written to keyFilePath with mode 0600
func LoadOrCreateMasterKey(envKey, keyFilePath string) ([]byte, error) {
	if trimmed := strings.TrimSpace(envKey); trimmed != "" {
		return decodeKey(trimmed)
	}

	if keyFilePath == "" {
		return nil, errors.New("master key file path is required when env key is unset")
	}

	if data, err := os.ReadFile(keyFilePath); err == nil {
		return decodeKey(strings.TrimSpace(string(data)))
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read master key file: %w", err)
	}

	key := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(keyFilePath), 0o750); err != nil {
		return nil, fmt.Errorf("create master key directory: %w", err)
	}

	encoded := base64.StdEncoding.EncodeToString(key) + "\n"
	if err := os.WriteFile(keyFilePath, []byte(encoded), 0o600); err != nil {
		return nil, fmt.Errorf("write master key file: %w", err)
	}
	return key, nil
}

// Encrypt seals plaintext using AES-256-GCM, a fresh 12-byte nonce, and AAD bound
// to user_id:scope:key_name:key_version.
func (v *Vault) Encrypt(userID, scope, keyName string, keyVersion int, plaintext []byte) (Envelope, error) {
	if keyVersion <= 0 {
		keyVersion = 1
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return Envelope{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return Envelope{}, err
	}

	nonce := make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return Envelope{}, fmt.Errorf("generate nonce: %w", err)
	}

	aad := buildAAD(userID, scope, keyName, keyVersion)
	ct := aead.Seal(nil, nonce, plaintext, aad)
	return Envelope{
		Nonce:      nonce,
		Ciphertext: ct,
		KeyVersion: keyVersion,
	}, nil
}

// Decrypt opens an Envelope and verifies the AAD binding.
func (v *Vault) Decrypt(userID, scope, keyName string, env Envelope) ([]byte, error) {
	if len(env.Nonce) != NonceSize {
		return nil, fmt.Errorf("invalid nonce length: got %d, want %d", len(env.Nonce), NonceSize)
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	aad := buildAAD(userID, scope, keyName, env.KeyVersion)
	pt, err := aead.Open(nil, env.Nonce, env.Ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("decrypt secret: %w", err)
	}
	return pt, nil
}

func buildAAD(userID, scope, keyName string, keyVersion int) []byte {
	return []byte(userID + ":" + scope + ":" + keyName + ":" + strconv.Itoa(keyVersion))
}

func decodeKey(encoded string) ([]byte, error) {
	if len(encoded) == KeySize*2 {
		if b, err := hex.DecodeString(encoded); err == nil && len(b) == KeySize {
			return b, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(encoded); err == nil && len(b) == KeySize {
			return b, nil
		}
	}
	return nil, fmt.Errorf("invalid master key: expected %d bytes encoded as base64 or hex", KeySize)
}

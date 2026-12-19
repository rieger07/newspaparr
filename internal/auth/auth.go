package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024
	argonThreads uint8  = 2
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16
)

// APIKey holds a newly generated API key, its display prefix, and its SHA-256 hash.
type APIKey struct {
	Plaintext string
	Prefix    string
	Hash      string
}

// HashPassword hashes a plaintext password with Argon2id and encodes it in PHC string format.
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("password must not be empty")
	}
	salt := make([]byte, argonSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argonMemory,
		argonTime,
		argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

// VerifyPassword checks a plaintext password against a PHC-encoded Argon2id hash.
func VerifyPassword(password, encodedHash string) (bool, error) {
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("unsupported password hash format")
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("unsupported argon2id version")
	}

	var mem uint32
	var timeCost uint32
	var threads uint8
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false, errors.New("invalid argon2id parameter")
		}
		val, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil {
			return false, errors.New("invalid argon2id parameter value")
		}
		switch pair[0] {
		case "m":
			mem = uint32(val)
		case "t":
			timeCost = uint32(val)
		case "p":
			threads = uint8(val)
		}
	}
	if mem == 0 || timeCost == 0 || threads == 0 {
		return false, errors.New("missing argon2id parameters")
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("decode salt: %w", err)
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, fmt.Errorf("decode hash: %w", err)
	}

	got := argon2.IDKey([]byte(password), salt, timeCost, mem, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(got, expected) == 1, nil
}

// GenerateAPIKey creates a random np_live_ API key along with its display prefix and SHA-256 hash.
func GenerateAPIKey() (APIKey, error) {
	raw := make([]byte, 24)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return APIKey{}, fmt.Errorf("generate api key: %w", err)
	}
	hexBody := hex.EncodeToString(raw)
	plaintext := "np_live_" + hexBody
	prefix := plaintext[:14]
	sum := sha256.Sum256([]byte(plaintext))
	return APIKey{
		Plaintext: plaintext,
		Prefix:    prefix,
		Hash:      hex.EncodeToString(sum[:]),
	}, nil
}

// ExtractTrustedProxyUser returns the proxy-supplied identity header only when r.RemoteAddr
// falls within one of the configured trusted CIDR prefixes.
func ExtractTrustedProxyUser(r *http.Request, headerName string, trusted []netip.Prefix) (string, bool) {
	if r == nil || len(trusted) == 0 {
		return "", false
	}
	if headerName == "" {
		headerName = "Remote-User"
	}

	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return "", false
	}
	addr = addr.Unmap()

	isTrusted := false
	for _, pfx := range trusted {
		if pfx.Contains(addr) {
			isTrusted = true
			break
		}
	}
	if !isTrusted {
		return "", false
	}

	user := strings.TrimSpace(r.Header.Get(headerName))
	if user == "" {
		return "", false
	}
	return user, true
}

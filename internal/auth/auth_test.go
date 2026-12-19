package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword error: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("unexpected hash prefix: %s", hash)
	}

	ok, err := VerifyPassword("correct horse battery staple", hash)
	if err != nil || !ok {
		t.Fatalf("expected valid password match, ok=%v err=%v", ok, err)
	}

	ok, err = VerifyPassword("wrong password", hash)
	if err != nil || ok {
		t.Fatalf("expected mismatch, ok=%v err=%v", ok, err)
	}
}

func TestGenerateAPIKey(t *testing.T) {
	k, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey error: %v", err)
	}
	if !strings.HasPrefix(k.Plaintext, "np_live_") {
		t.Fatalf("unexpected prefix on key %q", k.Plaintext)
	}
	if !strings.HasPrefix(k.Plaintext, k.Prefix) {
		t.Fatalf("display prefix %q does not match key %q", k.Prefix, k.Plaintext)
	}
	sum := sha256.Sum256([]byte(k.Plaintext))
	if k.Hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash mismatch")
	}
}

func TestExtractTrustedProxyUser(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}

	reqTrusted := httptest.NewRequest("GET", "/", nil)
	reqTrusted.RemoteAddr = "10.1.2.3:45678"
	reqTrusted.Header.Set("Remote-User", "alice")
	user, ok := ExtractTrustedProxyUser(reqTrusted, "", trusted)
	if !ok || user != "alice" {
		t.Fatalf("expected alice from trusted proxy, got %q ok=%v", user, ok)
	}

	reqUntrusted := httptest.NewRequest("GET", "/", nil)
	reqUntrusted.RemoteAddr = "203.0.113.9:12345"
	reqUntrusted.Header.Set("Remote-User", "alice")
	reqUntrusted.Header.Set("X-Forwarded-For", "10.1.2.3")
	if user, ok := ExtractTrustedProxyUser(reqUntrusted, "", trusted); ok {
		t.Fatalf("untrusted remote addr spoofed user %q", user)
	}

	if _, ok := ExtractTrustedProxyUser(reqTrusted, "", nil); ok {
		t.Fatal("empty trusted CIDR list must reject proxy header")
	}
}

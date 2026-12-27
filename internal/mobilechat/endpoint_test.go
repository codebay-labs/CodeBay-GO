package mobilechat

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseEndpointAcceptsTailscaleRange(t *testing.T) {
	valid := []string{
		"100.64.0.0:1",
		"100.64.0.1:8080",
		"100.100.100.100:443",
		"100.127.255.255:65535",
		"  100.101.2.3:9000  ",
	}
	for _, raw := range valid {
		ep, err := ParseEndpoint(raw)
		if err != nil {
			t.Fatalf("ParseEndpoint(%q) error = %v", raw, err)
		}
		want := strings.TrimSpace(raw)
		if got := ep.String(); got != want {
			t.Fatalf("ParseEndpoint(%q).String() = %q, want %q", raw, got, want)
		}
		if err := ep.Validate(); err != nil {
			t.Fatalf("Endpoint(%q).Validate() = %v", raw, err)
		}
	}
}

func TestParseEndpointRejectsUnsafeInputs(t *testing.T) {
	invalid := []string{
		"",
		"   ",
		"100.63.255.255:8080",
		"100.128.0.1:8080",
		"100.64.0.1",
		"100.64.0.1:",
		"100.64.0.1:0",
		"100.64.0.1:65536",
		"100.64.0.1:-1",
		"100.64.0.1:+80",
		"100.64.0.1:abc",
		"192.168.1.2:8080",
		"127.0.0.1:8080",
		"8.8.8.8:80",
		"example.com:8080",
		"http://100.64.0.1:8080",
		"https://100.64.0.1:8080",
		"100.64.0.1:8080/v1/groups",
		"100.64.0.1:8080?x=1",
		"user@100.64.0.1:8080",
		"[fd7a:115c:a1e0::1]:8080",
		"[::ffff:100.64.0.1]:8080",
		"::ffff:100.64.0.1:8080",
		"100.64.0.1:\n8080",
		"100.64.0.1 :8080",
		"100.064.0.1:8080",
	}
	for _, raw := range invalid {
		if ep, err := ParseEndpoint(raw); err == nil {
			t.Fatalf("ParseEndpoint(%q) unexpectedly succeeded: %v", raw, ep)
		}
	}
}

func TestEndpointZeroValueIsInvalid(t *testing.T) {
	if err := (Endpoint{}).Validate(); err == nil {
		t.Fatal("zero Endpoint.Validate() should fail")
	}
}

func TestValidateToken(t *testing.T) {
	good := strings.Repeat("a", MinTokenBytes)
	if err := ValidateToken(good); err != nil {
		t.Fatalf("ValidateToken(good) = %v", err)
	}
	if err := ValidateToken(strings.Repeat("b", MaxTokenBytes)); err != nil {
		t.Fatalf("ValidateToken(max) = %v", err)
	}
	bad := []string{
		"",
		"short",
		strings.Repeat("a", MinTokenBytes-1),
		strings.Repeat("a", MaxTokenBytes+1),
		strings.Repeat("a", 20) + " " + strings.Repeat("a", 20),
		strings.Repeat("a", 20) + "\n" + strings.Repeat("a", 20),
		strings.Repeat("a", 20) + "\x00" + strings.Repeat("a", 20),
		strings.Repeat("密", 20),
	}
	for _, tok := range bad {
		if err := ValidateToken(tok); err == nil {
			t.Fatalf("ValidateToken(%q) unexpectedly succeeded", tok)
		}
	}
}

func TestGenerateToken(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 4; i++ {
		tok, err := GenerateToken()
		if err != nil {
			t.Fatalf("GenerateToken() error = %v", err)
		}
		if err := ValidateToken(tok); err != nil {
			t.Fatalf("generated token invalid: %v", err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(tok)
		if err != nil || len(raw) != 32 {
			t.Fatalf("generated token is not 32-byte base64url: %q (%v)", tok, err)
		}
		if seen[tok] {
			t.Fatalf("duplicate token generated: %q", tok)
		}
		seen[tok] = true
	}
}

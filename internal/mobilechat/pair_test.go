package mobilechat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// testPairCode is base64.RawURLEncoding of 32 zero bytes: a synthetic,
// non-credential fixture with the contract's exact 43-character shape.
var testPairCode = strings.Repeat("A", 43)

const testSessionToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func validPairJSON(endpoint, code string) string {
	return fmt.Sprintf(`{"type":"codebay.chat.pair","v":1,"endpoint":%q,"code":%q}`, endpoint, code)
}

func TestParsePairQRAcceptsContractPayload(t *testing.T) {
	raw := validPairJSON("100.64.0.1:8787", testPairCode)
	inv, err := ParsePairQR(raw)
	if err != nil {
		t.Fatalf("ParsePairQR() error = %v", err)
	}
	if got := inv.Endpoint.String(); got != "100.64.0.1:8787" {
		t.Fatalf("endpoint = %q", got)
	}
	if inv.code != testPairCode {
		t.Fatal("pairing code was not preserved")
	}

	// Surrounding JSON whitespace is still a single JSON object and accepted.
	spaced := "  " + validPairJSON("100.127.255.254:1", testPairCode) + "\n"
	if _, err := ParsePairQR(spaced); err != nil {
		t.Fatalf("ParsePairQR(spaced) error = %v", err)
	}

	// A freshly generated code has the required 43-character shape.
	code, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != PairCodeLength {
		t.Fatalf("generated code length = %d, want %d", len(code), PairCodeLength)
	}
	if err := ValidatePairCode(code); err != nil {
		t.Fatalf("ValidatePairCode(generated) error = %v", err)
	}
	// The payload limit is measured in bytes: exactly 512 is allowed.
	base := len(validPairJSON("100.64.0.1:8787", testPairCode))
	if base > MaxPairQRBytes {
		t.Fatalf("base length %d exceeds %d", base, MaxPairQRBytes)
	}
	exact := validPairJSON("100.64.0.1:8787", testPairCode) + strings.Repeat(" ", MaxPairQRBytes-base)
	if len(exact) != MaxPairQRBytes {
		t.Fatalf("test payload length = %d", len(exact))
	}
	if _, err := ParsePairQR(exact); err != nil {
		t.Fatalf("ParsePairQR(512 bytes) error = %v", err)
	}
	if _, err := ParsePairQR(exact + " "); err == nil {
		t.Fatal("ParsePairQR accepted a payload larger than 512 bytes")
	}
}

func TestParsePairQRRejectsNonContractPayloads(t *testing.T) {
	ep := "100.64.0.1:8787"
	secret := strings.Repeat("Z", 43)
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace only", "   "},
		{"not json", "hello"},
		{"array", `["codebay.chat.pair"]`},
		{"null", `null`},
		{"truncated", `{"type":"codebay.chat.pair","v":1,"endpoint":"` + ep + `","code":"` + testPairCode + `"`},
		{"trailing object", validPairJSON(ep, testPairCode) + `{}`},
		{"trailing garbage", validPairJSON(ep, testPairCode) + `x`},
		{"invalid utf8", string([]byte{0xff, 0xfe}) + validPairJSON(ep, testPairCode)},
		{"missing type", `{"v":1,"endpoint":"` + ep + `","code":"` + testPairCode + `"}`},
		{"missing version", `{"type":"codebay.chat.pair","endpoint":"` + ep + `","code":"` + testPairCode + `"}`},
		{"missing endpoint", `{"type":"codebay.chat.pair","v":1,"code":"` + testPairCode + `"}`},
		{"missing code", `{"type":"codebay.chat.pair","v":1,"endpoint":"` + ep + `"}`},
		{"unknown type", validPairJSON(ep, testPairCode) + "" /* replaced below */},
		{"version 2", strings.Replace(validPairJSON(ep, testPairCode), `"v":1`, `"v":2`, 1)},
		{"version string", strings.Replace(validPairJSON(ep, testPairCode), `"v":1`, `"v":"1"`, 1)},
		{"version float", strings.Replace(validPairJSON(ep, testPairCode), `"v":1`, `"v":1.0`, 1)},
		{"version trailing digit", strings.Replace(validPairJSON(ep, testPairCode), `"v":1`, `"v":10`, 1)},
		{"type not string", strings.Replace(validPairJSON(ep, testPairCode), `"type":"codebay.chat.pair"`, `"type":1`, 1)},
		{"endpoint not string", strings.Replace(validPairJSON(ep, testPairCode), `"endpoint":"100.64.0.1:8787"`, `"endpoint":100`, 1)},
		{"code not string", strings.Replace(validPairJSON(ep, testPairCode), `"code":"`+testPairCode+`"`, `"code":["`+testPairCode+`"]`, 1)},
		{"unknown field", `{"type":"codebay.chat.pair","v":1,"endpoint":"` + ep + `","code":"` + testPairCode + `","extra":true}`},
		{"duplicate field", `{"type":"codebay.chat.pair","type":"codebay.chat.pair","v":1,"endpoint":"` + ep + `","code":"` + testPairCode + `"}`},
		{"duplicate code", `{"type":"codebay.chat.pair","v":1,"endpoint":"` + ep + `","code":"` + testPairCode + `","code":"` + testPairCode + `"}`},
		{"private endpoint", validPairJSON("192.168.1.20:8787", testPairCode)},
		{"loopback endpoint", validPairJSON("127.0.0.1:8787", testPairCode)},
		{"hostname endpoint", validPairJSON("desktop.local:8787", testPairCode)},
		{"ipv6 endpoint", validPairJSON("[fd7a:115c:a1e0::1]:8787", testPairCode)},
		{"scheme endpoint", validPairJSON("http://100.64.0.1:8787", testPairCode)},
		{"missing port", validPairJSON("100.64.0.1", testPairCode)},
		{"zero port", validPairJSON("100.64.0.1:0", testPairCode)},
		{"short code", validPairJSON(ep, strings.Repeat("A", 42))},
		{"long code", validPairJSON(ep, strings.Repeat("A", 44))},
		{"padded code", validPairJSON(ep, strings.Repeat("A", 42)+"=")},
		{"non-url alphabet code", validPairJSON(ep, strings.Repeat("+", 43))},
		{"non-canonical trailing bits", validPairJSON(ep, strings.Repeat("A", 42)+"B")},
		{"secret-looking bad code", validPairJSON(ep, secret[:42]+"!")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.raw
			if tc.name == "unknown type" {
				raw = "{\"type\":\"other.type\",\"v\":1,\"endpoint\":\"" + ep + "\",\"code\":\"" + testPairCode + "\"}"
			}
			if tc.name == "secret-looking bad code" {
				// A malformed payload must never echo its contents in the error.
				e := strings.Repeat("S", 43)
				raw = validPairJSON(ep, e[:42]+"!")
				_, err := ParsePairQR(raw)
				if err == nil {
					t.Fatal("accepted malformed code")
				}
				if strings.Contains(err.Error(), e) || strings.Contains(err.Error(), "100.64.0.1") {
					t.Fatalf("error leaked payload: %v", err)
				}
				return
			}
			if _, err := ParsePairQR(raw); err == nil {
				t.Fatalf("ParsePairQR accepted %s", tc.name)
			}
		})
	}
}

func TestValidatePairCodeAndSessionToken(t *testing.T) {
	if err := ValidatePairCode(testPairCode); err != nil {
		t.Fatalf("ValidatePairCode(valid) error = %v", err)
	}
	for _, bad := range []string{"", "short", strings.Repeat("A", 44), strings.Repeat("A", 42) + "=", strings.Repeat("A", 42) + "B"} {
		if err := ValidatePairCode(bad); err == nil {
			t.Fatalf("ValidatePairCode(%d chars) accepted invalid code", len(bad))
		}
	}
	if err := ValidateSessionToken(testSessionToken); err != nil {
		t.Fatalf("ValidateSessionToken(valid) error = %v", err)
	}
	for _, bad := range []string{
		"", "short", strings.Repeat("a", 63), strings.Repeat("a", 65),
		strings.Repeat("A", 64), strings.Repeat("g", 64), strings.Repeat("a", 63) + "\n",
		testPairCode + strings.Repeat("a", 21),
	} {
		if err := ValidateSessionToken(bad); err == nil {
			t.Fatalf("ValidateSessionToken(%d chars) accepted invalid token", len(bad))
		}
	}
}

func pairTestTransport(t *testing.T, h http.HandlerFunc) (*rewriteTransport, Endpoint) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	rt := newRewriteTransport(t, srv)
	ep, err := ParseEndpoint("100.64.0.10:8080")
	if err != nil {
		t.Fatal(err)
	}
	return rt, ep
}

func TestPairRequestAndStrictResponse(t *testing.T) {
	var got *recordedRequest
	rt, ep := pairTestTransport(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/pair" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"token":%q}`, testSessionToken)
	})
	inv, err := ParsePairQR(validPairJSON("100.64.0.1:8787", testPairCode))
	if err != nil {
		t.Fatal(err)
	}
	rawInv := inv
	rawInv.Endpoint = ep
	token, err := rawInv.Redeem(context.Background(), WithTransport(rt), WithTimeout(2*time.Second))
	if err != nil {
		t.Fatalf("Redeem() error = %v", err)
	}
	if token != testSessionToken {
		t.Fatalf("token = %q", token)
	}
	reqs := rt.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	got = &reqs[0]
	if got.Method != http.MethodPost || got.Path != "/v1/pair" || got.Query != "" {
		t.Fatalf("request = %s %s?%s", got.Method, got.Path, got.Query)
	}
	if got.Host != "100.64.0.10:8080" {
		t.Fatalf("host = %q", got.Host)
	}
	if got.Header.Get("Authorization") != "Bearer "+testPairCode {
		t.Fatalf("Authorization header missing pairing bearer")
	}
	if ct := got.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got.Body != "{}" {
		t.Fatalf("body = %q, want {}", got.Body)
	}
	if strings.Contains(got.Path+"?"+got.Query, testPairCode) {
		t.Fatal("pairing code must never appear in URL")
	}
}

func TestPairRejectsBadResponses(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		cache   string
		body    string
		wantErr string
	}{
		{"401 generic", 401, "", `{"error":"invalid"}`, "pairing code rejected"},
		{"401 echoes code", 401, "", `{"error":"bad code ` + testPairCode + `"}`, "pairing code rejected"},
		{"400 sanitized", 400, "", `{"error":"bad ` + testPairCode + `"}`, "***"},
		{"403", 403, "", `{"error":"peer unreachable"}`, "peer unreachable"},
		{"500 empty", 500, "", ``, "request failed (HTTP 500)"},
		{"302 redirect", 302, "", ``, "redirect rejected"},
		{"201 not 200", 201, "no-store", `{"token":"` + testSessionToken + `"}`, "HTTP 201"},
		{"200 missing cache control", 200, "", `{"token":"` + testSessionToken + `"}`, "Cache-Control"},
		{"200 cache control other", 200, "private", `{"token":"` + testSessionToken + `"}`, "Cache-Control"},
		{"200 short token", 200, "no-store", `{"token":"abc"}`, "invalid session token"},
		{"200 uppercase token", 200, "no-store", `{"token":"` + strings.Repeat("A", 64) + `"}`, "invalid session token"},
		{"200 non-hex token", 200, "no-store", `{"token":"` + strings.Repeat("g", 64) + `"}`, "invalid session token"},
		{"200 token not string", 200, "no-store", `{"token":123}`, "invalid JSON response"},
		{"200 missing token", 200, "no-store", `{}`, "missing token"},
		{"200 unknown field", 200, "no-store", `{"token":"` + testSessionToken + `","extra":1}`, "invalid JSON response"},
		{"200 duplicate token", 200, "no-store", `{"token":"` + testSessionToken + `","token":"` + testSessionToken + `"}`, "invalid JSON response"},
		{"200 trailing json", 200, "no-store", `{"token":"` + testSessionToken + `"}{}`, "invalid JSON response"},
		{"200 array", 200, "no-store", `["` + testSessionToken + `"]`, "invalid JSON response"},
		{"200 empty body", 200, "no-store", ``, "invalid JSON response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, ep := pairTestTransport(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.cache != "" {
					w.Header().Set("Cache-Control", tc.cache)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			token, err := Pair(context.Background(), ep, testPairCode, WithTransport(rt), WithTimeout(2*time.Second))
			if err == nil {
				t.Fatalf("Pair() accepted bad response (token len %d)", len(token))
			}
			if token != "" {
				t.Fatal("Pair() returned a token with an error")
			}
			if tc.name == "201 not 200" || tc.name == "200 missing cache control" || tc.name == "200 token not string" || tc.name == "200 duplicate token" || tc.name == "200 empty body" {
				if !strings.Contains(err.Error(), tc.wantErr) && !strings.Contains(err.Error(), "invalid JSON") {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			} else if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), testPairCode) || strings.Contains(err.Error(), testSessionToken) {
				t.Fatalf("error leaked credential material: %v", err)
			}
		})
	}
}

func TestPairAcceptsCacheControlCaseAndList(t *testing.T) {
	for _, header := range []string{"NO-STORE", "private, no-store, max-age=0"} {
		rt, ep := pairTestTransport(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", header)
			io.WriteString(w, `{"token":"`+testSessionToken+`"}`)
		})
		if _, err := Pair(context.Background(), ep, testPairCode, WithTransport(rt)); err != nil {
			t.Fatalf("Pair(%q) error = %v", header, err)
		}
	}
}

func TestPairValidatesBeforeNetwork(t *testing.T) {
	ep, _ := ParseEndpoint("100.64.0.10:8080")
	calls := 0
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("unexpected")
	})
	if _, err := Pair(context.Background(), ep, "weak", WithTransport(rt)); err == nil {
		t.Fatal("Pair accepted weak code")
	}
	if _, err := Pair(context.Background(), Endpoint{}, testPairCode, WithTransport(rt)); err == nil {
		t.Fatal("Pair accepted invalid endpoint")
	}
	if _, err := (PairInvite{}).Redeem(context.Background(), WithTransport(rt)); err == nil {
		t.Fatal("Redeem accepted zero invite")
	}
	if calls != 0 {
		t.Fatalf("transport called %d times after validation failure", calls)
	}
}

func TestPairDoesNotFollowRedirects(t *testing.T) {
	var targetCalls int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalls++
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, `{"token":"`+testSessionToken+`"}`)
	}))
	t.Cleanup(target.Close)
	rt, ep := pairTestTransport(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	})
	_, err := Pair(context.Background(), ep, testPairCode, WithTransport(rt))
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("err = %v, want 307 APIError", err)
	}
	if targetCalls != 0 {
		t.Fatalf("redirect target was called %d times", targetCalls)
	}
}

func TestPairTransportErrorDoesNotLeakCode(t *testing.T) {
	ep, _ := ParseEndpoint("100.64.0.10:8080")
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial failed")
	})
	_, err := Pair(context.Background(), ep, testPairCode, WithTransport(rt))
	if err == nil {
		t.Fatal("Pair succeeded despite transport error")
	}
	if strings.Contains(err.Error(), testPairCode) {
		t.Fatalf("transport error leaked code: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

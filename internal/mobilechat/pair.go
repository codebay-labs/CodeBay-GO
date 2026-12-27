package mobilechat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Pairing wire constants. A pairing QR code is a UTF-8 JSON object of at most
// MaxPairQRBytes bytes. Its one-time code is base64url (no padding) of 32
// random bytes, which is always 43 characters. The session token returned by
// POST /v1/pair is 32 random bytes as 64 lowercase hex characters.
const (
	PairQRType        = "codebay.chat.pair"
	PairQRVersion     = 1
	MaxPairQRBytes    = 512
	PairCodeLength    = 43
	SessionTokenBytes = 32
	SessionTokenLen   = 2 * SessionTokenBytes
)

// PairInvite is a strictly validated pairing QR payload. The one-time code is
// kept unexported so it cannot accidentally be formatted into logs or errors;
// callers redeem it through Redeem.
type PairInvite struct {
	Endpoint Endpoint
	code     string
}

// ValidatePairCode checks that code is the canonical unpadded base64url
// encoding of exactly 32 bytes (43 characters).
func ValidatePairCode(code string) error {
	if len(code) != PairCodeLength {
		return errors.New("mobilechat: pairing code must be 43 characters")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil || len(decoded) != SessionTokenBytes {
		return errors.New("mobilechat: pairing code is not canonical base64url")
	}
	// Reject non-canonical encodings with non-zero trailing bits.
	if base64.RawURLEncoding.EncodeToString(decoded) != code {
		return errors.New("mobilechat: pairing code is not canonical base64url")
	}
	return nil
}

// ValidateSessionToken checks the pairing response token: 64 lowercase hex
// characters representing 32 random bytes.
func ValidateSessionToken(token string) error {
	if len(token) != SessionTokenLen {
		return errors.New("mobilechat: session token must be 64 characters")
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			continue
		}
		return errors.New("mobilechat: session token must be lowercase hex")
	}
	return nil
}

// ParsePairQR strictly parses a pairing QR payload. It accepts only a single
// UTF-8 JSON object with exactly the four contract fields, no unknown or
// duplicate keys, version 1, a Tailscale IPv4 endpoint and a valid one-time
// code. Error messages never contain the scanned text.
func ParsePairQR(raw string) (PairInvite, error) {
	if len(raw) == 0 {
		return PairInvite{}, errors.New("mobilechat: pairing QR is empty")
	}
	if len(raw) > MaxPairQRBytes {
		return PairInvite{}, errors.New("mobilechat: pairing QR is too large")
	}
	if !utf8.ValidString(raw) {
		return PairInvite{}, errors.New("mobilechat: pairing QR is not UTF-8")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return PairInvite{}, errors.New("mobilechat: pairing QR is not JSON")
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return PairInvite{}, errors.New("mobilechat: pairing QR must be a JSON object")
	}
	seen := map[string]bool{}
	var typ string
	var versionOK bool
	var endpointRaw, code string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return PairInvite{}, errors.New("mobilechat: pairing QR is not JSON")
		}
		key, ok := keyTok.(string)
		if !ok {
			return PairInvite{}, errors.New("mobilechat: pairing QR has an invalid key")
		}
		if seen[key] {
			return PairInvite{}, errors.New("mobilechat: pairing QR has duplicate fields")
		}
		seen[key] = true
		switch key {
		case "type":
			v, err := dec.Token()
			s, ok := v.(string)
			if err != nil || !ok {
				return PairInvite{}, errors.New("mobilechat: pairing QR type must be a string")
			}
			typ = s
		case "v":
			v, err := dec.Token()
			n, ok := v.(json.Number)
			if err != nil || !ok || string(n) != "1" {
				return PairInvite{}, errors.New("mobilechat: pairing QR version must be 1")
			}
			versionOK = true
		case "endpoint":
			v, err := dec.Token()
			s, ok := v.(string)
			if err != nil || !ok {
				return PairInvite{}, errors.New("mobilechat: pairing QR endpoint must be a string")
			}
			endpointRaw = s
		case "code":
			v, err := dec.Token()
			s, ok := v.(string)
			if err != nil || !ok {
				return PairInvite{}, errors.New("mobilechat: pairing QR code must be a string")
			}
			code = s
		default:
			return PairInvite{}, errors.New("mobilechat: pairing QR has unknown fields")
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return PairInvite{}, errors.New("mobilechat: pairing QR is truncated")
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return PairInvite{}, errors.New("mobilechat: pairing QR is malformed")
	}
	// Reject trailing content after the JSON object.
	if _, err := dec.Token(); err != io.EOF {
		return PairInvite{}, errors.New("mobilechat: pairing QR has trailing content")
	}
	if !seen["type"] || !seen["v"] || !seen["endpoint"] || !seen["code"] {
		return PairInvite{}, errors.New("mobilechat: pairing QR is missing fields")
	}
	if typ != PairQRType {
		return PairInvite{}, errors.New("mobilechat: pairing QR has an unknown type")
	}
	if !versionOK {
		return PairInvite{}, errors.New("mobilechat: pairing QR version must be 1")
	}
	ep, err := ParseEndpoint(endpointRaw)
	if err != nil {
		return PairInvite{}, errors.New("mobilechat: pairing QR endpoint is invalid")
	}
	if err := ValidatePairCode(code); err != nil {
		return PairInvite{}, errors.New("mobilechat: pairing QR code is invalid")
	}
	return PairInvite{Endpoint: ep, code: code}, nil
}

// Redact replaces the invite's one-time code in text with "***" so callers
// can safely surface an upstream error without echoing the code.
func (p PairInvite) Redact(text string) string {
	if p.code == "" {
		return text
	}
	return sanitizeWithSecret(text, p.code)
}

// Redeem exchanges this one-time pairing code for a session token at
// POST /v1/pair. It performs exactly one request and never retries.
func (p PairInvite) Redeem(ctx context.Context, opts ...Option) (string, error) {
	if err := p.Endpoint.Validate(); err != nil {
		return "", err
	}
	if err := ValidatePairCode(p.code); err != nil {
		return "", err
	}
	return Pair(ctx, p.Endpoint, p.code, opts...)
}

// Pair redeems a one-time pairing code for a session token. The request uses
// the pairing code as its bearer token, has a fixed "{}" JSON body and never
// follows redirects or uses a proxy. The success response must be HTTP 200
// with Cache-Control: no-store and a strictly formed {"token":"..."} object.
func Pair(ctx context.Context, endpoint Endpoint, code string, opts ...Option) (string, error) {
	if err := endpoint.Validate(); err != nil {
		return "", err
	}
	if err := ValidatePairCode(code); err != nil {
		return "", err
	}
	hc, err := newHTTPClient(code, opts)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "http", Host: endpoint.addr, Path: apiPrefix + "/pair"}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader("{}"))
	if err != nil {
		return "", errors.New("mobilechat: build POST /v1/pair request")
	}
	req.Header.Set("Authorization", "Bearer "+code)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		// Transport errors only mention the host, never request headers.
		return "", fmt.Errorf("mobilechat: POST /v1/pair: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		apiErr := &APIError{StatusCode: resp.StatusCode}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			apiErr.Message = "redirect rejected"
			return "", apiErr
		}
		if resp.StatusCode == http.StatusUnauthorized {
			// Invalid, expired and already-used codes share one safe message.
			apiErr.Message = "pairing code rejected"
			return "", apiErr
		}
		data, readErr := readLimited(resp.Body, MaxErrorBodyBytes)
		if readErr == nil {
			var body ErrorResponse
			if json.Unmarshal(data, &body) == nil {
				apiErr.Message = sanitizeWithSecret(body.Error, code)
			}
		}
		if apiErr.Message == "" {
			apiErr.Message = fmt.Sprintf("request failed (HTTP %d)", resp.StatusCode)
		}
		return "", apiErr
	}
	if !hasNoStore(resp.Header.Values("Cache-Control")) {
		return "", errors.New("mobilechat: POST /v1/pair: missing Cache-Control: no-store")
	}
	data, err := readLimited(resp.Body, MaxResponseBytes)
	if err != nil {
		return "", errors.New("mobilechat: POST /v1/pair: response could not be read")
	}
	token, err := parsePairResponse(data)
	if err != nil {
		return "", err
	}
	return token, nil
}

func parsePairResponse(data []byte) (string, error) {
	if !utf8.Valid(data) {
		return "", errors.New("mobilechat: POST /v1/pair: invalid JSON response")
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return "", errors.New("mobilechat: POST /v1/pair: invalid JSON response")
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return "", errors.New("mobilechat: POST /v1/pair: invalid JSON response")
	}
	var token string
	seenToken := false
	for dec.More() {
		keyTok, err := dec.Token()
		key, ok := keyTok.(string)
		if err != nil || !ok || key != "token" || seenToken {
			return "", errors.New("mobilechat: POST /v1/pair: invalid JSON response")
		}
		seenToken = true
		valTok, err := dec.Token()
		s, ok := valTok.(string)
		if err != nil || !ok {
			return "", errors.New("mobilechat: POST /v1/pair: invalid JSON response")
		}
		token = s
	}
	endTok, err := dec.Token()
	if err != nil {
		return "", errors.New("mobilechat: POST /v1/pair: invalid JSON response")
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return "", errors.New("mobilechat: POST /v1/pair: invalid JSON response")
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", errors.New("mobilechat: POST /v1/pair: invalid JSON response")
	}
	if !seenToken {
		return "", errors.New("mobilechat: POST /v1/pair: missing token")
	}
	if err := ValidateSessionToken(token); err != nil {
		return "", errors.New("mobilechat: POST /v1/pair: invalid session token")
	}
	return token, nil
}

func hasNoStore(values []string) bool {
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "no-store") {
				return true
			}
		}
	}
	return false
}

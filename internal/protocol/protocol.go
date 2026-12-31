// Package protocol defines the control-plane envelopes carried over the daemon's
// IPC socket. The terminal data plane stays binary; these messages carry domain
// requests such as listing projects or reading Git diffs.
package protocol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

// Error codes are part of the wire contract: clients switch on them.
const (
	// Legacy codes kept for backwards compatibility with v1 clients.
	CodeInvalidRequest = "invalid_request"
	CodeMethodNotFound = "method_not_found"
	CodeBusy           = "busy"
	CodeTimeout        = "timeout"

	// Standard machine-readable error codes shared across platforms.
	CodeInvalidParams       = "invalid_params"
	CodeUnauthorized        = "unauthorized"
	CodeForbiddenScope      = "forbidden_scope"
	CodeLocalOnly           = "local_only"
	CodeNotFound            = "not_found"
	CodeConflict            = "conflict"
	CodeIdempotencyConflict = "idempotency_conflict"
	CodeInProgress          = "in_progress"
	CodeResyncRequired      = "resync_required"
	CodePayloadTooLarge     = "payload_too_large"
	CodeHostUnavailable     = "host_unavailable"
	CodeInternal            = "internal"
)

// standardErrorCodes is the canonical 12-code contract enumerated in the
// cross-platform protocol specification. Order is stable for schema export.
var standardErrorCodes = []string{
	CodeInvalidParams,
	CodeUnauthorized,
	CodeForbiddenScope,
	CodeLocalOnly,
	CodeNotFound,
	CodeConflict,
	CodeIdempotencyConflict,
	CodeInProgress,
	CodeResyncRequired,
	CodePayloadTooLarge,
	CodeHostUnavailable,
	CodeInternal,
}

var standardErrorCodeSet = func() map[string]struct{} {
	out := make(map[string]struct{}, len(standardErrorCodes))
	for _, code := range standardErrorCodes {
		out[code] = struct{}{}
	}
	return out
}()

// StandardErrorCodes returns the canonical cross-platform error code enum.
func StandardErrorCodes() []string {
	return append([]string(nil), standardErrorCodes...)
}

// IsStandardErrorCode reports whether code belongs to the canonical error code
// enum shared by every client platform.
func IsStandardErrorCode(code string) bool {
	_, ok := standardErrorCodeSet[code]
	return ok
}

// Request is one control-plane call. ID is echoed verbatim so a client can match
// a response to the call that produced it.
type Request struct {
	ID             json.RawMessage `json:"id"`
	Method         string          `json:"method"`
	Params         json.RawMessage `json:"params,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	TimeoutMS      int64           `json:"timeout_ms,omitempty"`
}

// Response answers exactly one Request.
type Response struct {
	ID     json.RawMessage `json:"id"`
	Result any             `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error is a machine-readable failure. Message is for logs, not for user-facing
// copy: every client renders its own localized text from Code.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Errorf builds a coded error.
func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// DecodeRequest validates the envelope before any handler sees it.
func DecodeRequest(p []byte) (Request, error) {
	var req Request
	if err := json.Unmarshal(p, &req); err != nil {
		return Request{}, Errorf(CodeInvalidRequest, "malformed request: %v", err)
	}
	if req.Method == "" {
		return Request{}, Errorf(CodeInvalidRequest, "missing method")
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return Request{}, Errorf(CodeInvalidRequest, "missing id")
	}
	return req, nil
}

// EncodeResponse turns a handler outcome into one response payload. A plain
// error becomes internal; callers that know better wrap it with Errorf.
func EncodeResponse(id json.RawMessage, result any, err error) []byte {
	if len(id) == 0 || string(id) == "null" {
		id = json.RawMessage("null")
	}
	resp := Response{ID: id, Result: result}
	if err != nil {
		var coded *Error
		if errors.As(err, &coded) {
			resp.Error, resp.Result = coded, nil
		} else {
			resp.Error, resp.Result = &Error{Code: CodeInternal, Message: err.Error()}, nil
		}
	}
	b, mErr := json.Marshal(resp)
	if mErr != nil {
		b, _ = json.Marshal(Response{ID: id, Error: Errorf(CodeInternal, "encode response: %v", mErr)})
	}
	return b
}

// Event is a server-pushed control-plane message. Seq is monotonic per daemon
// process so a reconnecting client can discard stale UI updates. InstanceID
// identifies the daemon process generation: a change means every sequence
// number the client holds is stale and a full resync is required.
type Event struct {
	Seq        uint64 `json:"seq"`
	InstanceID string `json:"instance_id,omitempty"`
	Type       string `json:"type"`
	// Event mirrors Type for v2 clients while Type stays readable for v1.
	Event   string          `json:"event,omitempty"`
	TS      int64           `json:"ts,omitempty"`
	Reason  EventReason     `json:"reason,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// EncodeEvent marshals one event; it is the only place the envelope is built, so
// producers cannot forget the sequence number. It is kept for callers that do
// not carry a daemon instance id (tests and legacy producers).
func EncodeEvent(seq uint64, typ string, payload any) ([]byte, error) {
	return EncodeEventWithInstance("", seq, typ, payload)
}

// EncodeEventWithInstance marshals one event with the daemon instance id.
func EncodeEventWithInstance(instanceID string, seq uint64, typ string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return encodeEventBody(instanceID, seq, typ, body)
}

// EncodeEventRaw marshals one event whose payload is already encoded.
func EncodeEventRaw(instanceID string, seq uint64, typ string, payload json.RawMessage) ([]byte, error) {
	if len(payload) == 0 {
		payload = json.RawMessage("null")
	}
	return encodeEventBody(instanceID, seq, typ, payload)
}

func encodeEventBody(instanceID string, seq uint64, typ string, payload json.RawMessage) ([]byte, error) {
	return json.Marshal(Event{
		Seq:        seq,
		InstanceID: instanceID,
		Type:       typ,
		Event:      typ,
		TS:         time.Now().UnixMilli(),
		Reason:     extractEventReason(payload),
		Payload:    payload,
	})
}

// extractEventReason promotes payload["reason"] to the top-level envelope so
// clients can filter turn transitions without decoding every payload shape.
func extractEventReason(payload json.RawMessage) EventReason {
	if len(payload) == 0 {
		return ""
	}
	var probe struct {
		Reason EventReason `json:"reason"`
	}
	if err := json.Unmarshal(payload, &probe); err != nil {
		return ""
	}
	return probe.Reason
}

var instanceFallbackSeq atomic.Uint64

// NewInstanceID returns a fresh 128-bit random identifier rendered as 32
// lowercase hex characters. It must differ on every daemon restart.
func NewInstanceID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return fmt.Sprintf("%x", buf[:])
	}
	// crypto/rand failing is practically impossible; keep the contract (a
	// 32-character unique id) intact instead of panicking the daemon.
	seed := fmt.Sprintf("%d-%d", time.Now().UnixNano(), instanceFallbackSeq.Add(1))
	sum := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("%x", sum[:16])
}

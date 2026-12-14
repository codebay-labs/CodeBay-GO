// Package protocol defines the control-plane envelopes carried over the daemon's
// IPC socket. The terminal data plane stays binary; these messages carry domain
// requests such as listing projects or reading Git diffs.
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Error codes are part of the wire contract: clients switch on them.
const (
	CodeInvalidRequest = "invalid_request"
	CodeMethodNotFound = "method_not_found"
	CodeInvalidParams  = "invalid_params"
	CodeNotFound       = "not_found"
	CodeInternal       = "internal"
	CodeBusy           = "busy"
	CodeTimeout        = "timeout"
	CodeUnauthorized   = "unauthorized"
)

// Request is one control-plane call. ID is echoed verbatim so a client can match
// a response to the call that produced it.
type Request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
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
// process so a reconnecting client can discard stale UI updates.
type Event struct {
	Seq     uint64          `json:"seq"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// EncodeEvent marshals one event; it is the only place the envelope is built, so
// producers cannot forget the sequence number.
func EncodeEvent(seq uint64, typ string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Event{Seq: seq, Type: typ, Payload: body})
}

package chatbridge

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const blobLimit = 16 << 20

// The SQLite artifact API accepts one bounded byte slice per transfer.
var blobSlots = make(chan struct{}, 4)

func (s *Server) serveBlob(w http.ResponseWriter, r *http.Request, key string) {
	b, ok := s.backend.(*IPCBackend)
	caller, _ := protocol.CallerFromContext(r.Context())
	if !ok || b.V2 == nil || caller == nil || caller.Kind != protocol.CallerPairedDevice {
		http.Error(w, "forbidden", 403)
		return
	}
	token, _ := bearerToken(r)
	current := func() bool {
		d, ok, _ := s.pairing.AuthenticateDevice(token)
		return ok && d.ID == caller.DeviceID && d.ScopeRev == caller.ScopeRev
	}
	select {
	case blobSlots <- struct{}{}:
		defer func() { <-blobSlots }()
	default:
		w.WriteHeader(429)
		return
	}
	rc := http.NewResponseController(w)
	q := r.URL.Query()
	if !validID(q.Get("topic_id")) || q.Has("group_id") && !validID(q.Get("group_id")) {
		http.Error(w, "invalid identifier", 400)
		return
	}
	params := map[string]any{"topic_id": q.Get("topic_id"), "group_id": q.Get("group_id")}
	blob := new(protocol.Blob)
	method := protocol.MethodChannelsReadArtifact
	switch r.Method {
	case "POST":
		if !caller.HasScope(protocol.ScopeFilesWrite) {
			http.Error(w, "forbidden", 403)
			return
		}
		name, validName := validArtifactFilename(q.Get("name"))
		if key == "" || !validName {
			http.Error(w, "invalid upload", 400)
			return
		}
		if r.ContentLength > blobLimit {
			http.Error(w, "too large", 413)
			return
		}
		typ := r.Header.Get("Content-Type")
		switch typ {
		case "application/octet-stream", "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			http.Error(w, "unsupported type", 415)
			return
		}
		rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
		rc.SetWriteDeadline(time.Now().Add(11 * time.Minute))
		var data bytes.Buffer
		if r.ContentLength > 0 {
			data.Grow(int(r.ContentLength))
		}
		body := http.MaxBytesReader(w, r.Body, blobLimit)
		for {
			_, err := io.CopyN(&data, body, 64<<10)
			if !current() {
				w.WriteHeader(403)
				return
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				var tooLarge *http.MaxBytesError
				var timeout net.Error
				switch {
				case errors.As(err, &tooLarge):
					w.WriteHeader(413)
				case errors.As(err, &timeout) && timeout.Timeout():
					w.WriteHeader(408)
				default:
					w.WriteHeader(400)
				}
				return
			}
			rc.SetReadDeadline(time.Now().Add(time.Minute))
		}
		blob.Data = data.Bytes()
		if len(blob.Data) == 0 {
			http.Error(w, "invalid body", 400)
			return
		}
		if typ != "application/octet-stream" && http.DetectContentType(blob.Data) != typ {
			http.Error(w, "type mismatch", 415)
			return
		}
		params["name"] = name
		params["digest"] = fmt.Sprintf("%x", sha256.Sum256(blob.Data))
		method = protocol.MethodChannelsPublishFile
	case "GET":
		if !caller.HasScope(protocol.ScopeFilesRead) {
			http.Error(w, "forbidden", 403)
			return
		}
		id, err := strconv.ParseInt(q.Get("id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "invalid id", 400)
			return
		}
		params["id"] = id
		if q.Has("version") {
			v, err := strconv.Atoi(q.Get("version"))
			if err != nil || v <= 0 {
				w.WriteHeader(400)
				return
			}
			params["version"] = v
		}
		key = ""
	default:
		w.WriteHeader(405)
		return
	}
	if !current() {
		s.unauthorized(w)
		return
	}
	data, _ := json.Marshal(params)
	raw, _ := json.Marshal(protocol.Request{ID: json.RawMessage("1"), Method: method, Params: data, IdempotencyKey: key})
	out, err := b.V2(protocol.WithBlob(r.Context(), blob), raw)
	var result protocol.Response
	if err != nil || json.Unmarshal(out, &result) != nil {
		http.Error(w, "unavailable", 503)
		return
	}
	if result.Error != nil {
		status := 500
		switch result.Error.Code {
		case protocol.CodeInvalidParams:
			status = 400
		case protocol.CodePayloadTooLarge:
			status = 413
		case protocol.CodeUnauthorized:
			status = 401
		case protocol.CodeHostUnavailable:
			status = 503
		case protocol.CodeForbiddenScope:
			status = 403
		case protocol.CodeConflict, protocol.CodeIdempotencyConflict, protocol.CodeInProgress:
			status = 409
		case protocol.CodeNotFound:
			status = 404
		}
		http.Error(w, result.Error.Code, status)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "POST" {
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
		return
	}
	if !current() {
		w.WriteHeader(403)
		return
	}
	if q.Get("preview") == "1" {
		var reply struct {
			Result struct {
				Artifact wireArtifact `json:"artifact"`
			} `json:"result"`
		}
		if json.Unmarshal(out, &reply) != nil {
			w.WriteHeader(500)
			return
		}
		offset := 0
		if q.Has("offset") {
			n, err := strconv.Atoi(q.Get("offset"))
			if err != nil || n < 0 || n > maxFilePreviewLine {
				w.WriteHeader(400)
				return
			}
			offset = n
		}
		s.writeFilePreview(w, buildArtifactPreview(reply.Result.Artifact, blob.Data, offset))
		return
	}
	if len(blob.Data) > blobLimit {
		w.WriteHeader(413)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(blob.Data)))
	reader := bytes.NewReader(blob.Data)
	for reader.Len() > 0 && current() {
		rc.SetWriteDeadline(time.Now().Add(time.Minute))
		if _, err := io.CopyN(w, reader, int64(min(reader.Len(), 64<<10))); err != nil {
			return
		}
	}
}

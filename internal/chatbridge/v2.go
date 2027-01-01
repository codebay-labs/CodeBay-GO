package chatbridge

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/gorilla/websocket"
)

func (s *Server) serveRPC(w http.ResponseWriter, r *http.Request) {
	b, ok := s.backend.(*IPCBackend)
	caller, _ := protocol.CallerFromContext(r.Context())
	if !ok || b.V2 == nil || b.Wake == nil || caller == nil || caller.Kind != protocol.CallerPairedDevice {
		http.Error(w, "forbidden", 403)
		return
	}
	// Opt-in application payload compression. Old phones and ordinary RPC
	// callers still receive text frames; the authenticated tunnel remains TLS.
	encodingHeader := "X-CodeBay-RPC-Encoding"
	compressResponses := r.Header.Get(encodingHeader) == "gzip"
	headers := http.Header{}
	if compressResponses {
		headers.Set(encodingHeader, "gzip")
	}
	u := websocket.Upgrader{HandshakeTimeout: 10 * time.Second}
	c, err := u.Upgrade(w, r, headers)
	if err != nil {
		return
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	c.UnderlyingConn().SetDeadline(time.Time{})
	c.SetReadLimit(ipc.MaxPayload)
	refresh := func(string) error { return c.SetReadDeadline(time.Now().Add(90 * time.Second)) }
	refresh("")
	c.SetPongHandler(refresh)
	pong := c.PingHandler()
	c.SetPingHandler(func(data string) error {
		if err := refresh(""); err != nil {
			return err
		}
		return pong(data)
	})
	// Backpressure the reader. Only the main loop writes data frames, including
	// errors and revocation, so no worker can interleave a frame or outlive a write.
	requests := make(chan []byte)
	results := make(chan []byte)
	const maxRunning = 16
	running := 0
	go func() {
		defer cancel()
		for {
			kind, raw, err := c.ReadMessage()
			if err != nil || kind != websocket.TextMessage {
				return
			}
			select {
			case requests <- raw:
				if refresh("") != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	write := func(raw []byte) bool {
		if len(raw) > ipc.MaxPayload {
			return false
		}
		kind := websocket.TextMessage
		if compressResponses && len(raw) >= 4096 {
			var buf bytes.Buffer
			z, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
			_, err := z.Write(raw)
			closeErr := z.Close()
			if err == nil && closeErr == nil && buf.Len()+64 < len(raw) {
				raw, kind = buf.Bytes(), websocket.BinaryMessage
			}
		}
		c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return c.WriteMessage(kind, raw) == nil
	}
	token, _ := bearerToken(r)
	valid := func() bool {
		d, ok, _ := s.pairing.AuthenticateDevice(token)
		if ok && d.ID == caller.DeviceID && d.ScopeRev == caller.ScopeRev {
			return true
		}
		raw, _ := protocol.EncodeEvent(0, protocol.EventAuthScopeRevoked, map[string]any{"device_id": caller.DeviceID, "scope_rev": d.ScopeRev})
		write(raw)
		return false
	}
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	var cursor json.RawMessage
	var kinds []string
	wake := b.Wake()
	for valid() {
		input := requests
		if running >= maxRunning {
			input = nil
		}
		var raw []byte
		push := false
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if c.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
			continue
		case <-wake:
			wake = b.Wake()
			if cursor == nil {
				continue
			}
			push = true
			raw, _ = json.Marshal(protocol.Request{ID: json.RawMessage("0"), Method: "events.poll", Params: cursor})
		case out := <-results:
			running--
			if !valid() || !write(out) {
				return
			}
			continue
		case raw = <-input:
		}
		if !valid() {
			return
		}
		req, err := protocol.DecodeRequest(raw)
		subscribe := err == nil && req.Method == "events.subscribe"
		var params protocol.SubscribeParams
		if subscribe {
			if len(req.Params) > 0 && json.Unmarshal(req.Params, &params) != nil {
				if !write(protocol.EncodeResponse(req.ID, nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid subscription"))) {
					return
				}
				continue
			}
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(req.Params, &fields)
			if fields["since_seq"] == nil && fields["since"] == nil {
				if fields == nil {
					fields = map[string]json.RawMessage{}
				}
				fields["live_only"] = json.RawMessage("true")
				req.Params, _ = json.Marshal(fields)
			}
			req.Method = "events.poll"
			raw, _ = json.Marshal(req)
		}
		if !subscribe && !push {
			running++
			go func(raw []byte, id json.RawMessage) {
				call, stop := context.WithTimeout(ctx, 24*time.Second)
				defer stop()
				out, err := b.V2(context.WithValue(call, projectionKey{}, projectionContext{s, call}), raw)
				if err != nil || call.Err() != nil {
					out = protocol.EncodeResponse(id, nil, protocol.Errorf(protocol.CodeHostUnavailable, "upstream unavailable"))
				}
				if len(out) > ipc.MaxPayload {
					out = protocol.EncodeResponse(id, nil, protocol.Errorf(protocol.CodePayloadTooLarge, "response exceeds frame limit"))
				}
				if len(out) > ipc.MaxPayload {
					out = protocol.EncodeResponse(nil, nil, protocol.Errorf(protocol.CodePayloadTooLarge, "request id exceeds frame limit"))
				}
				select {
				case results <- out:
				case <-ctx.Done():
				}
			}(raw, req.ID)
			continue
		}
		call, stop := context.WithTimeout(ctx, DefaultUpstreamTimeout)
		out, err := b.V2(context.WithValue(call, projectionKey{}, projectionContext{s, call}), raw)
		stop()
		if err != nil || !valid() {
			return
		}
		if subscribe || push {
			var reply struct {
				Result *protocol.SubscribeResult `json:"result"`
			}
			if json.Unmarshal(out, &reply) != nil {
				return
			}
			if p := reply.Result; p != nil {
				if subscribe {
					kinds = params.Kinds
				}
				cursor, _ = json.Marshal(map[string]any{"instance_id": p.InstanceID, "since_seq": p.HeadSeq, "kinds": kinds})
				if push && p.ResyncRequired {
					out, _ = protocol.EncodeEventWithInstance(p.InstanceID, 0, protocol.EventResyncRequired, map[string]any{"instance_id": p.InstanceID, "head_seq": p.HeadSeq, "reason": p.ResyncReason, "resync_required": true})
				} else if push {
					for _, ev := range p.Events {
						if !valid() || !write(ev) {
							return
						}
					}
					continue
				}
			} else if push {
				return
			}
		}
		if !write(out) {
			return
		}
	}
}

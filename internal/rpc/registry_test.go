package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func decode(t *testing.T, b []byte) protocol.Response {
	t.Helper()
	var resp protocol.Response
	if err := json.Unmarshal(b, &resp); err != nil {
		t.Fatalf("decode response: %v (%s)", err, b)
	}
	return resp
}

func request(id, method, params string) []byte {
	return []byte(fmt.Sprintf(`{"id":%s,"method":%q,"params":%s}`, id, method, params))
}

func TestHandleReturnsResult(t *testing.T) {
	r := NewRegistry()
	r.Register(protocol.MethodPing, func(context.Context, json.RawMessage) (any, error) {
		return map[string]bool{"pong": true}, nil
	})
	b := r.Handle(context.Background(), request(`"1"`, protocol.MethodPing, `null`))
	resp := decode(t, b)
	if resp.Error != nil || string(resp.ID) != `"1"` {
		t.Fatalf("response %+v", resp)
	}
}

func TestHandleUnknownMethod(t *testing.T) {
	r := NewRegistry()
	b := r.Handle(context.Background(), request(`"2"`, "nope", `null`))
	resp := decode(t, b)
	if resp.Error == nil || resp.Error.Code != protocol.CodeMethodNotFound {
		t.Fatalf("response %+v", resp)
	}
	if string(resp.ID) != `"2"` {
		t.Fatalf("id not echoed: %s", resp.ID)
	}
}

func TestHandleInvalidRequest(t *testing.T) {
	r := NewRegistry()
	resp := decode(t, r.Handle(context.Background(), []byte(`not json`)))
	if resp.Error == nil || resp.Error.Code != protocol.CodeInvalidRequest {
		t.Fatalf("response %+v", resp)
	}
}

func TestHandleRecoversPanic(t *testing.T) {
	r := NewRegistry()
	r.Register("boom", func(context.Context, json.RawMessage) (any, error) { panic("x") })
	resp := decode(t, r.Handle(context.Background(), request(`"3"`, "boom", `null`)))
	if resp.Error == nil || resp.Error.Code != protocol.CodeInternal {
		t.Fatalf("response %+v", resp)
	}
}

func TestHandleConcurrentIDsMatch(t *testing.T) {
	r := NewRegistry()
	r.Register("echo", func(_ context.Context, params json.RawMessage) (any, error) {
		return json.RawMessage(params), nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("%d", i)
			resp := decode(t, r.Handle(context.Background(), request(id, "echo", fmt.Sprintf(`{"n":%d}`, i))))
			if string(resp.ID) != id {
				t.Errorf("id %s got %s", id, resp.ID)
			}
		}(i)
	}
	wg.Wait()
}

func TestNextSeqIsMonotonic(t *testing.T) {
	r := NewRegistry()
	for i := uint64(1); i <= 100; i++ {
		if got := r.NextSeq(); got != i {
			t.Fatalf("seq %d want %d", got, i)
		}
	}
}

// An answer the transport cannot frame has to become an error for that one call.
// Sending it anyway desynchronises the client, which then fails every later call
// on the same connection.
func TestHandleTurnsAnUnframeableAnswerIntoAnError(t *testing.T) {
	reg := NewRegistry()
	reg.Register("big", func(context.Context, json.RawMessage) (any, error) {
		return map[string]any{"text": strings.Repeat("x", 4<<20)}, nil
	})
	body, _ := json.Marshal(map[string]any{"id": "1", "method": "big"})
	out := reg.Handle(context.Background(), body)
	if len(out) > 4<<20 {
		t.Fatalf("answer is %d bytes, past the frame limit", len(out))
	}
	var resp struct {
		Error *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Code != protocol.CodePayloadTooLarge {
		t.Fatalf("error = %+v, want payload_too_large naming the size", resp.Error)
	}
}

// An answer that fits is untouched.
func TestHandlePassesASmallAnswerThrough(t *testing.T) {
	reg := NewRegistry()
	reg.Register("small", func(context.Context, json.RawMessage) (any, error) {
		return map[string]any{"ok": true}, nil
	})
	body, _ := json.Marshal(map[string]any{"id": "1", "method": "small"})
	if out := reg.Handle(context.Background(), body); len(out) > 4096 {
		t.Fatalf("answer is %d bytes", len(out))
	}
}

func TestRPCEnvelopeDeadlineReachesHandler(t *testing.T) {
	r := NewRegistry()
	r.Register("fixture.wait", func(ctx context.Context, _ json.RawMessage) (any, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
			return nil, errors.New("deadline missing")
		}
	})
	start := time.Now()
	_ = r.Handle(context.Background(), []byte(`{"id":1,"method":"fixture.wait","timeout_ms":20}`))
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("server deadline not enforced: %v", elapsed)
	}
}

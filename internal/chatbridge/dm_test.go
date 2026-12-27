package chatbridge

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestMobileOpenDM(t *testing.T) {
	server, _ := newBridgeWithIPC(t, func(method string, raw json.RawMessage) (any, error) {
		var req dmRequest
		if method != protocol.MethodChannelsOpenDM || json.Unmarshal(raw, &req) != nil || req != (dmRequest{"g", "m"}) {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "unexpected request")
		}
		return map[string]string{"id": "d", "persona": "hidden"}, nil
	})
	const body = `{"group_id":"g","member_id":"m"}`
	assertError(t, request(server, "POST", "/v1/dm", body, func(r *http.Request) { r.Header.Del("Authorization") }), 401)
	assertError(t, request(server, "POST", "/v1/dm", `{"group_id":"g","member_id":"m","persona":"x"}`, nil), 400)
	rec := request(server, "POST", "/v1/dm", body, nil)
	if rec.Code != 200 || rec.Body.String() != "{\"id\":\"d\"}\n" {
		t.Fatal(rec.Code, rec.Body.String())
	}
}

func TestMobileInbox(t *testing.T) {
	server, _ := newBridgeWithIPC(t, func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsList:
			return []map[string]any{{"id": "g", "topics": []map[string]string{{"id": "t", "verify_command": "hidden"}}}}, nil
		case protocol.MethodChannelsPreviews:
			return map[string]any{"t": map[string]string{"text": "latest", "work_dir": "hidden"}, "other": map[string]string{"text": "hidden"}}, nil
		}
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "unexpected request")
	})
	rec := request(server, "GET", "/v1/inbox", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "latest") || strings.Contains(rec.Body.String(), "hidden") {
		t.Fatal(rec.Code, rec.Body.String())
	}
}

func TestMobileMessageContinuation(t *testing.T) {
	server, _ := newBridgeWithIPC(t, func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			return map[string]any{"id": "g", "topics": []map[string]string{{"id": "t"}}}, nil
		case protocol.MethodChannelsMessagesPage:
			var req struct {
				Topic  string `json:"topic_id"`
				Part   string `json:"part"`
				Mobile bool   `json:"mobile"`
			}
			if json.Unmarshal(raw, &req) == nil && req.Mobile && req.Topic == "t" {
				if req.Part == "next" {
					return map[string]any{"id": 3, "text": "end", "output": "hidden"}, nil
				}
				return map[string]any{"messages": []map[string]any{{"id": 3, "text": "start"}}, "next_part": "next", "split": true, "older": true}, nil
			}
		}
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "unexpected request")
	})
	const path = "/v1/messages?group_id=g&topic_id=t"
	page := request(server, "GET", path, "", nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `"next_part":"next"`) || !strings.Contains(page.Body.String(), `"split":true`) {
		t.Fatal(page.Body.String())
	}
	part := request(server, "GET", path+"&part=next", "", nil)
	if part.Code != 200 || !strings.Contains(part.Body.String(), "end") || strings.Contains(part.Body.String(), "hidden") {
		t.Fatal(part.Body.String())
	}
	assertError(t, request(server, "GET", path+"&part=next&before=3", "", nil), 400)
	assertError(t, request(server, "GET", path+"&part=next", "", func(r *http.Request) { r.Header.Del("Authorization") }), 401)
}

package chatbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestFilePreviewRoute(t *testing.T) {
	backend := newFakeBackend()
	target := "/v1/file/preview?channel_id=g1&topic_id=t1&message_id=9&path=backend%2Fapi%2Fhandler.go&line=10&end_line=12&offset=5"
	backend.preview = FilePreview{
		Path:          "backend/api/handler.go",
		Name:          "handler.go",
		Kind:          "text",
		MimeType:      "text/plain; charset=utf-8",
		Text:          "line 5\nline 6",
		StartLine:     5,
		EndLine:       6,
		TotalLines:    20,
		TargetLine:    10,
		TargetEndLine: 12,
		HasMore:       true,
		NextOffset:    7,
	}
	server := newTestServer(t, backend)
	rec := request(server, http.MethodGet, target, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unsafe headers: %v", rec.Header())
	}
	var got FilePreview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	if got.Path != "backend/api/handler.go" || got.Text != "line 5\nline 6" || got.StartLine != 5 || got.NextOffset != 7 || !got.HasMore {
		t.Fatalf("unexpected preview: %+v", got)
	}
	if len(backend.previews) != 1 {
		t.Fatalf("preview calls = %d, want 1", len(backend.previews))
	}
	want := FilePreviewRequest{ChannelID: "g1", TopicID: "t1", MessageID: 9, Path: "backend/api/handler.go", Line: 10, EndLine: 12, Offset: 5}
	if backend.previews[0] != want {
		t.Fatalf("request = %+v, want %+v", backend.previews[0], want)
	}
}

func TestFilePreviewRouteValidation(t *testing.T) {
	backend := newFakeBackend()
	server := newTestServer(t, backend)
	cases := []struct {
		name   string
		method string
		target string
		status int
	}{
		{"missing path", http.MethodGet, "/v1/file/preview?channel_id=g1&message_id=1", http.StatusBadRequest},
		{"missing message", http.MethodGet, "/v1/file/preview?channel_id=g1&path=a.go", http.StatusBadRequest},
		{"bad message", http.MethodGet, "/v1/file/preview?channel_id=g1&message_id=x&path=a.go", http.StatusBadRequest},
		{"bad channel", http.MethodGet, "/v1/file/preview?channel_id=g1&message_id=1&path=a.go&channel_id=g2", http.StatusBadRequest},
		{"unknown param", http.MethodGet, "/v1/file/preview?channel_id=g1&message_id=1&path=a.go&root=/", http.StatusBadRequest},
		{"bad line", http.MethodGet, "/v1/file/preview?channel_id=g1&message_id=1&path=a.go&line=0", http.StatusBadRequest},
		{"reversed lines", http.MethodGet, "/v1/file/preview?channel_id=g1&message_id=1&path=a.go&line=10&end_line=5", http.StatusBadRequest},
		{"control in path", http.MethodGet, "/v1/file/preview?channel_id=g1&message_id=1&path=a%00.go", http.StatusBadRequest},
		{"unknown topic", http.MethodGet, "/v1/file/preview?channel_id=g1&topic_id=missing&message_id=1&path=a.go", http.StatusNotFound},
		{"unknown group", http.MethodGet, "/v1/file/preview?channel_id=missing&message_id=1&path=a.go", http.StatusNotFound},
		{"post", http.MethodPost, "/v1/file/preview?channel_id=g1&message_id=1&path=a.go", http.StatusMethodNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := request(server, tc.method, tc.target, "", nil)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.status, rec.Body.String())
			}
			if tc.status == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != "GET" {
				t.Fatalf("allow = %q", rec.Header().Get("Allow"))
			}
		})
	}
	if len(backend.previews) != 0 {
		t.Fatalf("invalid requests reached backend: %+v", backend.previews)
	}
}

func TestFilePreviewRouteBackendErrors(t *testing.T) {
	backend := newFakeBackend()
	server := newTestServer(t, backend)
	target := "/v1/file/preview?channel_id=g1&message_id=1&path=a.go"
	backend.previewErr = ErrNotFound
	if rec := request(server, http.MethodGet, target, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("not found status = %d", rec.Code)
	}
	backend.previewErr = ErrInvalid
	if rec := request(server, http.MethodGet, target, "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d", rec.Code)
	}
	backend.previewErr = ErrUnavailable
	if rec := request(server, http.MethodGet, target, "", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable status = %d", rec.Code)
	}
	backend.previewErr = nil
	backend.preview = FilePreview{Path: "a.go", Kind: "text", Text: strings.Repeat("x", maxFilePreviewBytes+1024)}
	if rec := request(server, http.MethodGet, target, "", nil); rec.Code != http.StatusBadGateway {
		t.Fatalf("oversize status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec := request(server, http.MethodGet, target, "", nil); len(rec.Body.Bytes()) > maxFilePreviewBytes {
		t.Fatalf("response exceeded 1MiB limit: %d", rec.Body.Len())
	}
}

func TestFilePreviewRouteControlCharsStayUnderPayloadCap(t *testing.T) {
	root := t.TempDir()
	raw := []byte(strings.Repeat("\x01", files.PreviewTextBudget+2048))
	if err := os.WriteFile(filepath.Join(root, "control.txt"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	preview, err := files.New().Preview(context.Background(), files.PreviewRequest{
		Roots: []string{root}, Path: "control.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := newFakeBackend()
	backend.preview = FilePreview{
		Path:       preview.Path,
		Name:       preview.Name,
		Kind:       preview.Kind,
		MimeType:   preview.MimeType,
		Bytes:      preview.Bytes,
		ModTime:    preview.ModTime,
		Text:       preview.Text,
		StartLine:  preview.StartLine,
		EndLine:    preview.EndLine,
		TotalLines: preview.TotalLines,
		Truncated:  preview.Truncated,
		HasMore:    preview.HasMore,
		NextOffset: preview.NextOffset,
	}
	server := newTestServer(t, backend)
	rec := request(server, http.MethodGet, "/v1/file/preview?channel_id=g1&message_id=1&path=control.txt", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() > maxFilePreviewBytes {
		t.Fatalf("response %d bytes exceeds 1MiB cap", rec.Body.Len())
	}
	if strings.Contains(rec.Body.String(), "\ufffd") {
		t.Fatalf("control characters were mangled")
	}
}

func TestGroupsPreservesMemberEnabled(t *testing.T) {
	backend := newFakeBackend()
	backend.list = []ChannelInfo{{
		ID:   "g1",
		Kind: "group",
		Name: "Team",
		Members: []MemberInfo{
			{ID: "m1", Handle: "on", Name: "On", Enabled: true},
			{ID: "m2", Handle: "off", Name: "Off", Enabled: false},
		},
		Topics: []TopicInfo{{ID: "t1", Title: "Topic"}},
	}}
	backend.channels = map[string]ChannelInfo{"g1": backend.list[0]}
	server := newTestServer(t, backend)
	rec := request(server, http.MethodGet, "/v1/groups", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"enabled":false`) || !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("enabled flags missing: %s", rec.Body.String())
	}
	var body struct {
		Groups []Group `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Groups) != 1 || len(body.Groups[0].Members) != 2 {
		t.Fatalf("unexpected groups: %+v", body.Groups)
	}
	if !body.Groups[0].Members[0].Enabled || body.Groups[0].Members[1].Enabled {
		t.Fatalf("enabled flags wrong: %+v", body.Groups[0].Members)
	}
}

func TestIPCFilePreviewParamsAndResponse(t *testing.T) {
	server, fake := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			return map[string]any{
				"id": p.ID, "kind": "group", "name": "Team",
				"members": []map[string]any{{"handle": "dev", "display_name": "Dev", "enabled": true}},
				"topics":  []map[string]any{{"id": "t1", "title": "Topic"}},
			}, nil
		case protocol.MethodChannelsFilePreview:
			return map[string]any{
				"path": "internal/app/foo.go", "name": "foo.go", "kind": "text",
				"mime_type": "text/plain; charset=utf-8", "text": "package app", "start_line": 1,
				"end_line": 1, "total_lines": 1, "bytes": 12, "mod_time": 1700000000000,
				"remote": "dev-server",
			}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "method %s", method)
		}
	})
	rec := request(server, http.MethodGet, "/v1/file/preview?channel_id=g1&topic_id=t1&message_id=4&path=internal%2Fapp%2Ffoo.go&line=7&end_line=9&offset=3", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var got FilePreview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != "internal/app/foo.go" || got.Text != "package app" || got.Remote != "dev-server" || got.ModTime != 1700000000000 {
		t.Fatalf("unexpected IPC preview: %+v", got)
	}
	calls := fake.Calls()
	var params map[string]json.RawMessage
	for _, call := range calls {
		if call.Method == protocol.MethodChannelsFilePreview {
			params = call.Params
		}
	}
	if params == nil {
		t.Fatalf("file preview RPC not called: %+v", calls)
	}
	expect := map[string]string{
		"channel_id": `"g1"`,
		"topic_id":   `"t1"`,
		"message_id": `4`,
		"path":       `"internal/app/foo.go"`,
		"line":       `7`,
		"end_line":   `9`,
		"offset":     `3`,
	}
	for key, want := range expect {
		if strings.TrimSpace(string(params[key])) != want {
			t.Fatalf("param %s = %s, want %s", key, params[key], want)
		}
	}
}

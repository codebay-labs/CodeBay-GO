package chatbridge

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestMemberOptionsProxySingleRPC(t *testing.T) {
	wantResp := agentopts.OptionsResponse{
		Remote:    "dev-server",
		AgentKind: "claudeCode",
		WorkDir:   "/srv/app",
		Workspaces: []agentopts.WorkspaceOption{
			{ID: "p1", Name: "backend", Path: "/workspace/backend", Remote: "dev-server"},
		},
		Hosts: []agentopts.HostOption{
			{Host: "dev-server", Connected: true, Reconnecting: true, Error: "retrying"},
		},
		Engines: []agentopts.EngineOption{
			{Kind: "claudeCode", Name: "Claude Code", Installed: true},
		},
		EnginesCached: true,
		Bili: agentopts.BiliOptionStatus{
			ContextEngine:  "builtin",
			NodeInstalled:  true,
			BiliInstalled:  true,
			Ready:          true,
			Running:        true,
			EffectiveReady: true,
		},
		Models:        []agentopts.ChoiceOption{{Value: "opus", Name: "Opus"}},
		Thoughts:      []agentopts.ChoiceOption{{Value: "high", Name: "High"}},
		ModelThoughts: map[string][]agentopts.ChoiceOption{"opus": {{Value: "high", Name: "High"}}},
		Modes:         []agentopts.ChoiceOption{{Value: "plan", Name: "Plan", Description: "Plan first"}},
		CurrentMode:   "plan",
		Skills:        []agentopts.SkillOption{{Name: "go-test", Description: "Run focused Go tests", Scope: "user"}},
		CatalogAt:     1700000000,
		Cached:        true,
		Refreshed:     true,
	}
	var gotMethod string
	var gotParams agentopts.OptionsRequest
	server, fake := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		gotMethod = method
		if err := json.Unmarshal(params, &gotParams); err != nil {
			return nil, err
		}
		return wantResp, nil
	})

	target := "/v1/member-options?" + url.Values{
		"remote":     {"dev-server"},
		"agent_kind": {"claudeCode"},
		"work_dir":   {"/srv/app"},
		"model":      {"opus"},
		"refresh":    {"1"},
	}.Encode()
	rec := request(server, http.MethodGet, target, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("member-options status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var got MemberOptionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode member-options response: %v", err)
	}
	if !reflect.DeepEqual(got, wantResp) {
		t.Fatalf("member-options response mismatch:\n got=%+v\nwant=%+v", got, wantResp)
	}

	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("member-options must issue exactly one IPC call, got %d: %+v", len(calls), calls)
	}
	const wantMethod = "agent.options"
	if protocol.MethodAgentOptions != wantMethod {
		t.Fatalf("protocol.MethodAgentOptions = %q, want %q", protocol.MethodAgentOptions, wantMethod)
	}
	if calls[0].Method != wantMethod {
		t.Fatalf("member-options IPC method = %q, want %q", calls[0].Method, wantMethod)
	}
	wantParams := agentopts.OptionsRequest{
		Remote:    "dev-server",
		AgentKind: "claudeCode",
		WorkDir:   "/srv/app",
		Model:     "opus",
		Refresh:   true,
	}
	if gotMethod != protocol.MethodAgentOptions || !reflect.DeepEqual(gotParams, wantParams) {
		t.Fatalf("agent.options request = method %q params %+v, want method %q params %+v",
			gotMethod, gotParams, protocol.MethodAgentOptions, wantParams)
	}
	for _, key := range []string{"remote", "agent_kind", "work_dir", "model", "refresh"} {
		if _, ok := calls[0].Params[key]; !ok {
			t.Fatalf("agent.options params missing %q: %+v", key, calls[0].Params)
		}
	}
	if len(calls[0].Params) != 5 {
		t.Fatalf("agent.options params keys = %v, want exactly five", paramKeys(calls[0]))
	}
}

func TestMemberOptionsProxyNormalizesNilSlices(t *testing.T) {
	arrayKeys := []string{"workspaces", "hosts", "engines", "models", "thoughts", "modes", "skills"}
	cases := []struct {
		name       string
		result     any
		wantModels int
		wantRemote string
	}{
		{
			name:   "empty object",
			result: map[string]any{},
		},
		{
			name: "explicit null arrays",
			result: map[string]any{
				"remote":         "dev-server",
				"workspaces":     nil,
				"hosts":          nil,
				"engines":        nil,
				"models":         nil,
				"thoughts":       nil,
				"modes":          nil,
				"skills":         nil,
				"model_thoughts": nil,
			},
			wantRemote: "dev-server",
		},
		{
			name: "partial payload with one model",
			result: map[string]any{
				"models": []map[string]any{{"value": "opus", "name": "Opus"}},
			},
			wantModels: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newBridgeWithIPC(t, func(method string, _ json.RawMessage) (any, error) {
				if method != protocol.MethodAgentOptions {
					return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
				}
				return tc.result, nil
			})
			rec := request(server, http.MethodGet, "/v1/member-options", "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("member-options status = %d; body=%s", rec.Code, rec.Body.String())
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatalf("decode raw body: %v; body=%s", err, rec.Body.String())
			}
			for _, key := range arrayKeys {
				value, ok := raw[key]
				if !ok {
					t.Fatalf("response missing %q: %s", key, rec.Body.String())
				}
				if key == "models" && tc.wantModels > 0 {
					var models []agentopts.ChoiceOption
					if err := json.Unmarshal(value, &models); err != nil || len(models) != tc.wantModels {
						t.Fatalf("models = %s (err=%v), want %d entries", value, err, tc.wantModels)
					}
					continue
				}
				if string(value) != "[]" {
					t.Fatalf("response %q = %s, want [] (nil slices must be normalized)", key, value)
				}
			}
			if tc.wantModels == 0 {
				if _, ok := raw["model_thoughts"]; ok {
					t.Fatalf("nil model_thoughts must stay omitted: %s", rec.Body.String())
				}
			}
			var resp MemberOptionsResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode typed response: %v", err)
			}
			if resp.Remote != tc.wantRemote {
				t.Fatalf("remote = %q, want %q", resp.Remote, tc.wantRemote)
			}
			if len(resp.Models) != tc.wantModels {
				t.Fatalf("models len = %d, want %d", len(resp.Models), tc.wantModels)
			}
		})
	}
}

func TestMemberOptionsProxyErrorMapping(t *testing.T) {
	cases := []struct {
		name        string
		err         error
		wantStatus  int
		wantMessage string
		wantAuth    bool
	}{
		{
			name:        "forbidden scope",
			err:         protocol.Errorf(protocol.CodeForbiddenScope, "missing workspace:read and runtime:read"),
			wantStatus:  http.StatusForbidden,
			wantMessage: "forbidden_scope",
		},
		{
			name:        "unauthorized",
			err:         protocol.Errorf(protocol.CodeUnauthorized, "token revoked"),
			wantStatus:  http.StatusUnauthorized,
			wantMessage: "unauthorized",
			wantAuth:    true,
		},
		{
			name:        "local only",
			err:         protocol.Errorf(protocol.CodeLocalOnly, "desktop session required"),
			wantStatus:  http.StatusForbidden,
			wantMessage: "local_only",
		},
		{
			name:        "internal error",
			err:         protocol.Errorf(protocol.CodeInternal, "agent options backend failed"),
			wantStatus:  http.StatusBadGateway,
			wantMessage: "upstream error",
		},
		{
			name:        "host unavailable",
			err:         protocol.Errorf(protocol.CodeHostUnavailable, "host offline"),
			wantStatus:  http.StatusBadGateway,
			wantMessage: "upstream error",
		},
		{
			name:        "plain error",
			err:         errors.New("unexpected failure"),
			wantStatus:  http.StatusBadGateway,
			wantMessage: "upstream error",
		},
		{
			name:        "invalid params",
			err:         protocol.Errorf(protocol.CodeInvalidParams, "agent_kind is required to refresh"),
			wantStatus:  http.StatusBadRequest,
			wantMessage: "invalid request",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, fake := newBridgeWithIPC(t, func(method string, _ json.RawMessage) (any, error) {
				if method != protocol.MethodAgentOptions {
					return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
				}
				return nil, tc.err
			})
			rec := request(server, http.MethodGet, "/v1/member-options?agent_kind=claudeCode&work_dir=%2Fworkspace%2Fapp&refresh=1", "", nil)
			gotMessage := assertError(t, rec, tc.wantStatus)
			if gotMessage != tc.wantMessage {
				t.Fatalf("error message = %q, want %q; body=%s", gotMessage, tc.wantMessage, rec.Body.String())
			}
			if tc.wantAuth {
				if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
					t.Fatalf("WWW-Authenticate = %q, want Bearer", got)
				}
			}
			calls := fake.Calls()
			if len(calls) != 1 || calls[0].Method != protocol.MethodAgentOptions {
				t.Fatalf("unexpected IPC calls: %+v", calls)
			}
		})
	}
}

func TestMemberOptionsRefreshParsing(t *testing.T) {
	cases := []struct {
		name        string
		query       string
		wantRefresh bool
	}{
		{name: "absent", query: "", wantRefresh: false},
		{name: "empty", query: "refresh=", wantRefresh: false},
		{name: "zero", query: "refresh=0", wantRefresh: false},
		{name: "false", query: "refresh=false", wantRefresh: false},
		{name: "one", query: "refresh=1", wantRefresh: true},
		{name: "true", query: "refresh=true", wantRefresh: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got agentopts.OptionsRequest
			server, _ := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
				if method != protocol.MethodAgentOptions {
					return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
				}
				if err := json.Unmarshal(params, &got); err != nil {
					return nil, err
				}
				return map[string]any{}, nil
			})
			target := "/v1/member-options?agent_kind=claudeCode"
			if tc.query != "" {
				target += "&" + tc.query
			}
			rec := request(server, http.MethodGet, target, "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
			}
			if got.Refresh != tc.wantRefresh {
				t.Fatalf("refresh param = %v, want %v", got.Refresh, tc.wantRefresh)
			}
		})
	}
}

func TestMemberOptionsHTTPValidation(t *testing.T) {
	server, fake := newBridgeWithIPC(t, func(method string, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	tooLongValue := strings.Repeat("a", maxFieldValueBytes+1)
	tooLongWorkDir := strings.Repeat("a", maxFieldWorkDirBytes+1)
	cases := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantError  string
	}{
		{
			name:       "unsupported method",
			method:     http.MethodPost,
			target:     "/v1/member-options",
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method not allowed",
		},
		{
			name:       "unknown query field",
			method:     http.MethodGet,
			target:     "/v1/member-options?bogus=1",
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid query",
		},
		{
			name:       "duplicate query field",
			method:     http.MethodGet,
			target:     "/v1/member-options?remote=a&remote=b",
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid query",
		},
		{
			name:       "invalid refresh",
			method:     http.MethodGet,
			target:     "/v1/member-options?refresh=maybe",
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid refresh",
		},
		{
			name:       "control character in field",
			method:     http.MethodGet,
			target:     "/v1/member-options?agent_kind=a%00b",
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid query",
		},
		{
			name:       "remote too long",
			method:     http.MethodGet,
			target:     "/v1/member-options?remote=" + tooLongValue,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid query",
		},
		{
			name:       "work_dir too long",
			method:     http.MethodGet,
			target:     "/v1/member-options?work_dir=" + tooLongWorkDir,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid query",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := request(server, tc.method, tc.target, "", nil)
			gotMessage := assertError(t, rec, tc.wantStatus)
			if gotMessage != tc.wantError {
				t.Fatalf("error = %q, want %q; body=%s", gotMessage, tc.wantError, rec.Body.String())
			}
			if tc.wantStatus == http.StatusMethodNotAllowed {
				if allow := rec.Header().Get("Allow"); allow != "GET" {
					t.Fatalf("Allow = %q, want GET", allow)
				}
			}
		})
	}
	if calls := fake.Calls(); len(calls) != 0 {
		t.Fatalf("invalid member-options requests must not reach the daemon, got %+v", calls)
	}
}

func TestMemberOptionsBackendUnavailable(t *testing.T) {
	server := newTestServer(t, newFakeBackend())
	rec := request(server, http.MethodGet, "/v1/member-options", "", nil)
	if gotMessage := assertError(t, rec, http.StatusServiceUnavailable); gotMessage != "upstream unavailable" {
		t.Fatalf("error = %q, want upstream unavailable", gotMessage)
	}
}

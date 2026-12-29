package chatbridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

func TestMemberOptionsLocalAggregationAndRemoteIsolation(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "remote-cache.sqlite")
	saveCachedCatalog(cachePath, "", "claudeCode", cachedAgentCatalog{
		At: 1000,
		Config: []acp.ConfigOption{
			{
				ID:           "model",
				Category:     "model",
				CurrentValue: `"sonnet"`,
				Options:      []acp.ConfigValue{{Value: `"sonnet"`, Name: "Sonnet"}},
			},
			{
				ID:       "thought_level",
				Category: "thought_level",
				Options:  []acp.ConfigValue{{Value: `"medium"`, Name: "Medium"}},
			},
		},
		Modes:       []acp.ModeOption{{ID: "plan", Name: "Plan"}},
		CurrentMode: "plan",
		ModelThoughts: map[string][]acp.ConfigValue{
			`"opus"`: {{Value: `"xhigh"`, Name: "XHigh"}},
		},
	})
	remoteAgentsRaw, _ := json.Marshal(map[string]string{"codex": "/usr/local/bin/codex"})
	writeCacheValue(cachePath, memberAgentsCacheTable, "ssh:dev-server", string(remoteAgentsRaw))

	var localProbeCalls int
	fake := newFakeIPC(t, func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodProjectsList:
			return map[string]any{
				"projects": []map[string]any{
					{"id": "p1", "name": "backend", "path": "/workspace/backend", "remote": ""},
					{"id": "p2", "name": "api", "path": "/srv/api", "remote": "dev-server"},
				},
			}, nil
		case protocol.MethodChannelsList:
			return []map[string]any{
				{"id": "g1", "members": []map[string]any{{"remote": "dev-server"}}},
			}, nil
		case protocol.MethodChannelsRemoteStatus:
			return map[string]any{
				"dev-server": map[string]any{"host": "dev-server", "connected": true},
			}, nil
		case protocol.MethodSettingsGet:
			return map[string]any{
				"settings": map[string]any{"contextEngine": "builtin"},
			}, nil
		case protocol.MethodAgentsList:
			localProbeCalls++
			return map[string]any{
				"installed": map[string]string{"claudeCode": "/usr/bin/claude"},
				"bili":      bilicontext.Status{Ready: false},
			}, nil
		case protocol.MethodAgentList:
			return map[string]any{"sessions": []any{}}, nil
		case protocol.MethodSkillsList:
			localProbeCalls++
			return map[string]any{
				"skills": []map[string]any{
					{"name": "go-test", "description": "Run focused Go tests", "scope": "user"},
				},
			}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
		}
	})
	backend := NewIPCBackend(fake.socket, 2*time.Second)
	backend.CachePath = cachePath
	server, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Token:           testToken,
		UpstreamTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// Local request aggregates workspaces, hosts, engines, builtin bili readiness, cached models/modes, and skills.
	rec := request(server, http.MethodGet, `/v1/member-options?agent_kind=claudeCode&work_dir=/workspace/backend&model=%22opus%22`, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("local member-options status = %d body=%s", rec.Code, rec.Body.String())
	}
	var local MemberOptionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &local); err != nil {
		t.Fatalf("decode local options: %v", err)
	}
	if len(local.Workspaces) != 2 || len(local.Hosts) != 1 || !local.Hosts[0].Connected {
		t.Fatalf("unexpected workspaces/hosts: %+v %+v", local.Workspaces, local.Hosts)
	}
	if !local.Bili.EffectiveReady || local.Bili.ContextEngine != "builtin" || local.Bili.Unknown {
		t.Fatalf("unexpected bili status: %+v", local.Bili)
	}
	if len(local.Models) != 1 || len(local.Thoughts) != 1 || local.Thoughts[0].Value != `"xhigh"` {
		t.Fatalf("expected per-model thoughts for opus: models=%+v thoughts=%+v", local.Models, local.Thoughts)
	}
	if len(local.Modes) != 1 || local.Modes[0].Value != "plan" || len(local.Skills) != 1 || local.Skills[0].Name != "go-test" {
		t.Fatalf("unexpected modes/skills: %+v %+v", local.Modes, local.Skills)
	}

	// Remote request never invokes local agents.list / skills.list / bili.status.
	localProbeCalls = 0
	remRec := request(server, http.MethodGet, `/v1/member-options?remote=dev-server&agent_kind=codex&work_dir=/srv/api&refresh=1`, "", nil)
	if remRec.Code != http.StatusOK {
		t.Fatalf("remote member-options status = %d body=%s", remRec.Code, remRec.Body.String())
	}
	if localProbeCalls != 0 {
		t.Fatalf("remote member-options must not probe local host, got %d local calls", localProbeCalls)
	}
	var remote MemberOptionsResponse
	if err := json.Unmarshal(remRec.Body.Bytes(), &remote); err != nil {
		t.Fatalf("decode remote options: %v", err)
	}
	if !remote.Bili.Unknown || !remote.EnginesCached || remote.RefreshError == "" {
		t.Fatalf("unexpected remote options: bili=%+v engines_cached=%v refresh_err=%q", remote.Bili, remote.EnginesCached, remote.RefreshError)
	}
	codexInstalled := false
	for _, e := range remote.Engines {
		if e.Kind == "codex" && e.Installed {
			codexInstalled = true
		}
	}
	if !codexInstalled {
		t.Fatalf("expected cached codex engine on remote host: %+v", remote.Engines)
	}
}

type streamingOptionsFakeIPC struct {
	hub       *rpc.Hub
	reg       *rpc.Registry
	mu        sync.Mutex
	conns     map[string]func(ipc.Frame) bool
	order     []string
	closedID  string
	startedID string
	socket    string
	srv       *ipc.Server
}

func newStreamingOptionsFakeIPC(t *testing.T) *streamingOptionsFakeIPC {
	t.Helper()
	dir, err := os.MkdirTemp("", "cbopt-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	f := &streamingOptionsFakeIPC{
		hub:    rpc.NewHub(),
		reg:    rpc.NewRegistry(),
		conns:  map[string]func(ipc.Frame) bool{},
		socket: filepath.Join(dir, "daemon.sock"),
	}
	srv, err := ipc.Listen(f.socket, f)
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("ipc.Listen: %v", err)
	}
	f.srv = srv
	t.Cleanup(func() {
		srv.Close()
		_ = os.RemoveAll(dir)
	})
	return f
}

func (f *streamingOptionsFakeIPC) Open(c ipc.Conn) func() {
	f.mu.Lock()
	f.conns[c.ID] = c.Send
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.conns, c.ID)
		f.mu.Unlock()
		f.hub.Unsubscribe(c.ID)
	}
}

func (f *streamingOptionsFakeIPC) broadcast(typ string, payload any) {
	targets, body, err := f.hub.Publish(f.reg, typ, payload)
	if err != nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range targets {
		if send := f.conns[id]; send != nil {
			send(ipc.Frame{Type: ipc.TypeRPC, Payload: body})
		}
	}
}

func (f *streamingOptionsFakeIPC) Handle(from string, frame ipc.Frame) ([]ipc.Frame, error) {
	if frame.Type != ipc.TypeRPC {
		return nil, fmt.Errorf("unexpected frame type %d", frame.Type)
	}
	req, err := protocol.DecodeRequest(frame.Payload)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.order = append(f.order, req.Method)
	f.mu.Unlock()

	var result any
	var rpcErr error
	switch req.Method {
	case "events.subscribe":
		var p protocol.SubscribeParams
		_ = json.Unmarshal(req.Params, &p)
		f.hub.Subscribe(from, p.Kinds)
		result = protocol.SubscribeResult{Kinds: p.Kinds}
	case protocol.MethodProjectsList:
		result = map[string]any{"projects": []any{}}
	case protocol.MethodChannelsList:
		result = []any{}
	case protocol.MethodChannelsRemoteStatus:
		result = map[string]any{}
	case protocol.MethodSettingsGet:
		result = map[string]any{"settings": map[string]any{}}
	case protocol.MethodAgentsList:
		result = map[string]any{"installed": map[string]string{"claudeCode": "/usr/bin/claude"}, "bili": bilicontext.Status{Ready: true}}
	case protocol.MethodAgentsResolve:
		result = map[string]any{"argv": []string{"claude-acp"}}
	case protocol.MethodSkillsList:
		result = map[string]any{"skills": []any{}}
	case protocol.MethodAgentList:
		result = map[string]any{"sessions": []any{}}
	case protocol.MethodAgentStart:
		var p acpservice.StartParams
		_ = json.Unmarshal(req.Params, &p)
		f.mu.Lock()
		f.startedID = p.ID
		f.mu.Unlock()
		result = map[string]any{"id": p.ID}
		go func() {
			time.Sleep(15 * time.Millisecond)
			f.broadcast(protocol.EventAgentStatus, acpservice.StatusEvent{ID: p.ID, Status: acpservice.StatusReady})
			f.broadcast(protocol.EventAgentMeta, acpservice.MetaEvent{
				ID: p.ID,
				Config: []acp.ConfigOption{
					{
						ID:           "model",
						Category:     "model",
						CurrentValue: `"claude-sonnet"`,
						Options:      []acp.ConfigValue{{Value: `"claude-sonnet"`, Name: "Claude Sonnet"}},
					},
					{
						ID:       "thought_level",
						Category: "thought_level",
						Options:  []acp.ConfigValue{{Value: `"high"`, Name: "High"}},
					},
				},
				Modes:       []acp.ModeOption{{ID: "acceptEdits", Name: "Accept edits"}},
				CurrentMode: "acceptEdits",
			})
		}()
	case protocol.MethodAgentClose:
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(req.Params, &p)
		f.mu.Lock()
		f.closedID = p.ID
		f.mu.Unlock()
		result = map[string]any{"id": p.ID}
	default:
		rpcErr = protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", req.Method)
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, rpcErr)}}, nil
}

func TestMemberOptionsRefreshSubscribesBeforeStartAndCloses(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "remote-cache.sqlite")
	fake := newStreamingOptionsFakeIPC(t)
	backend := NewIPCBackend(fake.socket, 3*time.Second)
	backend.CachePath = cachePath
	server, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Token:           testToken,
		UpstreamTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	rec := request(server, http.MethodGet, `/v1/member-options?agent_kind=claudeCode&work_dir=/workspace/app&refresh=1`, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp MemberOptionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Refreshed || resp.RefreshError != "" {
		t.Fatalf("expected refreshed without error: %+v", resp)
	}
	if len(resp.Models) != 1 || resp.Models[0].Value != `"claude-sonnet"` || len(resp.Modes) != 1 || resp.Modes[0].Value != "acceptEdits" {
		t.Fatalf("unexpected refreshed choices: models=%+v modes=%+v", resp.Models, resp.Modes)
	}

	fake.mu.Lock()
	subIdx, startIdx := -1, -1
	for i, m := range fake.order {
		if m == "events.subscribe" && subIdx == -1 {
			subIdx = i
		}
		if m == protocol.MethodAgentStart && startIdx == -1 {
			startIdx = i
		}
	}
	startedID, closedID := fake.startedID, fake.closedID
	fake.mu.Unlock()
	if subIdx < 0 || startIdx < 0 || subIdx >= startIdx {
		t.Fatalf("events.subscribe must happen before agent.start: order=%v", fake.order)
	}
	if !strings.HasPrefix(startedID, "chan:mobile-opt-") || closedID != startedID {
		t.Fatalf("expected temp session closed: started=%q closed=%q", startedID, closedID)
	}

	cached, ok := loadCachedCatalog(cachePath, "", "claudeCode", "/workspace/app")
	if !ok || len(cached.Config) == 0 || len(cached.Modes) == 0 {
		t.Fatalf("expected refreshed catalog persisted to cache: ok=%v cat=%+v", ok, cached)
	}
}

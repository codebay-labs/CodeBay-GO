// Package channelmcp serves topic-scoped MCP over stdio. Only the window owns
// the journal. A daemon advertises pending IDs, never file bytes, on its bus.
package channelmcp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	Method      = "agent.channelMCP"
	Event       = "agent.channelMCP"
	MaxFile     = 16 << 20
	maxEnvelope = 32 << 20
	chunk       = 512 << 10
)

type Call struct {
	Name string
	Args Args
	Data []byte
}
type Args struct {
	ID             int64     `json:"id,omitempty"`
	After          int64     `json:"after,omitempty"`
	Offset         int       `json:"offset,omitempty"`
	KnowledgeID    string    `json:"knowledge_id,omitempty"`
	IncludeHistory bool      `json:"include_history,omitempty"`
	Version        int       `json:"version,omitempty"`
	Limit          int       `json:"limit,omitempty"`
	Wait           int       `json:"wait,omitempty"`
	Target         string    `json:"target,omitempty"`
	Text           string    `json:"text,omitempty"`
	Path           string    `json:"path,omitempty"`
	Name           string    `json:"name,omitempty"`
	Status         string    `json:"status,omitempty"`
	Mode           string    `json:"mode,omitempty"`
	Scope          string    `json:"scope,omitempty"`
	Kind           string    `json:"kind,omitempty"`
	Action         string    `json:"action,omitempty"`
	JobID          string    `json:"job_id,omitempty"`
	Schedule       string    `json:"schedule,omitempty"`
	Timezone       string    `json:"timezone,omitempty"`
	Overlap        string    `json:"overlap,omitempty"`
	Enabled        *bool     `json:"enabled,omitempty"`
	Immediate      bool      `json:"immediate,omitempty"`
	PatchesOnly    bool      `json:"patches_only,omitempty"`
	MemberID       string    `json:"member_id,omitempty"`
	ProfileID      string    `json:"profile_id,omitempty"`
	Handle         string    `json:"handle,omitempty"`
	DisplayName    string    `json:"display_name,omitempty"`
	AgentKind      string    `json:"agent_kind,omitempty"`
	Model          *string   `json:"model,omitempty"`
	ThoughtLevel   *string   `json:"thought_level,omitempty"`
	MemberKind     string    `json:"member_kind,omitempty"`
	RoleKind       *string   `json:"role_kind,omitempty"`
	Remote         *string   `json:"remote,omitempty"`
	WorkDir        string    `json:"work_dir,omitempty"`
	Role           *string   `json:"role,omitempty"`
	Persona        *string   `json:"persona,omitempty"`
	SkillMode      string    `json:"skill_mode,omitempty"`
	Skills         *[]string `json:"skills,omitempty"`
	CompactPercent *int      `json:"compact_percent,omitempty"`
	TopicID        string    `json:"topic_id,omitempty"`
	Title          string    `json:"title,omitempty"`
	Description    *string   `json:"description,omitempty"`
	DoneMeans      *string   `json:"done_means,omitempty"`
	Targets        *[]string `json:"targets,omitempty"`
}
type Result struct {
	Text   string
	Error  string
	Data   []byte
	Digest string
	Cursor int64
	Mime   string
}
type Ticket struct {
	Attempt string `json:",omitempty"`
	ID, Key string
	Turn    int64
}
type Frame struct {
	Ticket
	Offset      int
	Push, Final bool
	Bytes       []byte
}

type pending struct {
	t              Ticket
	request, reply []byte
	ready          chan struct{}
}
type Broker struct {
	// Executable optionally points to the real CodeBay command when the
	// embedding process is not itself that executable (integration tests).
	Executable string
	mu         sync.Mutex
	calls      map[string]*pending
	directMu   sync.RWMutex
	direct     func(Ticket, Call) Result
}

// SetDirectHandler installs an in-process handler for channel MCP calls so a
// daemon-hosted Hub can serve local members even when zero GUI windows are open.
func (b *Broker) SetDirectHandler(fn func(Ticket, Call) Result) {
	b.directMu.Lock()
	b.direct = fn
	b.directMu.Unlock()
}

// Exchange runs on the existing authenticated daemon RPC connection. Offset
// checks allow an interrupted transfer to restart without repeating the tool.
func (b *Broker) Exchange(_ context.Context, raw json.RawMessage) (any, error) {
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.calls[f.Key]
	if p == nil || p.t != f.Ticket {
		return nil, errors.New("expired channel request")
	}
	if !f.Push {
		if f.Offset < 0 || f.Offset >= len(p.request) {
			return nil, errors.New("invalid offset")
		}
		end := min(len(p.request), f.Offset+chunk)
		return Frame{Bytes: p.request[f.Offset:end], Final: end == len(p.request)}, nil
	}
	select {
	case <-p.ready:
		return true, nil
	default:
	}
	if f.Offset == 0 {
		p.reply = nil
	}
	if f.Offset != len(p.reply) || len(f.Bytes) > chunk || len(p.reply)+len(f.Bytes) > maxEnvelope {
		return nil, errors.New("invalid chunk")
	}
	p.reply = append(p.reply, f.Bytes...)
	if f.Final {
		close(p.ready)
	}
	return true, nil
}

func (b *Broker) call(ctx context.Context, ticket Ticket, remoteChannel bool, req Call, emit func(string, any)) Result {
	b.directMu.RLock()
	direct := b.direct
	b.directMu.RUnlock()
	if !remoteChannel && direct != nil {
		return direct(ticket, req)
	}
	raw, err := json.Marshal(req)
	if err != nil || len(raw) > maxEnvelope {
		return Result{Error: "request too large"}
	}
	ticket.Key = rand.Text()
	p := &pending{t: ticket, request: raw, ready: make(chan struct{})}
	b.mu.Lock()
	if b.calls == nil {
		b.calls = make(map[string]*pending)
	}
	b.calls[p.t.Key] = p
	b.mu.Unlock()
	defer func() { b.mu.Lock(); delete(b.calls, p.t.Key); b.mu.Unlock() }()
	retry := time.NewTicker(2 * time.Second)
	defer retry.Stop()
	for {
		emit(Event, p.t)
		select {
		case <-ctx.Done():
			return Result{Error: "channel disconnected or timed out"}
		case <-p.ready:
			var r Result
			if err := json.Unmarshal(p.reply, &r); err != nil {
				return Result{Error: err.Error()}
			}
			return r
		case <-retry.C:
		}
	}
}

// Open creates one private local socket per ACP session on the executing
// machine. The helper receives no database path or selectable member ID.
func (b *Broker) Open(ctx context.Context, id, cwd string, remoteChannel bool, turn func() (int64, string), emit func(string, any)) ([]map[string]any, error) {
	exe := b.Executable
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return nil, err
		}
	}
	dir, err := os.MkdirTemp("", "cbm-")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		os.Remove(dir)
		return nil, err
	}
	go func() { <-ctx.Done(); l.Close(); os.RemoveAll(dir) }()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(100 * time.Second))
				// Bind once before reading the body, including file preflight and replay.
				current, attempt := turn()
				ticket := Ticket{ID: id, Turn: current, Attempt: attempt}
				var req Call
				if json.NewDecoder(io.LimitReader(conn, maxEnvelope)).Decode(&req) != nil {
					return
				}
				c, cancel := context.WithTimeout(ctx, 90*time.Second)
				defer cancel()
				res := withFiles(cwd, req, func(in Call) Result { return b.call(c, ticket, remoteChannel, in, emit) })
				json.NewEncoder(conn).Encode(res)
			}()
		}
	}()
	return []map[string]any{{"name": "codebay-channel", "command": exe, "args": []string{"--channel-mcp", path}, "env": []any{}}}, nil
}

type RPC func(string, any, any) error
type Handler func(Ticket, Call) Result
type job struct {
	running bool
	reply   []byte
}
type Router struct {
	mu       sync.Mutex
	jobs     map[string]*job
	handlers map[string]Handler
}

func (r *Router) Bind(id string, h Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.handlers == nil {
		r.handlers = map[string]Handler{}
	}
	if h == nil {
		delete(r.handlers, id)
	} else {
		r.handlers[id] = h
	}
}

// Dispatch is called from the event reader, never blocking that reader.
// Cache side effects until the daemon acknowledges the last reply chunk.
func (r *Router) Dispatch(raw json.RawMessage, rpc RPC) {
	var t Ticket
	if json.Unmarshal(raw, &t) != nil || t.Key == "" {
		return
	}
	r.mu.Lock()
	h := r.handlers[t.ID]
	if h == nil {
		r.mu.Unlock()
		return
	}
	if r.jobs == nil {
		r.jobs = map[string]*job{}
	}
	j := r.jobs[t.Key]
	if j == nil {
		j = &job{}
		r.jobs[t.Key] = j
		time.AfterFunc(110*time.Second, func() { r.mu.Lock(); delete(r.jobs, t.Key); r.mu.Unlock() })
	}
	if j.running {
		r.mu.Unlock()
		return
	}
	j.running = true
	r.mu.Unlock()
	go func() {
		defer func() { r.mu.Lock(); j.running = false; r.mu.Unlock() }()
		if j.reply == nil {
			var buf []byte
			for {
				var f Frame
				if rpc(Method, Frame{Ticket: t, Offset: len(buf)}, &f) != nil || len(f.Bytes) == 0 || len(buf)+len(f.Bytes) > maxEnvelope {
					return
				}
				buf = append(buf, f.Bytes...)
				if f.Final {
					break
				}
			}
			var req Call
			if json.Unmarshal(buf, &req) != nil {
				return
			}
			res := h(t, req)
			j.reply, _ = json.Marshal(res)
			if len(j.reply) > maxEnvelope {
				j.reply, _ = json.Marshal(Result{Error: "result too large; request a smaller page"})
			}
		}
		for i := 0; i < len(j.reply); i += chunk {
			end := min(i+chunk, len(j.reply))
			if rpc(Method, Frame{Ticket: t, Push: true, Offset: i, Bytes: j.reply[i:end], Final: end == len(j.reply)}, nil) != nil {
				return
			}
		}
		r.mu.Lock()
		delete(r.jobs, t.Key)
		j.reply = nil
		r.mu.Unlock()
	}()
}

func localCall(socket string, req Call) Result {
	conn, err := net.DialTimeout("unix", socket, 3*time.Second)
	if err != nil {
		return Result{Error: err.Error()}
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(105 * time.Second))
	if err = json.NewEncoder(conn).Encode(req); err != nil {
		return Result{Error: err.Error()}
	}
	var r Result
	if err = json.NewDecoder(io.LimitReader(conn, maxEnvelope)).Decode(&r); err != nil {
		return Result{Error: fmt.Sprintf("channel response: %v", err)}
	}
	return r
}

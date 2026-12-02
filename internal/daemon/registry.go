package daemon

import (
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/vt"

	"github.com/codebay-labs/codebay-go/internal/attention"
	"github.com/codebay-labs/codebay-go/internal/ipc"
)

// clientQueue bounds one attachment's backlog; bytes beyond it are dropped and
// the client resyncs from a snapshot.
const clientQueue = 256

// Registry is the daemon's session table.
type Registry struct {
	mu        sync.RWMutex
	sessions  map[string]*Session
	exits     map[string]exitRec
	host      Guardian
	epoch     uint32
	clientSeq atomic.Uint64
	// OnAttention and OnExit are set before any session starts; each is called
	// outside the session lock so a slow observer cannot stall the tick.
	OnAttention func(Info, attention.Signal)
	OnExit      func(Info, int32, int)
}

func NewRegistry(g Guardian) *Registry {
	epoch := rand.Uint32()
	if epoch == 0 {
		epoch = 1
	}
	return &Registry{sessions: map[string]*Session{}, host: g, epoch: epoch}
}

// Epoch changes when the daemon restarts, so a client can tell a resume from a
// stale handle.
func (r *Registry) Epoch() uint32 { return r.epoch }

func (r *Registry) Session(id string) *Session {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.sessions[id]
}

// All lists the sessions, for the ticker.
func (r *Registry) All() []*Session {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Session, 0, len(r.sessions))
	for _, s := range r.sessions {
		out = append(out, s)
	}
	return out
}

// Infos describes every session for a LIST reply.
func (r *Registry) Infos() []Info {
	all := r.All()
	out := make([]Info, 0, len(all))
	for _, s := range all {
		out = append(out, s.Info())
	}
	return out
}

// Spawn starts a PTY through the host and registers it. The offset starts at
// what the host already banked: output can arrive before Spawn returns.
func (r *Registry) Spawn(spec Spec) (string, error) {
	id, pid, err := r.host.Spawn(SpawnRequest{
		Argv: spec.Argv, Env: spec.Env, Cwd: spec.Cwd, Rows: spec.Rows, Cols: spec.Cols,
	})
	if err != nil {
		return "", err
	}
	now := time.Now()
	s := &Session{
		ID: id, Spec: spec, Pid: pid, Epoch: r.epoch, threshold: quietThreshold(spec),
		Cols: int(spec.Cols), Rows: int(spec.Rows),
		Started: now, ActivitySince: now,
		clients: map[string]*clientView{}, host: r.host,
		onAttention: func(info Info, sig attention.Signal) {
			if r.OnAttention != nil {
				r.OnAttention(info, sig)
			}
		},
	}
	r.mu.Lock()
	r.sessions[id] = s
	r.mu.Unlock()
	// Output can land before this registration, and FeedAt drops what it cannot
	// find; replay the gap so the title scanner still sees those first bytes.
	s.mu.Lock()
	offset := s.Offset
	s.mu.Unlock()
	if tail := r.host.Range(id, offset, rangeProbe); len(tail) > 0 {
		s.feedAt(offset, tail)
	}
	return id, nil
}

// quietThreshold clamps a session's requested quiet window to the range the
// client exposes; a zero or out-of-range value uses the default.
func quietThreshold(spec Spec) time.Duration {
	if spec.QuietSeconds <= 0 {
		return DefaultQuiet
	}
	window := time.Duration(spec.QuietSeconds) * time.Second
	if window < MinQuiet {
		return MinQuiet
	}
	if window > MaxQuiet {
		return MaxQuiet
	}
	return window
}

// ConfigureThreshold changes one session's quiet window.
func (r *Registry) ConfigureThreshold(id string, window time.Duration) bool {
	s := r.Session(id)
	if s == nil {
		return false
	}
	s.SetThreshold(window)
	return true
}

// AckAttention clears one session's outstanding notice.
func (r *Registry) AckAttention(id string) bool {
	s := r.Session(id)
	if s == nil {
		return false
	}
	s.ClearAttention()
	return true
}

// Attach attaches a writer and returns its screen and live frames. It is the
// test-facing form; production callers need the client id to detach.
func (r *Registry) Attach(id string, cols, rows int) (Snapshot, <-chan ipc.Frame, error) {
	snap, ch, _, err := r.AttachClient(AttachRequest{ID: id, Cols: cols, Rows: rows})
	return snap, ch, err
}

// AttachClient attaches one client. A writer's order is grid, then offset, then
// registration: any other order leaves a window where bytes are lost.
func (r *Registry) AttachClient(req AttachRequest) (Snapshot, <-chan ipc.Frame, string, error) {
	if err := req.Validate(); err != nil {
		return Snapshot{}, nil, "", err
	}
	s := r.Session(req.ID)
	if s == nil {
		return Snapshot{}, nil, "", fmt.Errorf("no session %q", req.ID)
	}
	writer := req.Writer()
	s.mu.Lock()
	defer s.mu.Unlock()
	var snap Snapshot
	if writer {
		s.ensureGridLocked(req.Cols, req.Rows)
		s.Cols, s.Rows = req.Cols, req.Rows
		snap = s.snapshotLocked()
	} else {
		// A reader only needs the stream's position, so its offsets line up with
		// whatever a writer attaches next.
		snap = Snapshot{Epoch: s.Epoch, Offset: s.Offset, Cols: s.Cols, Rows: s.Rows}
	}
	client := fmt.Sprintf("c%d", r.clientSeq.Add(1))
	ch := make(chan ipc.Frame, clientQueue)
	s.clients[client] = &clientView{
		ch: ch, flow: NewFlow(FlowHighWater, FlowLowWater), writer: writer,
	}
	return snap, ch, client, nil
}

// gridScrollbackLines is how much history the checkpoint grid keeps. The client
// owns the real scrollback; this only has to cover a reattach.
const gridScrollbackLines = 200

// ensureGridLocked gives the session a grid at the writer's size, rebuilt from
// the checkpoint plus the bytes banked since it.
func (s *Session) ensureGridLocked(cols, rows int) {
	if s.Grid == nil {
		s.Grid = vt.NewSafeEmulator(cols, rows)
		// The grid exists only to checkpoint the screen for the next client, so the
		// scrollback is capped rather than disabled: a zero means "use the default"
		// in this dependency, and 10000 lines costs about 3 KB each.
		s.Grid.SetScrollbackSize(gridScrollbackLines)
		s.pump = startResponsePump(s.host, s.ID, s.Grid)
		if s.Checkpoint.VT != "" {
			_, _ = s.Grid.Write([]byte(s.Checkpoint.VT))
		}
		if tail := s.host.Range(s.ID, s.Checkpoint.Offset, s.Offset); tail != nil {
			_, _ = s.Grid.Write(s.strip.Strip(tail))
		}
		return
	}
	if s.Cols != cols || s.Rows != rows {
		s.Grid.Resize(cols, rows)
	}
}

// Detach drops one client. The last writer's departure checkpoints the screen
// and frees the grid; readers keep their subscription without one.
func (r *Registry) Detach(id, client string) {
	s := r.Session(id)
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clients[client]
	if !ok {
		return
	}
	delete(s.clients, client)
	close(c.ch)
	if c.writer && s.Grid != nil && !s.hasWriterLocked() {
		s.Checkpoint = s.snapshotLocked()
		s.stopGridLocked()
	}
}

func (s *Session) hasWriterLocked() bool {
	for _, c := range s.clients {
		if c.writer {
			return true
		}
	}
	return false
}

// Kill stops the child through the host, tells whoever is attached, and forgets
// the session.
func (r *Registry) Kill(id string) {
	s := r.Session(id)
	if s == nil {
		return
	}
	s.Kill()
	s.mu.Lock()
	s.deliverLocked(exitFrame(id, -1, 0, "killed"), 0, false)
	s.dropClientsLocked()
	if s.Grid != nil {
		s.stopGridLocked()
	}
	s.mu.Unlock()
	r.mu.Lock()
	delete(r.sessions, id)
	r.mu.Unlock()
}

// exitRec keeps a reaped session's fate for polling clients, which ask after
// the registry has already forgotten the session.
type exitRec struct {
	code   int32
	signal int
}

// Poll serves one output range for a polling client: a negative from builds
// the writer grid and returns the screen, then the banked bytes up to now.
func (r *Registry) Poll(id string, from int64, cols, rows int) (PollResult, error) {
	s := r.Session(id)
	if s == nil {
		r.mu.Lock()
		rec, ok := r.exits[id]
		r.mu.Unlock()
		if !ok {
			return PollResult{}, fmt.Errorf("no session %q", id)
		}
		return PollResult{From: from, Offset: from, Exited: true, Code: rec.code, Signal: rec.signal}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := PollResult{Epoch: s.Epoch, Cols: s.Cols, Rows: s.Rows, Title: s.Title}
	if from < 0 {
		s.ensureGridLocked(cols, rows)
		s.Cols, s.Rows = cols, rows
		snap := s.snapshotLocked()
		res.VT = snap.VT
		res.Cols, res.Rows = snap.Cols, snap.Rows
		from = snap.Offset
	}
	res.From = from
	res.Offset = s.Offset
	res.Data = s.host.Range(id, from, s.Offset)
	return res, nil
}

// PollResult is one poll answer: the screen on the first call, banked output
// after it, and the exit fate once the child is gone.
type PollResult struct {
	Epoch  uint32 `json:"epoch"`
	From   int64  `json:"from"`
	Offset int64  `json:"offset"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	VT     string `json:"vt,omitempty"`
	Data   []byte `json:"data,omitempty"`
	Exited bool   `json:"exited"`
	Code   int32  `json:"code"`
	Signal int    `json:"signal"`
	Title  string `json:"title,omitempty"`
}

// Exit reports that the child is gone: the host reaps it before anyone asks.
func (r *Registry) Exit(id string, code int32, signal int) {
	s := r.Session(id)
	if s == nil {
		return
	}
	r.mu.Lock()
	if r.exits == nil {
		r.exits = map[string]exitRec{}
	}
	// ponytail: cache trimmed wholesale at 256; a per-session LRU is the
	// upgrade if long-lived daemons ever hold enough exits to matter.
	if len(r.exits) > 256 {
		r.exits = map[string]exitRec{}
	}
	r.exits[id] = exitRec{code: code, signal: signal}
	r.mu.Unlock()
	exitInfo := s.Info()
	if r.OnExit != nil {
		r.OnExit(exitInfo, code, signal)
	}
	s.mu.Lock()
	s.deliverLocked(exitFrame(id, code, signal, "exited"), 0, false)
	s.dropClientsLocked()
	s.Grid = nil
	s.mu.Unlock()
	r.mu.Lock()
	delete(r.sessions, id)
	r.mu.Unlock()
}

func (s *Session) dropClientsLocked() {
	for cid, c := range s.clients {
		close(c.ch)
		delete(s.clients, cid)
	}
}

// Feed takes bytes whose banked offset is the session's current one.
func (r *Registry) Feed(id string, p []byte) { r.FeedAt(id, -1, p) }

// FeedAt takes bytes at their absolute offset, as the byte source numbered them.
func (r *Registry) FeedAt(id string, start int64, p []byte) {
	s := r.Session(id)
	if s == nil || len(p) == 0 {
		return
	}
	s.feedAt(start, p)
}

// Ack records bytes a client has parsed. A paused client gets a fresh snapshot
// once it has caught up: the frames it missed are gone, not deferred.
func (r *Registry) Ack(id, client string, n int64) {
	s := r.Session(id)
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clients[client]
	if !ok {
		return
	}
	c.unacked -= n
	if c.unacked < 0 {
		c.unacked = 0
	}
	if !c.paused || !c.flow.ShouldResume(c.unacked) || s.Grid == nil {
		return
	}
	c.paused = false
	c.unacked = 0
	select {
	case c.ch <- s.snapshotLocked().Frame():
	default:
	}
}

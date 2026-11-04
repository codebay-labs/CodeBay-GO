package daemon

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/vt"

	"github.com/codebay-labs/codebay-go/internal/attention"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/osc"
)

// Spec is what the daemon needs to spawn a session and to describe it to
// clients.
type Spec struct {
	Argv          []string `json:"argv"`
	Env           []string `json:"env"`
	Cwd           string   `json:"cwd"`
	Rows          uint16   `json:"rows"`
	Cols          uint16   `json:"cols"`
	Agent         string   `json:"agent"`
	ProjectPath   string   `json:"project_path"`
	WorkspacePath string   `json:"workspace_path"`
	TabID         string   `json:"tab_id"`
	// QuietSeconds is how long a turn must be silent before it is called finished;
	// zero uses the daemon default, and the range is the one the client exposes.
	QuietSeconds int `json:"quiet_seconds,omitempty"`
}

// AttachRequest is one client asking to see a session.
type AttachRequest struct {
	ID   string `json:"id"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
	// Role is "writer" (the default) or "reader". Only a writer owns the size
	// and makes the daemon build a grid; a reader subscribes to events only.
	Role string `json:"role"`
}

const (
	RoleWriter = "writer"
	RoleReader = "reader"
)

// Writer reports whether the attachment owns the screen and its size.
func (a AttachRequest) Writer() bool { return a.Role != RoleReader }

// Validate reports whether the daemon can serve the request as asked.
func (a AttachRequest) Validate() error {
	switch a.Role {
	case "", RoleWriter:
		if a.Cols <= 0 || a.Rows <= 0 {
			return errors.New("attach: a writer needs positive cols and rows")
		}
		return nil
	case RoleReader:
		return nil
	}
	return fmt.Errorf("attach: unknown role %q", a.Role)
}

// SpawnRequest is the part of Spec the host needs to start a PTY.
type SpawnRequest struct {
	Argv []string `json:"argv"`
	Env  []string `json:"env"`
	Cwd  string   `json:"cwd"`
	Rows uint16   `json:"rows"`
	Cols uint16   `json:"cols"`
}

// Guardian is what the daemon needs from the PTY host: start a PTY, read back
// what it banked, and stop it.
type Guardian interface {
	Spawn(req SpawnRequest) (id string, pid int, err error)
	// Range returns banked output in [from, to), clamped to what is retained.
	// nil means those bytes are gone: the caller rebuilds from a checkpoint.
	Range(session string, from, to int64) []byte
	Kill(session string) error
	// Input sends bytes to the child: the grid's own answers — a cursor position
	// report, a mode report — have to reach the program that asked.
	Input(session string, p []byte) error
}

// Snapshot is a screen at one offset; replaying VT reaches that state.
type Snapshot struct {
	Epoch  uint32 `json:"epoch"`
	Offset int64  `json:"offset"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	Alt    bool   `json:"alt_screen"`
	VT     string `json:"vt"`
}

// Frame wraps the snapshot as the SNAPSHOT frame clients decode.
func (s Snapshot) Frame() ipc.Frame {
	body, _ := json.Marshal(s)
	return ipc.Frame{Type: ipc.TypeSnapshot, Payload: body}
}

const outputHeader = 12

// OutputFrame carries the offset its bytes start at, so a client can tell a
// continuation from a gap without guessing.
func OutputFrame(epoch uint32, offset int64, p []byte) ipc.Frame {
	b := make([]byte, outputHeader+len(p))
	binary.BigEndian.PutUint32(b[0:4], epoch)
	binary.BigEndian.PutUint64(b[4:12], uint64(offset))
	copy(b[outputHeader:], p)
	return ipc.Frame{Type: ipc.TypeOutput, Payload: b}
}

// DecodeOutput reads what OutputFrame wrote.
func DecodeOutput(p []byte) (epoch uint32, offset int64, body []byte, ok bool) {
	if len(p) < outputHeader {
		return 0, 0, nil, false
	}
	return binary.BigEndian.Uint32(p[0:4]), int64(binary.BigEndian.Uint64(p[4:12])), p[outputHeader:], true
}

type titlePayload struct {
	ID       string             `json:"id"`
	Title    string             `json:"title"`
	Activity attention.Activity `json:"activity"`
}

// TitleFrame tells clients what the tab is called and what the agent is doing.
func TitleFrame(id, title string, activity attention.Activity) ipc.Frame {
	body, _ := json.Marshal(titlePayload{ID: id, Title: title, Activity: activity})
	return ipc.Frame{Type: ipc.TypeTitle, Payload: body}
}

type attentionPayload struct {
	ID      string           `json:"id"`
	Reason  attention.Reason `json:"reason"`
	Name    string           `json:"name"`
	Detail  string           `json:"detail"`
	Retired bool             `json:"retired"`
}

func attentionFrame(id, name, detail string, sig attention.Signal) ipc.Frame {
	body, _ := json.Marshal(attentionPayload{
		ID: id, Reason: sig.Reason, Name: name, Detail: detail,
		Retired: sig.Kind == attention.SignalRetired,
	})
	return ipc.Frame{Type: ipc.TypeAttention, Payload: body}
}

func exitFrame(id string, code int32, signal int, reason string) ipc.Frame {
	body, _ := json.Marshal(map[string]any{
		"id": id, "code": code, "signal": signal, "reason": reason,
	})
	return ipc.Frame{Type: ipc.TypeExit, Payload: body}
}

// clientView is one attached client's queue, its role, and how far behind it is.
type clientView struct {
	ch      chan ipc.Frame
	flow    *Flow
	writer  bool
	unacked int64
	paused  bool
}

// Session is one PTY as the daemon sees it: a byte offset, an optional grid,
// and the state the attention ticker reads.
type Session struct {
	ID       string
	Spec     Spec
	Pid      int
	Epoch    uint32
	Offset   int64
	Grid     *vt.SafeEmulator // nil while nobody is attached
	pump     *responsePump    // drains the grid's answers; nil with the grid
	Cols     int
	Rows     int
	Detector attention.Detector
	// threshold is this session's quiet window; a client may change it, and the
	// ticker reads it per session rather than from one global setting.
	threshold time.Duration
	Title     string
	Activity  attention.Activity
	// ActivitySince is when Activity last changed; zero until the first title.
	ActivitySince time.Time
	LastOutput    time.Time
	Started       time.Time
	Checkpoint    Snapshot

	mu              sync.Mutex
	scanner         osc.Scanner
	strip           titleStrip
	clients         map[string]*clientView
	host            Guardian
	needsAttention  bool
	attentionReason attention.Reason
	// onAttention reports a raise to the daemon owner: the control plane turns it
	// into an event for clients that never attach to the PTY.
	onAttention func(Info, attention.Signal)
}

// titleStrip removes OSC strings on their way to the grid: x/vt ends one at a raw
// 0x9C inside a UTF-8 glyph (✳, ✦, ✋) and draws the rest of the title as text.
type titleStrip struct {
	inOSC bool
	esc   bool
}

// Strip returns the bytes of p that belong on the screen, holding back a
// partially received escape sequence until the next call.
func (t *titleStrip) Strip(p []byte) []byte {
	if !t.inOSC && !t.esc && bytes.IndexByte(p, 0x1b) < 0 {
		return p
	}
	out := make([]byte, 0, len(p))
	for _, b := range p {
		if t.inOSC {
			if t.esc {
				t.esc = false
				if b == '\\' {
					t.inOSC = false
				}
				continue
			}
			switch b {
			case 0x07:
				t.inOSC = false
			case 0x1b:
				t.esc = true
			}
			continue
		}
		if t.esc {
			t.esc = false
			if b == ']' {
				t.inOSC = true
				continue
			}
			out = append(out, 0x1b, b)
			continue
		}
		if b == 0x1b {
			t.esc = true
			continue
		}
		out = append(out, b)
	}
	return out
}

// Threshold is the quiet window this session uses. It takes no lock: every
// caller already holds s.mu (Info, Tick through Quiet), and a second Lock here
// deadlocks the daemon on its first LIST.
func (s *Session) Threshold() time.Duration {
	if s.threshold <= 0 {
		return DefaultQuiet
	}
	return s.threshold
}

// SetThreshold replaces the quiet window for this session only.
func (s *Session) SetThreshold(window time.Duration) {
	if window <= 0 {
		window = DefaultQuiet
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threshold = window
}

// ClearAttention takes back the outstanding notice, for a client that has shown
// the session to the user. It leaves HasWorked alone: acknowledging a turn must
// not require another working phase before the next notice can fire.
func (s *Session) ClearAttention() {
	s.mu.Lock()
	pending := s.needsAttention
	s.needsAttention = false
	s.Detector.IsPending = false
	s.mu.Unlock()
	if pending {
		s.deliverRetired()
	}
}

func (s *Session) deliverRetired() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deliverLocked(attentionFrame(s.ID, s.nameLocked(), s.detailLocked(),
		attention.Signal{Kind: attention.SignalRetired}), 0, false)
}

// Kill stops the child's process group through the host.
func (s *Session) Kill() { _ = s.host.Kill(s.ID) }

// CurrentTitle is the title and activity a late client has to be told: the
// frame that carried them was broadcast before it attached.
func (s *Session) CurrentTitle() (string, attention.Activity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Title, s.Activity
}

// activityNow is the title-derived activity the ticker observes.
func (s *Session) activityNow() attention.Activity {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Activity
}

// Quiet is how long the session has printed nothing.
func (s *Session) Quiet(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.LastOutput.IsZero() {
		return now.Sub(s.Started)
	}
	return now.Sub(s.LastOutput)
}

// Raise tells attached clients the session wants the user, or has moved on.
func (s *Session) Raise(sig attention.Signal) {
	s.mu.Lock()
	s.needsAttention = sig.Kind == attention.SignalNeedsAttention
	if s.needsAttention {
		s.attentionReason = sig.Reason
	}
	s.deliverLocked(attentionFrame(s.ID, s.nameLocked(), s.detailLocked(), sig), 0, false)
	hook := s.onAttention
	info := s.infoLocked()
	s.mu.Unlock()
	if hook != nil {
		hook(info, sig)
	}
}

// AttentionFrame is the notice a client that attached after the broadcast has
// to be told; nil when the session wants nothing.
func (s *Session) AttentionFrame() (ipc.Frame, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.needsAttention {
		return ipc.Frame{}, false
	}
	sig := attention.Signal{Kind: attention.SignalNeedsAttention, Reason: s.attentionReason}
	return attentionFrame(s.ID, s.nameLocked(), s.detailLocked(), sig), true
}

func (s *Session) nameLocked() string {
	if s.Title != "" {
		return s.Title
	}
	if s.Spec.Agent != "" {
		return s.Spec.Agent
	}
	return filepath.Base(s.Spec.WorkspacePath)
}

func (s *Session) detailLocked() string {
	var parts []string
	if s.Spec.ProjectPath != "" {
		parts = append(parts, filepath.Base(s.Spec.ProjectPath))
	}
	if s.Spec.WorkspacePath != "" {
		parts = append(parts, filepath.Base(s.Spec.WorkspacePath))
	}
	return strings.Join(parts, " · ")
}

// deliverLocked queues a frame and drops it for a client that is behind: a slow
// client must never stall the pump. Screen bytes only go to writers.
func (s *Session) deliverLocked(f ipc.Frame, n int64, screen bool) {
	for _, c := range s.clients {
		if screen && !c.writer {
			continue
		}
		if c.flow.ShouldPause(c.unacked) {
			c.paused = true
			continue
		}
		select {
		case c.ch <- f:
			c.unacked += n
		default:
		}
	}
}

// feedAt takes bytes at their absolute offset, negative meaning "the current
// one". The offset is set from the source so a replayed batch cannot inflate it.
func (s *Session) feedAt(start int64, p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if start < 0 {
		start = s.Offset
	}
	if end := start + int64(len(p)); end > s.Offset {
		s.Offset = end
	}
	s.LastOutput = time.Now()

	titleChanged := false
	s.scanner.Feed(p, func(title string) {
		s.adoptTitleLocked(title)
		titleChanged = true
	})
	if s.Grid != nil {
		_, _ = s.Grid.Write(s.strip.Strip(p))
	}
	// Only a writer holds a screen, so only a writer gets the bytes: a tray
	// subscription must not make the pump allocate a frame per chunk.
	if s.hasWriterLocked() {
		s.deliverLocked(OutputFrame(s.Epoch, start, p), int64(len(p)), true)
	}
	// The tab's name and dot follow the title without waiting for a tick.
	if titleChanged {
		s.deliverLocked(TitleFrame(s.ID, s.Title, s.Activity), 0, false)
	}
}

// wakeQuery is a cursor-position request: any terminal answers it with exactly one
// short reply, which is what unblocks a reader parked in Read.
const wakeQuery = "\x1b[6n"

// responsePump drains the emulator's answer stream.
//
// The emulator replies to queries on an unbuffered pipe: with nobody reading, the
// write that produces an answer blocks forever — and it runs inside this session's
// lock, so one `ESC[6n` would wedge LIST for the whole daemon.
type responsePump struct {
	grid *vt.SafeEmulator
	stop atomic.Bool
	done chan struct{}
}

func startResponsePump(host Guardian, id string, grid *vt.SafeEmulator) *responsePump {
	p := &responsePump{grid: grid, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		buf := make([]byte, 4096)
		for {
			n, err := grid.Read(buf)
			if n > 0 {
				_ = host.Input(id, append([]byte(nil), buf[:n]...))
			}
			if p.stop.Load() || err != nil {
				return
			}
		}
	}()
	return p
}

// stopAndClose ends the pump and closes the grid.
//
// The wake write must be bounded: a pump that has already left leaves nobody to
// read the unbuffered pipe, and an unbounded write would freeze the daemon while
// it holds the session lock. Closing the grid is what unblocks a reader that did
// not take the wake query, because Close ends the answer stream with EOF.
func (p *responsePump) stopAndClose() {
	p.stop.Store(true)
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		_, _ = p.grid.Write([]byte(wakeQuery))
	}()
	select {
	case <-p.done:
		// The pump was already after its last read; the write will fail on close.
	case <-wrote:
		// The query landed. Give the reader a moment to take it and leave.
		select {
		case <-p.done:
		case <-time.After(500 * time.Millisecond):
		}
	case <-time.After(500 * time.Millisecond):
		// Nobody is reading: Close below is the only way out.
	}
	_ = p.grid.Close()
	// Close has ended the stream, so a reader still parked in Read returns right
	// away; wait for it so the grid is not closed under a live reader.
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
	}
}

// stopGridLocked releases the screen, which is the expensive part of a session.
func (s *Session) stopGridLocked() {
	if s.pump != nil {
		s.pump.stopAndClose()
		s.pump = nil
	}
	s.Grid = nil
}

func (s *Session) adoptTitleLocked(raw string) {
	agent := agentFor(s.Spec.Agent)
	if ad, ok := attention.Adopt(raw, agent); ok {
		s.Title = ad.Title
		s.setActivityLocked(ad.Activity)
		return
	}
	s.Title = raw
	s.setActivityLocked(attention.ActivityUnknown)
}

// setActivityLocked restamps ActivitySince so the tray measures from the change,
// not from when the session started.
func (s *Session) setActivityLocked(a attention.Activity) {
	if a != s.Activity {
		s.ActivitySince = time.Now()
	}
	s.Activity = a
}

func agentFor(name string) *attention.Agent {
	if name == "" {
		return nil
	}
	return &attention.Agent{ShortName: name}
}

// snapshotLocked renders the grid the caller has already checked for nil.
func (s *Session) snapshotLocked() Snapshot {
	return Snapshot{
		Epoch: s.Epoch, Offset: s.Offset, Cols: s.Cols, Rows: s.Rows,
		Alt: s.Grid.IsAltScreen(), VT: Serialize(s.Grid),
	}
}

// Info is one session as LIST describes it.
type Info struct {
	ID             string             `json:"id"`
	Pid            int                `json:"pid"`
	Epoch          uint32             `json:"epoch"`
	Agent          string             `json:"agent"`
	Title          string             `json:"title"`
	Activity       attention.Activity `json:"activity"`
	Cwd            string             `json:"cwd"`
	ProjectPath    string             `json:"project_path"`
	WorkspacePath  string             `json:"workspace_path"`
	TabID          string             `json:"tab_id"`
	Cols           int                `json:"cols"`
	Rows           int                `json:"rows"`
	Offset         int64              `json:"offset"`
	Clients        int                `json:"clients"`
	RunningSeconds int                `json:"running_seconds"`
	// ActivitySince is Unix seconds; 0 means the start is unknown.
	ActivitySince int64 `json:"activity_since"`
	// NeedsAttention and AttentionReason are the daemon's own judgement, so a
	// client that only reads LIST still knows who is waiting.
	NeedsAttention  bool             `json:"needs_attention"`
	AttentionReason attention.Reason `json:"attention_reason,omitempty"`
	QuietSeconds    int              `json:"quiet_seconds"`
}

// Info describes the session for a LIST reply.
func (s *Session) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.infoLocked()
}

// infoLocked is Info for a caller that already holds the lock.
func (s *Session) infoLocked() Info {
	var since int64
	if !s.ActivitySince.IsZero() {
		since = s.ActivitySince.Unix()
	}
	return Info{
		ID: s.ID, Pid: s.Pid, Epoch: s.Epoch, Agent: s.Spec.Agent,
		Title: s.Title, Activity: s.Activity, Cwd: s.Spec.Cwd,
		ProjectPath: s.Spec.ProjectPath, WorkspacePath: s.Spec.WorkspacePath,
		TabID: s.Spec.TabID, Cols: s.Cols, Rows: s.Rows, Offset: s.Offset,
		Clients: len(s.clients), RunningSeconds: int(time.Since(s.Started).Seconds()),
		ActivitySince:  since,
		NeedsAttention: s.needsAttention, AttentionReason: s.attentionReason,
		QuietSeconds: int(s.Threshold().Seconds()),
	}
}

// rangeProbe asks the byte source for everything it still holds.
const rangeProbe = int64(math.MaxInt64)

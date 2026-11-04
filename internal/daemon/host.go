package daemon

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ptyhost"
)

// hostRingSize is per session: a checkpoint rebuilds the grid, so this only has
// to cover a client that reconnects while an agent is mid-sentence.
const hostRingSize = 8 << 20

// Host owns the PTY sessions in process and is the Guardian the registry drives.
type Host struct {
	mu       sync.RWMutex
	sessions map[string]*ptyhost.Session
	seq      atomic.Uint64

	// OnOutput and OnExit are set before the first spawn.
	OnOutput func(id string, start int64, p []byte)
	OnExit   func(id string, code int32, signal int)
}

func NewHost() *Host { return &Host{sessions: map[string]*ptyhost.Session{}} }

func (h *Host) Spawn(req SpawnRequest) (string, int, error) {
	if len(req.Argv) == 0 {
		return "", 0, fmt.Errorf("spawn: empty argv")
	}
	id := fmt.Sprintf("s%d-%d", os.Getpid(), h.seq.Add(1))
	sess, err := ptyhost.Start(ptyhost.Spec{
		Argv: req.Argv, Env: req.Env, Cwd: req.Cwd, Rows: req.Rows, Cols: req.Cols,
		OnOutput: func(start int64, p []byte) {
			if h.OnOutput != nil {
				h.OnOutput(id, start, p)
			}
		},
	}, hostRingSize)
	if err != nil {
		return "", 0, err
	}
	h.mu.Lock()
	h.sessions[id] = sess
	h.mu.Unlock()
	go func() {
		code, signal := sess.WaitExit(24 * time.Hour)
		h.mu.Lock()
		delete(h.sessions, id)
		h.mu.Unlock()
		if h.OnExit != nil {
			h.OnExit(id, code, signal)
		}
	}()
	return id, sess.Pid(), nil
}

// Range returns banked output in [from, to), clamped to what the ring holds.
func (h *Host) Range(id string, from, to int64) []byte {
	sess := h.session(id)
	if sess == nil {
		return nil
	}
	return sess.Range(from, to)
}

func (h *Host) Kill(id string) error {
	sess := h.session(id)
	if sess == nil {
		return fmt.Errorf("no session %q", id)
	}
	sess.Kill()
	return nil
}

func (h *Host) Input(id string, p []byte) error {
	sess := h.session(id)
	if sess == nil {
		return fmt.Errorf("no session %q", id)
	}
	return sess.Write(p)
}

func (h *Host) Resize(id string, rows, cols uint16) error {
	sess := h.session(id)
	if sess == nil {
		return fmt.Errorf("no session %q", id)
	}
	return sess.Resize(rows, cols)
}

// CloseAll hangs up every PTY, so each child gets SIGHUP.
func (h *Host) CloseAll() {
	h.mu.Lock()
	all := make([]*ptyhost.Session, 0, len(h.sessions))
	for _, sess := range h.sessions {
		all = append(all, sess)
	}
	h.mu.Unlock()
	for _, sess := range all {
		sess.Close()
	}
}

func (h *Host) session(id string) *ptyhost.Session {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sessions[id]
}

package app

import (
	"sort"
	"time"

	"github.com/egoist/mygo"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"path/filepath"
)

// sessionLeaseSweep is how often the rail asks the kernel which conversations
// another DSH process is writing. A lease outlives a click by seconds, so a
// sweep is enough; the click itself re-asks so a freed row never stays blocked.
const sessionLeaseSweep = 4 * time.Second

// leaseProbe reads one session's lease. A test swaps it rather than forging
// lock files.
type leaseProbe func(dir string) (bool, error)

// leaseTarget is one conversation the sweep asks about.
type leaseTarget struct {
	key string
	dir string
}

// sessionLeaseKey is the map key: the same conversation in two projects is two
// rows and two leases.
func sessionLeaseKey(s agentsession.AgentSession) string {
	return s.StableIdentity()
}

// leaseDir is the directory whose session.lock guards this conversation. Only
// DSH keeps one, and only beside its own transcript: a shared store names no
// single session.
func (a *App) leaseDir(s agentsession.AgentSession) (string, bool) {
	if s.Agent != agentsession.DeepSeek || s.FileURL == nil || s.FileURLIsSharedStore() {
		return "", false
	}
	dir := s.FileURL.Path()
	if dir == "" {
		return "", false
	}
	return filepath.Dir(dir), true
}

// probeLease asks whether another process holds the conversation's write lease.
func (a *App) probeLease(dir string) (bool, error) {
	if a.sessionLeaseProbe != nil {
		return a.sessionLeaseProbe(dir)
	}
	var held bool
	err := a.daemonCallNow(protocol.MethodSessionLocked, map[string]string{"directory": dir}, &held)
	return held, err
}

// sessionLeaseHeld is the sweep's cached answer, the one the rail draws from:
// a row never blocks a frame on a syscall.
func (a *App) sessionLeaseHeld(s agentsession.AgentSession) bool {
	return a.sessionLeases[sessionLeaseKey(s)]
}

// sessionLeaseHeldNow asks the kernel at click time. The sweep can only add a
// hint; refusing a row is decided by this live probe, so a lease released a
// moment ago cannot keep the conversation shut.
func (a *App) sessionLeaseHeldNow(s agentsession.AgentSession) bool {
	dir, ok := a.leaseDir(s)
	if !ok {
		return false
	}
	held, err := a.probeLease(dir)
	if err != nil {
		return false
	}
	return held
}

// leaseTargets snapshots the indexed DSH conversations that carry a lease,
// keyed by stable identity so a row seen twice is asked about once. It reads
// the loaded session lists, so it runs on the main thread.
func (a *App) leaseTargets() []leaseTarget {
	targets := make([]leaseTarget, 0, len(a.sessions))
	seen := make(map[string]bool, len(a.sessions))
	for _, list := range a.sessions {
		for _, session := range list {
			if a.isChannelSession(session) {
				continue
			}
			dir, ok := a.leaseDir(session)
			if !ok {
				continue
			}
			key := sessionLeaseKey(session)
			if seen[key] {
				continue
			}
			seen[key] = true
			targets = append(targets, leaseTarget{key: key, dir: dir})
		}
	}
	return targets
}

// sweepLeases probes every target and returns the conversations still written.
// It reads no App state, so the sweep can run off the main thread.
func (a *App) sweepLeases(targets []leaseTarget) map[string]bool {
	next := make(map[string]bool, len(targets))
	for _, target := range targets {
		if held, err := a.probeLease(target.dir); err == nil && held {
			next[target.key] = true
		}
	}
	return next
}

// refreshSessionLeases sweeps every indexed DSH conversation and republishes
// the ones another process writes. The snapshot happens here, the probe off
// the main thread; rows are redrawn only when the set changed.
func (a *App) refreshSessionLeases() {
	if a.leaseSweeping {
		return
	}
	if a.win != nil && (!a.isWindowForeground() || a.mode() != workspace.Agent && !(a.mode() == workspace.Code && a.editorHistory)) {
		return
	}
	if !a.leaseSweptAt.IsZero() && time.Since(a.leaseSweptAt) < sessionLeaseSweep {
		return
	}
	targets := a.leaseTargets()
	if len(targets) == 0 {
		return
	}
	a.leaseSweeping = true
	a.leaseSweptAt = time.Now()
	go func() {
		next := a.sweepLeases(targets)
		apply := func() {
			a.leaseSweeping = false
			if sameSessionLeases(a.sessionLeases, next) {
				return
			}
			a.sessionLeases = next
			a.invalidateMainWindow()
		}
		if a.win != nil {
			mygo.RunOnMain(apply)
			return
		}
		a.post(apply)
	}()
}

// sameSessionLeases reports whether two sweeps found the same writers.
func sameSessionLeases(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for key := range a {
		if !b[key] {
			return false
		}
	}
	return true
}

// leaseHint is the tooltip a row wears while another process holds it.
func leaseHint() string {
	return t("这个会话正被另一个 DSH 进程占用（比如 DSH 桌面端），在那边关闭它之前 CodeBay 打不开。",
		"This session is in use by another DSH process (such as the DSH app); CodeBay cannot open it until it is closed there.")
}

// leaseRefusal is why a click refused: the same words, in the error card.
func leaseRefusal() string {
	return t("这个会话正被另一个 DSH 进程占用，先在占用它的窗口里关闭会话再打开。",
		"This session is in use by another DSH process; close the conversation there before opening it here.")
}

// MarkLeasesForRender pretends another process writes the project's newest DSH
// conversations, so the headless harness can photograph the rail's hint. The
// rail orders rows by activity, so the newest are the ones in view. It returns
// how many rows it marked.
func (a *App) MarkLeasesForRender(limit int) int {
	recent := append([]agentsession.AgentSession(nil), a.sessionsOf(a.activeProject)...)
	sort.SliceStable(recent, func(i, j int) bool {
		return recent[i].LastActiveAt.After(recent[j].LastActiveAt)
	})
	next := make(map[string]bool, limit)
	for _, session := range recent {
		if len(next) >= limit {
			break
		}
		if _, ok := a.leaseDir(session); !ok {
			continue
		}
		next[sessionLeaseKey(session)] = true
	}
	a.sessionLeases = next
	return len(next)
}

// ClearLeasesForRender drops the marks again, for the frames that follow.
func (a *App) ClearLeasesForRender() { a.sessionLeases = map[string]bool{} }

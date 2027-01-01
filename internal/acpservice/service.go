// Package acpservice owns the ACP agent sessions of the daemon: one child
// process per tab, its timeline, its approval requests and its status.
//
// The daemon runs them rather than the window so a session survives closing the
// window, exactly as a terminal session does. The window talks to it over the
// control plane (agent.* methods) and follows agent.* events.
package acpservice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/contextlaunch"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// missingSession reports a load/resume answer meaning the provider no longer
// knows the session id, as opposed to a failure worth surfacing to the tab.
func missingSession(err error) bool {
	var rpc *acp.RPCError
	return errors.As(err, &rpc) && rpc.Code == -32602 &&
		strings.Contains(strings.ToLower(rpc.Message), "not found")
}

// Status values a session reports.
const (
	StatusStarting   = "starting"
	StatusRunning    = "running"
	StatusNeedsInput = "needs_input"
	StatusReady      = "ready"
	StatusFailed     = "failed"
	StatusClosed     = "closed"
	StatusDormant    = "dormant"
)

// StartParams is the body of agent.start.
type StartParams struct {
	CompactPercent int    `json:"compact_percent,omitempty"`
	BillionContext bool   `json:"billion_context,omitempty"`
	ContextEngine  string `json:"context_engine,omitempty"`
	// Kept on the wire for older executors. New executors infer ownership from the entry point.
	RemoteChannel  bool   `json:"remote_channel,omitempty"`
	ChannelAttempt string `json:"channel_attempt,omitempty"`
	ChannelTurn    int64  `json:"channel_turn,omitempty"`
	// ID is the tab the session belongs to.
	ID                  string       `json:"id"`
	ProjectID           string       `json:"project_id,omitempty"`
	Agent               string       `json:"agent"`
	Cwd                 string       `json:"cwd"`
	Argv                []string     `json:"argv"`
	Env                 []string     `json:"env,omitempty"`
	Title               string       `json:"title,omitempty"`
	Prompt              string       `json:"prompt,omitempty"`
	ChannelInstructions string       `json:"channel_instructions,omitempty"`
	Attachments         []Attachment `json:"attachments,omitempty"`
	// Resume is a provider session id to reopen (session/load).
	Resume string `json:"resume,omitempty"`
	// Model is the config value the session must run on, applied once the agent
	// advertises its options. Empty leaves the agent's own choice.
	Model string `json:"model,omitempty"`
	// ThoughtLevel is the reasoning-effort config value applied after Model once
	// the agent advertises its options. Empty leaves the agent's own choice.
	ThoughtLevel string `json:"thought_level,omitempty"`
	// Restore marks a launch-time reopen: a provider that refuses the id
	// fails the start instead of fabricating a replacement session.
	Restore     bool               `json:"restore,omitempty"`
	AutoApprove bool               `json:"auto_approve,omitempty"`
	InitialPerm *PendingPermission `json:"initial_permission,omitempty"`
	// Policies are the channel's hard prohibitions for this machine, and
	// PolicyHost is the host they were written for. They outrank AutoApprove and
	// the agent's own permission modes: a rule is a person's decision, not a
	// permission prompt the user can wave through.
	Policies     []policy.Rule `json:"policies,omitempty"`
	TurnPolicies []policy.Rule `json:"turn_policies,omitempty"`
	PolicyHost   string        `json:"policy_host,omitempty"`
	Version      string        `json:"version,omitempty"`
}

// PendingPermission is a permission change scheduled to take effect at the next
// turn boundary (or immediately on steer/cancel), or passed at session start.
type PendingPermission struct {
	Kind     string `json:"kind"` // "config" | "mode" | "auto_approve"
	ConfigID string `json:"config_id,omitempty"`
	Value    string `json:"value,omitempty"`
	Enabled  bool   `json:"enabled,omitempty"`
}

// Attachment is one file or image the composer sends with a message.
type Attachment struct {
	Path     string `json:"path,omitempty"`
	Name     string `json:"name,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	Data     string `json:"data,omitempty"`
}

// PromptParams is the body of agent.prompt.
type PromptParams struct {
	CompactPercent int    `json:"compact_percent,omitempty"`
	ChannelAttempt string `json:"channel_attempt,omitempty"`
	ChannelTurn    int64  `json:"channel_turn,omitempty"`
	// A surviving channel session must use the current member setting on reuse.
	MemberAutoApprove *bool         `json:"member_auto_approve,omitempty"`
	TurnPolicies      []policy.Rule `json:"turn_policies,omitempty"`
	ID                string        `json:"id"`
	Text              string        `json:"text"`
	Attachments       []Attachment  `json:"attachments,omitempty"`
}

// ApproveParams answers one approval request.
type ApproveParams struct {
	ID        string `json:"id"`
	RequestID int64  `json:"request_id"`
	OptionID  string `json:"option_id"`
}

// SetConfigParams changes one session setting. When controls running-turn
// permission changes: ""/"auto"/"queue" queues until the current turn ends;
// "steer" interrupts the current turn so the change applies immediately.
type SetConfigParams struct {
	ID       string `json:"id"`
	ConfigID string `json:"config_id"`
	Value    string `json:"value"`
	When     string `json:"when,omitempty"`
}

// AutoApproveParams turns client-side auto-approval on or off: when on, the
// service answers an agent's permission request with allow_once itself instead
// of waiting for the user. This is the permission relaxation for agents that
// offer no native mode of their own, or explicit channel-member settings.
type AutoApproveParams struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	When    string `json:"when,omitempty"`
}

// PendingPermParams applies immediately ("apply_now") or cancels ("cancel") a
// queued permission change on a session.
type PendingPermParams struct {
	ID     string `json:"id"`
	Action string `json:"action"` // "apply_now" | "cancel"
}

// IDParams names one session.
type IDParams struct {
	ID string `json:"id"`
}

type EntryEvent struct {
	ChannelAttempt string    `json:"channel_attempt,omitempty"`
	ID             string    `json:"id"`
	Index          int       `json:"index"`
	Entry          acp.Entry `json:"entry"`
}

type AppendEvent struct {
	ChannelAttempt string `json:"channel_attempt,omitempty"`
	ID             string `json:"id"`
	Index          int    `json:"index"`
	Text           string `json:"text"`
}

// SnapshotEvent ships a whole folded timeline at once: a load replay arrives
// as a fine-grained stream, and clients replace their entries wholesale.
type SnapshotEvent struct {
	ChannelAttempt string      `json:"channel_attempt,omitempty"`
	ID             string      `json:"id"`
	Entries        []acp.Entry `json:"entries"`
}

type StatusEvent struct {
	Context        *acp.TurnContext     `json:"context,omitempty"`
	ChannelAttempt string               `json:"channel_attempt,omitempty"`
	ID             string               `json:"id"`
	Status         string               `json:"status"`
	Error          string               `json:"error,omitempty"`
	Title          string               `json:"title,omitempty"`
	SessionID      string               `json:"session_id,omitempty"`
	Agent          string               `json:"agent,omitempty"`
	ContextEngine  string               `json:"context_engine,omitempty"`
	Reason         protocol.EventReason `json:"reason,omitempty"`
}

type RequestEvent struct {
	ChannelAttempt string                `json:"channel_attempt,omitempty"`
	ID             string                `json:"id"`
	RequestID      int64                 `json:"request_id"`
	Request        acp.PermissionRequest `json:"request"`
	Pending        int                   `json:"pending,omitempty"`
}

// ElicitParams answers a pending elicitation request.
type ElicitParams struct {
	ID        string         `json:"id"`
	RequestID int64          `json:"request_id"`
	Action    string         `json:"action"`
	Content   map[string]any `json:"content,omitempty"`
}

// ElicitEvent delivers the head of a session's pending elicitation queue.
type ElicitEvent struct {
	ChannelAttempt string                 `json:"channel_attempt,omitempty"`
	ID             string                 `json:"id"`
	RequestID      int64                  `json:"request_id"`
	Request        acp.ElicitationRequest `json:"request"`
	Pending        int                    `json:"pending,omitempty"`
}

// QueuedPrompt is one follow-up message waiting to run after the current turn.
type QueuedPrompt struct {
	ID          int64        `json:"id"`
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// QueueParams manages the session's follow-up prompt queue. Action is "add",
// "remove", "update", "clear", or "promote" (cancel current turn and run item).
type QueueParams struct {
	ID          string       `json:"id"`
	Action      string       `json:"action"`
	ItemID      int64        `json:"item_id,omitempty"`
	Text        string       `json:"text,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// QueueEvent publishes the updated follow-up queue of a session.
type QueueEvent struct {
	ID    string         `json:"id"`
	Items []QueuedPrompt `json:"items"`
}

// SteerParams interrupts the current turn and immediately runs a new prompt.
type SteerParams struct {
	ID          string       `json:"id"`
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// StderrEvent streams one diagnostic stderr line from the agent process.
type StderrEvent struct {
	ID   string `json:"id"`
	Line string `json:"line"`
}

// RevertParams rolls the worktree back to a turn's captured checkpoint tree.
type RevertParams struct {
	ID         string `json:"id"`
	Checkpoint string `json:"checkpoint"`
}

// TurnDiffParams requests the unified diff since a turn's checkpoint tree.
type TurnDiffParams struct {
	ID         string `json:"id"`
	Checkpoint string `json:"checkpoint"`
}

type ExitEvent struct {
	ChannelAttempt string `json:"channel_attempt,omitempty"`
	ID             string `json:"id"`
	Code           int    `json:"code"`
	Error          string `json:"error,omitempty"`
}

// MetaEvent carries the session's settings, modes, usage and commands: the
// state the toolbar draws, apart from the conversation itself.
type MetaEvent struct {
	ChannelAttempt    string             `json:"channel_attempt,omitempty"`
	ID                string             `json:"id"`
	Config            []acp.ConfigOption `json:"config,omitempty"`
	Modes             []acp.ModeOption   `json:"modes,omitempty"`
	CurrentMode       string             `json:"current_mode,omitempty"`
	Usage             *acp.Usage         `json:"usage,omitempty"`
	Commands          []acp.Command      `json:"commands,omitempty"`
	Jobs              []Activity         `json:"jobs,omitempty"`
	Agents            []Activity         `json:"agents,omitempty"`
	ImagePrompt       bool               `json:"image_prompt"`
	MCPAttached       *bool              `json:"mcp_attached,omitempty"`
	NextHint          string             `json:"next_hint,omitempty"`
	AutoApprove       bool               `json:"auto_approve"`
	PendingPermission *PendingPermission `json:"pending_permission,omitempty"`
}

// FileStat is one file the turn changed, with git's line counts.
type FileStat struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Area    string `json:"area"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// ChangesEvent reports the files a turn left changed in the worktree.
type ChangesEvent struct {
	ID      string     `json:"id"`
	Files   []FileStat `json:"files"`
	Added   int        `json:"added"`
	Removed int        `json:"removed"`
}

type pendingPermission struct {
	answered bool
	expires  time.Time
	attempt  string
	id       int64
	request  acp.PermissionRequest
	answer   chan string
}

type pendingElicitation struct {
	answered bool
	expires  time.Time
	attempt  string
	id       int64
	request  acp.ElicitationRequest
	answer   chan acp.ElicitationAnswer
}

const maxStderrLines = 200

// Session is one running ACP conversation.
type Session struct {
	channelTurn    atomic.Int64
	ownsChannel    bool
	idleTimer      *time.Timer
	lastProgress   time.Time
	channelAttempt string // Protected by mu; retries reuse channelTurn.
	mu             sync.Mutex
	id             string
	project        string
	agent          string
	cwd            string
	title          string
	status         string
	err            string
	provider       string
	timeline       *acp.Timeline
	client         *acp.Client
	cancel         context.CancelFunc
	// requests and elicitations are FIFO queues so concurrent tool approvals or
	// interactive prompts never clobber each other.
	requests     []*pendingPermission
	elicitations []*pendingElicitation
	queue        []QueuedPrompt
	stderr       []string
	cancelling   bool
	closed       bool
	created      bool
	started      time.Time

	autoApprove    bool
	pendingPerm    *PendingPermission
	replaying      bool
	titled         bool
	titleSeeded    bool
	nextHint       string
	caps           acp.AgentCapabilities
	config         []acp.ConfigOption
	modes          []acp.ModeOption
	currentMode    string
	usage          *acp.Usage
	commands       []acp.Command
	jobs           []Activity
	agents         []Activity
	jobIx          map[string]int
	agentIx        map[string]int
	activityInputs map[string]activityInput

	policies     []policy.Rule
	turnPolicies []policy.Rule
	policyHost   string
	mcpAttached  bool
	// policyHits keeps one report per tool call: an agent retries a denied
	// command, and the topic must not fill with the same refusal.
	policyHits map[string]string

	turnBase    map[string]string
	turnChanges []FileStat
	turnAdded   int
	turnRemoved int
	// turnUsage is the usage snapshot at the turn's start; the turn's own
	// consumption is what grew past it.
	turnUsage      *acp.Usage
	turnContext    *acp.TurnContext
	compacting     bool
	retired        bool // A dead compacting client cannot accept another prompt.
	billionContext bool
	contextEngine  string
	contextCleanup func()
	// contextRoute is non-nil while this session is routed through the
	// built-in context engine. Direct launches have no active route.
	contextRoute   ContextRoute
	builtinContext bool
	// Codex metadata is immutable after launch. The reported usage window can
	// subsequently override it only for the model of the active turn.
	contextModelMu   sync.Mutex
	contextCatalog   *contextlaunch.CodexWindowCatalog
	contextModel     string
	contextTurnModel string
	startupTrace     *channelStartupTrace
	channelPrompted  bool
}

// Service owns every ACP session in the daemon.
type Service struct {
	MCP          channelmcp.Broker
	emit         func(kind string, payload any)
	ctxEngine    ContextEngine
	mirrorLoader func() contextlaunch.MirrorConfig

	mu       sync.Mutex
	sessions map[string]*Session
	nextReq  atomic.Int64
	gitOnce  sync.Once
	git      *gitread.Reader
	gitErr   error
}

// New returns a service publishing through emit.
func New(emit func(kind string, payload any)) *Service {
	go sweepAttachmentTemps()
	return &Service{
		emit:     emit,
		sessions: map[string]*Session{},
	}
}

// attachmentTempDir holds pictures landed for agents that cannot take image
// blocks: a resource_link needs a real path on the agent's own machine.
func attachmentTempDir() string {
	return filepath.Join(os.TempDir(), "codebay-attachments")
}

// writeAttachmentTemp lands one inline payload beside the agent and returns
// its path, so a pasted picture is never silently dropped.
func writeAttachmentTemp(att Attachment) (string, error) {
	data, err := base64.StdEncoding.DecodeString(att.Data)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(attachmentTempDir(), 0o755); err != nil {
		return "", err
	}
	ext := ".png"
	if exts, err := mime.ExtensionsByType(att.MimeType); err == nil && len(exts) > 0 {
		ext = exts[0]
	}
	f, err := os.CreateTemp(attachmentTempDir(), "att-*"+ext)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return "", err
	}
	return f.Name(), nil
}

// sweepAttachmentTemps drops landed pictures older than a day at daemon start.
// shortcut: mtime-only sweep; a session still referencing an old file loses it
// -- track per-session files if that ever bites.
func sweepAttachmentTemps() {
	cutoff := time.Now().Add(-24 * time.Hour)
	_ = filepath.WalkDir(attachmentTempDir(), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, serr := d.Info(); serr == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(p)
		}
		return nil
	})
}

// reader lazily finds git; a machine without git still runs agents, it just
// reports no change statistics.
func (s *Service) reader() (*gitread.Reader, error) {
	s.gitOnce.Do(func() { s.git, s.gitErr = gitread.New() })
	return s.git, s.gitErr
}

// Start begins one agent process and answers at once; the handshake and the
// first prompt report through status and entry events.
func (s *Service) Start(_ context.Context, raw json.RawMessage) (any, error) {
	var p StartParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return s.start(p, false)
}

// SetContextEngine installs the daemon-owned context engine.
func (s *Service) SetContextEngine(engine ContextEngine) {
	s.mu.Lock()
	s.ctxEngine = engine
	s.mu.Unlock()
}

func (s *Service) getContextEngine() ContextEngine {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctxEngine
}

// StartOwnedChannel is only called by the in-process channel driver. An RPC
// caller owns its own router, even if it predates the remote_channel flag.
func (s *Service) StartOwnedChannel(p StartParams) error {
	_, err := s.start(p, true)
	return err
}

func (s *Service) start(p StartParams, ownsChannel bool) (any, error) {
	if p.ID == "" || p.Cwd == "" || len(p.Argv) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id, cwd and argv are required")
	}
	// Provider sessions from other engines may contain incompatible references.
	if p.BillionContext && p.ContextEngine != ContextEngineBuiltin {
		p.Resume = ""
	}
	s.mu.Lock()
	if _, exists := s.sessions[p.ID]; exists {
		s.mu.Unlock()
		return nil, protocol.Errorf(protocol.CodeBusy, "session %q is already running", p.ID)
	}
	ctx, cancel := context.WithCancel(context.Background())
	sess := &Session{channelAttempt: p.ChannelAttempt, ownsChannel: ownsChannel,
		id: p.ID, project: p.ProjectID, agent: p.Agent, cwd: p.Cwd, title: p.Title,
		status: StatusStarting, timeline: acp.NewTimeline(), cancel: cancel,
		started: time.Now(), autoApprove: p.AutoApprove, billionContext: p.BillionContext,
		contextEngine: ResolveChannelContextEngine(p.BillionContext),
		policies:      p.Policies, policyHost: p.PolicyHost, policyHits: map[string]string{},
	}
	s.sessions[p.ID] = sess
	s.mu.Unlock()

	// Say starting before the handshake can finish: the goroutine may reach
	// ready first, and the late starting status would stick.
	s.emitStatus(sess, "")
	go s.run(ctx, sess, p)
	return map[string]any{"id": p.ID, "status": StatusStarting}, nil
}

func (s *Service) run(ctx context.Context, sess *Session, p StartParams) {
	started := time.Now()
	var engineTime, initTime, sessionTime time.Duration
	ready := false
	defer func() {
		if !ready {
			stage := "failed"
			if ctx.Err() != nil {
				stage = "cancelled"
			}
			logChannelSessionStart(p.ID, p.ChannelTurn, p.BillionContext, p.Resume != "", stage, time.Since(started), engineTime, initTime, sessionTime)
		}
	}()
	// The child's local working directory must exist; a remote agent's cwd is
	// a path on the server, so fall back to home for the local SSH process.
	procDir := p.Cwd
	if info, err := os.Stat(p.Cwd); err != nil || !info.IsDir() {
		if home, err := os.UserHomeDir(); err == nil {
			procDir = home
		} else {
			procDir = "."
		}
	}
	argv := p.Argv
	var modelProxy string
	launchEnv := p.Env
	var sessionMeta map[string]any
	if p.BillionContext {
		engineStarted := time.Now()
		engine := s.getContextEngine()
		if engine == nil {
			s.fail(sess, "context-engine: built-in engine is unavailable")
			return
		}
		wantTools := p.ChannelTurn > 0 && sess.channelMember()
		initialModel, initialWindow, initialMaxOutput := p.Model, 0, 0
		var catalog *contextlaunch.CodexWindowCatalog
		if launch.Kind(p.Agent) == launch.Codex {
			// This runs in the same daemon that spawns the ACP process (on
			// the SSH executor for remote sessions), never on the UI host.
			catalog = contextlaunch.ReadCodexWindowCatalog(procDir, argv, p.Env)
			if resolved := catalog.Resolve(p.Model); resolved.Model != "" {
				initialModel, initialWindow, initialMaxOutput = resolved.Model, resolved.Window, resolved.MaxOutput
			} else if name := contextlaunch.CodexModelName(p.Model); name != "" {
				initialModel = name
			}
		} else if launch.Kind(p.Agent) == launch.DeepSeek {
			// Resolve only the selected provider/model's explicit DSH
			// profile budget before the first request. The later ACP usage
			// update can still report the actual runtime window.
			initialWindow, initialMaxOutput = contextlaunch.ReadDSHModelWindow(argv, p.Env, p.Model)
		}
		route, rerr := engine.OpenRoute(ctx, ContextRouteOptions{
			SessionID:  p.ID,
			ProviderID: p.Resume,
			Agent:      p.Agent,
			Protocol:   "anthropic",
			WorkDir:    p.Cwd,
			Model:      initialModel,
			Window:     initialWindow,
			MaxOutput:  initialMaxOutput,
			Tools:      wantTools,
		})
		if rerr != nil {
			s.fail(sess, "context-engine: "+rerr.Error())
			return
		}
		target := contextlaunch.BuiltinTarget{BindURL: route.BindURL}
		if mitm, ok := route.(ContextMITMInfo); ok {
			if origin, rootCA, combinedCA, ok := mitm.MITMTarget(); ok && origin != "" {
				target.MITM = true
				target.ProxyOrigin = origin
				modelProxy = origin
				target.RootCA = rootCA
				target.CombinedCA = combinedCA
			}
		}
		prep, perr := contextlaunch.PrepareBuiltinAgent(paths.DataDir(), p.ID, p.Agent, p.Cwd, argv, p.Env, target)
		if perr != nil {
			engine.CloseRoute(p.ID)
			s.fail(sess, "context-engine: "+perr.Error())
			return
		}
		if prep.Direct {
			engine.CloseRoute(p.ID)
			s.onStderr(sess, "[context-engine] "+p.Agent+" cannot be routed through the built-in engine; continuing direct")
		} else {
			sess.mu.Lock()
			if sess.closed {
				sess.mu.Unlock()
				if prep.Cleanup != nil {
					prep.Cleanup()
				}
				engine.CloseRoute(p.ID)
				return
			}
			sess.contextRoute = route
			sess.builtinContext = true
			sess.contextCatalog = catalog
			sess.contextModel = initialModel
			if launch.Kind(p.Agent) == launch.Claude {
				// The requested selector is not a confirmed ACP selection yet.
				sess.contextModel = ""
			}
			cleanup := prep.Cleanup
			sess.contextCleanup = func() {
				if cleanup != nil {
					cleanup()
				}
				engine.CloseRoute(p.ID)
			}
			sess.mu.Unlock()
			argv = prep.Argv
			p.Env = prep.Env
			sessionMeta = prep.SessionMeta
		}
		engineTime = time.Since(engineStarted)
	}
	// A bare program name dies on the daemon's inherited PATH: neither a GUI
	// launch nor an SSH bootstrap loads the user's shell profile. Resolve it
	// the way terminal launches do — PATH first, then the install directories.
	if len(argv) > 0 && !strings.ContainsAny(argv[0], "/\\") {
		var resolved string
		var err error
		if len(p.Env) > 0 {
			envMap := make(map[string]string, len(p.Env))
			for _, kv := range p.Env {
				if k, v, ok := strings.Cut(kv, "="); ok {
					envMap[k] = v
				}
			}
			resolved, err = (launch.Machine{Env: envMap}).Resolver().Resolve(argv[0])
		}
		if resolved == "" {
			resolved, err = (launch.Machine{}).Resolver().Resolve(argv[0])
		}
		if err != nil {
			s.fail(sess, fmt.Sprintf("cannot start the agent: %v", err))
			return
		}
		argv = append([]string{resolved}, argv[1:]...)
	}
	originalArgv, originalEnv := argv, p.Env
	launchInjected := false
	if sess.channelMember() && p.ChannelInstructions != "" {
		prep, prepErr := contextlaunch.PrepareInstructions(ctx, launch.Kind(p.Agent), procDir, argv, p.Env, p.ChannelInstructions)
		if prepErr != nil {
			s.onStderr(sess, "Channel instruction setup unavailable; using inline instructions")
		} else if !prep.Direct {
			sess.mu.Lock()
			if sess.closed {
				sess.mu.Unlock()
				if prep.Cleanup != nil {
					prep.Cleanup()
				}
				return
			}
			if prep.Cleanup != nil {
				previous := sess.contextCleanup
				sess.contextCleanup = func() {
					prep.Cleanup()
					if previous != nil {
						previous()
					}
				}
			}
			sess.mu.Unlock()
			argv, p.Env = prep.Argv, prep.Env
			launchInjected = true
		}
	}
	isNPX := isNPXArgv(argv)
	if isNPX {
		probeCtx, probeCancel := context.WithTimeout(ctx, 4*time.Second)
		reg := contextlaunch.ResolveNPMRegistryForMirror(probeCtx, s.loadMirror())
		probeCancel()
		if reg != "" {
			hasReg := false
			for _, kv := range p.Env {
				if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "npm_config_registry") {
					hasReg = true
					break
				}
			}
			if !hasReg {
				if len(p.Env) == 0 {
					p.Env = os.Environ()
				}
				p.Env = append(append([]string(nil), p.Env...), "npm_config_registry="+reg)
			}
		}
		p.Env = builtinNPXEnv(p.Env, launchEnv, modelProxy)
	}
	var unlockNPX func()
	if isNPX {
		unlockNPX = acquireNPXInitLock(argv)
		cleanBrokenNPXDirs(p.Env)
	}
	releaseNPX := func() {
		if unlockNPX != nil {
			unlockNPX()
			unlockNPX = nil
		}
	}
	defer releaseNPX()

	version := p.Version
	if version == "" {
		version = "0"
	}
	initTimeout := 60 * time.Second
	if isNPX {
		initTimeout = 180 * time.Second
	}
	initCtx, cancel := context.WithTimeout(ctx, initTimeout)
	defer cancel()

	var (
		client        *acp.Client
		init          acp.InitializeResult
		err           error
		activeAttempt atomic.Int32
		initReady     atomic.Bool
	)
	for attempt := 0; attempt < 2; attempt++ {
		var cur *acp.Client
		var stderrMu sync.Mutex
		var stderrLines []string
		// Initialize owns pre-ready errors/retries. Identify each attempt
		// without capturing the asynchronously assigned client pointer, so
		// a late exit from the rejected process cannot close the next one.
		attemptID := int32(attempt + 1)
		activeAttempt.Store(attemptID)
		cur, err = acp.Start(ctx, acp.Config{
			Argv: argv, Env: p.Env, Dir: procDir,
			OnUpdate:      func(u acp.Update) { s.onUpdate(sess, u) },
			OnPermission:  func(req acp.PermissionRequest) (string, bool) { return s.onPermission(ctx, sess, req) },
			OnElicitation: func(req acp.ElicitationRequest) acp.ElicitationAnswer { return s.onElicitation(ctx, sess, req) },
			OnExit: func(code int, exitErr error) {
				if initReady.Load() && activeAttempt.Load() == attemptID {
					s.onExit(sess, code, exitErr)
				}
			},
			OnStderr: func(line string) {
				stderrMu.Lock()
				stderrLines = append(stderrLines, line)
				stderrMu.Unlock()
				s.onStderr(sess, line)
			},
		})
		if err != nil {
			if attempt == 0 && launchInjected && initCtx.Err() == nil {
				argv, p.Env, launchInjected = originalArgv, originalEnv, false
				continue
			}
			s.fail(sess, fmt.Sprintf("cannot start the agent: %v", err))
			return
		}
		sess.mu.Lock()
		sess.client = cur
		sess.mu.Unlock()

		init, err = cur.Initialize(initCtx, version)
		if err == nil {
			initReady.Store(true)
			client = cur
			break
		}
		if attempt == 0 && launchInjected && initCtx.Err() == nil {
			activeAttempt.Store(0)
			cur.Close()
			argv, p.Env, launchInjected = originalArgv, originalEnv, false
			s.onStderr(sess, "Agent initialization failed with channel instructions; retrying with inline instructions")
			continue
		}
		stderr := cur.Stderr()
		if attempt == 0 && isNPX {
			// Give stderrLoop a brief moment to drain lines emitted right before EOF.
			for wait := 0; wait < 10; wait++ {
				if extractBrokenNPXDir(stderr) != "" {
					break
				}
				time.Sleep(15 * time.Millisecond)
				stderrMu.Lock()
				joined := strings.Join(stderrLines, "\n")
				stderrMu.Unlock()
				if curStr := cur.Stderr(); len(curStr) > len(joined) {
					stderr = curStr
				} else {
					stderr = joined
				}
			}
			if badDir := extractBrokenNPXDir(stderr); badDir != "" {
				activeAttempt.Store(0)
				sess.mu.Lock()
				if sess.client == cur {
					sess.client = nil
				}
				sess.mu.Unlock()
				cur.Close()
				s.onStderr(sess, fmt.Sprintf("detected corrupted npx cache %s; removing and retrying once", badDir))
				_ = os.RemoveAll(badDir)
				continue
			}
		}
		message := "the agent did not answer initialize: " + err.Error()
		if stderr != "" {
			message += ": " + stderr
		}
		s.fail(sess, message)
		return
	}
	releaseNPX()
	initTime = time.Since(started)
	var servers []map[string]any
	if p.ChannelTurn > 0 && sess.channelMember() {
		servers, err = s.MCP.Open(ctx, p.ID, p.Cwd, !sess.ownsChannel, func() (int64, string) {
			sess.mu.Lock()
			defer sess.mu.Unlock()
			return sess.channelTurn.Load(), sess.channelAttempt
		}, s.emit)
		if err != nil {
			s.onStderr(sess, "Channel MCP unavailable: "+err.Error())
		}
	}
	contextMCPServer := ""
	if sess.contextRoute != nil {
		if srv := sess.contextRoute.MCPServer(); srv != nil {
			if name, _ := srv["name"].(string); name != "" {
				contextMCPServer = name
				servers = append(servers, contextMCPForAgent(sess.agent, srv))
			}
		}
	}
	var instructions *acp.SystemPrompt
	if sess.channelMember() && (p.Agent == string(launch.Claude) || p.Agent == string(launch.Codex)) {
		instructions = init.AgentCapabilities.AppendInstructions(p.ChannelInstructions)
	}
	agyAppend := sess.channelMember() && p.Agent == string(launch.Antigravity) && p.ChannelInstructions != "" && init.AgentCapabilities.AntigravityAppend()
	openSession := func(load bool) (acp.SessionInfo, error) {
		open := func() (acp.SessionInfo, error) {
			if load {
				return client.LoadSessionWithInstructions(initCtx, p.Resume, p.Cwd, servers, init.AgentCapabilities, sessionMeta, instructions)
			}
			// Antigravity persists the append with the new session. Replaying
			// it during load/resume duplicates the instructions.
			meta := sessionMeta
			if agyAppend {
				meta = acp.AntigravitySessionMeta(sessionMeta, p.ChannelInstructions)
			}
			return client.NewSessionWithInstructions(initCtx, p.Cwd, servers, meta, instructions)
		}
		info, err := open()
		// Retry only a rejected setup parameter, never an ambiguous transport failure.
		var rpc *acp.RPCError
		if (instructions != nil || agyAppend && !load) && errors.As(err, &rpc) && !missingSession(err) && !strings.Contains(strings.ToLower(rpc.Message), "mcp") &&
			(rpc.Code == -32602 || strings.Contains(strings.ToLower(rpc.Message), "systemprompt")) {
			original, originalAGY := instructions, agyAppend
			instructions, agyAppend = nil, false
			retry, retryErr := open()
			if retryErr != nil {
				// An unrelated error (e.g. a missing session) must not disable the next open.
				instructions, agyAppend = original, originalAGY
			}
			return retry, retryErr
		}
		return info, err
	}
	var info acp.SessionInfo
	loaded := false
	loadWarning := ""
	var resumed dshModel
	if p.Resume != "" && init.AgentCapabilities.CanLoadSession() {
		// Reopening replays the transcript as session/update chunks; the user's
		// own messages arrive as user_message_chunk only during this replay.
		sess.mu.Lock()
		sess.replaying = true
		sess.mu.Unlock()
		info, err = openSession(true)
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "mcp") {
			if contextMCPServer != "" && hasMCPServer(servers, contextMCPServer) {
				s.onStderr(sess, "Context MCP rejected: "+err.Error())
				s.disableContextTools(sess)
				servers = removeMCPServer(servers, contextMCPServer)
				info, err = openSession(true)
			}
			if err != nil && hasMCPServer(servers, "codebay-channel") {
				servers = nil
				info, err = openSession(true)
			}
		}
		switch {
		case err == nil:
			loaded = true
			if init.AgentCapabilities.ResumeInsteadOfLoad() {
				// A resume-only agent (DSH) never replays; fold its on-disk
				// transcript so the reopened tab shows the conversation.
				home, _ := os.UserHomeDir()
				updates, sel := dshHistory(home, p.Resume)
				resumed = sel
				for _, u := range updates {
					s.onUpdate(sess, u)
				}
			} else {
				// OpenCode 2.x loads config but replays nothing; fold its store
				// only when the load left the timeline empty, so an agent that
				// does replay is never doubled.
				sess.mu.Lock()
				empty := len(sess.timeline.Entries) == 0
				sess.mu.Unlock()
				if name, _ := init.AgentInfo["name"].(string); empty && strings.EqualFold(name, "OpenCode") {
					home, _ := os.UserHomeDir()
					for _, u := range opencodeHistoryUpdates(home, p.Resume) {
						s.onUpdate(sess, u)
					}
				}
			}
			// Late replay chunks can trail the load answer by a beat.
			time.Sleep(300 * time.Millisecond)
		case missingSession(err):
			// The provider no longer knows this id (its process or storage was
			// replaced). The tab keeps its local transcript; a new provider
			// session beats failing the whole tab over a stale id.
		default:
			// A load refusal (a cwd the provider no longer accepts, a model it
			// no longer has, a torn store) must not kill the tab: fall through
			// to a new provider session and report it once, non-fatally.
			loadWarning = "cannot reopen the session: " + err.Error()
			if stderr := client.Stderr(); stderr != "" {
				loadWarning += ": " + stderr
			}
			loadWarning += "; started a new session"
		}
		sess.mu.Lock()
		sess.replaying = false
		if !sess.channelMember() {
			var lastKind string
			var lastHint string
			for i := range sess.timeline.Entries {
				e := &sess.timeline.Entries[i]
				switch e.Kind {
				case acp.EntryUser:
					e.Text = acp.StripNextHintInstruction(e.Text)
					lastKind = e.Kind
				case acp.EntryAgent:
					cleaned, hint, found := acp.ExtractNextHint(e.Text, false)
					if found {
						e.Text = cleaned
						lastHint = hint
					} else {
						lastHint = ""
					}
					lastKind = e.Kind
				}
			}
			if lastKind == acp.EntryAgent {
				sess.nextHint = lastHint
			}
		}
		sess.mu.Unlock()
		s.emitSnapshot(sess)
	}
	if !loaded {
		if p.Restore {
			// Restoring last run's tabs must not litter the provider with fresh
			// empty sessions when the stored id cannot be reopened.
			message := loadWarning
			if message == "" {
				message = "the provider no longer knows session " + p.Resume
			}
			s.fail(sess, message)
			return
		}
		info, err = openSession(false)
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "mcp") {
			if contextMCPServer != "" && hasMCPServer(servers, contextMCPServer) {
				s.onStderr(sess, "Context MCP rejected: "+err.Error())
				s.disableContextTools(sess)
				servers = removeMCPServer(servers, contextMCPServer)
				info, err = openSession(false)
			}
			if err != nil && hasMCPServer(servers, "codebay-channel") {
				s.onStderr(sess, "Agent rejected channel MCP: "+err.Error())
				servers = nil
				info, err = openSession(false)
			}
		}
		if err != nil {
			message := "the agent did not open a session: " + err.Error()
			if stderr := client.Stderr(); stderr != "" {
				message += ": " + stderr
			}
			s.fail(sess, message)
			return
		}
	}
	sessionTime = time.Since(started)
	sess.mu.Lock()
	sess.provider = info.SessionID
	sess.created = !loaded
	sess.caps = init.AgentCapabilities
	sess.mcpAttached = len(servers) > 0
	sess.config = info.Config
	sess.modes = info.Modes
	sess.currentMode = info.CurrentMode
	sess.status = StatusReady
	hasRoute := sess.contextRoute != nil
	sess.mu.Unlock()
	if hasRoute {
		if engine := s.getContextEngine(); engine != nil {
			// Do not replace canonical launch metadata with an ACP JSON
			// selector before the requested model has actually been applied.
			if uerr := engine.UpdateRoute(p.ID, ContextRouteUpdate{ProviderID: info.SessionID}); uerr != nil {
				s.onStderr(sess, "Context engine route update failed: "+uerr.Error())
			}
		}
		if contextMCPServer == "" || !hasMCPServer(servers, contextMCPServer) {
			if p.ChannelTurn > 0 && sess.channelMember() {
				s.onStderr(sess, "[context-engine] recovery MCP is not attached; new context references are disabled")
			}
			s.disableContextTools(sess)
		}
	}
	if err := s.applyStartModel(sess, p.Model, p.ThoughtLevel, resumed); err != nil && loadWarning == "" {
		loadWarning = "model not restored: " + err.Error()
	}
	s.syncCodexContextWindow(sess, 0)
	s.syncClaudeContextWindow(sess, 0)
	if p.InitialPerm != nil {
		if err := s.applyPermissionNow(sess, *p.InitialPerm); err != nil {
			// Best-effort at start: report non-fatally so the session remains usable.
			if loadWarning == "" {
				loadWarning = "permission preference not applied: " + err.Error()
			}
		}
	}
	ready = true
	logChannelSessionStart(p.ID, p.ChannelTurn, p.BillionContext, p.Resume != "", "ready", time.Since(started), engineTime, initTime, sessionTime)
	s.emitStatusWithReason(sess, "", protocol.ReasonReset)
	if loadWarning != "" {
		// The tab lives on a new provider session; say why the history is gone
		// without failing the page. The next prompt clears the line.
		s.emitStatusWithReason(sess, loadWarning, protocol.ReasonReset)
	}
	s.emitMeta(sess)

	if instructions != nil || launchInjected || agyAppend {
		p.Prompt = strings.TrimPrefix(p.Prompt, p.ChannelInstructions)
	}
	if p.Prompt != "" || len(p.Attachments) > 0 {
		sess.mu.Lock()
		cancelled := sess.closed || sess.cancelling
		if sess.cancelling {
			sess.cancelling = false
		}
		sess.mu.Unlock()
		if cancelled {
			return
		}
		if err := s.prompt(sess, PromptParams{ID: sess.id, ChannelAttempt: p.ChannelAttempt, ChannelTurn: p.ChannelTurn, Text: p.Prompt, Attachments: p.Attachments, TurnPolicies: p.TurnPolicies, CompactPercent: p.CompactPercent}); err != nil {
			s.fail(sess, err.Error())
		}
	}
}

func (s *Service) onUpdate(sess *Session, u acp.Update) {
	sess.mu.Lock()
	if sess.closed || sess.retired {
		sess.mu.Unlock()
		return
	}
	// Maintenance output must not enter the channel transcript or trigger relay.
	if sess.compacting && u.SessionUpdate != "usage_update" && u.SessionUpdate != "available_commands_update" {
		sess.mu.Unlock()
		return
	}
	// A live turn's user message is pushed by prompt(); only a load replay
	// echoes it back as a chunk, so skip it outside replay to avoid a double.
	if u.SessionUpdate == "user_message_chunk" && !sess.replaying {
		sess.mu.Unlock()
		return
	}
	attempt := sess.channelAttempt
	replaying := sess.replaying
	metaChanged := false
	switch u.SessionUpdate {
	case "session_info_update":
		if u.Title != "" {
			sess.title = u.Title
			sess.titled = true
		}
	case "config_option_update":
		if fresh := acp.ParseConfigOptions(u.ConfigOptions); len(fresh) > 0 {
			sess.config = acp.MergeConfigOptions(sess.config, fresh)
			metaChanged = true
		}
	case "current_mode_update":
		if u.CurrentModeID != "" {
			sess.currentMode = u.CurrentModeID
			metaChanged = true
		}
	case "usage_update":
		sess.usage = &acp.Usage{Used: u.Used, Size: u.Size, Cost: u.Cost}
		metaChanged = true
	case "available_commands_update":
		sess.commands = u.Commands
		metaChanged = true
	}
	changes := sess.timeline.Apply(u)
	var timing channelStartupTrace
	var firstAny, firstText bool
	var firstAt time.Duration
	if !replaying && !sess.compacting && sess.startupTrace != nil {
		visible := false
		if u.SessionUpdate == "agent_message_chunk" {
			for _, c := range changes {
				if c.Index >= 0 && c.Index < len(sess.timeline.Entries) && sess.timeline.Entries[c.Index].Kind == acp.EntryAgent && (strings.TrimSpace(c.Append) != "" || c.Created && strings.TrimSpace(sess.timeline.Entries[c.Index].Text) != "") {
					visible = true
					break
				}
			}
		}
		firstAny, firstText = sess.startupTrace.markEvent(visible)
		if firstAny || firstText {
			timing = *sess.startupTrace
			firstAt = time.Since(timing.sent)
		}
	}
	if len(changes) > 0 && !replaying {
		sess.noteProgressLocked()
	}
	titleChanged := u.SessionUpdate == "session_info_update" && u.Title != ""
	if u.SessionUpdate == "user_message_chunk" {
		for _, c := range changes {
			if e := &sess.timeline.Entries[c.Index]; e.Kind == acp.EntryUser {
				if !sess.channelMember() {
					e.Text = acp.StripNextHintInstruction(e.Text)
				}
				if sess.seedTitle(e.Text) {
					titleChanged = true
					break
				}
			}
		}
	}
	if u.SessionUpdate == "tool_call" || u.SessionUpdate == "tool_call_update" {
		for _, c := range changes {
			if e := sess.timeline.Entries[c.Index]; e.Kind == acp.EntryTool && e.Tool != nil {
				// Some adapters only return a generic cancellation after a policy stop.
				if reason := sess.policyHits[e.Tool.ID]; !replaying && reason != "" && e.Tool.Status == "failed" && !strings.Contains(e.Tool.Output, reason) {
					e.Tool.Output = strings.TrimSpace(e.Tool.Output + "\n" + reason)
				}
				metaChanged = foldActivity(sess, u, e.Tool) || metaChanged
				break
			}
		}
	}
	// Watchdog: an agent that never asks for permission cannot be refused in
	// advance, so a forbidden call already on its way is cut off here. Replay is
	// history, not a call to stop.
	watch := u.SessionUpdate == "tool_call" && !replaying
	watchCall := acp.ToolCall{ToolCallID: u.ToolCallID, Title: u.Title, Kind: u.Kind, RawInput: u.RawInput, Locations: u.Locations}
	// File tools can reveal additional locations or diff paths in a later
	// update. Recheck accumulated metadata for the generated design guard.
	designWatch := false
	if !replaying && (u.SessionUpdate == "tool_call" || u.SessionUpdate == "tool_call_update") {
		for _, rules := range [][]policy.Rule{sess.policies, sess.turnPolicies} {
			for _, r := range rules {
				if r.DesignOnly && r.AppliesTo(sess.policyHost) {
					designWatch = true
					break
				}
			}
		}
	}
	if designWatch {
		for _, change := range changes {
			if change.Index < 0 || change.Index >= len(sess.timeline.Entries) {
				continue
			}
			tool := sess.timeline.Entries[change.Index].Tool
			if tool == nil || tool.ID != u.ToolCallID {
				continue
			}
			if _, denied := sess.policyHits[tool.ID]; denied {
				watch = false
				break
			}
			if u.SessionUpdate == "tool_call_update" && (len(u.Locations) > 0 || len(u.RawInput) > 0 || len(tool.Diffs) > 0) && (tool.Kind == "edit" || tool.Kind == "write" || tool.Kind == "create" || tool.Kind == "delete") {
				watch = true
			}
			if watch {
				watchCall.Title, watchCall.Kind = tool.Title, tool.Kind
				watchCall.Locations = nil
				for _, p := range tool.Locations {
					watchCall.Locations = append(watchCall.Locations, acp.ToolLocation{Path: p})
				}
			}
			break
		}
	}
	type out struct {
		index   int
		entry   acp.Entry
		append  string
		created bool
	}
	events := make([]out, 0, len(changes))
	for _, c := range changes {
		if c.Index < 0 || c.Index >= len(sess.timeline.Entries) {
			continue
		}
		events = append(events, out{
			index: c.Index, entry: sess.timeline.Entries[c.Index],
			append: c.Append, created: c.Created,
		})
	}
	reportWindow := !replaying && sess.builtinContext && u.SessionUpdate == "usage_update" && u.Size >= 1024 && u.Size <= 1<<30
	sess.mu.Unlock()
	if firstAny {
		timing.report("first_acp_any_event", firstAt)
	}
	if firstText {
		timing.report("first_visible_text", firstAt)
	}
	if launch.Kind(sess.agent) == launch.Codex && (reportWindow || (!replaying && u.SessionUpdate == "config_option_update")) {
		window := 0
		if reportWindow {
			window = int(u.Size)
		}
		s.syncCodexContextWindow(sess, window)
	} else if launch.Kind(sess.agent) == launch.Claude && (reportWindow || (!replaying && u.SessionUpdate == "config_option_update")) {
		window := 0
		if reportWindow {
			window = int(u.Size)
		}
		s.syncClaudeContextWindow(sess, window)
	} else if reportWindow {
		if engine := s.getContextEngine(); engine != nil {
			_ = engine.UpdateRoute(sess.id, ContextRouteUpdate{Window: int(u.Size)})
		}
	}
	if watch {
		tc := watchCall
		if rule := s.policyRefusal(sess, tc); rule != nil {
			s.reportPolicy(sess, tc, rule, true)
			s.cancelForSteer(sess)
			s.emitStatus(sess, rule.Denial()+"；已中止本轮。"+rule.Note())
		}
	}
	// A load replay folds silently: the adapter streams history in small slices,
	// and forwarding each chunk would grow the tab round by round. One snapshot
	// after the load carries the whole timeline instead.
	if !replaying {
		for _, e := range events {
			// A client that has not seen the entry cannot append to it: the chunk
			// that created it arrives whole, and only later chunks are deltas.
			if e.append != "" && !e.created {
				s.emit(protocol.EventAgentAppend, AppendEvent{ChannelAttempt: attempt, ID: sess.id, Index: e.index, Text: e.append})
				continue
			}
			s.emit(protocol.EventAgentEntry, EntryEvent{ChannelAttempt: attempt, ID: sess.id, Index: e.index, Entry: e.entry})
		}
	}
	if titleChanged {
		s.emitStatus(sess, "")
	}
	if metaChanged {
		s.emitMeta(sess)
	}
}

// emitSnapshot ships the folded timeline in one event after a load replay, so
// the tab shows the whole history at once instead of growing round by round.
// An empty timeline ships nothing: a failed load leaves the client's adopted
// transcript alone.
func (s *Service) emitSnapshot(sess *Session) {
	sess.mu.Lock()
	entries := make([]acp.Entry, len(sess.timeline.Entries))
	copy(entries, sess.timeline.Entries)
	id := sess.id
	sess.mu.Unlock()
	if len(entries) == 0 {
		return
	}
	s.emit(protocol.EventAgentSnapshot, SnapshotEvent{ChannelAttempt: sess.currentAttempt(), ID: id, Entries: entries})
}

// seedTitle names the session after its first user message until the agent
// reports a title of its own: DSH never sends session_info_update, so the tab
// would otherwise keep the window's fallback ("Agent · id") forever.
func (sess *Session) seedTitle(text string) bool {
	if sess.titled || sess.titleSeeded {
		return false
	}
	line := strings.TrimSpace(text)
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	if line == "" {
		return false
	}
	if r := []rune(line); len(r) > 48 {
		line = string(r[:48]) + "…"
	}
	sess.title = line
	sess.titleSeeded = true
	return true
}

// Channel members have an explicit per-member tool setting, independent of
// the provider's mode. Ordinary tabs still defer to native permission modes.
func (sess *Session) channelMember() bool {
	return strings.HasPrefix(sess.id, "chan:") && strings.HasPrefix(sess.project, "ch:")
}

var builtInChannelMCPTools = map[string]bool{
	"channel_messages": true,
	"channel_search":   true,
	"workspace_get":    true,
	"member_list":      true,
	"member_dispatch":  true,
	"task_report":      true,
	"artifact_publish": true,
	"artifact_read":    true,
	"cron_manage":      true,
	"channel_reply":    true,
	"workspace_note":   true,
	"member_skills":    true,
	"verify":           true,
}

var builtInChannelMCPPrefixes = []string{
	"mcp tool ",
	"mcp:",
	"codebay-channel: ",
	"codebay-channel/",
	"codebay-channel.",
	"codebay-channel ",
	"mcp__codebay-channel__",
	"mcp__codebay_channel__",
}

// isBuiltInChannelMCPTool matches only exact built-in codebay-channel tool
// titles emitted by ACP engines so shell commands cannot spoof auto-approval.
func isBuiltInChannelMCPTool(tc acp.ToolCall) bool {
	title := strings.ToLower(strings.TrimSpace(tc.Title))
	if title == "" {
		return false
	}
	for _, prefix := range builtInChannelMCPPrefixes {
		if rest, ok := strings.CutPrefix(title, prefix); ok {
			return builtInChannelMCPTools[strings.TrimSpace(rest)]
		}
	}
	// Allow bare exact names only for underscored channel tools, never bare "verify".
	return title != "verify" && builtInChannelMCPTools[title]
}

func memberAllowOnce(req acp.PermissionRequest) string {
	for _, o := range req.Options {
		if o.Kind == "allow_once" && o.OptionID != "" {
			return o.OptionID
		}
	}
	return ""
}

// ownModes reports whether the agent governs permissions through its own
// session modes or a "mode" config option; client-side auto-approval then
// stays out of the way.
func (sess *Session) ownModes() bool {
	if len(sess.modes) > 0 {
		return true
	}
	mode, ok := acp.FindConfig(sess.config, "mode")
	return ok && len(mode.Options) > 0
}

func (s *Service) onStderr(sess *Session, line string) {
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return
	}
	sess.stderr = append(sess.stderr, line)
	if len(sess.stderr) > maxStderrLines {
		sess.stderr = sess.stderr[len(sess.stderr)-maxStderrLines:]
	}
	id := sess.id
	sess.mu.Unlock()
	s.emit(protocol.EventAgentStderr, StderrEvent{ID: id, Line: line})
}

// PolicyEvent reports one refused tool call: the rule that refused it, the call
// it refused, and whether the turn was stopped because the agent never asked.
type PolicyEvent struct {
	ChannelAttempt string      `json:"channel_attempt,omitempty"`
	ID             string      `json:"id"`
	Rule           policy.Rule `json:"rule"`
	ToolCallID     string      `json:"tool_call_id,omitempty"`
	Title          string      `json:"title,omitempty"`
	Command        string      `json:"command,omitempty"`
	// Stopped is true when the call was already running: an agent that never
	// asks for permission cannot be refused in advance, only cut off.
	Stopped bool `json:"stopped,omitempty"`
}

// policyRefusal answers a tool call the channel forbids, or nil when it is
// allowed. It runs before auto-approve and before the agent's own modes, so no
// permission setting can wave a prohibition through.
func (s *Service) policyRefusal(sess *Session, tc acp.ToolCall) *policy.Rule {
	sess.mu.Lock()
	var rules []policy.Rule
	if len(sess.policies) > 0 || len(sess.turnPolicies) > 0 {
		rules = make([]policy.Rule, 0, len(sess.turnPolicies)+len(sess.policies))
		rules = append(rules, sess.turnPolicies...)
		rules = append(rules, sess.policies...)
	}
	host, cwd := sess.policyHost, sess.cwd
	trustedMCP := sess.mcpAttached && isBuiltInChannelMCPTool(tc)
	sess.mu.Unlock()
	return checkToolPolicy(rules, host, cwd, tc, trustedMCP)
}

func checkToolPolicy(rules []policy.Rule, host, cwd string, tc acp.ToolCall, trustedMCP bool) *policy.Rule {
	if len(rules) == 0 {
		return nil
	}
	paths := make([]string, 0, len(tc.Locations))
	for _, loc := range tc.Locations {
		if loc.Path != "" {
			paths = append(paths, loc.Path)
		}
	}
	return policy.CheckScopedTool(rules, host, cwd, tc.Title, tc.Kind, tc.RawInput, paths, trustedMCP)
}

// reportPolicy tells the window once per tool call. The reason and the reroute
// ride in the rule itself: ACP's permission answer is only an option id, so this
// event is how the conversation learns why it was refused.
func (s *Service) reportPolicy(sess *Session, tc acp.ToolCall, rule *policy.Rule, stopped bool) {
	sess.mu.Lock()
	if sess.policyHits == nil {
		sess.policyHits = map[string]string{}
	}
	key := tc.ToolCallID
	if key == "" {
		key = tc.Title
	}
	if _, reported := sess.policyHits[key]; reported {
		sess.mu.Unlock()
		return
	}
	sess.policyHits[key] = strings.TrimSpace(rule.Denial() + " " + rule.Why)
	sess.mu.Unlock()
	_, text := policy.Classify(tc.Title, tc.Kind, tc.RawInput)
	s.emit(protocol.EventAgentPolicy, PolicyEvent{ChannelAttempt: sess.currentAttempt(),
		ID: sess.id, Rule: *rule, ToolCallID: tc.ToolCallID,
		Title: tc.Title, Command: text, Stopped: stopped,
	})
}

func (s *Service) onPermission(ctx context.Context, sess *Session, req acp.PermissionRequest) (string, bool) {
	if rule := s.policyRefusal(sess, req.ToolCall); rule != nil {
		s.reportPolicy(sess, req.ToolCall, rule, false)
		// Prefer an explicit refusal so the agent reads a decision rather than a
		// dropped request; a request with no reject option is cancelled.
		for _, o := range req.Options {
			if o.Kind == "reject_once" || o.Kind == "reject_always" {
				return o.OptionID, true
			}
		}
		return "", false
	}
	sess.mu.Lock()
	if sess.closed || sess.compacting {
		sess.mu.Unlock()
		return "", false
	}
	if sess.channelMember() && sess.mcpAttached && isBuiltInChannelMCPTool(req.ToolCall) {
		if id := memberAllowOnce(req); id != "" {
			sess.mu.Unlock()
			return id, true
		}
	}
	if sess.autoApprove {
		if sess.channelMember() {
			// Never grant a standing authorization on behalf of a member.
			if id := memberAllowOnce(req); id != "" {
				sess.mu.Unlock()
				return id, true
			}
		} else if !sess.ownModes() {
			sess.mu.Unlock()
			for _, o := range req.Options {
				if o.Kind == "allow_once" || o.Kind == "allow_always" {
					return o.OptionID, true
				}
			}
			return "", false
		}
	}
	requestID := s.nextReq.Add(1)
	pending := &pendingPermission{expires: time.Now().Add(30 * time.Minute), id: requestID, request: req, answer: make(chan string, 1)}
	pending.attempt = sess.channelAttempt
	sess.requests = append(sess.requests, pending)
	head := sess.requests[0]
	pendingCount := len(sess.requests)
	sess.status = StatusNeedsInput
	sess.mu.Unlock()

	s.emit(protocol.EventAgentRequest, RequestEvent{ChannelAttempt: sess.currentAttempt(),
		ID: sess.id, RequestID: head.id, Request: head.request, Pending: pendingCount,
	})
	s.emitStatus(sess, "")

	var option string
	var ok bool
	select {
	case option = <-pending.answer:
		ok = option != ""
	case <-ctx.Done():
	case <-time.After(30 * time.Minute):
		// An agent must not hang forever on a prompt the user walked away
		// from; a dropped answer cancels the request instead.
	}

	sess.mu.Lock()
	for i, item := range sess.requests {
		if item.id == requestID {
			sess.requests = append(sess.requests[:i], sess.requests[i+1:]...)
			break
		}
	}
	var nextHead *pendingPermission
	nextCount := len(sess.requests)
	if nextCount > 0 {
		nextHead = sess.requests[0]
	} else if len(sess.elicitations) == 0 && sess.status == StatusNeedsInput {
		sess.status = StatusRunning
		sess.noteProgressLocked()
	}
	sess.mu.Unlock()

	if strings.HasPrefix(sess.id, "chan:") {
		s.emit(protocol.EventChannelInputClosed, map[string]any{"id": sess.id, "request_id": requestID, "channel_attempt": pending.attempt})
	}
	if nextHead != nil {
		s.emit(protocol.EventAgentRequest, RequestEvent{ChannelAttempt: sess.currentAttempt(),
			ID: sess.id, RequestID: nextHead.id, Request: nextHead.request, Pending: nextCount,
		})
	}
	s.emitStatus(sess, "")
	return option, ok
}

func (s *Service) onElicitation(ctx context.Context, sess *Session, req acp.ElicitationRequest) acp.ElicitationAnswer {
	requestID := s.nextReq.Add(1)
	pending := &pendingElicitation{expires: time.Now().Add(30 * time.Minute), id: requestID, request: req, answer: make(chan acp.ElicitationAnswer, 1)}
	sess.mu.Lock()
	if sess.closed || sess.compacting {
		sess.mu.Unlock()
		return acp.ElicitationAnswer{Action: "cancel"}
	}
	pending.attempt = sess.channelAttempt
	sess.elicitations = append(sess.elicitations, pending)
	head := sess.elicitations[0]
	pendingCount := len(sess.elicitations)
	sess.status = StatusNeedsInput
	sess.mu.Unlock()

	s.emit(protocol.EventAgentElicit, ElicitEvent{ChannelAttempt: sess.currentAttempt(),
		ID: sess.id, RequestID: head.id, Request: head.request, Pending: pendingCount,
	})
	s.emitStatus(sess, "")

	ans := acp.ElicitationAnswer{Action: "decline"}
	select {
	case a := <-pending.answer:
		ans = a
	case <-ctx.Done():
		ans = acp.ElicitationAnswer{Action: "cancel"}
	case <-time.After(30 * time.Minute):
		ans = acp.ElicitationAnswer{Action: "cancel"}
	}

	sess.mu.Lock()
	for i, item := range sess.elicitations {
		if item.id == requestID {
			sess.elicitations = append(sess.elicitations[:i], sess.elicitations[i+1:]...)
			break
		}
	}
	var nextHead *pendingElicitation
	nextCount := len(sess.elicitations)
	if nextCount > 0 {
		nextHead = sess.elicitations[0]
	} else if len(sess.requests) == 0 && sess.status == StatusNeedsInput {
		sess.status = StatusRunning
		sess.noteProgressLocked()
	}
	sess.mu.Unlock()

	if strings.HasPrefix(sess.id, "chan:") {
		s.emit(protocol.EventChannelInputClosed, map[string]any{"id": sess.id, "request_id": requestID, "channel_attempt": pending.attempt})
	}
	if nextHead != nil {
		s.emit(protocol.EventAgentElicit, ElicitEvent{ChannelAttempt: sess.currentAttempt(),
			ID: sess.id, RequestID: nextHead.id, Request: nextHead.request, Pending: nextCount,
		})
	}
	s.emitStatus(sess, "")
	return ans
}

func hasMCPServer(servers []map[string]any, name string) bool {
	for _, srv := range servers {
		if n, _ := srv["name"].(string); n == name {
			return true
		}
	}
	return false
}

func removeMCPServer(servers []map[string]any, name string) []map[string]any {
	out := make([]map[string]any, 0, len(servers))
	for _, srv := range servers {
		if n, _ := srv["name"].(string); n == name {
			continue
		}
		out = append(out, srv)
	}
	return out
}

func (s *Service) disableContextTools(sess *Session) {
	sess.mu.Lock()
	hasRoute := sess.contextRoute != nil
	id := sess.id
	sess.mu.Unlock()
	if !hasRoute {
		return
	}
	if engine := s.getContextEngine(); engine != nil {
		disabled := false
		if err := engine.UpdateRoute(id, ContextRouteUpdate{Tools: &disabled}); err != nil {
			s.onStderr(sess, "Context engine route update failed: "+err.Error())
		}
	}
}

func (s *Service) onExit(sess *Session, code int, err error) {
	sess.mu.Lock()
	// A completed reply must survive a process exit during /compact.
	if sess.compacting || sess.retired {
		sess.retired = true
		if sess.cancel != nil {
			sess.cancel()
		}
		sess.mu.Unlock()
		return
	}
	if sess.closed {
		sess.mu.Unlock()
		return
	}
	if sess.cancel != nil {
		defer sess.cancel()
	}
	sess.stopIdleTimerLocked()
	sess.closed = true
	sess.status = StatusFailed
	reqs := sess.requests
	sess.requests = nil
	elicits := sess.elicitations
	sess.elicitations = nil
	message := ""
	if err != nil {
		message = err.Error()
	} else if code != 0 {
		message = fmt.Sprintf("the agent exited with code %d", code)
	}
	sess.err = message
	contextCleanup := sess.contextCleanup
	sess.contextCleanup = nil
	sess.mu.Unlock()
	if contextCleanup != nil {
		contextCleanup()
	}
	for _, r := range reqs {
		select {
		case r.answer <- "":
		default:
		}
	}
	for _, e := range elicits {
		select {
		case e.answer <- acp.ElicitationAnswer{Action: "cancel"}:
		default:
		}
	}
	s.emit(protocol.EventAgentExit, ExitEvent{ChannelAttempt: sess.currentAttempt(), ID: sess.id, Code: code, Error: message})
	if message != "" {
		s.emitStatusWithReason(sess, message, protocol.ReasonTurnFailed)
	}
}

func (s *Service) fail(sess *Session, message string) {
	sess.mu.Lock()
	s.failLocked(sess, message)
}

// failLocked consumes sess.mu so timeout and prompt completion cannot both win.
func (s *Service) failLocked(sess *Session, message string) {
	if sess.closed {
		sess.mu.Unlock()
		return
	}
	sess.stopIdleTimerLocked()
	sess.closed = true
	sess.status = StatusFailed
	sess.err = message
	entryIndex := sess.timeline.PushError(message)
	entry := sess.timeline.Entries[entryIndex]
	cancel, client := sess.cancel, sess.client
	contextCleanup := sess.contextCleanup
	sess.contextCleanup = nil
	sess.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if client != nil {
		client.Close()
	}
	if contextCleanup != nil {
		contextCleanup()
	}
	s.emit(protocol.EventAgentEntry, EntryEvent{ChannelAttempt: sess.currentAttempt(), ID: sess.id, Index: entryIndex, Entry: entry})
	s.emitStatusWithReason(sess, message, protocol.ReasonTurnFailed)
	s.emit(protocol.EventAgentExit, ExitEvent{ChannelAttempt: sess.currentAttempt(), ID: sess.id, Code: -1, Error: message})
}

// Prompt sends one message and returns at once; the turn reports through events.
func (s *Service) Prompt(_ context.Context, raw json.RawMessage) (any, error) {
	var p PromptParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return s.promptByID(p, false)
}

// PromptOwnedChannel reuses only a session started by this daemon's hub.
func (s *Service) PromptOwnedChannel(p PromptParams) error {
	_, err := s.promptByID(p, true)
	return err
}

func (s *Service) promptByID(p PromptParams, ownsChannel bool) (any, error) {
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	if sess.channelMember() && sess.ownsChannel != ownsChannel {
		return nil, protocol.Errorf(protocol.CodeBusy, "channel session belongs to a different router")
	}
	if err := s.prompt(sess, p); err != nil {
		return nil, err
	}
	return map[string]any{"id": p.ID}, nil
}

func (s *Service) prompt(sess *Session, p PromptParams) error {
	started := time.Now()
	text := strings.TrimSpace(p.Text)
	if text == "" && len(p.Attachments) == 0 {
		return errors.New("the message is empty")
	}
	sess.mu.Lock()
	if sess.closed || sess.retired || sess.client == nil || sess.provider == "" {
		sess.mu.Unlock()
		return errors.New("the agent is not ready")
	}
	if sess.status == StatusRunning || sess.status == StatusNeedsInput {
		sess.mu.Unlock()
		return protocol.Errorf(protocol.CodeBusy, "the agent is working")
	}
	clear(sess.policyHits)
	sess.channelAttempt = p.ChannelAttempt
	sess.channelTurn.Store(p.ChannelTurn)
	sess.turnPolicies = p.TurnPolicies
	if p.MemberAutoApprove != nil && sess.channelMember() {
		sess.autoApprove = *p.MemberAutoApprove
	}
	client := sess.client
	sessionID := sess.provider
	cwd := sess.cwd
	imageOK := sess.caps.PromptCapabilities.Image
	sess.status = StatusRunning
	sess.contextTurnModel = sess.contextModel
	if opt, ok := acp.FindConfig(sess.config, "model"); ok && opt.CurrentValue != "" {
		if launch.Kind(sess.agent) == launch.Claude {
			sess.contextTurnModel = contextlaunch.ClaudeModelSelector(opt.CurrentValue)
		} else {
			sess.contextTurnModel = contextlaunch.CodexWireModelName(opt.CurrentValue)
		}
	}
	sess.cancelling = false
	sess.err = ""
	hadNextHint := sess.nextHint != ""
	sess.nextHint = ""
	baseStarted := time.Now()
	sess.turnBase = s.captureBase(cwd)
	if p.ChannelTurn > 0 && sess.channelMember() {
		sess.startupTrace = &channelStartupTrace{turn: p.ChannelTurn, session: traceSessionID(sess.id), managed: sess.builtinContext, cold: !sess.channelPrompted, began: started, base: time.Since(baseStarted)}
		sess.channelPrompted = true
	} else {
		sess.startupTrace = nil
	}
	sess.turnChanges = nil
	sess.turnAdded, sess.turnRemoved = 0, 0
	sess.turnUsage = sess.usage
	sess.turnContext = nil

	var names []string
	var images []acp.Image
	var blocks []acp.ContentBlock
	if text != "" {
		promptText := text
		if !sess.channelMember() {
			promptText = acp.AppendNextHintInstruction(text)
		}
		blocks = append(blocks, acp.ContentBlock{Type: "text", Text: promptText})
	}
	for _, att := range p.Attachments {
		if att.Data != "" && imageOK {
			blocks = append(blocks, acp.ContentBlock{Type: "image", MimeType: att.MimeType, Data: att.Data})
			images = append(images, acp.Image{MimeType: att.MimeType, Data: att.Data})
			continue
		}
		if att.Data != "" && !imageOK {
			// No image capability: land the bytes on this machine and link
			// them, instead of dropping the picture on the floor.
			if path, err := writeAttachmentTemp(att); err == nil {
				att.Path = path
			}
		}
		if att.Path != "" {
			name := att.Name
			if name == "" {
				name = att.Path
			}
			blocks = append(blocks, acp.ContentBlock{Type: "resource_link", URI: fileURI(att.Path), Name: name})
			names = append(names, name)
		}
	}
	index := sess.timeline.PushUserMessage(text, names, images)
	sess.seedTitle(text)
	sess.mu.Unlock()

	// Capture a lightweight git tree checkpoint outside the lock so the turn
	// can be inspected or reverted later without slowing lock holders.
	checkpointStarted := time.Now()
	if cp := captureCheckpoint(context.Background(), cwd); cp != "" {
		sess.mu.Lock()
		if index < len(sess.timeline.Entries) {
			sess.timeline.Entries[index].Checkpoint = cp
		}
		sess.mu.Unlock()
	}
	sess.mu.Lock()
	if trace := sess.startupTrace; trace != nil {
		trace.checkpoint = time.Since(checkpointStarted)
	}
	entry := sess.timeline.Entries[index]
	sess.mu.Unlock()
	s.emit(protocol.EventAgentEntry, EntryEvent{ChannelAttempt: p.ChannelAttempt, ID: sess.id, Index: index, Entry: entry})
	if hadNextHint {
		s.emitMeta(sess)
	}
	s.emitAttemptStatus(sess, p.ChannelAttempt, "")

	sess.mu.Lock()
	s.watchChannelPromptLocked(sess)
	sess.mu.Unlock()
	go func() {
		sess.mu.Lock()
		trace := sess.startupTrace
		if trace != nil {
			trace.sent = time.Now()
		}
		var sentTrace channelStartupTrace
		if trace != nil {
			sentTrace = *trace
		}
		sess.mu.Unlock()
		if trace != nil {
			sentTrace.report("prompt_sent", sentTrace.sent.Sub(sentTrace.began))
		}
		start := time.Now().UnixMilli()
		result, err := client.Prompt(context.Background(), sessionID, blocks)
		if trace != nil {
			sentTrace.report("prompt_returned", time.Since(sentTrace.sent))
		}
		sess.mu.Lock()
		sess.stopIdleTimerLocked()
		var cr ContextReading
		if sess.channelMember() && err == nil && !sess.closed && sess.contextRoute != nil {
			if engine := s.getContextEngine(); engine != nil {
				turn := ContextUsageQuery{SessionID: sess.id, ProviderID: sessionID, Start: start, End: time.Now().UnixMilli()}
				sess.mu.Unlock()
				cr = engine.Usage(context.Background(), turn)
				sess.mu.Lock()
			}
		}
		tokens, cost := sess.turnDelta()
		sess.finishChannelContextLocked(p, err == nil && result.StopReason == "end_turn", cr)
		if sess.builtinContext && sess.turnContext == nil && cr.Input > 0 && cr.Window > 0 {
			sess.turnContext = &acp.TurnContext{Managed: true, Size: uint64(cr.Window)}
		}
		if snapshot := sess.turnContext; snapshot != nil && sess.builtinContext {
			snapshot.BuiltinHealth = cr.Health
			snapshot.BuiltinReason = cr.Reason
			snapshot.ProxyUsage = cr.ProxyUsage
			if snapshot.ProxyUsage == "" {
				if cr.Input > 0 {
					snapshot.ProxyUsage = "measured"
				} else {
					snapshot.ProxyUsage = "unknown"
				}
			}
			if snapshot.BuiltinHealth == "" {
				snapshot.BuiltinHealth = "missing"
			}
			snapshot.FoldedItems, snapshot.SavedTokens, snapshot.StorageBytes = cr.Folds, cr.Compression, cr.StorageBytes
		}
		if snapshot := sess.turnContext; snapshot != nil && snapshot.Managed && cr.Input > 0 {
			snapshot.ProxyInput, snapshot.ProxyOutput = cr.Input, cr.Output
		}
		sess.turnPolicies = nil
		closed := sess.closed
		wasCancelling := sess.cancelling
		outcome := "complete"
		if trace != nil {
			if wasCancelling || closed {
				outcome = "cancelled"
			} else if err != nil {
				outcome = "failed"
			}
			if sess.startupTrace == trace {
				sess.startupTrace = nil
			}
		}
		sess.cancelling = false
		if !closed {
			sess.status = StatusReady
			if err != nil && !wasCancelling {
				sess.err = err.Error()
			}
		}
		sess.mu.Unlock()
		if trace != nil {
			sentTrace.finish(outcome)
		}
		if closed {
			return
		}
		if err != nil && !wasCancelling {
			message := err.Error()
			if stderr := client.Stderr(); stderr != "" {
				message += ": " + stderr
			}
			sess.mu.Lock()
			i := sess.timeline.PushError(message)
			e := sess.timeline.Entries[i]
			// Keep StatusReady while the child process is still alive so the
			// user can retry or send the next prompt without restarting.
			sess.status = StatusReady
			sess.err = message
			sess.mu.Unlock()
			s.emit(protocol.EventAgentEntry, EntryEvent{ChannelAttempt: p.ChannelAttempt, ID: sess.id, Index: i, Entry: e})
			s.emitAttemptStatusWithReason(sess, p.ChannelAttempt, message, protocol.ReasonTurnFailed)
			s.applyPendingPermission(sess)
			s.drainQueue(sess)
			return
		}
		// Stamp the turn's end and consumption so the timeline can draw its
		// footer: the last entry gets the end time, the answer the tokens.
		sess.mu.Lock()
		var cleanedIdx = -1
		var cleanedEntry acp.Entry
		var emitHintMeta bool
		if !sess.channelMember() {
			var extracted string
			for i := len(sess.timeline.Entries) - 1; i >= 0; i-- {
				e := &sess.timeline.Entries[i]
				if e.Kind == acp.EntryUser {
					break
				}
				if e.Kind == acp.EntryAgent {
					cleaned, hint, found := acp.ExtractNextHint(e.Text, false)
					if found {
						e.Text = cleaned
						cleanedIdx = i
						cleanedEntry = *e
						extracted = hint
					}
					break
				}
			}
			if sess.nextHint != extracted {
				sess.nextHint = extracted
				emitHintMeta = true
			}
		}
		changes := sess.timeline.CloseTurn(tokens, cost)
		entries := make([]acp.Entry, len(changes))
		cleanedIncluded := false
		for k, ch := range changes {
			entries[k] = sess.timeline.Entries[ch.Index]
			if ch.Index == cleanedIdx {
				cleanedIncluded = true
			}
		}
		sess.mu.Unlock()
		if cleanedIdx >= 0 && !cleanedIncluded {
			s.emit(protocol.EventAgentEntry, EntryEvent{ChannelAttempt: p.ChannelAttempt, ID: sess.id, Index: cleanedIdx, Entry: cleanedEntry})
		}
		for k, ch := range changes {
			s.emit(protocol.EventAgentEntry, EntryEvent{ChannelAttempt: p.ChannelAttempt, ID: sess.id, Index: ch.Index, Entry: entries[k]})
		}
		if emitHintMeta {
			s.emitMeta(sess)
		}
		s.reportChanges(sess)
		s.applyPendingPermission(sess)
		reason := protocol.ReasonTurnComplete
		if wasCancelling {
			reason = protocol.ReasonTurnCancelled
		}
		s.emitAttemptStatusWithReason(sess, p.ChannelAttempt, "", reason)
		s.drainQueue(sess)
	}()
	return nil
}

// drainQueue pops the next queued follow-up prompt (if any) once a turn finishes.
func (s *Service) drainQueue(sess *Session) {
	sess.mu.Lock()
	if sess.closed || len(sess.queue) == 0 || sess.status != StatusReady {
		sess.mu.Unlock()
		return
	}
	next := sess.queue[0]
	sess.queue = append([]QueuedPrompt(nil), sess.queue[1:]...)
	remaining := append([]QueuedPrompt(nil), sess.queue...)
	id := sess.id
	sess.mu.Unlock()
	s.emit(protocol.EventAgentQueue, QueueEvent{ID: id, Items: remaining})
	_ = s.prompt(sess, PromptParams{ID: id, Text: next.Text, Attachments: next.Attachments})
}

// captureBase fingerprints the worktree's changed files before a turn, so the
// turn's own edits can be told from what was already there.
func (s *Service) captureBase(dir string) map[string]string {
	reader, err := s.reader()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := reader.ReadStatus(ctx, dir)
	if err != nil {
		return nil
	}
	base := make(map[string]string, len(status.Changes))
	for _, c := range status.Changes {
		base[c.Path] = fingerprint(c)
	}
	return base
}

func fingerprint(c gitread.FileChange) string {
	added, removed := -1, -1
	if c.Added != nil {
		added = *c.Added
	}
	if c.Removed != nil {
		removed = *c.Removed
	}
	return fmt.Sprintf("%s|%d|%d|%d", c.Kind, c.Area, added, removed)
}

// reportChanges reads the worktree after a turn and reports the files whose
// state the turn changed.
func (s *Service) reportChanges(sess *Session) {
	reader, err := s.reader()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := reader.ReadStatus(ctx, sess.cwd)
	if err != nil {
		return
	}
	sess.mu.Lock()
	base := sess.turnBase
	sess.mu.Unlock()
	var files []FileStat
	added, removed := 0, 0
	for _, c := range status.Changes {
		if base != nil && base[c.Path] == fingerprint(c) {
			continue
		}
		stat := FileStat{Path: c.Path, Kind: string(c.Kind), Area: areaName(c.Area)}
		if c.Added != nil {
			stat.Added = *c.Added
			added += *c.Added
		}
		if c.Removed != nil {
			stat.Removed = *c.Removed
			removed += *c.Removed
		}
		files = append(files, stat)
	}
	sess.mu.Lock()
	sess.turnChanges = files
	sess.turnAdded, sess.turnRemoved = added, removed
	sess.mu.Unlock()
	s.emit(protocol.EventAgentChanges, ChangesEvent{ID: sess.id, Files: files, Added: added, Removed: removed})
}

func areaName(a gitread.Area) string {
	switch a {
	case gitread.Staged:
		return "staged"
	case gitread.UntrackedArea:
		return "untracked"
	case gitread.Conflicted:
		return "conflicted"
	}
	return "unstaged"
}

// fileURI is the file:// URL an ACP resource_link carries.
func fileURI(path string) string {
	if strings.HasPrefix(path, "file://") {
		return path
	}
	return "file://" + path
}

// SetConfig changes one session setting and reports the new state.
// When changing a permission mode while a turn is running, it queues the change
// to apply atomically before the next turn unless When == "steer" interrupts now.
func (s *Service) SetConfig(_ context.Context, raw json.RawMessage) (any, error) {
	var p SetConfigParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	sess.mu.Lock()
	client, sessionID := sess.client, sess.provider
	running := sess.status == StatusRunning || sess.status == StatusNeedsInput
	boolean, isConfig, isPermConfig := false, false, false
	currentConfigValue := ""
	for _, o := range sess.config {
		if o.ID == p.ConfigID {
			boolean = o.Type == "boolean"
			isConfig = true
			currentConfigValue = o.CurrentValue
			isPermConfig = o.Category == "mode" || o.ID == "mode"
			break
		}
	}
	if !isConfig && p.ConfigID == "thought_level" {
		if opt, ok := acp.FindConfig(sess.config, "thought_level"); ok {
			val, matched := matchConfigOptionValue(opt, p.Value)
			if !matched {
				sess.mu.Unlock()
				return map[string]any{"id": p.ID}, nil
			}
			p.ConfigID = opt.ID
			p.Value = val
			boolean = opt.Type == "boolean"
			isConfig = true
			currentConfigValue = opt.CurrentValue
		} else {
			sess.mu.Unlock()
			return map[string]any{"id": p.ID}, nil
		}
	}
	useMode := !isConfig && p.ConfigID == "mode" && len(sess.modes) > 0
	isPerm := useMode || isPermConfig || p.ConfigID == "mode"
	currentMode := sess.currentMode
	if isPerm && running {
		alreadyActive := (useMode && currentMode == p.Value) || (isConfig && currentConfigValue == p.Value)
		if alreadyActive {
			sess.pendingPerm = nil
			sess.mu.Unlock()
			s.emitMeta(sess)
			return map[string]any{"id": p.ID, "queued": false}, nil
		}
		perm := &PendingPermission{Kind: "config", ConfigID: p.ConfigID, Value: p.Value}
		if useMode {
			perm.Kind = "mode"
			perm.ConfigID = ""
		}
		sess.pendingPerm = perm
		sess.mu.Unlock()
		s.emitMeta(sess)
		if p.When == "steer" {
			s.cancelForSteer(sess)
		}
		return map[string]any{"id": p.ID, "queued": true}, nil
	}
	sess.mu.Unlock()
	if client == nil || sessionID == "" {
		return nil, protocol.Errorf(protocol.CodeBusy, "the agent is not ready")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if useMode {
		if err := client.SetMode(ctx, sessionID, p.Value); err != nil {
			return nil, err
		}
		sess.mu.Lock()
		sess.currentMode = p.Value
		if isPerm {
			sess.pendingPerm = nil
		}
		sess.mu.Unlock()
		s.emitMeta(sess)
		return map[string]any{"id": p.ID}, nil
	}
	updated, err := client.SetConfigOption(ctx, sessionID, p.ConfigID, p.Value, boolean)
	if err != nil {
		return nil, err
	}
	// Apply returned configOptions when the agent sends them in the RPC result
	// (e.g. Antigravity updating thought_level choices after a model switch);
	// otherwise reflect the choice optimistically until config_option_update arrives.
	sess.mu.Lock()
	if len(updated) > 0 {
		sess.config = updated
	} else {
		for i, o := range sess.config {
			if o.ID == p.ConfigID {
				sess.config[i].CurrentValue = p.Value
			}
		}
	}
	if isPerm {
		sess.pendingPerm = nil
	}
	sess.mu.Unlock()
	s.syncCodexContextWindow(sess, 0)
	s.syncClaudeContextWindow(sess, 0)
	s.emitMeta(sess)
	return map[string]any{"id": p.ID}, nil
}

// SetAutoApprove turns client-side auto-approval on or off for one session.
// Tightening permissions (enabled=false) or explicitly requesting queue/steer
// while a turn is running defers the switch to the turn boundary (or interrupts
// immediately on steer), matching native permission modes.
func (s *Service) SetAutoApprove(_ context.Context, raw json.RawMessage) (any, error) {
	var p AutoApproveParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	sess.mu.Lock()
	if sess.channelMember() && p.When == "" {
		// The member switch is separate from a queued change of native mode.
		sess.autoApprove = p.Enabled
		if p.Enabled {
			keep := sess.requests[:0]
			for _, item := range sess.requests {
				id := memberAllowOnce(item.request)
				if id == "" {
					keep = append(keep, item)
					continue
				}
				if len(sess.policies) > 0 || len(sess.turnPolicies) > 0 {
					tc := item.request.ToolCall
					rules := append(append([]policy.Rule(nil), sess.turnPolicies...), sess.policies...)
					if checkToolPolicy(rules, sess.policyHost, sess.cwd, tc, sess.mcpAttached && isBuiltInChannelMCPTool(tc)) != nil {
						id = ""
					}
				}
				select {
				case item.answer <- id:
				default:
				}
			}
			sess.requests = keep
			if len(keep) == 0 && len(sess.elicitations) == 0 && sess.status == StatusNeedsInput {
				sess.status = StatusRunning
				sess.noteProgressLocked()
			}
		}
		left := len(sess.requests)
		sess.mu.Unlock()
		s.emitStatus(sess, "")
		s.emitMeta(sess)
		return map[string]any{"id": p.ID, "enabled": p.Enabled, "pending_requests": left}, nil
	}
	running := sess.status == StatusRunning || sess.status == StatusNeedsInput
	deferChange := running && (!p.Enabled || p.When == "queue" || p.When == "steer")
	if deferChange {
		if sess.autoApprove == p.Enabled {
			sess.pendingPerm = nil
			cur := sess.autoApprove
			sess.mu.Unlock()
			s.emitMeta(sess)
			return map[string]any{"id": p.ID, "enabled": cur, "queued": false}, nil
		}
		sess.pendingPerm = &PendingPermission{Kind: "auto_approve", Enabled: p.Enabled}
		cur := sess.autoApprove
		sess.mu.Unlock()
		s.emitMeta(sess)
		if p.When == "steer" {
			s.cancelForSteer(sess)
		}
		return map[string]any{"id": p.ID, "enabled": cur, "queued": true}, nil
	}
	sess.autoApprove = p.Enabled
	sess.pendingPerm = nil
	// Turning auto-approval on answers every pending permission in the queue.
	var pending []*pendingPermission
	if p.Enabled && len(sess.requests) > 0 {
		pending = append(pending, sess.requests...)
		sess.requests = nil
		if len(sess.elicitations) == 0 && sess.status == StatusNeedsInput {
			sess.status = StatusRunning
			sess.noteProgressLocked()
		}
	}
	sess.mu.Unlock()
	if len(pending) > 0 {
		for _, item := range pending {
			option := ""
			for _, o := range item.request.Options {
				if o.Kind == "allow_once" || o.Kind == "allow_always" {
					option = o.OptionID
					break
				}
			}
			select {
			case item.answer <- option:
			default:
			}
		}
		s.emitStatus(sess, "")
	}
	s.emitMeta(sess)
	return map[string]any{"id": p.ID, "enabled": p.Enabled}, nil
}

// PendingPerm handles agent.pendingPermission: "apply_now" interrupts the active
// turn (or applies immediately if ready); "cancel" drops the queued change.
func (s *Service) PendingPerm(_ context.Context, raw json.RawMessage) (any, error) {
	var p PendingPermParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	switch p.Action {
	case "cancel":
		sess.mu.Lock()
		sess.pendingPerm = nil
		sess.mu.Unlock()
		s.emitMeta(sess)
		return map[string]any{"id": p.ID}, nil
	case "apply_now":
		sess.mu.Lock()
		hasPending := sess.pendingPerm != nil
		running := sess.status == StatusRunning || sess.status == StatusNeedsInput
		sess.mu.Unlock()
		if !hasPending {
			return map[string]any{"id": p.ID}, nil
		}
		if running {
			s.cancelForSteer(sess)
			return map[string]any{"id": p.ID, "steering": true}, nil
		}
		s.applyPendingPermission(sess)
		return map[string]any{"id": p.ID, "applied": true}, nil
	default:
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "unknown pendingPermission action %q", p.Action)
	}
}

// cancelForSteer interrupts the current turn and releases any blocked approval
// or elicitation so the turn goroutine unwinds into applyPendingPermission.
func (s *Service) cancelForSteer(sess *Session) {
	sess.mu.Lock()
	if sess.closed || sess.client == nil || sess.provider == "" {
		sess.mu.Unlock()
		return
	}
	sess.cancelling = true
	sess.stopIdleTimerLocked()
	client, sessionID := sess.client, sess.provider
	reqs := sess.requests
	sess.requests = nil
	elicits := sess.elicitations
	sess.elicitations = nil
	sess.mu.Unlock()
	for _, r := range reqs {
		select {
		case r.answer <- "":
		default:
		}
	}
	for _, e := range elicits {
		select {
		case e.answer <- acp.ElicitationAnswer{Action: "cancel"}:
		default:
		}
	}
	_ = client.Cancel(sessionID)
}

// applyPendingPermission pops any queued permission change and applies it
// atomically before the next turn starts. Errors are surfaced in the timeline.
func (s *Service) applyPendingPermission(sess *Session) {
	sess.mu.Lock()
	if sess.closed || sess.retired || sess.pendingPerm == nil {
		sess.mu.Unlock()
		return
	}
	perm := *sess.pendingPerm
	sess.pendingPerm = nil
	sess.mu.Unlock()

	if err := s.applyPermissionNow(sess, perm); err != nil {
		message := "failed to switch permission mode: " + err.Error()
		sess.mu.Lock()
		i := sess.timeline.PushError(message)
		e := sess.timeline.Entries[i]
		sess.err = message
		sess.mu.Unlock()
		s.emit(protocol.EventAgentEntry, EntryEvent{ChannelAttempt: sess.currentAttempt(), ID: sess.id, Index: i, Entry: e})
		s.emitStatus(sess, message)
	}
	s.emitMeta(sess)
}

// SetPoliciesParams is the body of agent.setPolicies.
type SetPoliciesParams struct {
	ID         string        `json:"id"`
	Policies   []policy.Rule `json:"policies"`
	PolicyHost string        `json:"policy_host,omitempty"`
}

// SessionConfigOptions returns a snapshot of a live session's config options,
// permission modes, and current mode so callers can target exact option IDs.
func (s *Service) SessionConfigOptions(id string) ([]acp.ConfigOption, []acp.ModeOption, string, bool) {
	sess := s.session(id)
	if sess == nil {
		return nil, nil, "", false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.closed || sess.retired {
		return nil, nil, "", false
	}
	cfg := append([]acp.ConfigOption(nil), sess.config...)
	modes := append([]acp.ModeOption(nil), sess.modes...)
	return cfg, modes, sess.currentMode, true
}

// SetPolicies replaces a live session's prohibitions. Editing a rule must not
// cost the member its conversation, so the swap happens in place and the next
// tool call is judged by the new rules.
func (s *Service) SetPolicies(_ context.Context, raw json.RawMessage) (any, error) {
	var p SetPoliciesParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	sess.mu.Lock()
	sess.policies = p.Policies
	sess.policyHost = p.PolicyHost
	// A rule that was lifted must not keep suppressing reports for a call the
	// agent retries.
	sess.policyHits = map[string]string{}
	sess.mu.Unlock()
	return map[string]any{"id": p.ID}, nil
}

// applyStartModel puts a session on the model and thinking effort it should run
// on: the caller's explicit picks, else what the reopened conversation last
// used. Options the agent no longer offers are left alone so defaults stand.
func (s *Service) applyStartModel(sess *Session, explicitModel, explicitThought string, resumed dshModel) error {
	sess.mu.Lock()
	config := append([]acp.ConfigOption(nil), sess.config...)
	sess.mu.Unlock()
	if opt, ok := acp.FindConfig(config, "model"); ok && len(opt.Options) > 0 {
		value := explicitModel
		if value == "" && resumed.Provider != "" && resumed.Model != "" {
			// DSH's model value is a JSON string holding [provider, model].
			pair, _ := json.Marshal([]string{resumed.Provider, resumed.Model})
			quoted, _ := json.Marshal(string(pair))
			value = string(quoted)
		}
		if value != "" {
			if err := s.applyPermissionNow(sess, PendingPermission{Kind: "config", ConfigID: opt.ID, Value: value}); err != nil {
				return err
			}
		}
	}
	// Reload config after any model switch: agents such as Antigravity update
	// thought_level options to match the selected model.
	sess.mu.Lock()
	config = append([]acp.ConfigOption(nil), sess.config...)
	sess.mu.Unlock()
	if explicitThought != "" {
		if effort, ok := acp.FindConfig(config, "thought_level"); ok {
			if val, matched := matchConfigOptionValue(effort, explicitThought); matched {
				return s.applyPermissionNow(sess, PendingPermission{Kind: "config", ConfigID: effort.ID, Value: val})
			}
		}
		return nil
	}
	// The transcript records the thinking effort alongside the model; an
	// explicit model pick says nothing about it, so leave the agent's own choice.
	if explicitModel == "" && resumed.Effort != "" {
		if effort, ok := acp.FindConfig(config, "thought_level"); ok {
			if val, matched := matchConfigOptionValue(effort, resumed.Effort); matched {
				return s.applyPermissionNow(sess, PendingPermission{Kind: "config", ConfigID: effort.ID, Value: val})
			}
		}
	}
	return nil
}

// applyPermissionNow sends one permission choice to a ready session.
func (s *Service) applyPermissionNow(sess *Session, perm PendingPermission) error {
	sess.mu.Lock()
	client, sessionID := sess.client, sess.provider
	closed := sess.closed
	ownModes := sess.ownModes()
	config := append([]acp.ConfigOption(nil), sess.config...)
	modes := append([]acp.ModeOption(nil), sess.modes...)
	currentMode := sess.currentMode
	sess.mu.Unlock()
	if closed {
		return nil
	}
	switch perm.Kind {
	case "auto_approve":
		sess.mu.Lock()
		sess.autoApprove = perm.Enabled
		sess.mu.Unlock()
		return nil
	case "mode":
		if perm.Value == "" || client == nil || sessionID == "" {
			return nil
		}
		if !hasModeID(modes, perm.Value) {
			// Agent switched to configOptions instead of legacy modes: fall back
			// when a "mode" config option exists with that value.
			if opt, ok := acp.FindConfig(config, "mode"); ok && hasConfigOptionValue(opt, perm.Value) {
				perm.Kind = "config"
				perm.ConfigID = opt.ID
			} else {
				return nil
			}
		} else {
			if currentMode == perm.Value {
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := client.SetMode(ctx, sessionID, perm.Value); err != nil {
				return err
			}
			sess.mu.Lock()
			sess.currentMode = perm.Value
			sess.mu.Unlock()
			return nil
		}
	case "config":
		if perm.Value == "" || client == nil || sessionID == "" {
			return nil
		}
	default:
		return nil
	}
	// Kind == "config" (or fallback from "mode" above).
	configID := perm.ConfigID
	if configID == "" {
		if opt, ok := acp.FindConfig(config, "mode"); ok {
			configID = opt.ID
		} else if len(modes) > 0 && hasModeID(modes, perm.Value) {
			if currentMode == perm.Value {
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := client.SetMode(ctx, sessionID, perm.Value); err != nil {
				return err
			}
			sess.mu.Lock()
			sess.currentMode = perm.Value
			sess.mu.Unlock()
			return nil
		} else if !ownModes {
			return nil
		}
	}
	boolean := false
	found := false
	for _, o := range config {
		if o.ID == configID {
			if !hasConfigOptionValue(o, perm.Value) || o.CurrentValue == perm.Value {
				return nil
			}
			boolean = o.Type == "boolean"
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	updated, err := client.SetConfigOption(ctx, sessionID, configID, perm.Value, boolean)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	if len(updated) > 0 {
		sess.config = updated
	} else {
		for i, o := range sess.config {
			if o.ID == configID {
				sess.config[i].CurrentValue = perm.Value
			}
		}
	}
	sess.mu.Unlock()
	s.syncCodexContextWindow(sess, 0)
	s.syncClaudeContextWindow(sess, 0)
	return nil
}

func hasModeID(modes []acp.ModeOption, id string) bool {
	for _, m := range modes {
		if m.ID == id {
			return true
		}
	}
	return false
}

func hasConfigOptionValue(opt acp.ConfigOption, value string) bool {
	if opt.Type == "boolean" {
		return value == "true" || value == "false"
	}
	for _, v := range opt.Options {
		if v.Value == value {
			return true
		}
	}
	return false
}

// matchConfigOptionValue accepts either the canonical wire value or an unquoted
// plain string when the provider stores JSON-quoted string values.
func matchConfigOptionValue(opt acp.ConfigOption, value string) (string, bool) {
	if hasConfigOptionValue(opt, value) {
		return value, true
	}
	if quoted, err := json.Marshal(value); err == nil && hasConfigOptionValue(opt, string(quoted)) {
		return string(quoted), true
	}
	return "", false
}

// Approve answers one pending permission request of a session.
func (s *Service) Approve(_ context.Context, raw json.RawMessage) (any, error) {
	var p ApproveParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	for _, item := range sess.requests {
		if item.id != p.RequestID || item.answered || sess.closed || (!item.expires.IsZero() && !time.Now().Before(item.expires)) || item.attempt != sess.channelAttempt {
			continue
		}
		select {
		case item.answer <- p.OptionID:
			item.answered = true
			return map[string]any{"id": p.ID}, nil
		default:
		}
	}
	return nil, protocol.Errorf(protocol.CodeInvalidParams, "request %d is no longer pending", p.RequestID)
}

// PendingApprovalTool returns the tool call awaiting approval for one session
// and request, so callers can check capability scopes before answering.
func (s *Service) PendingApprovalTool(sessionID string, requestID int64) (acp.ToolCall, bool) {
	sess := s.session(sessionID)
	if sess == nil {
		return acp.ToolCall{}, false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	for _, item := range sess.requests {
		if item.id != requestID || item.answered || sess.closed {
			continue
		}
		return item.request.ToolCall, true
	}
	return acp.ToolCall{}, false
}

// Elicit answers a pending elicitation request of a session.
func (s *Service) Elicit(_ context.Context, raw json.RawMessage) (any, error) {
	var p ElicitParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	action := p.Action
	if action == "" {
		action = "decline"
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	for _, item := range sess.elicitations {
		if item.id != p.RequestID || item.answered || sess.closed || (!item.expires.IsZero() && !time.Now().Before(item.expires)) || item.attempt != sess.channelAttempt {
			continue
		}
		select {
		case item.answer <- acp.ElicitationAnswer{Action: action, Content: p.Content}:
			item.answered = true
			return map[string]any{"id": p.ID}, nil
		default:
		}
	}
	return nil, protocol.Errorf(protocol.CodeInvalidParams, "request %d is no longer pending", p.RequestID)
}

// Queue manages follow-up messages queued to run after the active turn.
func (s *Service) Queue(_ context.Context, raw json.RawMessage) (any, error) {
	var p QueueParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	var promote *QueuedPrompt
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "session %q is closed", p.ID)
	}
	switch p.Action {
	case "add", "":
		text := strings.TrimSpace(p.Text)
		if text == "" && len(p.Attachments) == 0 {
			sess.mu.Unlock()
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "the message is empty")
		}
		if sess.status == StatusReady && len(sess.queue) == 0 {
			sess.mu.Unlock()
			if err := s.prompt(sess, PromptParams{ID: p.ID, Text: text, Attachments: p.Attachments}); err != nil {
				return nil, err
			}
			return map[string]any{"id": p.ID, "started": true}, nil
		}
		item := QueuedPrompt{ID: s.nextReq.Add(1), Text: text, Attachments: p.Attachments}
		sess.queue = append(sess.queue, item)
	case "remove":
		for i, item := range sess.queue {
			if item.ID == p.ItemID {
				sess.queue = append(sess.queue[:i], sess.queue[i+1:]...)
				break
			}
		}
	case "update":
		text := strings.TrimSpace(p.Text)
		for i, item := range sess.queue {
			if item.ID == p.ItemID {
				if text == "" && len(item.Attachments) == 0 {
					sess.queue = append(sess.queue[:i], sess.queue[i+1:]...)
				} else {
					sess.queue[i].Text = text
				}
				break
			}
		}
	case "clear":
		sess.queue = nil
	case "promote":
		for i, item := range sess.queue {
			if item.ID == p.ItemID {
				cp := item
				promote = &cp
				sess.queue = append(sess.queue[:i], sess.queue[i+1:]...)
				break
			}
		}
	default:
		sess.mu.Unlock()
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "unknown queue action %q", p.Action)
	}
	items := append([]QueuedPrompt(nil), sess.queue...)
	sess.mu.Unlock()
	if promote != nil {
		return s.steer(sess, promote.Text, promote.Attachments)
	}
	s.emit(protocol.EventAgentQueue, QueueEvent{ID: p.ID, Items: items})
	return map[string]any{"id": p.ID, "items": items}, nil
}

// Steer interrupts the active turn and immediately sends a replacement prompt.
func (s *Service) Steer(_ context.Context, raw json.RawMessage) (any, error) {
	var p SteerParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	return s.steer(sess, p.Text, p.Attachments)
}

func (s *Service) steer(sess *Session, text string, attachments []Attachment) (any, error) {
	text = strings.TrimSpace(text)
	if text == "" && len(attachments) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "the message is empty")
	}
	sess.mu.Lock()
	if sess.closed || sess.client == nil || sess.provider == "" {
		sess.mu.Unlock()
		return nil, errors.New("the agent is not ready")
	}
	if sess.status == StatusReady {
		sess.mu.Unlock()
		if err := s.prompt(sess, PromptParams{ID: sess.id, Text: text, Attachments: attachments}); err != nil {
			return nil, err
		}
		return map[string]any{"id": sess.id}, nil
	}
	// Prepend so drainQueue picks it up as soon as the cancelled turn unwinds.
	item := QueuedPrompt{ID: s.nextReq.Add(1), Text: text, Attachments: attachments}
	sess.queue = append([]QueuedPrompt{item}, sess.queue...)
	sess.cancelling = true
	sess.stopIdleTimerLocked()
	client, sessionID := sess.client, sess.provider
	reqs := sess.requests
	sess.requests = nil
	elicits := sess.elicitations
	sess.elicitations = nil
	items := append([]QueuedPrompt(nil), sess.queue...)
	sess.mu.Unlock()

	for _, r := range reqs {
		select {
		case r.answer <- "":
		default:
		}
	}
	for _, e := range elicits {
		select {
		case e.answer <- acp.ElicitationAnswer{Action: "cancel"}:
		default:
		}
	}
	s.emit(protocol.EventAgentQueue, QueueEvent{ID: sess.id, Items: items})
	_ = client.Cancel(sessionID)
	return map[string]any{"id": sess.id, "items": items}, nil
}

// Stderr returns the buffered stderr diagnostic lines of a session.
func (s *Service) Stderr(_ context.Context, raw json.RawMessage) (any, error) {
	var p IDParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	sess.mu.Lock()
	lines := append([]string(nil), sess.stderr...)
	sess.mu.Unlock()
	return map[string]any{"id": p.ID, "lines": lines}, nil
}

// Revert restores the session's worktree to a previously captured turn checkpoint.
func (s *Service) Revert(ctx context.Context, raw json.RawMessage) (any, error) {
	var p RevertParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	sess.mu.Lock()
	cwd := sess.cwd
	running := sess.status == StatusRunning || sess.status == StatusNeedsInput
	sess.mu.Unlock()
	if running {
		return nil, protocol.Errorf(protocol.CodeBusy, "stop the agent before reverting")
	}
	if err := revertToCheckpoint(ctx, cwd, p.Checkpoint); err != nil {
		return nil, err
	}
	s.reportChanges(sess)
	return map[string]any{"id": p.ID, "checkpoint": p.Checkpoint}, nil
}

// TurnDiff returns the unified diff between a turn's checkpoint and the current worktree.
func (s *Service) TurnDiff(ctx context.Context, raw json.RawMessage) (any, error) {
	var p TurnDiffParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	sess.mu.Lock()
	cwd := sess.cwd
	sess.mu.Unlock()
	patch, err := turnDiffPatch(ctx, cwd, p.Checkpoint)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": p.ID, "patch": patch}, nil
}

// Cancel stops the turn the agent is running.
func (s *Service) Cancel(_ context.Context, raw json.RawMessage) (any, error) {
	var p IDParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	sess := s.session(p.ID)
	if sess == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", p.ID)
	}
	sess.mu.Lock()
	sess.cancelling = true
	sess.stopIdleTimerLocked()
	client, sessionID := sess.client, sess.provider
	reqs := sess.requests
	sess.requests = nil
	elicits := sess.elicitations
	sess.elicitations = nil
	sess.mu.Unlock()
	for _, r := range reqs {
		select {
		case r.answer <- "":
		default:
		}
	}
	for _, e := range elicits {
		select {
		case e.answer <- acp.ElicitationAnswer{Action: "cancel"}:
		default:
		}
	}
	if client != nil && sessionID != "" {
		_ = client.Cancel(sessionID)
	}
	return map[string]any{"id": p.ID}, nil
}

// Close ends the session and its process.
func (s *Service) Close(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		IDParams
		Replacing              bool   `json:"replacing,omitempty"`
		ExpectedChannelAttempt string `json:"expected_channel_attempt,omitempty"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	s.mu.Lock()
	sess, ok := s.sessions[p.ID]
	if !ok {
		s.mu.Unlock()
		return map[string]any{"id": p.ID}, nil
	}
	sess.mu.Lock()
	if p.ExpectedChannelAttempt != "" && (!sess.channelMember() || sess.ownsChannel || sess.channelAttempt != p.ExpectedChannelAttempt) {
		sess.mu.Unlock()
		s.mu.Unlock()
		return nil, protocol.Errorf(protocol.CodeBusy, "session ownership or attempt changed")
	}
	delete(s.sessions, p.ID)
	s.mu.Unlock()
	sess.stopIdleTimerLocked()
	sess.closed = true
	sess.status = StatusClosed
	cancel := sess.cancel
	client := sess.client
	reqs := sess.requests
	sess.requests = nil
	elicits := sess.elicitations
	sess.elicitations = nil
	abandoned := p.ExpectedChannelAttempt == "" && sess.created && sess.provider != "" && len(sess.timeline.Entries) == 0
	provider := sess.provider
	contextCleanup := sess.contextCleanup
	sess.contextCleanup = nil
	sess.mu.Unlock()
	for _, r := range reqs {
		select {
		case r.answer <- "":
		default:
		}
	}
	for _, e := range elicits {
		select {
		case e.answer <- acp.ElicitationAnswer{Action: "cancel"}:
		default:
		}
	}
	// A session we created and never used is litter in the agent's own history
	// list (the rail reads that store): delete it before the process dies.
	// Agents without session/delete just answer method-not-found.
	if abandoned && client != nil {
		dctx, done := context.WithTimeout(context.Background(), 3*time.Second)
		_ = client.DeleteSession(dctx, provider)
		done()
	}
	if cancel != nil {
		cancel()
	}
	if client != nil {
		client.Close()
	}
	if contextCleanup != nil {
		contextCleanup()
	}
	// A replacement reuses the channel key. A late exit from its predecessor
	// would otherwise fail the new turn in the window.
	if !p.Replacing || !sess.channelMember() {
		s.emit(protocol.EventAgentExit, ExitEvent{ChannelAttempt: sess.currentAttempt(), ID: p.ID, Code: 0})
	}
	return map[string]any{"id": p.ID}, nil
}

// List reports the live sessions, for a client that reconnects.
func (s *Service) List(context.Context, json.RawMessage) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sess.mu.Lock()
		entry := map[string]any{
			"id": sess.id, "project_id": sess.project, "agent": sess.agent, "title": sess.title,
			"status": sess.status, "error": sess.err, "cwd": sess.cwd, "session_id": sess.provider,
			"started_at": sess.started.UnixMilli(),
			"entries":    sess.timeline.Entries,
			"config":     sess.config, "modes": sess.modes, "current_mode": sess.currentMode,
			"usage": sess.usage, "commands": sess.commands,
			"jobs": sess.jobs, "agents": sess.agents,
			"image_prompt":       sess.caps.PromptCapabilities.Image,
			"auto_approve":       sess.autoApprove,
			"next_hint":          sess.nextHint,
			"pending_permission": sess.pendingPerm,
			"changes":            sess.turnChanges,
			"changes_added":      sess.turnAdded, "changes_removed": sess.turnRemoved,
			"queue":  sess.queue,
			"stderr": sess.stderr,
		}
		if len(sess.requests) > 0 {
			entry["request_id"] = sess.requests[0].id
			entry["request"] = &sess.requests[0].request
			entry["pending_requests"] = len(sess.requests)
		}
		if len(sess.elicitations) > 0 {
			entry["elicit_id"] = sess.elicitations[0].id
			entry["elicit"] = &sess.elicitations[0].request
			entry["pending_elicits"] = len(sess.elicitations)
		}
		out = append(out, entry)
		sess.mu.Unlock()
	}
	return map[string]any{"sessions": out}, nil
}

// SetMirrorLoader supplies this daemon host's Node.js/npm mirror configuration
// for npx-based ACP launches.
func (s *Service) SetMirrorLoader(fn func() contextlaunch.MirrorConfig) {
	s.mu.Lock()
	s.mirrorLoader = fn
	s.mu.Unlock()
}

func (s *Service) loadMirror() contextlaunch.MirrorConfig {
	s.mu.Lock()
	fn := s.mirrorLoader
	s.mu.Unlock()
	if fn == nil {
		return contextlaunch.MirrorConfig{}
	}
	return fn()
}

// CloseAll ends every session; the daemon calls it while shutting down.
func (s *Service) CloseAll() {
	s.mu.Lock()
	sessions := make([]*Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	s.sessions = map[string]*Session{}
	s.mu.Unlock()
	for _, sess := range sessions {
		sess.mu.Lock()
		sess.stopIdleTimerLocked()
		sess.closed = true
		cancel, client := sess.cancel, sess.client
		abandoned := sess.created && sess.provider != "" && len(sess.timeline.Entries) == 0
		provider := sess.provider
		contextCleanup := sess.contextCleanup
		sess.contextCleanup = nil
		sess.mu.Unlock()
		if abandoned && client != nil {
			dctx, done := context.WithTimeout(context.Background(), 2*time.Second)
			_ = client.DeleteSession(dctx, provider)
			done()
		}
		if cancel != nil {
			cancel()
		}
		if client != nil {
			client.Close()
		}
		if contextCleanup != nil {
			contextCleanup()
		}
	}
}

func (s *Service) session(id string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

func (sess *Session) currentAttempt() string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.channelAttempt
}

// RunningCount reports how many ACP sessions are currently executing or
// waiting for user input.
func (s *Service) RunningCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, sess := range s.sessions {
		sess.mu.Lock()
		if !sess.closed && (sess.status == StatusRunning || sess.status == StatusNeedsInput || sess.status == StatusStarting) {
			n++
		}
		sess.mu.Unlock()
	}
	return n
}

func (s *Service) emitStatus(sess *Session, message string) {
	s.emitAttemptStatusWithReason(sess, "", message, "")
}

func (s *Service) emitStatusWithReason(sess *Session, message string, reason protocol.EventReason) {
	s.emitAttemptStatusWithReason(sess, "", message, reason)
}

func (s *Service) emitAttemptStatus(sess *Session, expected, message string) {
	s.emitAttemptStatusWithReason(sess, expected, message, "")
}

func (s *Service) emitAttemptStatusWithReason(sess *Session, expected, message string, reason protocol.EventReason) {
	sess.mu.Lock()
	if expected != "" && expected != sess.channelAttempt {
		sess.mu.Unlock()
		return
	}
	status := StatusEvent{ChannelAttempt: sess.channelAttempt,
		ID: sess.id, Status: sess.status, Error: sess.err,
		Title: sess.title, SessionID: sess.provider, Agent: sess.agent,
		ContextEngine: sess.contextEngine,
		Reason:        reason,
	}
	if sess.status == StatusReady {
		status.Context = sess.turnContext
	}
	sess.mu.Unlock()
	if message != "" {
		status.Error = message
	}
	s.emit(protocol.EventAgentStatus, status)
}

func (s *Service) emitMeta(sess *Session) {
	sess.mu.Lock()
	mcpAttached := sess.mcpAttached
	meta := MetaEvent{ChannelAttempt: sess.channelAttempt,
		ID: sess.id, Config: sess.config, Modes: sess.modes, CurrentMode: sess.currentMode,
		Usage: sess.usage, Commands: sess.commands, ImagePrompt: sess.caps.PromptCapabilities.Image,
		MCPAttached: &mcpAttached,
		NextHint:    sess.nextHint,
		AutoApprove: sess.autoApprove, PendingPermission: clonePendingPerm(sess.pendingPerm),
		Jobs: sess.jobs, Agents: sess.agents,
	}
	sess.mu.Unlock()
	s.emit(protocol.EventAgentMeta, meta)
}

func clonePendingPerm(p *PendingPermission) *PendingPermission {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

// A resumed session may not replay usage. Its first cumulative reading
// establishes a baseline, not the cost of the current prompt.
func (sess *Session) turnDelta() (uint64, *acp.Cost) {
	if !sess.created && sess.turnUsage == nil {
		return 0, nil
	}
	return sess.usage.Since(sess.turnUsage)
}

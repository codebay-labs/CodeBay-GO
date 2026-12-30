// Package remotessh hosts headless SSH tunnels and RPC routing inside the
// local daemon so remote channel members keep working after the GUI quits.
package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// Options configures a daemon-hosted remote SSH bridge.
type Options struct {
	Settings       *settings.Store
	OnEvent        func(kind string, payload any)
	OnTool         func(remote string, ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result
	OnInputChanged func(topicID string)
	DialHost       func(ctx context.Context, host string) (func() (*ipc.Client, error), func(), error)
	PulseInterval  time.Duration
	ReconnectDelay time.Duration
}

// HostStatus summarizes one remote host tunnel managed by the daemon.
type HostStatus struct {
	Host         string `json:"host"`
	Connected    bool   `json:"connected"`
	Reconnecting bool   `json:"reconnecting,omitempty"`
	Error        string `json:"error,omitempty"`
}

type connectFlight struct {
	done chan struct{}
	link *hostLink
	err  error
}

type remoteSession struct {
	host           string
	topicID        string
	cwd            string
	started        bool
	billionContext bool
	attempt        string
	requests       []acpservice.PendingInput
	elicitations   []acpservice.PendingInput
}

// Bridge keeps per-host SSH daemon links alive inside the local daemon and
// implements channelsapi's RemoteBridge, RemoteInputBridge, and status hooks.
type Bridge struct {
	opts        Options
	askpass     *askpassBroker
	sshMasterMu sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once

	mu         sync.Mutex
	closed     bool
	knownHosts map[string]struct{}
	hosts      map[string]*hostLink
	// Keep bindings and unacknowledged MCP results across tunnel replacements.
	routers       map[string]*channelmcp.Router
	disabledHosts map[string]bool
	hostErrs      map[string]string
	connecting    map[string]*connectFlight
	reconnecting  map[string]bool
	retryCount    map[string]int
	nextRetry     map[string]time.Time
	sessions      map[string]*remoteSession
}

const (
	defaultRemoteInputTTL          = 30 * time.Minute
	disabledMachineHostsSettingKey = "projectDisabledMachineHosts"
)

func disabledHostsFromSettings(store *settings.Store) []string {
	if store == nil {
		return nil
	}
	doc, err := store.Load()
	if err != nil {
		return nil
	}
	raw, ok := doc.Values[disabledMachineHostsSettingKey]
	if !ok || raw == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		h := strings.TrimSpace(s)
		if h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	switch v := raw.(type) {
	case []string:
		for _, s := range v {
			add(s)
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				add(s)
			}
		}
	}
	return out
}

// NewBridge creates and starts the background pulse loop of a Bridge.
func NewBridge(opts Options) *Bridge {
	if opts.PulseInterval == 0 {
		opts.PulseInterval = 15 * time.Second
	}
	if opts.ReconnectDelay == 0 {
		opts.ReconnectDelay = 1500 * time.Millisecond
	}
	disabled := map[string]bool{}
	for _, h := range disabledHostsFromSettings(opts.Settings) {
		disabled[h] = true
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Bridge{
		opts:          opts,
		askpass:       newAskpassBroker(),
		ctx:           ctx,
		cancel:        cancel,
		knownHosts:    map[string]struct{}{},
		hosts:         map[string]*hostLink{},
		routers:       map[string]*channelmcp.Router{},
		disabledHosts: disabled,
		hostErrs:      map[string]string{},
		connecting:    map[string]*connectFlight{},
		reconnecting:  map[string]bool{},
		retryCount:    map[string]int{},
		nextRetry:     map[string]time.Time{},
		sessions:      map[string]*remoteSession{},
	}
	if opts.PulseInterval > 0 {
		b.wg.Add(1)
		go b.pulseLoop()
	}
	return b
}

// SyncDisabledHosts updates the disabled host set, drops any active SSH links
// for newly disabled hosts, and clears their retry/error state.
func (b *Bridge) SyncDisabledHosts(hosts []string) {
	next := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		if trimmed := strings.TrimSpace(h); trimmed != "" {
			next[trimmed] = true
		}
	}
	var toClose []*hostLink
	b.mu.Lock()
	b.disabledHosts = next
	for h := range next {
		delete(b.knownHosts, h)
		delete(b.hostErrs, h)
		delete(b.retryCount, h)
		delete(b.nextRetry, h)
		delete(b.reconnecting, h)
		if l := b.hosts[h]; l != nil {
			toClose = append(toClose, l)
			delete(b.hosts, h)
		}
	}
	b.mu.Unlock()
	for _, l := range toClose {
		l.Close()
	}
}

// Close shuts down every SSH tunnel, askpass broker, and background goroutine.
func (b *Bridge) Close() {
	b.once.Do(func() {
		b.cancel()
		b.mu.Lock()
		b.closed = true
		links := make([]*hostLink, 0, len(b.hosts))
		for h, l := range b.hosts {
			links = append(links, l)
			delete(b.hosts, h)
		}
		b.mu.Unlock()
		for _, l := range links {
			l.Close()
		}
		b.askpass.closeAll()
		b.wg.Wait()
	})
}

func (b *Bridge) pulseLoop() {
	defer b.wg.Done()
	tick := time.NewTicker(b.opts.PulseInterval)
	defer tick.Stop()
	for {
		select {
		case <-b.ctx.Done():
			return
		case <-tick.C:
			b.mu.Lock()
			snapshot := make(map[string]*hostLink, len(b.hosts))
			for h, l := range b.hosts {
				snapshot[h] = l
			}
			now := time.Now()
			var dueHosts []string
			for h := range b.knownHosts {
				if b.disabledHosts[h] {
					continue
				}
				if _, ok := b.hosts[h]; ok {
					continue
				}
				if b.connecting[h] != nil || b.reconnecting[h] {
					continue
				}
				if next, ok := b.nextRetry[h]; ok && now.Before(next) {
					continue
				}
				dueHosts = append(dueHosts, h)
			}
			b.mu.Unlock()
			for host, link := range snapshot {
				if link.alive() {
					continue
				}
				b.onLinkDead(host, link)
			}
			for _, host := range dueHosts {
				b.mu.Lock()
				if b.closed || b.hosts[host] != nil || b.connecting[host] != nil || b.reconnecting[host] {
					b.mu.Unlock()
					continue
				}
				b.wg.Add(1)
				b.mu.Unlock()
				go func(h string) {
					defer b.wg.Done()
					_, _ = b.ensureLink(b.ctx, h)
				}(host)
			}
		}
	}
}

func (b *Bridge) reconnectBackoff(attempt int) time.Duration {
	base := b.opts.PulseInterval
	if base <= 0 {
		base = 15 * time.Second
	}
	maxDelay := 4 * base
	if maxDelay < 60*time.Second {
		maxDelay = 60 * time.Second
	}
	delay := base
	for i := 1; i < attempt; i++ {
		if delay >= maxDelay/2 {
			return maxDelay
		}
		delay *= 2
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}

func (b *Bridge) scheduleReconnect(host string) {
	b.mu.Lock()
	if b.closed || b.disabledHosts[host] || b.reconnecting[host] || b.connecting[host] != nil {
		b.mu.Unlock()
		return
	}
	if l := b.hosts[host]; l != nil && !l.dead.Load() {
		b.mu.Unlock()
		return
	}
	b.reconnecting[host] = true
	delay := b.opts.ReconnectDelay
	if delay < 0 {
		delay = 0
	}
	b.wg.Add(1)
	b.mu.Unlock()

	go func() {
		defer b.wg.Done()
		defer func() {
			b.mu.Lock()
			delete(b.reconnecting, host)
			b.mu.Unlock()
		}()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-b.ctx.Done():
			return
		case <-timer.C:
		}
		if b.ctx.Err() != nil {
			return
		}
		_, _ = b.ensureLink(b.ctx, host)
	}()
}

func (b *Bridge) onLinkDead(host string, link *hostLink) {
	shouldReconnect := false
	b.mu.Lock()
	if b.hosts[host] == link {
		delete(b.hosts, host)
		if !b.disabledHosts[host] {
			b.hostErrs[host] = "disconnected"
			shouldReconnect = !b.closed && b.opts.PulseInterval > 0
		}
	}
	b.mu.Unlock()
	link.Close()
	if shouldReconnect {
		b.scheduleReconnect(host)
	}
}

func (b *Bridge) bindSessionMCP(link *hostLink, host, sessionKey string) {
	if link == nil || b.opts.OnTool == nil {
		return
	}
	link.mcp.Bind(sessionKey, func(ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
		return b.opts.OnTool(host, ticket, call)
	})
}

func (b *Bridge) ensureLink(ctx context.Context, host string) (*hostLink, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, fmt.Errorf("empty remote host")
	}
	for {
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return nil, fmt.Errorf("remote bridge closed")
		}
		if b.disabledHosts[host] {
			b.mu.Unlock()
			return nil, fmt.Errorf("remote host %s is disabled", host)
		}
		b.knownHosts[host] = struct{}{}
		if l := b.hosts[host]; l != nil && !l.dead.Load() {
			b.mu.Unlock()
			return l, nil
		}
		if flight := b.connecting[host]; flight != nil {
			b.mu.Unlock()
			select {
			case <-flight.done:
				return flight.link, flight.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		flight := &connectFlight{done: make(chan struct{})}
		b.connecting[host] = flight
		router := b.routers[host]
		if router == nil {
			router = &channelmcp.Router{}
			b.routers[host] = router
		}
		b.mu.Unlock()

		dialFn := b.connectHost
		if b.opts.DialHost != nil {
			dialFn = b.opts.DialHost
		}
		dial, cleanup, err := dialFn(ctx, host)
		var link *hostLink
		if err == nil {
			link, err = openHostLink(ctx, host, router, dial, cleanup, b.handleRemoteEvent, b.onLinkDead)
		}

		b.mu.Lock()
		delete(b.connecting, host)
		if b.closed && link != nil {
			b.mu.Unlock()
			link.Close()
			flight.err = fmt.Errorf("remote bridge closed")
			close(flight.done)
			return nil, flight.err
		}
		if err != nil {
			b.hostErrs[host] = err.Error()
			b.retryCount[host]++
			b.nextRetry[host] = time.Now().Add(b.reconnectBackoff(b.retryCount[host]))
			flight.err = err
			b.mu.Unlock()
			close(flight.done)
			return nil, err
		}
		b.hosts[host] = link
		delete(b.hostErrs, host)
		delete(b.retryCount, host)
		delete(b.nextRetry, host)
		b.mu.Unlock()
		flight.link = link
		close(flight.done)
		return link, nil
	}
}

func (b *Bridge) getLink(host string) *hostLink {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.hosts[host]
	if l != nil && l.dead.Load() {
		return nil
	}
	return l
}

// Prewarm asynchronously opens SSH links for configured remote hosts so
// incoming Feishu turns do not pay the initial handshake latency.
func (b *Bridge) Prewarm(hosts []string) {
	seen := map[string]bool{}
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return
		}
		if b.disabledHosts[h] {
			b.mu.Unlock()
			continue
		}
		b.knownHosts[h] = struct{}{}
		b.wg.Add(1)
		b.mu.Unlock()
		go func(host string) {
			defer b.wg.Done()
			_, _ = b.ensureLink(b.ctx, host)
		}(h)
	}
}

// Status returns the current connection state for each known remote host.
func (b *Bridge) Status() any {
	b.mu.Lock()
	defer b.mu.Unlock()
	all := make(map[string]struct{}, len(b.knownHosts)+len(b.hosts)+len(b.hostErrs)+len(b.connecting)+len(b.reconnecting))
	for h := range b.knownHosts {
		all[h] = struct{}{}
	}
	for h := range b.hosts {
		all[h] = struct{}{}
	}
	for h := range b.hostErrs {
		all[h] = struct{}{}
	}
	for h := range b.connecting {
		all[h] = struct{}{}
	}
	for h := range b.reconnecting {
		all[h] = struct{}{}
	}
	out := make(map[string]HostStatus, len(all))
	for h := range all {
		if b.disabledHosts[h] {
			continue
		}
		if l := b.hosts[h]; l != nil && !l.dead.Load() {
			out[h] = HostStatus{Host: h, Connected: true}
			continue
		}
		errMsg := b.hostErrs[h]
		if b.connecting[h] != nil || b.reconnecting[h] {
			if errMsg == "disconnected" {
				errMsg = ""
			}
			out[h] = HostStatus{Host: h, Connected: false, Reconnecting: true, Error: errMsg}
			continue
		}
		out[h] = HostStatus{Host: h, Connected: false, Error: errMsg}
	}
	return out
}

func (b *Bridge) handleRemoteEvent(host, kind string, raw json.RawMessage) {
	var head struct {
		ID      string `json:"id"`
		Attempt string `json:"channel_attempt"`
	}
	if json.Unmarshal(raw, &head) != nil || !strings.HasPrefix(head.ID, "chan:") {
		return
	}
	_, topicID, _, ok := channels.ParseSessionKey(head.ID)
	if !ok {
		return
	}
	notifyInput := false
	// A host subscription includes other clients' sessions and delayed events
	// from replaced turns. Check ownership before touching the input queues.
	b.mu.Lock()
	sess := b.sessions[head.ID]
	if sess == nil || sess.host != host || (head.Attempt != "" && head.Attempt != sess.attempt) {
		b.mu.Unlock()
		return
	}
	switch kind {
	case protocol.EventAgentRequest:
		var ev acpservice.RequestEvent
		if json.Unmarshal(raw, &ev) == nil {
			reqCopy := ev.Request
			pi := acpservice.PendingInput{
				ID:         ev.ID,
				Attempt:    ev.ChannelAttempt,
				RequestID:  ev.RequestID,
				Expires:    time.Now().Add(defaultRemoteInputTTL),
				Permission: &reqCopy,
			}
			sess.requests = upsertPendingInput(sess.requests, pi)
			notifyInput = true
		}
	case protocol.EventAgentElicit:
		var ev acpservice.ElicitEvent
		if json.Unmarshal(raw, &ev) == nil {
			qCopy := ev.Request
			pi := acpservice.PendingInput{
				ID:        ev.ID,
				Attempt:   ev.ChannelAttempt,
				RequestID: ev.RequestID,
				Expires:   time.Now().Add(defaultRemoteInputTTL),
				Question:  &qCopy,
			}
			sess.elicitations = upsertPendingInput(sess.elicitations, pi)
			notifyInput = true
		}
	case protocol.EventChannelInputClosed:
		var ev struct {
			RequestID int64 `json:"request_id"`
		}
		if json.Unmarshal(raw, &ev) == nil {
			sess.requests = removePendingInput(sess.requests, ev.RequestID)
			sess.elicitations = removePendingInput(sess.elicitations, ev.RequestID)
			notifyInput = true
		}
	case protocol.EventAgentStatus, protocol.EventAgentExit:
		var ev acpservice.StatusEvent
		if kind == protocol.EventAgentExit || (json.Unmarshal(raw, &ev) == nil &&
			(ev.Status == acpservice.StatusReady || ev.Status == acpservice.StatusFailed || ev.Status == acpservice.StatusClosed)) {
			notifyInput = len(sess.requests) > 0 || len(sess.elicitations) > 0
			sess.requests = nil
			sess.elicitations = nil
		}
	}
	b.mu.Unlock()

	if b.opts.OnEvent != nil {
		b.opts.OnEvent(kind, raw)
	}
	if notifyInput && b.opts.OnInputChanged != nil {
		b.opts.OnInputChanged(topicID)
	}
}

func (b *Bridge) ensureSessionLocked(sessionKey, host, topicID string) *remoteSession {
	sess := b.sessions[sessionKey]
	if sess == nil {
		sess = &remoteSession{host: host, topicID: topicID}
		b.sessions[sessionKey] = sess
	} else {
		if host != "" {
			sess.host = host
		}
		if topicID != "" {
			sess.topicID = topicID
		}
	}
	return sess
}

func upsertPendingInput(list []acpservice.PendingInput, item acpservice.PendingInput) []acpservice.PendingInput {
	for i := range list {
		if list[i].RequestID == item.RequestID {
			list[i] = item
			return list
		}
	}
	return append(list, item)
}

func removePendingInput(list []acpservice.PendingInput, reqID int64) []acpservice.PendingInput {
	if reqID == 0 || len(list) == 0 {
		return list
	}
	out := list[:0]
	for _, it := range list {
		if it.RequestID != reqID {
			out = append(out, it)
		}
	}
	return out
}

// Only replace an absent or unusable session. A busy agent or a lost
// response may still have work in progress.
func missingRemoteSession(err error) bool {
	e, ok := err.(*protocol.Error)
	return ok && (e.Code == protocol.CodeNotFound ||
		(e.Code == protocol.CodeInvalidParams && strings.HasPrefix(e.Message, "no agent session ")) ||
		(e.Code == protocol.CodeInternal && e.Message == "the agent is not ready"))
}

// SendTurn dispatches a channel member turn over the remote daemon SSH link.
func (b *Bridge) SendTurn(ctx context.Context, req channels.TurnRequest) error {
	host := strings.TrimSpace(req.Member.Remote)
	link, err := b.ensureLink(ctx, host)
	if err != nil {
		return err
	}
	effectiveCwd := strings.TrimSpace(req.EffectiveWorkDir)
	if effectiveCwd == "" {
		effectiveCwd = req.Member.WorkDir
	}

	b.mu.Lock()
	if old := b.sessions[req.SessionKey]; old != nil && old.host != host {
		if router := b.routers[old.host]; router != nil {
			router.Bind(req.SessionKey, nil)
		}
		delete(b.sessions, req.SessionKey)
	}
	sess := b.ensureSessionLocked(req.SessionKey, host, req.Topic.ID)
	cwdChanged := sess.cwd != "" && path.Clean(sess.cwd) != path.Clean(effectiveCwd)
	biliChanged := sess.started && sess.billionContext != req.Member.BillionContext
	if sess.attempt != req.Attempt {
		sess.requests = nil
		sess.elicitations = nil
	}
	sess.attempt = req.Attempt
	b.bindSessionMCP(link, host, req.SessionKey)
	b.mu.Unlock()

	resetSession := req.ResetSession || cwdChanged || biliChanged
	effectiveResume := req.ResumeSessionID
	if resetSession {
		effectiveResume = ""
	}
	contextEngine := ""
	if req.Member.BillionContext {
		if effectiveResume != "" {
			if req.ResumeContextEngine != "" && !acpservice.ValidContextEngine(req.ResumeContextEngine) {
				return fmt.Errorf("invalid context engine %q recorded for session %s; reset the session and retry", req.ResumeContextEngine, effectiveResume)
			}
			contextEngine = acpservice.ResolveChannelContextEngine(true, effectiveResume, req.ResumeContextEngine, "")
		} else {
			var settingsDoc struct {
				Settings map[string]any `json:"settings"`
			}
			if err := link.callRPC(protocol.MethodSettingsGet, nil, &settingsDoc); err != nil {
				var pe *protocol.Error
				if errors.As(err, &pe) && pe.Code == protocol.CodeMethodNotFound {
					return fmt.Errorf("remote daemon on %s is too old to report its context engine setting; upgrade it first: %w", host, err)
				}
				return fmt.Errorf("read executor settings on %s for context engine: %w", host, err)
			}
			if settingsDoc.Settings == nil {
				return fmt.Errorf("executor settings on %s are empty; cannot determine the context engine", host)
			}
			contextEngine = acpservice.ResolveChannelContextEngine(true, "", "", acpservice.ContextEngineFromValues(settingsDoc.Settings))
		}
	}

	atts := make([]acpservice.Attachment, 0, len(req.Images))
	for _, img := range req.Images {
		atts = append(atts, acpservice.Attachment{MimeType: img.MimeType, Data: img.Data})
	}
	auto := req.Member.AutoApprove
	compactPercent := req.Member.CompactPercent
	if req.Member.BillionContext {
		compactPercent = 0
	}
	var turnPolicies []policy.Rule
	if req.ReadOnly {
		turnPolicies = channels.ReadOnlyTurnPolicies(host)
	}

	if !resetSession {
		promptParams := acpservice.PromptParams{
			ID:                req.SessionKey,
			ChannelAttempt:    req.Attempt,
			ChannelTurn:       req.MessageID,
			Text:              req.Prompt,
			Attachments:       atts,
			MemberAutoApprove: &auto,
			TurnPolicies:      turnPolicies,
			CompactPercent:    compactPercent,
		}
		if err := link.callRPC(protocol.MethodAgentPrompt, promptParams, nil); err == nil {
			b.mu.Lock()
			sess.cwd = effectiveCwd
			sess.started = true
			sess.billionContext = req.Member.BillionContext
			b.mu.Unlock()
			return nil
		} else if !missingRemoteSession(err) {
			return err
		}
	}

	_ = link.callRPC(protocol.MethodAgentClose, map[string]any{"id": req.SessionKey, "replacing": true}, nil)

	agent, err := launch.Builtin(launch.Kind(req.Member.AgentKind))
	if err != nil {
		return err
	}
	resolveReq := map[string]any{
		"acp": true,
		"request": launch.Request{
			Agent:     agent,
			Project:   launch.Project{Name: req.Channel.ProjectKey, Path: effectiveCwd},
			Directory: effectiveCwd,
		},
	}
	var resolved struct {
		Argv []string `json:"argv"`
	}
	if err := link.callRPC(protocol.MethodAgentsResolve, resolveReq, &resolved); err != nil {
		return err
	}

	b.mu.Lock()
	sess.cwd = effectiveCwd
	sess.started = true
	sess.billionContext = req.Member.BillionContext
	sess.requests = nil
	sess.elicitations = nil
	b.mu.Unlock()

	if contextEngine == acpservice.ContextEngineBuiltin {
		var desc protocol.DescribeResult
		supported := link.callRPC("describe", nil, &desc) == nil
		if supported {
			supported = false
			for _, capability := range desc.Capabilities {
				if capability == "context.engine" {
					supported = true
					break
				}
			}
		}
		if !supported {
			return fmt.Errorf("remote daemon on %s is too old for the built-in context engine; upgrade it first", host)
		}
	}
	startParams := acpservice.StartParams{
		RemoteChannel:  true,
		ChannelAttempt: req.Attempt,
		ChannelTurn:    req.MessageID,
		ID:             req.SessionKey,
		ProjectID:      "ch:" + req.Channel.ID,
		Agent:          string(agent.Kind),
		Cwd:            effectiveCwd,
		Argv:           resolved.Argv,
		Title:          fmt.Sprintf("#%s / %s · %s", req.Channel.Name, req.Topic.Title, req.Member.Label()),
		Prompt:         req.Prompt,
		Attachments:    atts,
		Resume:         effectiveResume,
		Restore:        false,
		AutoApprove:    req.Member.AutoApprove,
		Model:          req.Member.Model,
		ThoughtLevel:   req.Member.ThoughtLevel,
		Policies:       channels.MemberEffectivePolicies(req.Channel, req.Member),
		TurnPolicies:   turnPolicies,
		CompactPercent: compactPercent,
		BillionContext: req.Member.BillionContext,
		ContextEngine:  contextEngine,
		PolicyHost:     host,
		Version:        "1",
	}
	if req.Member.PermissionMode != "" {
		startParams.InitialPerm = &acpservice.PendingPermission{Kind: "mode", Value: req.Member.PermissionMode}
	}
	return link.callRPC(protocol.MethodAgentStart, startParams, nil)
}

// CancelMember cancels an active remote member turn and clears its pending inputs.
func (b *Bridge) CancelMember(remote, sessionKey string) {
	host := strings.TrimSpace(remote)
	var topicID string
	hadInputs := false
	b.mu.Lock()
	if sess := b.sessions[sessionKey]; sess != nil {
		topicID = sess.topicID
		hadInputs = len(sess.requests) > 0 || len(sess.elicitations) > 0
		sess.requests = nil
		sess.elicitations = nil
	}
	b.mu.Unlock()
	if link := b.getLink(host); link != nil {
		_ = link.callRPC(protocol.MethodAgentCancel, map[string]any{"id": sessionKey}, nil)
	}
	if hadInputs && topicID != "" && b.opts.OnInputChanged != nil {
		b.opts.OnInputChanged(topicID)
	}
}

// CloseMember closes a remote member session and removes its MCP binding.
func (b *Bridge) CloseMember(remote, sessionKey string) {
	host := strings.TrimSpace(remote)
	var topicID string
	hadInputs := false
	b.mu.Lock()
	if router := b.routers[host]; router != nil {
		router.Bind(sessionKey, nil)
	}
	if sess := b.sessions[sessionKey]; sess != nil && sess.host == host {
		topicID = sess.topicID
		hadInputs = len(sess.requests) > 0 || len(sess.elicitations) > 0
		delete(b.sessions, sessionKey)
	}
	b.mu.Unlock()
	if link := b.getLink(host); link != nil {
		_ = link.callRPC(protocol.MethodAgentClose, map[string]any{"id": sessionKey}, nil)
	}
	if hadInputs && topicID != "" && b.opts.OnInputChanged != nil {
		b.opts.OnInputChanged(topicID)
	}
}

func remoteWorktreePath(repoRoot, topicID, handle string) (wtPath, branch string) {
	shortTopic := channels.SanitizeWorktreeToken(topicID)
	token := channels.SanitizeWorktreeToken(handle)
	root := strings.TrimRight(repoRoot, "/")
	if root == "" {
		root = "/"
	}
	return root + "/.codebay-worktrees/" + shortTopic + "-" + token, "cb/" + shortTopic + "/" + token
}

func (b *Bridge) NonGitDirectory(ctx context.Context, remote, dir string) bool {
	client, err := b.ensureLink(ctx, remote)
	if err != nil || client == nil {
		return false
	}
	var result struct{}
	err = client.callRPC(protocol.MethodWorkspacesList, map[string]any{"directory": dir}, &result)
	return channels.WorktreeListError(err) == channels.ErrNotGitRepo
}

// EnsureWorktree creates or reuses an isolated git worktree on the remote host
// using POSIX path semantics.
func (b *Bridge) EnsureWorktree(ctx context.Context, remote, repoDir, topicID, handle string) (string, string, string, error) {
	link, err := b.ensureLink(ctx, remote)
	if err != nil {
		return "", "", "", err
	}
	var wtList struct {
		Worktrees []struct {
			Path   string `json:"path"`
			Branch string `json:"branch"`
		} `json:"worktrees"`
	}
	if err := link.callRPC(protocol.MethodWorkspacesList, map[string]any{"directory": repoDir}, &wtList); err != nil {
		return "", "", "", channels.WorktreeListError(err)
	}
	if len(wtList.Worktrees) == 0 {
		return "", "", "", fmt.Errorf("empty worktree list")
	}
	repoRoot := wtList.Worktrees[0].Path
	if strings.TrimSpace(repoRoot) == "" {
		repoRoot = repoDir
	}
	wtPath, branch := remoteWorktreePath(repoRoot, topicID, handle)
	for _, existing := range wtList.Worktrees {
		if path.Clean(existing.Path) == path.Clean(wtPath) {
			if existing.Branch != branch {
				return "", "", "", fmt.Errorf("%w: %s is checked out on %q, want %q", gitwrite.ErrPathExists, wtPath, existing.Branch, branch)
			}
			return repoRoot, wtPath, branch, nil
		}
	}
	managedRoot := path.Join(path.Clean(repoRoot), gitwrite.ManagedWorktreeDir)
	managedCount := 0
	for _, existing := range wtList.Worktrees {
		target := path.Clean(existing.Path)
		if target == path.Clean(repoRoot) {
			continue
		}
		if strings.HasPrefix(target, managedRoot+"/") {
			managedCount++
		}
	}
	if managedCount >= gitwrite.DefaultManagedWorktreeLimit {
		return "", "", "", fmt.Errorf("%w: remote repository %s has %d managed worktrees under %s (limit %d); reuse or remove one explicitly",
			gitwrite.ErrManagedWorktreeLimit, repoRoot, managedCount,
			gitwrite.ManagedWorktreeDir, gitwrite.DefaultManagedWorktreeLimit)
	}
	var added struct {
		RepositoryRoot string `json:"RepositoryRoot"`
		Path           string `json:"Path"`
		Branch         string `json:"Branch"`
	}
	if err := link.callRPC("workspaces.create", map[string]any{
		"repository_root": repoRoot,
		"path":            wtPath,
		"branch":          branch,
	}, &added); err != nil {
		return "", "", "", err
	}
	if added.RepositoryRoot != "" {
		repoRoot = added.RepositoryRoot
	}
	if added.Path != "" {
		wtPath = added.Path
	}
	if added.Branch != "" {
		branch = added.Branch
	}
	return repoRoot, wtPath, branch, nil
}

// RemoveWorktree plans and applies a worktree removal on the remote host.
func (b *Bridge) RemoveWorktree(ctx context.Context, remote, repoRoot, wtPath string, force bool) error {
	link, err := b.ensureLink(ctx, remote)
	if err != nil {
		return err
	}
	var plan struct {
		Token string `json:"token"`
	}
	if err := link.callRPC("workspaces.remove.plan", map[string]any{
		"repository_root": repoRoot,
		"path":            wtPath,
		"force":           force,
	}, &plan); err != nil {
		return err
	}
	if plan.Token == "" {
		return fmt.Errorf("remove worktree plan returned empty token")
	}
	return link.callRPC("git.plan.apply", map[string]any{"token": plan.Token}, nil)
}

// PendingInputs returns non-expired pending approval/elicitation heads for a
// remote channel session.
func (b *Bridge) PendingInputs(sessionKey string) []acpservice.PendingInput {
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	sess := b.sessions[sessionKey]
	if sess == nil {
		return nil
	}
	var out []acpservice.PendingInput
	for _, p := range sess.requests {
		if now.Before(p.Expires) {
			out = append(out, p)
			break
		}
	}
	for _, p := range sess.elicitations {
		if now.Before(p.Expires) {
			out = append(out, p)
			break
		}
	}
	return out
}

// Approve forwards agent.approve to the remote daemon when raw targets a known
// remote channel session.
func (b *Bridge) Approve(ctx context.Context, raw json.RawMessage) (bool, any, error) {
	var p acpservice.ApproveParams
	if json.Unmarshal(raw, &p) != nil || p.ID == "" {
		return false, nil, nil
	}
	b.mu.Lock()
	sess := b.sessions[p.ID]
	if sess == nil || sess.host == "" {
		b.mu.Unlock()
		return false, nil, nil
	}
	host, topicID, attempt := sess.host, sess.topicID, sess.attempt
	b.mu.Unlock()

	link, err := b.ensureLink(ctx, host)
	if err != nil {
		return true, nil, err
	}
	var res any
	if err := link.callRPC(protocol.MethodAgentApprove, p, &res); err != nil {
		return true, nil, err
	}
	b.mu.Lock()
	if sess := b.sessions[p.ID]; sess != nil {
		sess.requests = removePendingInput(sess.requests, p.RequestID)
	}
	b.mu.Unlock()
	if b.opts.OnEvent != nil {
		closedPayload, _ := json.Marshal(map[string]any{
			"id":              p.ID,
			"request_id":      p.RequestID,
			"channel_attempt": attempt,
		})
		b.opts.OnEvent(protocol.EventChannelInputClosed, json.RawMessage(closedPayload))
	}
	if topicID != "" && b.opts.OnInputChanged != nil {
		b.opts.OnInputChanged(topicID)
	}
	if res == nil {
		res = map[string]bool{"ok": true}
	}
	return true, res, nil
}

// Elicit forwards agent.elicit to the remote daemon when raw targets a known
// remote channel session.
func (b *Bridge) Elicit(ctx context.Context, raw json.RawMessage) (bool, any, error) {
	var p acpservice.ElicitParams
	if json.Unmarshal(raw, &p) != nil || p.ID == "" {
		return false, nil, nil
	}
	b.mu.Lock()
	sess := b.sessions[p.ID]
	if sess == nil || sess.host == "" {
		b.mu.Unlock()
		return false, nil, nil
	}
	host, topicID, attempt := sess.host, sess.topicID, sess.attempt
	b.mu.Unlock()

	link, err := b.ensureLink(ctx, host)
	if err != nil {
		return true, nil, err
	}
	var res any
	if err := link.callRPC(protocol.MethodAgentElicit, p, &res); err != nil {
		return true, nil, err
	}
	b.mu.Lock()
	if sess := b.sessions[p.ID]; sess != nil {
		sess.elicitations = removePendingInput(sess.elicitations, p.RequestID)
	}
	b.mu.Unlock()
	if b.opts.OnEvent != nil {
		closedPayload, _ := json.Marshal(map[string]any{
			"id":              p.ID,
			"request_id":      p.RequestID,
			"channel_attempt": attempt,
		})
		b.opts.OnEvent(protocol.EventChannelInputClosed, json.RawMessage(closedPayload))
	}
	if topicID != "" && b.opts.OnInputChanged != nil {
		b.opts.OnInputChanged(topicID)
	}
	if res == nil {
		res = map[string]bool{"ok": true}
	}
	return true, res, nil
}

// CaptureSnapshot captures a git-tree checkpoint on the remote host.
func (b *Bridge) CaptureSnapshot(ctx context.Context, remote, dir string) string {
	link, err := b.ensureLink(ctx, remote)
	if err != nil || link == nil {
		return ""
	}
	var res struct {
		Tree string `json:"tree"`
	}
	if err := link.callRPC(protocol.MethodSnapshotCapture, map[string]any{"directory": dir}, &res); err != nil {
		return ""
	}
	return res.Tree
}

// RevertSnapshot restores a git-tree checkpoint on the remote host.
func (b *Bridge) RevertSnapshot(ctx context.Context, remote, dir, treeHash string) (string, error) {
	link, err := b.ensureLink(ctx, remote)
	if err != nil {
		return "", err
	}
	var res struct {
		UndoTree string `json:"undo_tree"`
	}
	if err := link.callRPC(protocol.MethodSnapshotRevert, map[string]any{"directory": dir, "tree": treeHash}, &res); err != nil {
		return "", err
	}
	return res.UndoTree, nil
}

// DiffSnapshot computes a unified diff between snapshots on the remote host.
func (b *Bridge) DiffSnapshot(ctx context.Context, remote, dir, fromTree, toTree string) (string, error) {
	link, err := b.ensureLink(ctx, remote)
	if err != nil {
		return "", err
	}
	var res struct {
		Patch string `json:"patch"`
	}
	if err := link.callRPC(protocol.MethodSnapshotDiff, map[string]any{"directory": dir, "from_tree": fromTree, "to_tree": toTree}, &res); err != nil {
		return "", err
	}
	return res.Patch, nil
}

// PreviewFile reads a bounded, root-confined file preview on the remote host.
func (b *Bridge) PreviewFile(ctx context.Context, remote string, req files.PreviewRequest) (files.Preview, error) {
	link, err := b.ensureLink(ctx, remote)
	if err != nil {
		return files.Preview{}, err
	}
	if link == nil {
		return files.Preview{}, fmt.Errorf("remote host %s is unavailable", remote)
	}
	var res files.Preview
	if err := link.callRPC(protocol.MethodFilesPreview, req, &res); err != nil {
		return files.Preview{}, err
	}
	return res, nil
}

// QuotaSnapshot queries built-in and custom quota snapshots on the remote host.
func (b *Bridge) QuotaSnapshot(ctx context.Context, remote string, custom []quota.CustomSource, force bool) (quota.SnapshotResult, error) {
	link, err := b.ensureLink(ctx, remote)
	if err != nil {
		return quota.SnapshotResult{}, err
	}
	if link == nil {
		return quota.SnapshotResult{}, fmt.Errorf("remote host %s is unavailable", remote)
	}
	fwd := make([]quota.CustomSource, len(custom))
	for i, src := range custom {
		src.RemoteHost = ""
		fwd[i] = src
	}
	var res quota.SnapshotResult
	if err := link.callRPC(protocol.MethodQuotaSnapshot, map[string]any{
		"custom": fwd,
		"force":  force,
		"direct": true,
	}, &res); err != nil {
		return quota.SnapshotResult{}, err
	}
	res.Host = remote
	return res, nil
}

// QuotaTest runs a live one-shot custom relay probe on the remote host.
func (b *Bridge) QuotaTest(ctx context.Context, remote string, src quota.CustomSource) (quota.ProviderSnapshot, error) {
	link, err := b.ensureLink(ctx, remote)
	if err != nil {
		return quota.ProviderSnapshot{}, err
	}
	if link == nil {
		return quota.ProviderSnapshot{}, fmt.Errorf("remote host %s is unavailable", remote)
	}
	src.RemoteHost = ""
	var res quota.ProviderSnapshot
	if err := link.callRPC(protocol.MethodQuotaTest, map[string]any{"source": src}, &res); err != nil {
		return quota.ProviderSnapshot{}, err
	}
	res.Host = remote
	return res, nil
}

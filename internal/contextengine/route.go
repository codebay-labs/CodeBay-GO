package contextengine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/contextlaunch"
)

// binding is one allowed upstream base for a route.
type binding struct {
	key        string
	protocol   string
	scheme     string
	auth       string
	host       string
	basePath   string
	publicOnly bool
}

// Route is one session's loopback binding, folding plan and MCP endpoint.
type Route struct {
	engine     *Engine
	token      string
	sessionID  string
	gate       *sessionGate
	epoch      uint64
	generation uint64 // provider/model selection generation, guarded by mu
	providerID string
	agent      string
	protocol   string
	workDir    string
	model      string
	window     int
	maxOutput  int
	tools      bool
	createdAt  time.Time
	ctx        context.Context
	cancel     context.CancelFunc

	planMu           sync.Mutex
	retrieval        retrievalState
	mu               sync.Mutex
	calibrationModel string
	offeredKey       string
	calibration      int
	closed           bool
	bindings         map[string]*binding
	bindingList      []*binding
	allowedMITM      map[string]bool
	mitmConns        map[net.Conn]struct{}
	bindingsMade     []string

	plan       plan
	planKey    string
	planLoaded bool
	turn       int
	recovered  map[string]int

	recoveryTokens int
	lastEntries    []planEntry
	candidates     []candidate

	mcpStartMu sync.Mutex
	mcpSrv     *http.Server
	mcpLn      net.Listener
	mcpPath    string
	mcpClosed  bool

	status routeStatus
	meter  *mainMeter // latest main exchange; guarded by mu
}

type routeStatus struct {
	RetrievalRemaining int      `json:"retrieval_tokens_remaining"`
	RetrievalPaused    bool     `json:"retrieval_paused"`
	RetrievalRounds    int      `json:"retrieval_rounds"`
	VisibleRefs        []string `json:"visible_refs,omitempty"`
	ActiveRefs         []string `json:"active_refs,omitempty"`
	At                 int64    `json:"-"`
	Saved              int      `json:"estimated_saved_tokens"`
	StorageBytes       int64    `json:"storage_bytes"`
	StorageLimit       int64    `json:"storage_limit"`
	SessionID          string   `json:"session"`
	Model              string   `json:"model"`
	Protocol           string   `json:"protocol"`
	Tools              bool     `json:"tools"`
	Storage            string   `json:"storage"`
	Window             int      `json:"window"`
	MaxOutput          int      `json:"max_output"`
	InputBudget        int      `json:"input_budget"`
	TriggerTokens      int      `json:"trigger_tokens"`
	TargetTokens       int      `json:"target_tokens"`
	LastInputTokens    int      `json:"last_input_tokens"`
	OverBudget         bool     `json:"over_input_budget"`
	FoldedResults      int      `json:"folded_results"`
	ActiveRanges       int      `json:"active_ranges"`
	PlanVersion        int      `json:"plan_version"`
	LastApplied        int      `json:"last_applied_folds"`
	LastModel          string   `json:"last_model,omitempty"`
	RecoveryPending    int      `json:"recovery_tokens_pending"`
	LastReason         string   `json:"last_reason,omitempty"`
}

// prepareResult carries the forwarded body and metering metadata for one
// request.
type prepareResult struct {
	Body           []byte
	Changed        bool
	DecodedRequest bool // changed encoded request now carries plain JSON
	Protocol       string
	Model          string
	Main           bool
	Conversation   string
	ProviderID     string
	Generation     uint64
	Branch         string
	EstSaved       int
	Recovery       int
	Folding        bool
	AppliedFolds   int
	OverBudget     bool
	Budget         int
	Trigger        int
	Target         int
	EstTokens      int
	CanRewrite     bool
	Reason         string
	RequestID      string
	At             time.Time
	SkipMeter      bool
	BodyRead       time.Duration
	PrepareWait    time.Duration
	PrepareTime    time.Duration
	StoreBlocked   bool
	Window         int
	InputBudget    int
	TriggerTokens  int
	TargetTokens   int
}

func normalizeProtocol(p string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", "auto":
		return "", nil
	case "anthropic", "claude", "messages":
		return "anthropic", nil
	case "openai", "openai-chat", "chat", "chat-completions", "responses", "openai-responses":
		return "openai", nil
	case "google", "gemini", "generatecontent":
		return "google", nil
	default:
		return "", fmt.Errorf("context-engine: unsupported protocol %q", p)
	}
}

func protoMarker(p string) string {
	if p == "" {
		return "auto"
	}
	return p
}

func protocolForRequest(base, path string) string {
	lower := strings.ToLower(path)
	switch {
	case strings.Contains(lower, "/messages"):
		return "anthropic"
	case strings.Contains(lower, ":generatecontent"), strings.Contains(lower, ":streamgeneratecontent"):
		return "google"
	case strings.Contains(lower, "/responses"), strings.Contains(lower, "/chat/completions"), strings.Contains(lower, "/completions"):
		return "openai"
	}
	if base != "" {
		return base
	}
	return "openai"
}

// BindURL registers an upstream and returns the loopback base URL the agent
// should use for it.
func (rt *Route) BindURL(upstream, protocol string) (string, error) {
	proto, err := normalizeProtocol(protocol)
	if err != nil {
		return "", err
	}
	if rt == nil || rt.engine == nil {
		return "", errors.New("context-engine: invalid route")
	}
	rt.mu.Lock()
	closed := rt.closed
	rt.mu.Unlock()
	if closed {
		return "", errors.New("context-engine: route closed")
	}
	scheme, auth, basePath, err := parseUpstream(upstream)
	if err != nil {
		return "", err
	}
	ln, err := rt.engine.ensureHTTP()
	if err != nil {
		return "", err
	}
	host := auth
	if h, _, err := splitHostPort(auth, scheme); err == nil {
		host = h
	}
	b := &binding{
		protocol: proto,
		scheme:   scheme,
		auth:     auth,
		host:     host,
		basePath: basePath,
	}
	// The engine accepts local provider bindings explicitly declared by
	// the user. A Codex/OMP HTTPS provider hostname is public-only, even
	// if someone holding its route token tries the direct HTTP path.
	if scheme == "https" && (strings.EqualFold(rt.agent, "codex") || strings.EqualFold(rt.agent, "omp")) {
		b.publicOnly = true
		if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
			b.publicOnly = false
		}
	}
	b.key = protoMarker(proto) + "|" + scheme + "|" + auth + "|" + basePath
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return "", errors.New("context-engine: route closed")
	}
	if _, ok := rt.bindings[b.key]; !ok {
		rt.bindings[b.key] = b
		rt.bindingList = append(rt.bindingList, b)
	}
	rt.addMITMHostForBindingLocked(b)
	rt.mu.Unlock()
	addr := ln.Addr().String()
	base := "http://" + addr + "/ctx/" + rt.token + "/" + protoMarker(proto) + "/" + scheme + "/" + auth + basePath
	return base, nil
}

// MCPServer returns the stdio MCP server definition for this route, starting
// the per-route unix socket lazily. It returns nil when the socket cannot be
// served so the caller can disable context tools.
func (rt *Route) MCPServer() map[string]any {
	rt.mu.Lock()
	if rt.closed || !rt.tools {
		rt.mu.Unlock()
		return nil
	}
	ready := rt.mcpPath != ""
	rt.mu.Unlock()
	if !ready {
		if err := rt.startMCP(); err != nil {
			return nil
		}
	}
	rt.mu.Lock()
	sock := rt.mcpPath
	rt.mu.Unlock()
	if sock == "" {
		return nil
	}
	return map[string]any{
		"type":    "stdio",
		"name":    "codebay-context",
		"command": rt.engine.opts.Exe,
		"args":    []string{"--context-mcp", sock},
		"env":     []string{},
	}
}

// MITMTarget returns proxy origin and CA paths for child processes that need
// CONNECT interception. It returns ok=false until requested for MITM-capable
// agents, or when the engine refuses to run MITM on a platform without CA
// files.
func (rt *Route) MITMTarget() (proxyOrigin, rootCA, combinedCA string, ok bool) {
	if rt == nil || rt.engine == nil {
		return "", "", "", false
	}
	if !rt.wantsMITM() {
		return "", "", "", false
	}
	rt.mu.Lock()
	closed := rt.closed
	rt.mu.Unlock()
	if closed {
		return "", "", "", false
	}
	ln, err := rt.engine.ensureMITM()
	if err != nil || ln == nil {
		return "", "", "", false
	}
	ca, err := rt.engine.ensureCA()
	if err != nil || ca == nil {
		return "", "", "", false
	}
	root, combo := ca.paths()
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return "", "", "", false
	}
	rt.initMITMHostsLocked()
	rt.mu.Unlock()
	return "http://codebay-ctx:" + rt.token + "@" + ln.Addr().String(), root, combo, true
}

func (rt *Route) wantsMITM() bool {
	a := strings.ToLower(rt.agent)
	return strings.Contains(a, "codex") || strings.Contains(a, "omp") || strings.Contains(a, "openai")
}

func parseUpstream(raw string) (scheme, auth, basePath string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", errors.New("context-engine: empty upstream")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	lower := strings.ToLower(raw)
	var rest string
	switch {
	case strings.HasPrefix(lower, "https://"):
		scheme = "https"
		rest = raw[len("https://"):]
	case strings.HasPrefix(lower, "http://"):
		scheme = "http"
		rest = raw[len("http://"):]
	default:
		return "", "", "", errors.New("context-engine: unsupported upstream scheme")
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	if strings.Contains(rest, "@") {
		return "", "", "", errors.New("context-engine: upstream must not contain credentials")
	}
	slash := strings.Index(rest, "/")
	if slash < 0 {
		auth, basePath = rest, ""
	} else {
		auth, basePath = rest[:slash], rest[slash:]
	}
	if auth == "" || strings.ContainsAny(auth, " \t\r\n\\") {
		return "", "", "", errors.New("context-engine: invalid upstream host")
	}
	if _, _, err := splitHostPort(auth, scheme); err != nil {
		return "", "", "", err
	}
	basePath = strings.TrimRight(basePath, "/")
	if badPath(basePath) {
		return "", "", "", errors.New("context-engine: invalid upstream path")
	}
	return scheme, auth, basePath, nil
}

func splitHostPort(auth, scheme string) (host, port string, err error) {
	a := auth
	def := "443"
	if scheme == "http" {
		def = "80"
	}
	if strings.HasPrefix(a, "[") {
		// IPv6 literal.
		end := strings.Index(a, "]")
		if end < 0 {
			return "", "", errors.New("context-engine: invalid IPv6 host")
		}
		host = a[:end+1]
		rest := a[end+1:]
		if strings.HasPrefix(rest, ":") {
			port = rest[1:]
		} else if rest != "" {
			return "", "", errors.New("context-engine: invalid host")
		}
	} else if i := strings.LastIndex(a, ":"); i >= 0 {
		host, port = a[:i], a[i+1:]
	} else {
		host = a
	}
	if host == "" || strings.ContainsAny(host, "/\\@") {
		return "", "", errors.New("context-engine: invalid host")
	}
	if port == "" {
		port = def
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			return "", "", errors.New("context-engine: invalid port")
		}
	}
	if port == "0" || len(port) > 5 {
		return "", "", errors.New("context-engine: invalid port")
	}
	return strings.ToLower(host), port, nil
}

func badPath(p string) bool {
	if p == "" {
		return false
	}
	if strings.Contains(p, "..") || strings.Contains(p, "\\") || strings.ContainsAny(p, "\r\n\x00") {
		return true
	}
	return false
}

func (rt *Route) lookupBinding(marker, scheme, auth, reqPath string) *binding {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed {
		return nil
	}
	var best *binding
	for _, b := range rt.bindingList {
		if b.scheme != scheme || !strings.EqualFold(b.auth, auth) {
			continue
		}
		if protoMarker(b.protocol) != marker {
			continue
		}
		if b.basePath != "" && reqPath != b.basePath && !strings.HasPrefix(reqPath, b.basePath+"/") {
			continue
		}
		if best == nil || len(b.basePath) > len(best.basePath) {
			best = b
		}
	}
	return best
}

func (rt *Route) update(upd RouteUpdate) error {
	rt.planMu.Lock()
	defer rt.planMu.Unlock()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed {
		return errors.New("context-engine: route closed")
	}
	if upd.ProviderID != "" {
		if rt.providerID != upd.ProviderID {
			rt.generation++
			rt.meter = nil
			if rt.providerID != "" {
				rt.window = 0
				rt.maxOutput = 0
			}
			rt.planKey = ""
			rt.planLoaded = false
			rt.plan = plan{}
			rt.candidates = nil
			rt.lastEntries = nil
			rt.retrieval = retrievalState{}
			rt.recovered = nil
			rt.recoveryTokens = 0
			rt.status = routeStatus{}
			rt.calibrationModel = ""
			rt.calibration = 0
			rt.offeredKey = ""
		}
		rt.providerID = upd.ProviderID
	}
	if upd.Model != "" {
		model := canonicalRouteModel(upd.Model)
		if model != rt.model {
			rt.generation++
			rt.meter = nil
			rt.calibrationModel, rt.calibration = "", 0
			rt.window = 0
			rt.maxOutput = 0
		}
		rt.model = model
	}
	if upd.Window > 0 {
		rt.window = upd.Window
	}
	if upd.MaxOutput > 0 {
		rt.maxOutput = upd.MaxOutput
	}
	if upd.Tools != nil {
		rt.tools = *upd.Tools
	}
	return nil
}

func (rt *Route) close() {
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return
	}
	rt.closed = true
	if rt.cancel != nil {
		rt.cancel()
	}
	ln := rt.mcpLn
	srv := rt.mcpSrv
	sock := rt.mcpPath
	rt.mcpLn = nil
	rt.mcpSrv = nil
	rt.mcpPath = ""
	rt.bindings = map[string]*binding{}
	rt.bindingList = nil
	rt.allowedMITM = nil
	conns := rt.mitmConns
	rt.mitmConns = nil
	rt.mu.Unlock()
	for conn := range conns {
		_ = conn.Close()
	}
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if sock != "" {
		_ = removeSocket(sock)
	}
}

// trackMITMConn ties already-authenticated socket lifetime to its route.
// Revoking the route immediately closes its active CONNECT sessions, and a
// token lookup racing with revocation cannot re-register an old connection.
func (rt *Route) trackMITMConn(conn net.Conn) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed {
		return false
	}
	if rt.mitmConns == nil {
		rt.mitmConns = make(map[net.Conn]struct{})
	}
	rt.mitmConns[conn] = struct{}{}
	return true
}

func (rt *Route) untrackMITMConn(conn net.Conn) {
	rt.mu.Lock()
	delete(rt.mitmConns, conn)
	rt.mu.Unlock()
}

func canonicalRouteModel(model string) string {
	model = strings.TrimSpace(model)
	var decoded string
	if json.Unmarshal([]byte(model), &decoded) == nil {
		model = strings.TrimSpace(decoded)
	}
	// DSH's Magpie picker returns ["magpie", "provider/model"], but
	// the local Magpie gateway receives the qualified provider/model on the
	// OpenAI wire. Retain that qualification: never borrow a window from a
	// different provider merely because the model slug happens to match.
	var selector []string
	if json.Unmarshal([]byte(model), &selector) == nil && len(selector) == 2 && selector[0] == "magpie" {
		qualified := strings.TrimSpace(selector[1])
		provider, name, ok := strings.Cut(qualified, "/")
		if ok && strings.TrimSpace(provider) != "" && strings.TrimSpace(name) != "" {
			return qualified
		}
	}
	return model
}

// matchesBudgetModel preserves the route selector as its generation identity.
// Claude's explicit [1m] suffix is a picker mode, not part of the wire model.
// Other protocols and agents retain exact canonical matching.
func (rt *Route) matchesBudgetModel(model string) bool {
	if rt.model == "" {
		return false
	}
	wire := canonicalRouteModel(model)
	if wire == rt.model {
		return true
	}
	if rt.agent == "claudeCode" {
		if declared, _ := contextlaunch.ClaudeDeclaredModelWindow(rt.model); declared != "" {
			return wire == declared
		}
	}
	return false
}

// Do not classify arbitrary POST bodies as model calls. Restrict context
// rewriting to known inference endpoints; control plane and native compact
// endpoints may contain model-looking payloads but must remain transparent.
func isModelPost(method, path string, body []byte) bool {
	if method != http.MethodPost || len(body) == 0 {
		return false
	}
	path = strings.ToLower(strings.TrimSuffix(path, "/"))
	for _, suffix := range []string{"/messages", "/chat/completions", "/completions", "/responses", ":generatecontent", ":streamgeneratecontent"} {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}

func (rt *Route) requestMeta(r *http.Request, path, protocol string, body []byte) *prepareResult {
	modelHint := rt.getModel()
	reqID := strings.TrimSpace(r.Header.Get("x-request-id"))
	if reqID == "" {
		reqID = strings.TrimSpace(r.Header.Get("request-id"))
	}
	if reqID == "" {
		reqID = "gen-" + randomHex(16)
	}
	if !isModelPost(r.Method, path, body) {
		return &prepareResult{
			Body: body, Protocol: "raw", Model: modelHint, RequestID: reqID,
			At: time.Now(), SkipMeter: true,
		}
	}
	// Any body-integrity declaration makes the wire body immutable, whether
	// the representation is plain JSON or compressed.
	if hasBodyIntegrityHeaders(r.Header) {
		return rt.prepareWithObserveReason(r.Context(), body, protocol, path, modelHint, reqID, "request body integrity protected")
	}
	encoding := contextBodyEncoding(r.Header)
	if encoding == "identity" {
		return rt.prepareContext(r.Context(), body, protocol, path, modelHint, reqID)
	}
	decoded, ok := decodeContextBody(body, encoding, maxDecodedContextBody)
	if !ok {
		return rt.prepareWithObserveReason(r.Context(), body, protocol, path, modelHint, reqID, "unsupported request encoding")
	}
	meta := rt.prepareContext(r.Context(), decoded, protocol, path, modelHint, reqID)
	if !meta.Changed {
		// The parser inspected plain JSON but the original encoded bytes and
		// headers remain authoritative if no context rewrite took place.
		meta.Body = body
	} else {
		// Modified JSON is sent as identity with a newly computed length;
		// retaining the old Content-Encoding would corrupt the request.
		meta.DecodedRequest = true
	}
	return meta
}

// handleProxy is invoked by the loopback HTTP server for an allowed binding.
func (rt *Route) handleProxy(w http.ResponseWriter, r *http.Request, target, protocol, pathHint string, b *binding) {
	if isWebSocketUpgrade(r) {
		http.Error(w, "WebSocket upgrades are not supported; use HTTP POST", http.StatusUpgradeRequired)
		return
	}
	readStarted := time.Now()
	body, err := readBodyLimit(r.Body, 64<<20)
	readTime := time.Since(readStarted)
	if err != nil {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	meta := rt.requestMeta(r, pathHint, protocol, body)
	meta.BodyRead = readTime
	if needAbort := rt.forward(w, r, target, meta, b != nil && b.publicOnly); needAbort {
		panic(http.ErrAbortHandler)
	}
}

func (rt *Route) getModel() string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.model
}

// beginSessionAccess prevents an old route from repopulating a cleared
// session. Keep the returned read lock until all persistence is complete.
func (rt *Route) beginSessionAccess() bool {
	if rt.gate == nil {
		return true
	}
	rt.gate.mu.RLock()
	if rt.epoch != rt.gate.epoch {
		rt.gate.mu.RUnlock()
		return false
	}
	return true
}

func (rt *Route) endSessionAccess() {
	if rt.gate != nil {
		rt.gate.mu.RUnlock()
	}
}

// prepare computes the folded request body, persists new folds and updates
// status. It retries on optimistic plan version conflicts without touching the
// network.
func (rt *Route) prepare(body []byte, protocol, pathHint, modelHint, requestID string) *prepareResult {
	return rt.prepareContext(context.Background(), body, protocol, pathHint, modelHint, requestID)
}

func (rt *Route) prepareContext(ctx context.Context, body []byte, protocol, pathHint, modelHint, requestID string) *prepareResult {
	return rt.prepareWithObserveReason(ctx, body, protocol, pathHint, modelHint, requestID, "")
}

func (rt *Route) prepareWithObserveReason(ctx context.Context, body []byte, protocol, pathHint, modelHint, requestID, observeReason string) (result *prepareResult) {
	waitStarted := time.Now()
	if !rt.beginSessionAccess() {
		return &prepareResult{Body: body, Protocol: protocol, Model: modelHint, RequestID: requestID, At: time.Now(), Reason: "session cleared", SkipMeter: true}
	}
	defer rt.endSessionAccess()
	rt.planMu.Lock()
	wait := time.Since(waitStarted)
	prepareStarted := time.Now()
	rt.mu.Lock()
	providerID, generation := rt.providerID, rt.generation
	rt.mu.Unlock()
	defer func() {
		if result != nil {
			result.ProviderID, result.Generation = providerID, generation
			result.PrepareWait = wait
			result.PrepareTime = time.Since(prepareStarted)
		}
		rt.planMu.Unlock()
	}()
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil || (rt.ctx != nil && rt.ctx.Err() != nil) {
			// A queued request can be cancelled or its route retired while
			// waiting for the folding plan. Never parse or mutate the plan
			// for work the agent has already abandoned.
			return &prepareResult{Body: body, Protocol: protocol, Model: modelHint, RequestID: requestID, At: time.Now(), Reason: "cancelled before preparation", SkipMeter: true}
		}
		if observeReason != "" {
			// Unknown/immutable wire requests cannot establish that they
			// are the main inference merely from the route's model hint.
			// Preserve an already verified main sample/plan. Auxiliary
			// usage may still be recorded if the response identifies it.
			res := &prepareResult{Protocol: protocol, Model: modelHint, RequestID: requestID, At: time.Now(), Reason: observeReason}
			rt.mu.Lock()
			noObservation := rt.status.At == 0
			rt.mu.Unlock()
			if noObservation {
				rt.recordObserve(res)
			}
			res.Body = body
			return res
		}
		res, retry := rt.prepareOnce(body, protocol, pathHint, modelHint, requestID)
		if retry {
			continue
		}
		return res
	}
	return &prepareResult{
		Body:      body,
		Protocol:  protocol,
		Model:     modelHint,
		Main:      true,
		RequestID: requestID,
		At:        time.Now(),
		Reason:    "plan conflict; forwarded original",
	}
}

func (rt *Route) prepareOnce(body []byte, protocol, pathHint, modelHint, requestID string) (*prepareResult, bool) {
	now := time.Now()
	res := &prepareResult{
		Body:      body,
		Protocol:  protocol,
		Model:     modelHint,
		RequestID: requestID,
		At:        now,
	}
	parsed, err := parseRequest(body, protocol, pathHint, modelHint)
	if err != nil {
		res.Main = classifyMain(modelHint)
		res.Reason = "unparsable request"
		if res.Main {
			rt.recordObserve(res)
		}
		return res, false
	}
	model := parsed.Model
	if model == "" {
		model = modelHint
	}
	res.Model = model
	res.Main = parsed.Main
	if !parsed.Main {
		// Auxiliary requests (worker/orchestrator side channels) are metered
		// separately and never mutate folding state or consume recovery.
		res.Reason = "auxiliary request; observe only"
		res.EstTokens = EstimateTokens(string(body))
		return res, false
	}
	if !parsed.CanRewrite {
		res.CanRewrite = false
		res.Reason = parsed.Reason
		rt.recordObserve(res)
		return res, false
	}

	rt.mu.Lock()
	rt.turn++
	turn := rt.turn
	providerID := rt.providerID
	scale := 100
	if rt.calibrationModel == model {
		scale = max(scale, rt.calibration)
	}
	window := rt.window
	tools := rt.tools
	maxOutput := rt.maxOutput
	if !rt.matchesBudgetModel(model) {
		window = 0
		maxOutput = 0
	}
	closed := rt.closed
	rt.cleanRecoveredLocked(turn)
	rt.mu.Unlock()
	if closed {
		res.Reason = "route closed"
		return res, false
	}
	if window <= 0 {
		if strings.EqualFold(rt.agent, "codex") {
			// Codex model/catalog windows are host-, account- and model-
			// specific. Only use explicitly supplied exact overrides here;
			// the adapter initializes and refreshes the actual runtime window.
			window = rt.engine.explicitModelWindow(model)
		} else {
			window = rt.engine.modelWindow(model)
		}
	}
	if window <= 0 {
		res.Reason = "unknown model window; observe only"
		rt.recordObserveWithBudget(res, 0, 0)
		return res, false
	}
	if !tools {
		res.Reason = "recovery tools unavailable; observe only"
		rt.recordObserveWithBudget(res, window, 0)
		return res, false
	}
	reserve := requestMaxOutput(protocol, parsed.Root)
	if reserve <= 0 {
		reserve = maxOutput
	}
	if reserve <= 0 {
		reserve = 8000
	}
	margin := max(window/20, 512)
	budget := window - reserve - margin
	if budget <= 0 {
		res.Reason = "output reserve exceeds window; observe only"
		rt.recordObserveWithBudget(res, window, 0)
		return res, false
	}
	trigger := budget * 80 / scale
	target := budget * 65 / scale
	est := EstimateTokens(string(body))
	res.Window = window
	res.Budget = budget
	res.Trigger = trigger
	res.Target = target
	res.EstTokens = est

	conversation := shortHash(rt.sessionID+"\x00"+providerID+"\x00"+parsed.Protocol+"\x00"+model+"\x00"+parsed.System+"\x00"+parsed.FirstUser, 16)
	rt.retrieval.begin(conversation, parsed.taskIndex, parsed.Query, budget)
	res.Conversation = conversation
	res.Branch = conversation

	// Load and cache the plan for this conversation.
	storeAvail := rt.engine.store != nil && rt.engine.store.available()
	rt.mu.Lock()
	if rt.planKey != conversation {
		rt.planKey = conversation
		rt.plan = plan{}
		rt.planLoaded = false
	}
	cachedPlan := rt.plan
	loaded := rt.planLoaded
	rt.mu.Unlock()
	if !loaded && storeAvail {
		p, err := rt.engine.store.loadPlan(rt.sessionID, conversation, conversation)
		if err == nil {
			cachedPlan = p
			rt.mu.Lock()
			rt.plan = p
			rt.planLoaded = true
			rt.mu.Unlock()
		}
	}

	// Match existing entries against units in the current request.
	unitByKey := map[string]*foldUnit{}
	dupKey := map[string]bool{}
	for _, u := range parsed.Units {
		if _, ok := unitByKey[u.Key]; ok {
			dupKey[u.Key] = true
		}
		unitByKey[u.Key] = u
	}
	matchedByKey := map[string]planEntry{}
	matchedUnitKeys := map[string]bool{}
	var matchedOrder []*foldUnit
	for _, e := range cachedPlan.Entries {
		if dupKey[e.Key] {
			continue
		}
		u := unitByKey[e.Key]
		if u == nil || !u.Foldable {
			continue
		}
		if sha256Hex(u.Text) != e.OriginalHash {
			continue
		}
		matchedByKey[e.Key] = e
		matchedUnitKeys[e.Key] = true
	}
	// An edited sibling invalidates the entire signed batch, even for a
	// previously cached plan. A new fold must pass all batch checks again.
	for _, b := range parsed.Batches {
		if !b.Signed {
			continue
		}
		complete := true
		for _, u := range b.Units {
			if !matchedUnitKeys[u.Key] {
				complete = false
				break
			}
		}
		if !complete {
			for _, u := range b.Units {
				delete(matchedByKey, u.Key)
				delete(matchedUnitKeys, u.Key)
			}
		}
	}

	refIndex := map[string]int{}
	for _, u := range parsed.Units {
		if e, ok := matchedByKey[u.Key]; ok {
			refIndex[e.ContentID] = len(matchedOrder)
			matchedOrder = append(matchedOrder, u)
		}
	}
	baseReplacements := map[string]string{}
	for _, u := range matchedOrder {
		baseReplacements[u.Key] = matchedByKey[u.Key].Text
	}
	// Range summaries: only current version, contiguous, non-overlapping.
	validRanges := make([]planRange, 0)
	covered := map[string]bool{}
	for _, rng := range cachedPlan.Ranges {
		indices := make([]int, 0, len(rng.Refs))
		seen := map[string]bool{}
		ok := len(rng.Refs) >= 1 && strings.TrimSpace(rng.Text) != ""
		for _, ref := range rng.Refs {
			if seen[ref] {
				ok = false
				break
			}
			seen[ref] = true
			found, exists := refIndex[ref]
			if !exists {
				ok = false
				break
			}
			indices = append(indices, found)
		}
		if ok {
			for i := 1; i < len(indices); i++ {
				if indices[i] != indices[i-1]+1 {
					ok = false
					break
				}
			}
		}
		if ok {
			for _, idx := range indices {
				if covered[matchedOrder[idx].Key] {
					ok = false
					break
				}
			}
		}
		if !ok {
			continue
		}
		for _, idx := range indices {
			delete(baseReplacements, matchedOrder[idx].Key)
		}
		for j, idx := range indices {
			u := matchedOrder[idx]
			key := u.Key
			if j == 0 {
				baseReplacements[key] = rng.Text + "\nref=" + rng.Refs[0]
			} else {
				baseReplacements[key] = rangePointerText(rng.ID, rng.Refs[j])
			}
			covered[key] = true
		}
		validRanges = append(validRanges, rng)
	}

	if len(baseReplacements) > 0 {
		for _, u := range parsed.Units {
			if u.Dialogue || covered[u.Key] {
				continue
			}
			if _, ok := baseReplacements[u.Key]; !ok {
				continue
			}
			if e, ok := matchedByKey[u.Key]; ok && strings.Contains(e.Text, "Read originals and proactively") {
				baseReplacements[u.Key] = compactHistory(e.ContentID, u)
			}
		}
	}
	baseEst := estWithReplacements(est, parsed.Units, baseReplacements)
	apply := cloneStringMap(baseReplacements)
	newEntries := map[string]planEntry{}
	allowNew := tools && storeAvail && window > 0 && budget > 0
	res.Reason = ""
	storedBlocked := false
	var originals []contentRow
	// Offer one chance to summarize before falling back to local extraction.
	// Never defer when a request would consume the reserved safety margin.
	var candidates []candidate
	offered := false
	if allowNew && baseEst+256 < budget*90/scale && baseEst*scale >= budget*55 {
		candidates = visibleCandidates(rt.sessionID, parsed.Units, apply)
		if len(candidates) >= 2 {
			key := conversation + ":" + candidates[0].entry.ContentID
			if rt.offeredKey != key && parsed.offerRange(candidates, true) {
				rt.offeredKey = key
				offered = true
			}
		}
	}
	shouldFold := baseEst > trigger && allowNew && !offered
	// Dense repetitive dialogue benefits from a larger fold while sparse
	// conversation and recent tool batches retain their normal protection.
	if shouldFold {
		noisy, sourceTokens, repeatedTokens := 0, 0, 0
		for _, u := range parsed.Units {
			if !u.Dialogue && u.Foldable && !matchedUnitKeys[u.Key] && sourcePreview("", u.Text) != "" {
				sourceTokens += u.Tokens
				if repeatedSource(u.Text) {
					repeatedTokens += u.Tokens
				}
			}
			if u.Dialogue && repeatedLayout(u.Text) && !matchedUnitKeys[u.Key] {
				noisy += u.Tokens
			}
		}
		if sourceTokens > baseEst/2 {
			target = budget * 34 / scale
			res.Target = target
		}
		if repeatedTokens > baseEst/2 {
			target = budget * 18 / scale
			res.Target = target
		}
		if noisy > baseEst/2 {
			target = budget * 10 / scale
			res.Target = target
		}
	}

	if shouldFold {
		// New candidates grouped by batch, oldest first.
		byBatch := map[int][]*foldUnit{}
		var batchOrder []int
		batches := map[int]*foldBatch{}
		for _, b := range parsed.Batches {
			batches[b.ID] = b
		}
		for _, u := range parsed.Units {
			if u == nil || !u.Foldable {
				continue
			}
			if matchedUnitKeys[u.Key] {
				continue
			}

			if rt.isRecovered(u.Text) || strings.Contains(u.Text, "context_read ref=") {
				continue
			}
			if !u.Dialogue && u.Tokens < 64 {
				continue
			}
			if _, ok := byBatch[u.Batch]; !ok {
				batchOrder = append(batchOrder, u.Batch)
			}
			byBatch[u.Batch] = append(byBatch[u.Batch], u)
		}
		sort.SliceStable(batchOrder, func(i, j int) bool {
			return batches[batchOrder[i]].Order < batches[batchOrder[j]].Order
		})
		curEst := baseEst
		for _, bid := range batchOrder {
			if curEst <= target {
				break
			}

			units := byBatch[bid]
			sort.SliceStable(units, func(i, j int) bool { return units[i].Pos < units[j].Pos })
			// Signed parallel batches fold all units or none.
			batch := batches[bid]
			if batch != nil && batch.Signed {
				allOK := true
				for _, bu := range batch.Units {
					if matchedUnitKeys[bu.Key] {
						continue
					}
					if !bu.Foldable || rt.isRecovered(bu.Text) || strings.Contains(bu.Text, "context_read ref=") || bu.Tokens < 64 {
						allOK = false
						break
					}
				}
				if !allOK {
					continue
				}
			}
			type pending struct {
				unit    *foldUnit
				entry   planEntry
				summary string
			}
			var group []pending
			for _, u := range units {
				origHash := sha256Hex(u.Text)
				ref := contentID(rt.sessionID, u.Key, origHash)
				summary := compactHistory(ref, u)
				summaryTokens := EstimateTokens(summary)
				if summaryTokens <= 0 || summaryTokens >= u.Tokens {
					continue
				}
				entry := planEntry{
					Key:           u.Key,
					ContentID:     ref,
					OriginalHash:  origHash,
					TextHash:      sha256Hex(summary),
					Text:          summary,
					OrigTokens:    u.Tokens,
					SummaryTokens: summaryTokens,
					Active:        true,
				}
				group = append(group, pending{unit: u, entry: entry, summary: summary})
			}
			if len(group) == 0 {
				continue
			}
			if batch != nil && batch.Signed && len(group) != len(units) {
				// Signed parallel batches fold all candidates or none.
				continue
			}
			// Commit originals for the whole batch before exposing summaries.

			nowMs := now.UnixMilli()
			for _, p := range group {
				row := contentRow{
					ID:           p.entry.ContentID,
					SessionID:    rt.sessionID,
					Conversation: conversation,
					Branch:       conversation,
					CallID:       p.unit.Key,
					ContentHash:  p.entry.OriginalHash,
					Raw:          p.unit.Text,
					LineCount:    len(splitLines(p.unit.Text)),
					Summary:      p.summary,
					CreatedAt:    nowMs,
				}
				originals = append(originals, row)
			}
			for _, p := range group {
				newEntries[p.unit.Key] = p.entry
				apply[p.unit.Key] = p.entry.Text
				curEst -= max(p.unit.Tokens-p.entry.SummaryTokens, 0)
			}
		}
		res.EstTokens = curEst
	} else {
		res.EstTokens = baseEst
	}

	// Build the new plan in unit order, keeping only matched entries and new
	// entries that survived storage.
	entriesInOrder := make([]planEntry, 0, len(matchedOrder)+len(newEntries))
	for _, u := range parsed.Units {
		if e, ok := matchedByKey[u.Key]; ok {
			entriesInOrder = append(entriesInOrder, e)
			continue
		}
		if e, ok := newEntries[u.Key]; ok {
			entriesInOrder = append(entriesInOrder, e)
		}
	}
	// All validated ranges refer only to matched entries retained above.
	keptRanges := validRanges
	newPlan := plan{Version: cachedPlan.Version, Entries: entriesInOrder, Ranges: keptRanges}
	changedPlan := !plansEqual(cachedPlan, newPlan)
	if changedPlan {
		newPlan.Version = cachedPlan.Version + 1
		if storeAvail {
			err := rt.engine.store.savePlan(rt.sessionID, conversation, conversation, newPlan, cachedPlan.Version, originals...)
			if errors.Is(err, errPlanConflict) {
				rt.mu.Lock()
				rt.planLoaded = false
				rt.mu.Unlock()
				return nil, true
			}
			if err != nil {
				storedBlocked = true
				res.Reason = "storage unavailable; new folds paused"
				// Revert to previously matched plan only, using fresh slices.
				keptEntries := make([]planEntry, 0, len(matchedOrder))
				for _, u := range parsed.Units {
					if e, ok := matchedByKey[u.Key]; ok {
						keptEntries = append(keptEntries, e)
					}
				}
				newPlan = plan{Version: cachedPlan.Version, Entries: keptEntries, Ranges: append([]planRange(nil), keptRanges...)}
				changedPlan = false
				apply = cloneStringMap(baseReplacements)
				res.EstTokens = baseEst
			}
		}
	}
	if storeAvail && changedPlan {
		rt.mu.Lock()
		rt.plan = newPlan
		rt.planKey = conversation
		rt.planLoaded = true
		rt.mu.Unlock()
	} else if storeAvail && !changedPlan {
		rt.mu.Lock()
		if rt.planKey == conversation {
			rt.plan = newPlan
			rt.planLoaded = true
		}
		rt.mu.Unlock()
	}

	res.Body = body
	res.Changed = false
	// If previews alone overflow, retain the references and drop previews
	// only for this request. Never alter the durable summaries or latest turn.
	if estWithReplacements(est, parsed.Units, apply)*scale > budget*100 {
		for _, entry := range newPlan.Entries {
			if !covered[entry.Key] {
				if unitByKey[entry.Key].Dialogue {
					apply[entry.Key] = "[context-engine] ref=" + entry.ContentID
				} else {
					apply[entry.Key] = "[context-engine] Older tool output folded into ref=" + entry.ContentID
				}
			}
		}
	}
	after := estWithReplacements(est, parsed.Units, apply)
	// Guidance needs the current headroom before the final wire size is known.
	rt.retrieval.setHeadroom(budget - after*scale/100)
	recoverRelevant(parsed.Query, parsed.Units, apply, min(1024, budget*100/scale-after-256))
	if shouldFold || storedBlocked {
		candidates = nil
	}
	if allowNew && !storedBlocked && candidates == nil {
		candidates = visibleCandidates(rt.sessionID, parsed.Units, apply)
	}
	// Keep bounds discoverable even after the one-time reminder expires.
	if !offered && after+256 < budget*90/scale && len(newEntries) == 0 {
		parsed.offerRange(candidates, false)
	}
	if len(apply) > 0 && after+512 < budget*100/scale {
		sourceNotes(parsed, apply, min(1800, budget*100/scale-after-1600))
		rt.retrieval.guide(parsed, apply)
	}
	if len(apply) > 0 || parsed.changed {
		if out, changed := parsed.finalize(apply); changed {
			res.Body = out
			res.Changed = true
		}
	}

	origTokens := 0
	newTokens := 0
	for _, u := range parsed.Units {
		rep, ok := apply[u.Key]
		if !ok {
			continue
		}
		origTokens += u.Tokens
		newTokens += EstimateTokens(rep)
	}
	res.EstSaved = max(origTokens-newTokens, 0)
	res.Folding = len(apply) > 0
	res.AppliedFolds = len(apply)
	res.EstTokens = est
	if res.Changed {
		res.EstTokens = EstimateTokens(string(res.Body))
	}
	res.OverBudget = res.EstTokens*scale > budget*100
	if res.OverBudget {
		if res.Reason == "" {
			res.Reason = "still over input budget; native compaction may be needed"
		}
	}

	rt.mu.Lock()
	rt.candidates = candidates
	recovery := rt.recoveryTokens
	rt.recoveryTokens = 0
	res.Recovery = recovery
	rt.lastEntries = append([]planEntry(nil), newPlan.Entries...)
	st := &rt.status
	st.At = res.At.UnixMilli()
	st.Saved = res.EstSaved
	st.SessionID = rt.sessionID
	st.Model = rt.model
	st.Protocol = protocol
	st.Tools = rt.tools
	st.Storage = storageState(rt.engine, storedBlocked)
	st.Window = window
	st.MaxOutput = reserve
	st.InputBudget = budget
	st.TriggerTokens = trigger
	st.TargetTokens = target
	st.LastInputTokens = res.EstTokens
	st.OverBudget = res.OverBudget
	st.FoldedResults = len(newPlan.Entries)
	st.ActiveRanges = len(keptRanges)
	st.PlanVersion = newPlan.Version
	st.LastApplied = res.AppliedFolds
	st.LastModel = model
	st.RecoveryPending = rt.recoveryTokens
	st.LastReason = res.Reason
	rt.retrieval.setHeadroom(budget - res.EstTokens*scale/100)
	rt.mu.Unlock()
	return res, false
}

func (rt *Route) recordObserve(res *prepareResult) {
	rt.recordObserveWithBudget(res, 0, 0)
}

func (rt *Route) recordObserveWithBudget(res *prepareResult, window, budget int) {
	// Estimate outside the route state lock so large observe-only requests
	// do not block unrelated status reads or upstream response accounting.
	if res.EstTokens == 0 && len(res.Body) > 0 {
		res.EstTokens = EstimateTokens(string(res.Body))
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.retrieval = retrievalState{}
	rt.lastEntries = nil
	rt.candidates = nil
	st := &rt.status
	*st = routeStatus{At: res.At.UnixMilli()}
	st.SessionID = rt.sessionID
	st.Model = rt.model
	st.Protocol = res.Protocol
	st.Tools = rt.tools
	st.Storage = storageState(rt.engine, false)
	st.Window = window
	if budget > 0 {
		st.InputBudget = budget
		st.TriggerTokens = budget * 80 / 100
		st.TargetTokens = budget * 65 / 100
	}
	st.LastInputTokens = res.EstTokens
	st.OverBudget = false
	st.LastApplied = 0
	st.LastModel = res.Model
	st.LastReason = res.Reason
	st.RecoveryPending = rt.recoveryTokens
}

func (rt *Route) cleanRecoveredLocked(turn int) {
	for h, at := range rt.recovered {
		if turn-at > 2 {
			delete(rt.recovered, h)
		}
	}
}

func (rt *Route) isRecovered(text string) bool {
	h := sha256Hex(text)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.recovered) == 0 {
		return false
	}
	return rt.recovered[h] > 0
}

// markRecovered protects content just returned by context_read/search from
// being folded again on the next request.
func (rt *Route) markRecovered(text string, tokens int) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.recovered == nil {
		rt.recovered = map[string]int{}
	}
	rt.recovered[sha256Hex(text)] = rt.turn
	rt.recoveryTokens += tokens
	rt.status.RecoveryPending = rt.recoveryTokens
}

func storageState(e *Engine, blocked bool) string {
	if e == nil || e.store == nil {
		return "unavailable"
	}
	if e.store.disabled {
		return "disabled"
	}
	if blocked {
		return "paused"
	}
	return "ok"
}

func contentID(sessionID, key, origHash string) string {
	return "ctx-" + shortHash(sessionID+"\x00"+key+"\x00"+origHash, 16)
}

func rangePointerText(rangeID string, ref string) string {
	return fmt.Sprintf("[context-engine] Historical data folded into range summary id=%s ref=%s", rangeID, ref)
}

func estWithReplacements(est int, units []*foldUnit, apply map[string]string) int {
	total := est
	for _, u := range units {
		rep, ok := apply[u.Key]
		if !ok {
			continue
		}
		total -= u.Tokens - EstimateTokens(rep)
	}
	return max(total, 1)
}

func cloneStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func plansEqual(a, b plan) bool {
	if len(a.Entries) != len(b.Entries) || len(a.Ranges) != len(b.Ranges) {
		return false
	}
	for i := range a.Entries {
		if a.Entries[i] != b.Entries[i] {
			return false
		}
	}
	for i := range a.Ranges {
		if a.Ranges[i].ID != b.Ranges[i].ID || a.Ranges[i].Text != b.Ranges[i].Text {
			return false
		}
		if len(a.Ranges[i].Refs) != len(b.Ranges[i].Refs) {
			return false
		}
		for j := range a.Ranges[i].Refs {
			if a.Ranges[i].Refs[j] != b.Ranges[i].Refs[j] {
				return false
			}
		}
	}
	return true
}

func requestMaxOutput(protocol string, root map[string]json.RawMessage) int {
	readInt := func(raw json.RawMessage) int {
		var n json.Number
		if json.Unmarshal(raw, &n) == nil {
			if v, err := n.Int64(); err == nil {
				return int(v)
			}
			if f, err := n.Float64(); err == nil {
				return int(f)
			}
		}
		return 0
	}
	if root == nil {
		return 0
	}
	if protocol == "google" {
		if raw, ok := root["generationConfig"]; ok {
			var gc map[string]json.RawMessage
			if json.Unmarshal(raw, &gc) == nil {
				if v, ok := gc["maxOutputTokens"]; ok {
					return readInt(v)
				}
			}
		}
		return 0
	}
	for _, key := range []string{"max_output_tokens", "max_completion_tokens", "max_tokens"} {
		if raw, ok := root[key]; ok {
			if v := readInt(raw); v > 0 {
				return v
			}
		}
	}
	return 0
}

func (rt *Route) statusSnapshot() routeStatus {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	st := rt.status
	for _, c := range rt.candidates {
		st.VisibleRefs = append(st.VisibleRefs, c.entry.ContentID)
	}
	for _, entry := range rt.lastEntries[max(0, len(rt.lastEntries)-64):] {
		st.ActiveRefs = append(st.ActiveRefs, entry.ContentID)
	}
	st.SessionID = rt.sessionID
	if st.Model == "" {
		st.Model = rt.model
	}
	if st.Protocol == "" {
		st.Protocol = rt.protocol
	}
	st.LastModel = rt.status.LastModel
	if st.Storage == "" {
		st.Storage = storageState(rt.engine, false)
	}
	st.Tools = rt.tools
	return st
}

var _ = tls.VersionTLS12

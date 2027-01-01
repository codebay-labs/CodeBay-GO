package contextengine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"time"
)

// Options configures a built-in context engine instance. All listeners are
// created lazily on first use so an idle daemon holds no ports or child
// certificate authority files.
type Options struct {
	Dir        string
	Exe        string
	MaxBytes   int64
	Models     map[string]int
	HTTPListen func(network, addr string) (net.Listener, error)
	MITMListen func(network, addr string) (net.Listener, error)
}

// RouteOptions describes one agent session route.
type RouteOptions struct {
	SessionID  string
	ProviderID string
	Agent      string
	Protocol   string
	WorkDir    string
	Model      string
	Window     int
	MaxOutput  int
	Tools      bool
}

// RouteUpdate updates metadata discovered after a route is opened.
type RouteUpdate struct {
	ProviderID string
	Model      string
	Window     int
	MaxOutput  int
	Tools      *bool
}

// UsageQuery selects the metering window for one session turn.
type UsageQuery struct {
	SessionID  string
	ProviderID string
	Start      int64
	End        int64
}

// Reading is the metering snapshot returned for a session turn.
type Reading struct {
	Folds        int
	StorageBytes int64
	Health       string
	Reason       string
	ProxyUsage   string
	Window       int

	Input       uint64
	Output      uint64
	Compression int
	Recovery    int
}

// Engine hosts loopback HTTP routes, a per-child MITM proxy, SQLite storage
// and the recovery MCP servers for all sessions of one daemon.
type Engine struct {
	opts  Options
	store *store

	httpOnce sync.Once
	httpLn   net.Listener
	httpSrv  *http.Server
	httpErr  error

	mitmOnce sync.Once
	mitmLn   net.Listener
	mitmErr  error

	caOnce sync.Once
	ca     *certAuthority
	caErr  error

	mcpOnce sync.Once
	mcpDir  string
	mcpErr  error

	models         map[string]int
	explicitModels map[string]int

	mu           sync.Mutex
	byToken      map[string]*Route
	bySess       map[string]*Route
	sessionGates sync.Map // session ID -> *sessionGate
	closed       bool
	shutdown     chan struct{}

	wg sync.WaitGroup

	httpClientOnce   sync.Once
	httpClientVal    *http.Client
	publicClientOnce sync.Once
	publicClientVal  *http.Client
	publicDial       func(context.Context, string, string) (net.Conn, error)
	codexPublicOnce  sync.Once
	codexPublicVal   *http.Client
	officialProxy    func(*url.URL) (*url.URL, error)
}

// New creates an engine rooted at opts.Dir. Storage failures degrade to
// observe-only rather than preventing the daemon from starting.
func New(opts Options) *Engine {
	if opts.Dir == "" {
		opts.Dir = filepath.Join(os.TempDir(), "codebay-context-engine")
	}
	if opts.Exe == "" {
		if exe, err := os.Executable(); err == nil {
			opts.Exe = exe
		}
	}
	e := &Engine{
		opts:          opts,
		store:         openStore(opts.Dir, opts.MaxBytes),
		byToken:       map[string]*Route{},
		bySess:        map[string]*Route{},
		shutdown:      make(chan struct{}),
		publicDial:    dialPublicContext,
		officialProxy: officialProxyFromEnvironment(),
	}
	e.models = loadModelWindows(opts.Models)
	e.explicitModels = map[string]int{}
	mergeModelWindows(e.explicitModels, os.Getenv("CODEBAY_CONTEXT_MODEL_WINDOWS"))
	for model, window := range opts.Models {
		if window > 0 && strings.TrimSpace(model) != "" {
			e.explicitModels[strings.ToLower(strings.TrimSpace(model))] = window
		}
	}

	return e
}

// StoreError reports why persistent state is unavailable, if it is.
func (e *Engine) StoreError() error {
	if e.store == nil {
		return errors.New("context-engine: store not initialized")
	}
	if !e.store.available() {
		if e.store.lastErr != nil {
			return e.store.lastErr
		}
		return errors.New("context-engine: store unavailable")
	}
	return nil
}

// sessionGate serializes explicit clearing with persistent writes for one
// session, including writes from routes that were replaced before the clear.
// No engine-global lock is held while waiting for a session to drain.
type sessionGate struct {
	mu    sync.RWMutex
	epoch uint64
}

func (e *Engine) sessionGate(id string) *sessionGate {
	if gate, ok := e.sessionGates.Load(id); ok {
		return gate.(*sessionGate)
	}
	gate, _ := e.sessionGates.LoadOrStore(id, &sessionGate{})
	return gate.(*sessionGate)
}

// OpenRoute registers a new session route and returns its proxy handle.
func (e *Engine) OpenRoute(ctx context.Context, opts RouteOptions) (*Route, error) {
	if opts.SessionID == "" {
		return nil, errors.New("context-engine: empty session id")
	}
	gate := e.sessionGate(opts.SessionID)
	gate.mu.RLock()
	defer gate.mu.RUnlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errors.New("context-engine: engine closed")
	}
	if old := e.bySess[opts.SessionID]; old != nil {
		e.removeRouteLocked(old)
	}
	token := randomHex(32)
	routeCtx, routeCancel := context.WithCancel(context.Background())
	rt := &Route{
		engine:      e,
		token:       token,
		sessionID:   opts.SessionID,
		gate:        gate,
		epoch:       gate.epoch,
		generation:  1,
		providerID:  opts.ProviderID,
		agent:       opts.Agent,
		protocol:    opts.Protocol,
		workDir:     opts.WorkDir,
		model:       canonicalRouteModel(opts.Model),
		window:      opts.Window,
		maxOutput:   opts.MaxOutput,
		tools:       opts.Tools,
		bindings:    map[string]*binding{},
		allowedMITM: map[string]bool{},
		recovered:   map[string]int{},
		createdAt:   time.Now(),
		ctx:         routeCtx,
		cancel:      routeCancel,
	}
	rt.initMITMHosts()
	e.byToken[token] = rt
	e.bySess[opts.SessionID] = rt
	return rt, nil
}

// UpdateRoute merges new metadata into an existing session route.
func (e *Engine) UpdateRoute(sessionID string, upd RouteUpdate) error {
	e.mu.Lock()
	rt := e.bySess[sessionID]
	if rt == nil {
		closed := e.closed
		e.mu.Unlock()
		if closed {
			return errors.New("context-engine: engine closed")
		}
		return errors.New("context-engine: unknown session route")
	}
	e.mu.Unlock()
	if err := rt.update(upd); err != nil {
		return err
	}
	return nil
}

// CloseRoute revokes a session route, its token and its MCP socket.
func (e *Engine) CloseRoute(sessionID string) {
	e.mu.Lock()
	rt := e.bySess[sessionID]
	if rt != nil {
		e.removeRouteLocked(rt)
	}
	e.mu.Unlock()
}

// ClearSession removes persisted data for one session.
func (e *Engine) ClearSession(sessionID string) error {
	gate := e.sessionGate(sessionID)
	gate.mu.Lock()
	defer gate.mu.Unlock()
	// Invalidate every previously opened route, not just the active one.
	gate.epoch++
	e.CloseRoute(sessionID)
	if e.store == nil {
		return nil
	}
	return e.store.deleteSession(sessionID)
}

// Usage returns the last main request snapshot and turn cumulative estimates.
func (e *Engine) Usage(ctx context.Context, q UsageQuery) Reading {
	out := Reading{ProxyUsage: "unknown"}
	e.mu.Lock()
	rt := e.bySess[q.SessionID]
	e.mu.Unlock()
	// The provider may report prompt completion before the proxy receives
	// EOF and persists the terminal SSE usage. Wait only for this turn's
	// pending main exchange, not arbitrary requests or a streaming timeout.
	var metered bool
	if rt != nil {
		out.Input, out.Output, out.ProxyUsage, metered = rt.readMainMeter(ctx, q)
	}
	if e.store == nil || !e.store.available() {
		if out.ProxyUsage != "measured" {
			out.ProxyUsage = "store_unavailable"
		}
		out.Health, out.Reason = "storage", "storage_unavailable"
		return out
	}
	if !metered {
		row, ok := e.store.lastUsage(ctx, q.SessionID, q.ProviderID, q.Start, q.End)
		if ok && row.Input > 0 {
			out.Input = uint64(row.Input)
			out.Output = uint64(max(row.Output, 0))
			out.ProxyUsage = "measured"
		} else if ok {
			out.ProxyUsage = "missing_sample"
		}
	}
	out.Compression, out.Recovery = e.store.usageWindowStats(ctx, q.SessionID, q.ProviderID, q.Start, q.End)
	if rt != nil {
		rt.mu.Lock()
		provider := rt.providerID
		st := rt.status
		rt.mu.Unlock()
		if (q.ProviderID == "" || provider == "" || provider == q.ProviderID) && st.At > 0 && st.At >= q.Start && st.At <= q.End {
			out.Folds = st.LastApplied
			out.Window = st.Window
			out.StorageBytes = e.store.dirSizeLocked()
			switch {
			case st.Storage != "ok":
				out.Health, out.Reason = "storage", "storage_unavailable"
			case !st.Tools:
				out.Health, out.Reason = "tools", "recovery_tools_unavailable"
			case st.OverBudget || (out.ProxyUsage == "measured" && st.InputBudget > 0 && out.Input > uint64(st.InputBudget)):
				out.Health, out.Reason = "budget", "over_budget"
			case st.LastReason != "":
				out.Health, out.Reason = "observe", builtinReason(st.LastReason)
			default:
				out.Health = "ok"
			}
			if out.ProxyUsage == "unknown" || out.ProxyUsage == "no_main_request" {
				out.ProxyUsage = "missing_sample"
			}
		} else if out.ProxyUsage == "no_main_request" {
			out.Health, out.Reason = "observe", "no_main_request"
		}
	}
	return out
}

// Close stops listeners, revokes routes, closes MCP sockets and the store.
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	close(e.shutdown)
	routes := make([]*Route, 0, len(e.bySess))
	for _, rt := range e.bySess {
		routes = append(routes, rt)
	}
	e.bySess = map[string]*Route{}
	e.byToken = map[string]*Route{}
	e.mu.Unlock()

	for _, rt := range routes {
		rt.close()
	}
	if e.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = e.httpSrv.Shutdown(ctx)
		cancel()
	}
	if e.httpLn != nil {
		_ = e.httpLn.Close()
	}
	if e.mitmLn != nil {
		_ = e.mitmLn.Close()
	}
	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	if e.mcpDir != "" {
		_ = os.RemoveAll(e.mcpDir)
	}
	if e.store != nil {
		return e.store.close()
	}
	return nil
}

func (e *Engine) removeRouteLocked(rt *Route) {
	if rt == nil {
		return
	}
	delete(e.byToken, rt.token)
	if e.bySess[rt.sessionID] == rt {
		delete(e.bySess, rt.sessionID)
	}
	rt.close()
}

func (e *Engine) lookupRoute(token string) *Route {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.byToken[token]
}

func (e *Engine) ensureHTTP() (net.Listener, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errors.New("context-engine: engine closed")
	}
	e.httpOnce.Do(func() {
		listen := e.opts.HTTPListen
		if listen == nil {
			listen = net.Listen
		}
		ln, err := listen("tcp", "127.0.0.1:0")
		if err != nil {
			e.httpErr = fmt.Errorf("context-engine: listen: %w", err)
			return
		}
		e.httpLn = ln
		e.httpSrv = &http.Server{
			Handler:           http.HandlerFunc(e.serveHTTP),
			ReadHeaderTimeout: 15 * time.Second,
		}
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			_ = e.httpSrv.Serve(ln)
		}()
	})
	return e.httpLn, e.httpErr
}

func (e *Engine) ensureCA() (*certAuthority, error) {
	e.caOnce.Do(func() {
		dir := filepath.Join(e.opts.Dir, "ca")
		ca, err := newCertAuthority(dir)
		if err != nil {
			e.caErr = err
			return
		}
		e.ca = ca
	})
	return e.ca, e.caErr
}

func (e *Engine) ensureMITM() (net.Listener, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errors.New("context-engine: engine closed")
	}
	e.mitmOnce.Do(func() {
		listen := e.opts.MITMListen
		if listen == nil {
			listen = net.Listen
		}
		ln, err := listen("tcp", "127.0.0.1:0")
		if err != nil {
			e.mitmErr = fmt.Errorf("context-engine: mitm listen: %w", err)
			return
		}
		e.mitmLn = ln
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.acceptMITM(ln)
		}()
	})
	return e.mitmLn, e.mitmErr
}

func (e *Engine) ensureMCPDir() (string, error) {
	e.mcpOnce.Do(func() {
		dir, err := os.MkdirTemp("", "cbe-ctx-")
		if err != nil {
			e.mcpErr = err
			return
		}
		_ = os.Chmod(dir, 0o700)
		e.mcpDir = dir
	})
	return e.mcpDir, e.mcpErr
}

// mcpSocketPath allocates the per-route unix socket path.
func (e *Engine) mcpSocketPath(token string) (string, error) {
	dir, err := e.ensureMCPDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, token[:24]+".sock"), nil
}

// Public model/control-plane destinations use a separate transport pool with
// a DNS-to-IP pinned public address dialer. Trusted explicitly configured
// direct bindings retain their existing private/local-provider support.
func newContextHTTPClient(dial func(context.Context, string, string) (net.Conn, error)) *http.Client {
	tr := &http.Transport{
		Proxy: nil, DialContext: dial, DisableCompression: true,
		ForceAttemptHTTP2: true, MaxIdleConns: 32, MaxIdleConnsPerHost: 8,
		IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 15 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (e *Engine) httpClient() *http.Client {
	e.httpClientOnce.Do(func() { e.httpClientVal = newContextHTTPClient(nil) })
	return e.httpClientVal
}

func (e *Engine) publicHTTPClient() *http.Client {
	e.publicClientOnce.Do(func() { e.publicClientVal = newContextHTTPClient(e.publicDial) })
	return e.publicClientVal
}

func (e *Engine) codexPublicHTTPClient() *http.Client {
	if e.officialProxy == nil {
		return e.publicHTTPClient()
	}
	e.codexPublicOnce.Do(func() { e.codexPublicVal = newContextHTTPClient(e.dialCodexOfficial) })
	return e.codexPublicVal
}

// serveHTTP handles direct loopback requests under /ctx/<token>/...
func (e *Engine) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/ctx/") {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/ctx/")
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	token, protoMarker := parts[0], parts[1]
	rt := e.lookupRoute(token)
	if rt == nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	tail := ""
	if len(parts) == 3 {
		tail = parts[2]
	}
	// tail = <scheme>/<authority>[/path...]
	segs := strings.SplitN(tail, "/", 3)
	if len(segs) < 2 || (segs[0] != "http" && segs[0] != "https") || segs[1] == "" {
		http.Error(w, "bad target", http.StatusBadRequest)
		return
	}
	scheme, authority := segs[0], segs[1]
	reqPath := ""
	if len(segs) == 3 {
		reqPath = "/" + segs[2]
	}
	if badPath(reqPath) {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	b := rt.lookupBinding(protoMarker, scheme, authority, reqPath)
	if b == nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	protocol := protocolForRequest(b.protocol, reqPath)
	target := scheme + "://" + authority + reqPath
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	rt.handleProxy(w, r, target, protocol, reqPath, b)
}

// ---------- model window resolution ----------

// defaultModelWindows lists known model context windows. Unknown models are
// observed only, never guessed.
var defaultModelWindows = map[string]int{
	"gemini-pro-orchestrator-neon": 1048576,
	"gemini-flash-worker-agy":      1048576,
	"gemini-":                      1048576,
	"claude-":                      200000,
	"gpt-4o":                       128000,
	"gpt-4.1":                      1047576,
	"gpt-5":                        400000,
	"o1":                           200000,
	"o3":                           200000,
	"o4":                           200000,
	"codex-mini":                   200000,
	"deepseek-chat":                128000,
	"deepseek-reasoner":            128000,
	"deepseek-":                    128000,
}

func loadModelWindows(extra map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range defaultModelWindows {
		out[strings.ToLower(k)] = v
	}
	mergeModelWindows(out, os.Getenv("CODEBAY_CONTEXT_MODEL_WINDOWS"))
	for k, v := range extra {
		if v > 0 && strings.TrimSpace(k) != "" {
			out[strings.ToLower(strings.TrimSpace(k))] = v
		}
	}
	return out
}

func mergeModelWindows(out map[string]int, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	var m map[string]int
	if err := json.Unmarshal([]byte(raw), &m); err == nil {
		for k, v := range m {
			if v > 0 && strings.TrimSpace(k) != "" {
				out[strings.ToLower(strings.TrimSpace(k))] = v
			}
		}
		return
	}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		k, v, ok := strings.Cut(item, ":")
		if !ok {
			k, v, ok = strings.Cut(item, "=")
		}
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = n
	}
}

func (e *Engine) explicitModelWindow(model string) int {
	return e.explicitModels[strings.ToLower(canonicalRouteModel(model))]
}

// modelWindow resolves a context window for model using configured,
// environment and default entries. Matching is case-insensitive prefix,
// preferring the longest key.
func (e *Engine) modelWindow(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return 0
	}
	candidates := []string{m}
	if i := strings.LastIndex(m, "/"); i >= 0 && i+1 < len(m) {
		candidates = append(candidates, m[i+1:])
	}
	if e.models != nil {
		if v, ok := e.models[m]; ok && v > 0 {
			return v
		}
	}
	keys := make([]string, 0, len(e.models))
	for k := range e.models {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	for _, cand := range candidates {
		for _, k := range keys {
			if strings.HasPrefix(cand, k) {
				return e.models[k]
			}
		}
	}
	return 0
}

// VerifyTLSForHost checks that a leaf certificate is signed by the engine CA.
func (e *Engine) verifyLeafForTest(host string) (*tls.Certificate, error) {
	ca, err := e.ensureCA()
	if err != nil {
		return nil, err
	}
	return ca.leafFor(host)
}

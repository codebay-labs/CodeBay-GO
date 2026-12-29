package contextengine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

var hopHeaders = map[string]bool{
	"Connection":          true,
	"Proxy-Connection":    true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

func removeHopHeaders(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for k := range hopHeaders {
		h.Del(k)
	}
}

func readBodyLimit(body io.Reader, limit int64) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	limited := io.LimitReader(body, limit+1)
	b, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("request body too large")
	}
	return b, nil
}

func removeSocket(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// forward sends the upstream request and streams the response byte-for-byte.
// The returned needAbort reports an upstream stream error after headers were
// sent: direct callers abort the connection while MITM callers close it.
func (rt *Route) forward(w http.ResponseWriter, r *http.Request, target string, meta *prepareResult) (needAbort bool) {
	start := meta.At
	if start.IsZero() {
		start = time.Now()
	}
	reqCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var bodyReader io.Reader
	if len(meta.Body) > 0 {
		bodyReader = bytes.NewReader(meta.Body)
	}
	upReq, err := http.NewRequestWithContext(reqCtx, r.Method, target, bodyReader)
	if err != nil {
		http.Error(w, "bad upstream request", http.StatusBadGateway)
		return false
	}
	if len(meta.Body) > 0 {
		upReq.ContentLength = int64(len(meta.Body))
	}
	for k, vals := range r.Header {
		if hopHeaders[http.CanonicalHeaderKey(k)] || strings.EqualFold(k, "Host") {
			continue
		}
		for _, v := range vals {
			upReq.Header.Add(k, v)
		}
	}
	if parsed, err := url.Parse(target); err == nil && parsed.Host != "" {
		upReq.Host = parsed.Host
	}

	resp, err := rt.engine.httpClient().Do(upReq)
	if err != nil {
		if r.Context().Err() != nil || reqCtx.Err() != nil {
			return true
		}
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		rt.recordUsage(meta, usageSample{}, 0, time.Now())
		return false
	}
	defer resp.Body.Close()

	dstHeader := w.Header()
	for k, vals := range resp.Header {
		if hopHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vals {
			dstHeader.Add(k, v)
		}
	}
	// Do not let an intermediary cache a credential-bearing response.
	if dstHeader.Get("Cache-Control") == "" {
		dstHeader.Set("Cache-Control", "no-store")
	}
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	isSSE := strings.Contains(ct, "text/event-stream")
	parser := newSSEParser(meta.Protocol)
	var jsonBuf bytes.Buffer
	const maxJSONCapture = 16 << 20
	jsonOverflow := false
	firstBody := true
	ttftMs := 0
	upstreamErr := false
	buf := make([]byte, 32*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if firstBody {
				firstBody = false
				ttftMs = int(time.Since(start).Milliseconds())
			}
			chunk := buf[:n]
			if isSSE {
				parser.feed(chunk)
			} else if !jsonOverflow {
				if jsonBuf.Len()+len(chunk) > maxJSONCapture {
					jsonOverflow = true
					jsonBuf.Reset()
				} else {
					jsonBuf.Write(chunk)
				}
			}
			if _, werr := w.Write(chunk); werr != nil {
				cancel()
				upstreamErr = false
				break
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				if r.Context().Err() == nil && reqCtx.Err() == nil {
					upstreamErr = true
				}
			}
			break
		}
	}

	if isSSE {
		parser.finish()
	}
	var sample usageSample
	if isSSE {
		sample = parser.sample
	} else if !jsonOverflow && jsonBuf.Len() > 0 {
		sample = usageSample{proto: meta.Protocol}
		absorbJSON(jsonBuf.Bytes(), &sample)
	}
	rt.recordUsage(meta, sample, ttftMs, time.Now())
	if upstreamErr {
		return true
	}
	return false
}

func (rt *Route) recordUsage(meta *prepareResult, sample usageSample, ttftMs int, ended time.Time) {
	if meta == nil || meta.SkipMeter || rt.engine == nil || rt.engine.store == nil || !rt.engine.store.available() {
		return
	}
	needRow := sample.found || (meta.Main && (meta.AppliedFolds > 0 || meta.Recovery > 0))
	if !needRow {
		return
	}
	rt.mu.Lock()
	providerID := rt.providerID
	// Calibrate on full main requests only. Never enlarge a window on an
	// optimistic sample, and bound the influence of a single outlier.
	if meta.Main && meta.Budget > 0 && meta.EstTokens >= 1024 && sample.input > 0 && rt.status.LastModel == meta.Model {
		ratio := min(200, max(100, sample.input*100/meta.EstTokens))
		if rt.calibrationModel == meta.Model {
			ratio = (rt.calibration + ratio) / 2
		}
		rt.calibrationModel, rt.calibration = meta.Model, ratio
	}
	rt.mu.Unlock()
	reqID := meta.RequestID
	if sample.requestID != "" && strings.HasPrefix(reqID, "gen-") {
		reqID = sample.requestID
	}
	model := sample.model
	if model == "" {
		model = meta.Model
	}
	row := usageRow{
		SessionID:    rt.sessionID,
		ProviderID:   providerID,
		Conversation: meta.Conversation,
		RequestID:    reqID,
		At:           meta.At.UnixMilli(),
		EndedAt:      ended.UnixMilli(),
		Main:         meta.Main,
		Model:        model,
		Input:        sample.input,
		Output:       sample.output,
		CacheRead:    sample.cacheRead,
		CacheWrite:   sample.cacheWrite,
		EstSaved:     meta.EstSaved,
		Recovery:     meta.Recovery,
		TTFTms:       ttftMs,
	}
	_ = rt.engine.store.addUsage(row)
}

// ---------- SSE and usage parsing ----------

type usageSample struct {
	proto      string
	model      string
	requestID  string
	input      int
	output     int
	cacheRead  int
	cacheWrite int
	found      bool
}

type sseParser struct {
	proto      string
	sample     usageSample
	line       []byte
	skipLine   bool
	constLimit int
}

func newSSEParser(protocol string) *sseParser {
	return &sseParser{proto: protocol, constLimit: 4 << 20, sample: usageSample{proto: protocol}}
}

func (p *sseParser) feed(chunk []byte) {
	for _, b := range chunk {
		if b == '\n' {
			p.flushLine()
			continue
		}
		if p.skipLine {
			continue
		}
		if len(p.line) >= p.constLimit {
			p.line = p.line[:0]
			p.skipLine = true
			continue
		}
		p.line = append(p.line, b)
	}
}

func (p *sseParser) finish() {
	if len(p.line) > 0 && !p.skipLine {
		p.flushLine()
	}
	p.line = p.line[:0]
	p.skipLine = false
}

func (p *sseParser) flushLine() {
	line := p.line
	p.line = p.line[:0]
	if p.skipLine {
		p.skipLine = false
		return
	}
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	trimmed := strings.TrimSpace(string(line))
	if !strings.HasPrefix(trimmed, "data:") {
		return
	}
	data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if data == "" || data == "[DONE]" {
		return
	}
	absorbJSON([]byte(data), &p.sample)
}

func jsonInt(m map[string]any, key string) (int, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := n.Float64(); err == nil {
			return int(f), true
		}
	case float64:
		return int(n), true
	case int:
		return n, true
	}
	return 0, false
}

func jsonMap(v any, key string) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	sub, ok := m[key].(map[string]any)
	return sub, ok
}

// absorbJSON walks one JSON document (event or full response) and updates
// usage metadata. Cached tokens are never added twice: Anthropic reports
// uncached input separately while OpenAI and Google include cache in input.
func absorbJSON(raw []byte, sample *usageSample) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return
	}
	var walk func(any)
	applyAnthropic := func(m map[string]any) {
		if in, ok := jsonInt(m, "input_tokens"); ok {
			cr, _ := jsonInt(m, "cache_read_input_tokens")
			cw, _ := jsonInt(m, "cache_creation_input_tokens")
			sample.input = in + cr + cw
			if cr > 0 || cw > 0 {
				sample.cacheRead = cr
				sample.cacheWrite = cw
			} else if _, hasCR := jsonInt(m, "cache_read_input_tokens"); hasCR {
				sample.cacheRead = cr
				sample.cacheWrite = cw
			}
			sample.found = true
		} else if cr, ok := jsonInt(m, "cache_read_input_tokens"); ok {
			sample.cacheRead = cr
		}
		if out, ok := jsonInt(m, "output_tokens"); ok {
			sample.output = out
			sample.found = true
		}
	}
	applyOpenAIChat := func(m map[string]any) {
		if pt, ok := jsonInt(m, "prompt_tokens"); ok {
			sample.input = pt
			sample.found = true
		} else if hit, ok := jsonInt(m, "prompt_cache_hit_tokens"); ok {
			miss, _ := jsonInt(m, "prompt_cache_miss_tokens")
			sample.input = hit + miss
			sample.cacheRead = hit
			sample.found = true
		}
		if ptd, ok := jsonMap(m, "prompt_tokens_details"); ok {
			if c, ok := jsonInt(ptd, "cached_tokens"); ok {
				sample.cacheRead = c
			}
		}
		if c, ok := jsonInt(m, "prompt_cache_hit_tokens"); ok {
			sample.cacheRead = c
		}
		if ct, ok := jsonInt(m, "completion_tokens"); ok {
			sample.output = ct
			sample.found = true
		}
	}
	applyResponses := func(m map[string]any) {
		if in, ok := jsonInt(m, "input_tokens"); ok {
			sample.input = in
			sample.found = true
		}
		if itd, ok := jsonMap(m, "input_tokens_details"); ok {
			if c, ok := jsonInt(itd, "cached_tokens"); ok {
				sample.cacheRead = c
			}
		}
		if out, ok := jsonInt(m, "output_tokens"); ok {
			sample.output = out
			sample.found = true
		}
	}
	applyGoogle := func(m map[string]any) {
		if in, ok := jsonInt(m, "promptTokenCount"); ok {
			sample.input = in
			sample.found = true
		}
		if c, ok := jsonInt(m, "cachedContentTokenCount"); ok {
			sample.cacheRead = c
		}
		cand, hasCand := jsonInt(m, "candidatesTokenCount")
		thoughts, hasThoughts := jsonInt(m, "thoughtsTokenCount")
		if hasCand || hasThoughts {
			sample.output = cand + thoughts
			sample.found = true
		}
	}
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if s, ok := n["id"].(string); ok && sample.requestID == "" {
				sample.requestID = s
			}
			if s, ok := n["model"].(string); ok && sample.model == "" && s != "" {
				sample.model = s
			}
			if m, ok := n["usage"].(map[string]any); ok {
				// Distinguish Anthropic vs OpenAI/Responses usage objects.
				_, hasAnthIn := m["input_tokens"]
				_, hasAnthOut := m["output_tokens"]
				_, hasChatIn := m["prompt_tokens"]
				_, hasChatOut := m["completion_tokens"]
				_, hasRespIn := m["input_tokens_details"]
				switch {
				case hasChatIn || hasChatOut || m["prompt_tokens_details"] != nil:
					applyOpenAIChat(m)
				case hasAnthIn || hasAnthOut:
					if hasRespIn || (sample.proto == "openai") {
						applyResponses(m)
					} else {
						applyAnthropic(m)
					}
				case hasRespIn:
					applyResponses(m)
				default:
					// Empty or unknown usage shape; fall back by protocol.
					switch sample.proto {
					case "anthropic":
						applyAnthropic(m)
					case "google":
						applyGoogle(m)
					default:
						if _, ok := m["prompt_tokens"]; ok {
							applyOpenAIChat(m)
						} else if _, ok := m["input_tokens"]; ok {
							applyResponses(m)
						}
					}
				}
			}
			if m, ok := n["usageMetadata"].(map[string]any); ok {
				applyGoogle(m)
			}
			for _, v := range n {
				walk(v)
			}
		case []any:
			for _, v := range n {
				walk(v)
			}
		}
	}
	walk(v)
}

// ---------- MITM proxy ----------

var defaultMITMHosts = map[string][]string{
	"codex": {"api.openai.com", "chatgpt.com", "auth.openai.com"},
	"omp":   {"api.openai.com", "api.anthropic.com", "generativelanguage.googleapis.com"},
}

func (rt *Route) initMITMHosts() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.initMITMHostsLocked()
}

func (rt *Route) initMITMHostsLocked() {
	if rt.allowedMITM == nil {
		rt.allowedMITM = map[string]bool{}
	}
	a := strings.ToLower(rt.agent)
	keys := make([]string, 0, len(defaultMITMHosts))
	for k := range defaultMITMHosts {
		keys = append(keys, k)
	}
	for _, k := range keys {
		if strings.Contains(a, k) {
			for _, h := range defaultMITMHosts[k] {
				rt.allowedMITM[strings.ToLower(h)+":443"] = true
			}
		}
	}
	for _, b := range rt.bindingList {
		rt.addMITMHostForBindingLocked(b)
	}
}

// addMITMHostForBinding requires rt.mu to be held.
func (rt *Route) addMITMHostForBinding(b *binding) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.addMITMHostForBindingLocked(b)
}

func (rt *Route) addMITMHostForBindingLocked(b *binding) {
	if b == nil {
		return
	}
	if rt.allowedMITM == nil {
		rt.allowedMITM = map[string]bool{}
	}
	host, port, err := splitHostPort(b.auth, b.scheme)
	if err != nil {
		return
	}
	rt.allowedMITM[host+":"+port] = true
	// TLS interception always connects on 443 regardless of the upstream URL
	// scheme when the upstream URL omitted a port.
	if !strings.Contains(b.auth, ":") {
		rt.allowedMITM[host+":443"] = true
	}
}

func (rt *Route) mitmHostAllowed(hostport string) bool {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.ToLower(hostport)
		port = "443"
	}
	host = strings.ToLower(host)
	if port == "" {
		port = "443"
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.allowedMITM[host+":"+port] {
		return true
	}
	return false
}

func (e *Engine) acceptMITM(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		e.wg.Add(1)
		go func(c net.Conn) {
			defer e.wg.Done()
			e.handleMITMConn(c)
		}(conn)
	}
}

func parseProxyAuth(header string) (user, pass string, ok bool) {
	const prefix = "Basic "
	if len(header) < len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(prefix):]))
	if err != nil {
		return "", "", false
	}
	user, pass, ok = strings.Cut(string(raw), ":")
	return user, pass, ok
}

func (e *Engine) handleMITMConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if req.Method != http.MethodConnect {
		_, _ = io.WriteString(conn, "HTTP/1.1 405 Method Not Allowed\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	user, pass, ok := parseProxyAuth(req.Header.Get("Proxy-Authorization"))
	if !ok || user != "codebay-ctx" || pass == "" {
		_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"codebay-context\"\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	rt := e.lookupRoute(pass)
	if rt == nil || subtle.ConstantTimeCompare([]byte(pass), []byte(rt.token)) != 1 {
		_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"codebay-context\"\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	hostport := req.Host
	if !strings.Contains(hostport, ":") {
		hostport += ":443"
	}
	if !rt.mitmHostAllowed(hostport) {
		_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return
	}
	ca, err := e.ensureCA()
	if err != nil {
		return
	}
	leaf, err := ca.leafFor(host)
	if err != nil {
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	tlsConn := tls.Server(conn, &tls.Config{
		Certificates: []tls.Certificate{*leaf},
		MinVersion:   tls.VersionTLS12,
	})
	_ = tlsConn.SetDeadline(time.Now().Add(15 * time.Second))
	if err := tlsConn.Handshake(); err != nil {
		return
	}
	_ = tlsConn.SetDeadline(time.Time{})
	_ = tlsConn.SetReadDeadline(time.Now().Add(30 * time.Second))
	inner, err := http.ReadRequest(bufio.NewReader(tlsConn))
	if err != nil {
		return
	}
	_ = tlsConn.SetReadDeadline(time.Time{})

	method := inner.Method
	path := inner.URL.Path
	if path == "" {
		path = "/"
	}
	if badPath(path) {
		_, _ = io.WriteString(tlsConn, "HTTP/1.1 400 Bad Request\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	targetHost := inner.Host
	if targetHost == "" {
		targetHost = host
	}
	thHost := targetHost
	if h, _, err := net.SplitHostPort(targetHost); err == nil {
		thHost = h
	}
	if !strings.EqualFold(thHost, host) {
		_, _ = io.WriteString(tlsConn, "HTTP/1.1 421 Misdirected Request\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	_, connPort, _ := net.SplitHostPort(hostport)
	targetAuthority := host
	if connPort != "" && connPort != "443" {
		targetAuthority = net.JoinHostPort(host, connPort)
	}
	target := "https://" + targetAuthority + inner.URL.RequestURI()

	body, err := readBodyLimit(inner.Body, 64<<20)
	if err != nil {
		_, _ = io.WriteString(tlsConn, "HTTP/1.1 413 Request Entity Too Large\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	protocol := protocolForRequest(rt.protocol, path)
	modelHint := rt.getModel()
	reqID := strings.TrimSpace(inner.Header.Get("x-request-id"))
	if reqID == "" {
		reqID = strings.TrimSpace(inner.Header.Get("request-id"))
	}
	if reqID == "" {
		reqID = "gen-" + randomHex(16)
	}
	meta := rt.prepare(body, protocol, path, modelHint, reqID)
	rw := newRawResponseWriter(tlsConn)
	rw.CloseAfter = true
	if method != http.MethodPost {
		meta = &prepareResult{
			Protocol:  "raw",
			Model:     modelHint,
			Main:      false,
			RequestID: "gen-" + randomHex(16),
			At:        time.Now(),
			SkipMeter: true,
		}
	}
	_ = rt.forward(rw, inner, target, meta)
	rw.finish()
}

// rawResponseWriter streams one HTTP/1.1 response to a MITM TLS connection.
// The connection is closed after the response (Connection: close), so chunked
// framing is unnecessary.
type rawResponseWriter struct {
	conn       net.Conn
	bufw       *bufio.Writer
	header     http.Header
	status     int
	wrote      bool
	CloseAfter bool
}

func newRawResponseWriter(conn net.Conn) *rawResponseWriter {
	return &rawResponseWriter{conn: conn, bufw: bufio.NewWriter(conn), header: http.Header{}}
}

func (w *rawResponseWriter) Header() http.Header { return w.header }

func (w *rawResponseWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.status = code
	if w.status == 0 {
		w.status = 200
	}
	text := http.StatusText(w.status)
	if text == "" {
		text = "Status"
	}
	_, _ = w.bufw.WriteString("HTTP/1.1 " + strconv.Itoa(w.status) + " " + text + "\r\n")
	w.header.Set("Connection", "close")
	w.header.Del("Transfer-Encoding")
	_ = w.header.Write(w.bufw)
	_, _ = w.bufw.WriteString("\r\n")
	_ = w.bufw.Flush()
}

func (w *rawResponseWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.bufw.Write(p)
	if err == nil {
		err = w.bufw.Flush()
	}
	return n, err
}

func (w *rawResponseWriter) Flush() {
	if w.bufw != nil {
		_ = w.bufw.Flush()
	}
}

func (w *rawResponseWriter) finish() {
	if w.bufw != nil {
		_ = w.bufw.Flush()
	}
}

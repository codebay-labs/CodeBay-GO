// Package acp speaks the Agent Client Protocol (version 1) to a coding agent
// running as a child process: newline-delimited JSON-RPC on its stdio.
//
// CodeBay is the client: it starts the agent, opens one session, sends prompts,
// folds the agent's session/update notifications into a timeline, and answers
// its permission requests. The protocol is the one Claude Code, Codex, OpenCode,
// OMP and DeepSeek Harness expose, so adding an agent is adding a command line,
// not another adapter.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ProtocolVersion is the ACP generation this client speaks. v1 is what the
// agents CodeBay supports answer when asked; v2 negotiation is a later step.
const ProtocolVersion = 1

// requestTimeout bounds one setup request. Prompts run as long as the agent
// works, so they are not sent with this deadline.
const requestTimeout = 60 * time.Second

// RPCError is a JSON-RPC error answer.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	msg := fmt.Sprintf("acp: %s (%d)", e.Message, e.Code)
	// Agents put the human-readable reason in error.data.details (e.g. OMP's
	// "Could not restore model …"); surface it instead of a bare Internal error.
	if len(e.Data) > 0 {
		var d struct {
			Details string `json:"details"`
		}
		if json.Unmarshal(e.Data, &d) == nil && d.Details != "" {
			msg += ": " + d.Details
		}
	}
	return msg
}

type message struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *RPCError        `json:"error,omitempty"`
}

type response struct {
	result json.RawMessage
	err    error
}

// ClientInfo identifies CodeBay in the initialize handshake.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type fileSystemCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type clientCapabilities struct {
	FS       fileSystemCapabilities `json:"fs"`
	Terminal bool                   `json:"terminal"`
}

type initializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities clientCapabilities `json:"clientCapabilities"`
	ClientInfo         ClientInfo         `json:"clientInfo"`
}

// PromptCapabilities is what the agent accepts in a prompt.
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// AgentCapabilities is what the agent reported at initialize.
type AgentCapabilities struct {
	Meta                json.RawMessage            `json:"_meta,omitempty"`
	LoadSession         bool                       `json:"loadSession"`
	PromptCapabilities  PromptCapabilities         `json:"promptCapabilities"`
	SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
}

// AntigravityAppend checks the vendor extension independently of ACP's standard field.
func (c AgentCapabilities) AntigravityAppend() bool {
	var meta struct {
		Antigravity struct{ SystemPrompt struct{ Append bool } }
	}
	return json.Unmarshal(c.Meta, &meta) == nil && meta.Antigravity.SystemPrompt.Append
}

// AntigravitySessionMeta preserves other extensions and existing append text.
// Copy each level so an MCP retry or a reopen cannot accumulate instructions.
func AntigravitySessionMeta(base map[string]any, text string) map[string]any {
	meta := map[string]any{}
	maps.Copy(meta, base)
	vendor, _ := base["antigravity"].(map[string]any)
	agy := map[string]any{}
	maps.Copy(agy, vendor)
	current, _ := vendor["systemPrompt"].(map[string]any)
	prompt := map[string]any{}
	maps.Copy(prompt, current)
	if previous, _ := current["append"].(string); previous != "" {
		text = previous + "\n\n" + text
	}
	prompt["append"] = text
	agy["systemPrompt"] = prompt
	meta["antigravity"] = agy
	return meta
}

// CanLoadSession reports whether a saved session can be reopened: loadSession,
// or a v1 agent's sessionCapabilities.resume (DeepSeek Harness).
func (c AgentCapabilities) CanLoadSession() bool {
	if c.LoadSession {
		return true
	}
	_, ok := c.SessionCapabilities["resume"]
	return ok
}

// ResumeInsteadOfLoad reports whether reopening is session/resume rather than
// session/load: a v1 agent that advertises sessionCapabilities.resume without
// loadSession (DeepSeek Harness).
func (c AgentCapabilities) ResumeInsteadOfLoad() bool {
	if c.LoadSession {
		return false
	}
	_, ok := c.SessionCapabilities["resume"]
	return ok
}

// InitializeResult is the handshake answer.
type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         map[string]any    `json:"agentInfo"`
	AuthMethods       []map[string]any  `json:"authMethods"`
}

// ContentBlock is one part of a prompt: text, a file link, an embedded
// resource, or an image. Data carries the base64 payload of an image.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	URI      string `json:"uri,omitempty"`
	Name     string `json:"name,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
	Resource *struct {
		URI      string `json:"uri"`
		MimeType string `json:"mimeType,omitempty"`
		Text     string `json:"text,omitempty"`
	} `json:"resource,omitempty"`
}

// SessionRef names an agent session.
type SessionRef struct {
	SessionID string `json:"sessionId"`
}

// SystemPrompt is the text-only append mode shared by Claude and Codex.
type SystemPrompt struct {
	Mode    string         `json:"mode"`
	Content []ContentBlock `json:"content"`
}

func (c AgentCapabilities) AppendInstructions(text string) *SystemPrompt {
	raw := bytes.TrimSpace(c.SessionCapabilities["systemPrompt"])
	if text == "" || len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) {
		return nil
	}
	return &SystemPrompt{Mode: "append", Content: []ContentBlock{{Type: "text", Text: text}}}
}

type sessionParams struct {
	SystemPrompt *SystemPrompt    `json:"systemPrompt,omitempty"`
	Cwd          string           `json:"cwd"`
	McpServers   []map[string]any `json:"mcpServers"`
	Meta         map[string]any   `json:"_meta,omitempty"`
}

type loadSessionParams struct {
	SystemPrompt *SystemPrompt    `json:"systemPrompt,omitempty"`
	SessionID    string           `json:"sessionId"`
	Cwd          string           `json:"cwd"`
	McpServers   []map[string]any `json:"mcpServers"`
	Meta         map[string]any   `json:"_meta,omitempty"`
}

type promptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// PromptResult is the end of one turn.
type PromptResult struct {
	StopReason string `json:"stopReason"`
}

// PermissionOption is one answer an approval request offers. Kind is
// allow_once, allow_always, reject_once or reject_always.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// ToolLocation names a file a tool call touched.
type ToolLocation struct {
	Path string `json:"path"`
}

// ToolCall describes the call an approval request is about.
type ToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	Content    json.RawMessage `json:"content,omitempty"`
	Locations  []ToolLocation  `json:"locations,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
}

// PermissionRequest is one session/request_permission request.
type PermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCall           `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// ElicitationRequest is one session/request_elicitation or elicitation/create
// request where the agent asks the user to answer structured questions.
type ElicitationRequest struct {
	SessionID       string          `json:"sessionId,omitempty"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema,omitempty"`
}

// ElicitationAnswer is the user's reply to an ElicitationRequest. Action is
// "accept", "decline", or "cancel".
type ElicitationAnswer struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}

type updateNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

// Config starts one agent process.
type Config struct {
	Argv []string
	Env  []string
	Dir  string
	// OnUpdate receives every session/update of the session.
	OnUpdate func(Update)
	// OnPermission answers an approval request with an option id, or false to
	// cancel it. It may block: the agent waits for the answer.
	OnPermission func(PermissionRequest) (string, bool)
	// OnElicitation answers an interactive user question request. When nil, the
	// client replies method-not-found as before.
	OnElicitation func(ElicitationRequest) ElicitationAnswer
	// OnExit runs once the process is gone.
	OnExit func(code int, err error)
	// OnStderr receives the agent's diagnostics, one line at a time.
	OnStderr func(line string)
}

// Client is one agent process speaking ACP.
type Client struct {
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	mu            sync.Mutex
	nextID        atomic.Int64
	pending       map[int64]chan response
	closed        chan struct{}
	closeOnce     sync.Once
	err           error
	onExit        func(code int, err error)
	onUpdate      func(Update)
	onPermission  func(PermissionRequest) (string, bool)
	onElicitation func(ElicitationRequest) ElicitationAnswer
	onStderr      func(line string)

	stderrMu   sync.Mutex
	stderrLast []string
}

// Start launches the agent and begins reading its answers. The context bounds
// the process lifetime: cancelling it kills the agent.
func Start(ctx context.Context, cfg Config) (*Client, error) {
	if len(cfg.Argv) == 0 {
		return nil, errors.New("acp: empty command")
	}
	cmd := exec.Command(cfg.Argv[0], cfg.Argv[1:]...)
	cmd.Dir = cfg.Dir
	if len(cfg.Env) > 0 {
		cmd.Env = cfg.Env
	} else {
		cmd.Env = os.Environ()
	}
	// A fresh npx fetch draws a progress spinner on stdout that would corrupt
	// the JSON-RPC stream; keep npm quiet for every adapter.
	cmd.Env = append(cmd.Env,
		"npm_config_progress=false", "npm_config_loglevel=error",
		"npm_config_fund=false", "npm_config_audit=false")
	configureProcess(cmd)
	// Use explicit pipes instead of StdoutPipe/StderrPipe: cmd.Wait closes the
	// pipes that Std*Pipe returned as soon as the child exits, which can make
	// a concurrent reader lose buffered stderr or fail with "file already
	// closed" before it sees EOF. Owning the read ends lets Wait run at any
	// time while the readers drain every line.
	childIn, parentIn, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	parentOut, childOut, err := os.Pipe()
	if err != nil {
		_ = parentIn.Close()
		_ = childIn.Close()
		return nil, err
	}
	parentErr, childErr, err := os.Pipe()
	if err != nil {
		_ = parentIn.Close()
		_ = childIn.Close()
		_ = childOut.Close()
		_ = parentOut.Close()
		return nil, err
	}
	cmd.Stdin = childIn
	cmd.Stdout = childOut
	cmd.Stderr = childErr
	if err := cmd.Start(); err != nil {
		_ = parentIn.Close()
		_ = childIn.Close()
		_ = childOut.Close()
		_ = parentOut.Close()
		_ = childErr.Close()
		_ = parentErr.Close()
		return nil, err
	}
	_ = childIn.Close()
	_ = childOut.Close()
	_ = childErr.Close()
	c := &Client{
		cmd: cmd, stdin: parentIn, pending: map[int64]chan response{},
		closed: make(chan struct{}), onExit: cfg.OnExit,
		onUpdate: cfg.OnUpdate, onPermission: cfg.OnPermission,
		onElicitation: cfg.OnElicitation, onStderr: cfg.OnStderr,
	}
	go func() {
		defer parentOut.Close()
		c.readLoop(bufio.NewReaderSize(parentOut, 1<<20))
	}()
	go func() {
		defer parentErr.Close()
		c.stderrLoop(parentErr)
	}()
	go func() {
		err := cmd.Wait()
		code := cmd.ProcessState.ExitCode()
		c.closeWith(err)
		if c.onExit != nil {
			c.onExit(code, err)
		}
	}()
	go func() {
		<-ctx.Done()
		c.Close()
	}()
	return c, nil
}

// Close stops the agent and every process it started.
func (c *Client) Close() {
	c.closeWith(errors.New("acp: closed"))
	_ = c.stdin.Close()
	killProcess(c.cmd)
}

func (c *Client) closeWith(err error) {
	// A clean process exit still ends the RPC transport. In particular, an
	// initialize request awaiting an answer cannot succeed with an empty
	// response merely because cmd.Wait returned nil before stdout hit EOF.
	if err == nil {
		err = io.EOF
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		for id, ch := range c.pending {
			delete(c.pending, id)
			ch <- response{err: err}
		}
		c.mu.Unlock()
		close(c.closed)
	})
}

func (c *Client) readLoop(r *bufio.Reader) {
	dec := json.NewDecoder(r)
	for {
		var msg message
		if err := dec.Decode(&msg); err != nil {
			if err != io.EOF {
				c.noteStderr("read: " + err.Error())
			}
			c.closeWith(err)
			return
		}
		switch {
		case msg.Method != "" && msg.ID != nil && string(*msg.ID) != "null":
			go c.handleRequest(msg)
		case msg.Method != "":
			c.handleNotification(msg)
		default:
			c.handleResponse(msg)
		}
	}
}

func (c *Client) handleResponse(msg message) {
	var id int64
	if msg.ID == nil || json.Unmarshal(*msg.ID, &id) != nil {
		return
	}
	c.mu.Lock()
	ch, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	if msg.Error != nil {
		ch <- response{err: msg.Error}
		return
	}
	ch <- response{result: msg.Result}
}

func (c *Client) handleNotification(msg message) {
	if msg.Method != "session/update" || c.onUpdate == nil {
		return
	}
	var n updateNotification
	if json.Unmarshal(msg.Params, &n) != nil || len(n.Update) == 0 {
		return
	}
	var u Update
	if json.Unmarshal(n.Update, &u) != nil {
		return
	}
	if u.SessionID == "" {
		u.SessionID = n.SessionID
	}
	c.onUpdate(u)
}

func (c *Client) handleRequest(msg message) {
	switch msg.Method {
	case "session/request_permission":
		var req PermissionRequest
		if err := json.Unmarshal(msg.Params, &req); err != nil {
			c.respondError(msg.ID, -32602, "malformed permission request")
			return
		}
		option, ok := "", false
		if c.onPermission != nil {
			option, ok = c.onPermission(req)
		}
		if !ok || option == "" {
			c.respond(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
			return
		}
		c.respond(msg.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": option}})
	case "session/request_elicitation", "elicitation/create":
		if c.onElicitation == nil {
			c.respondError(msg.ID, -32601, "elicitation is not supported")
			return
		}
		var req ElicitationRequest
		if err := json.Unmarshal(msg.Params, &req); err != nil {
			c.respondError(msg.ID, -32602, "malformed elicitation request")
			return
		}
		ans := c.onElicitation(req)
		if ans.Action == "" {
			ans.Action = "decline"
		}
		res := map[string]any{"action": ans.Action}
		if ans.Action == "accept" && ans.Content != nil {
			res["content"] = ans.Content
		}
		c.respond(msg.ID, res)
	default:
		c.respondError(msg.ID, -32601, "method not found: "+msg.Method)
	}
}

func (c *Client) respond(id *json.RawMessage, result any) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	c.write(body)
}

func (c *Client) respondError(id *json.RawMessage, code int, message string) {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
	c.write(body)
}

func (c *Client) write(body []byte) {
	body = append(body, '\n')
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	_, _ = c.stdin.Write(body)
}

// Call sends one request and waits for its answer.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan response, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.pending[id] = ch
	c.mu.Unlock()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method, "params": params,
	})
	if err != nil {
		return err
	}
	c.write(body)
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if out != nil && len(r.result) > 0 {
			return json.Unmarshal(r.result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.closed:
		return errors.New("acp: agent exited")
	}
}

// Notify sends one notification with no answer.
func (c *Client) Notify(method string, params any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return err
	}
	c.write(body)
	return nil
}

// Initialize performs the handshake.
func (c *Client) Initialize(ctx context.Context, version string) (InitializeResult, error) {
	var out InitializeResult
	err := c.Call(ctx, "initialize", initializeParams{
		ProtocolVersion: ProtocolVersion,
		ClientCapabilities: clientCapabilities{
			FS: fileSystemCapabilities{ReadTextFile: false, WriteTextFile: false},
		},
		ClientInfo: ClientInfo{Name: "CodeBay", Version: version},
	}, &out)
	return out, err
}

// NewSession opens a conversation in dir, with the MCP servers the agent gets,
// and reports the settings and modes the session starts with.
func (c *Client) NewSession(ctx context.Context, dir string, mcp []map[string]any) (SessionInfo, error) {
	return c.NewSessionWithMeta(ctx, dir, mcp, nil)
}

// NewSessionWithMeta opens a conversation in dir with optional ACP _meta
// parameters attached to session/new.
func (c *Client) NewSessionWithMeta(ctx context.Context, dir string, mcp []map[string]any, meta map[string]any) (SessionInfo, error) {
	return c.NewSessionWithInstructions(ctx, dir, mcp, meta, nil)
}

func (c *Client) NewSessionWithInstructions(ctx context.Context, dir string, mcp []map[string]any, meta map[string]any, prompt *SystemPrompt) (SessionInfo, error) {
	var out rawSessionResult
	if mcp == nil {
		mcp = []map[string]any{}
	}
	params := sessionParams{Cwd: dir, McpServers: mcp, SystemPrompt: prompt}
	if len(meta) > 0 {
		params.Meta = meta
	}
	if err := c.Call(ctx, "session/new", params, &out); err != nil {
		return SessionInfo{}, err
	}
	if out.SessionID == "" {
		return SessionInfo{}, errors.New("acp: session/new returned no session id")
	}
	return out.info(), nil
}

// LoadSession reopens a saved conversation, through session/load or the
// session/resume the agent advertised instead.
func (c *Client) LoadSession(ctx context.Context, id, dir string, mcp []map[string]any, caps AgentCapabilities) (SessionInfo, error) {
	return c.LoadSessionWithMeta(ctx, id, dir, mcp, caps, nil)
}

// LoadSessionWithMeta reopens a saved conversation with optional ACP _meta
// parameters attached to session/load or session/resume.
func (c *Client) LoadSessionWithMeta(ctx context.Context, id, dir string, mcp []map[string]any, caps AgentCapabilities, meta map[string]any) (SessionInfo, error) {
	return c.LoadSessionWithInstructions(ctx, id, dir, mcp, caps, meta, nil)
}

func (c *Client) LoadSessionWithInstructions(ctx context.Context, id, dir string, mcp []map[string]any, caps AgentCapabilities, meta map[string]any, prompt *SystemPrompt) (SessionInfo, error) {
	if mcp == nil {
		mcp = []map[string]any{}
	}
	method := "session/load"
	if caps.ResumeInsteadOfLoad() {
		method = "session/resume"
	}
	params := loadSessionParams{SessionID: id, Cwd: dir, McpServers: mcp, SystemPrompt: prompt}
	if len(meta) > 0 {
		params.Meta = meta
	}
	var out rawSessionResult
	if err := c.Call(ctx, method, params, &out); err != nil {
		return SessionInfo{}, err
	}
	info := out.info()
	if info.SessionID == "" {
		info.SessionID = id
	}
	return info, nil
}

// DeleteSession removes a conversation the client created and never used, so
// abandoned cover sessions do not pile up in the agent's own history list.
// Agents without session/delete answer method-not-found; callers ignore it.
func (c *Client) DeleteSession(ctx context.Context, id string) error {
	return c.Call(ctx, "session/delete", map[string]any{"sessionId": id}, nil)
}

// SetMode switches a session mode (plan, code…) for an agent that advertises
// modes through session/set_mode rather than a config option.
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	return c.Call(ctx, "session/set_mode", map[string]any{"sessionId": sessionID, "modeId": modeID}, nil)
}

// SetConfigOption changes one session setting (model, effort, mode…). A
// boolean option takes a boolean value; everything else a value id. Agents that
// return updated configOptions in the RPC result (e.g. Antigravity when model
// changes alter available thinking levels) have them parsed and returned.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID, value string, boolean bool) ([]ConfigOption, error) {
	params := map[string]any{"sessionId": sessionID, "configId": configID}
	if boolean {
		params["type"] = "boolean"
		params["value"] = value == "true"
	} else {
		// value is canonical JSON: a string for OMP/Antigravity, an array for
		// DeepSeek Harness. Sending it raw keeps the shape the agent advertised.
		params["value"] = json.RawMessage(value)
	}
	var out struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	if err := c.Call(ctx, "session/set_config_option", params, &out); err != nil {
		return nil, err
	}
	return ParseConfigOptions(out.ConfigOptions), nil
}

// Prompt sends one message and waits for the turn to end.
func (c *Client) Prompt(ctx context.Context, sessionID string, content []ContentBlock) (PromptResult, error) {
	var out PromptResult
	err := c.Call(ctx, "session/prompt", promptParams{SessionID: sessionID, Prompt: content}, &out)
	return out, err
}

// Cancel asks the agent to stop the turn it is running.
func (c *Client) Cancel(sessionID string) error {
	return c.Notify("session/cancel", SessionRef{SessionID: sessionID})
}

// Stderr returns the last diagnostics the agent wrote, for an error message.
func (c *Client) Stderr() string {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	return strings.Join(c.stderrLast, "\n")
}

func (c *Client) noteStderr(line string) {
	c.stderrMu.Lock()
	c.stderrLast = append(c.stderrLast, line)
	if len(c.stderrLast) > 100 {
		c.stderrLast = c.stderrLast[len(c.stderrLast)-100:]
	}
	c.stderrMu.Unlock()
}

func (c *Client) stderrLoop(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		c.noteStderr(line)
		if c.onStderr != nil {
			c.onStderr(line)
		}
	}
}

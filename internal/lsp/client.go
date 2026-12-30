package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Client is a JSON-RPC connection to one language server. It is safe to use
// from several goroutines: calls are matched to responses by id, and each
// frame is written under one lock.
type Client struct {
	rwc    io.ReadWriteCloser
	cmd    *exec.Cmd
	stderr *stderrBuffer

	writeMu sync.Mutex

	mu      sync.Mutex
	nextID  int
	pending map[int]chan callResult
	err     error
	rootURI string

	done      chan struct{}
	closeOnce sync.Once
	failOnce  sync.Once

	onDiagnostics func(PublishDiagnosticsParams)
	onLog         func(string)
}

type callResult struct {
	result json.RawMessage
	err    error
}

// New makes a client over an already connected stream. The caller owns rwc.
func New(rwc io.ReadWriteCloser) *Client {
	c := &Client{
		rwc:     rwc,
		pending: map[int]chan callResult{},
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// SetRootURI tells the client which workspace folder it answers for. It must
// be called before Initialize so server requests during startup see it.
func (c *Client) SetRootURI(uri string) {
	c.mu.Lock()
	c.rootURI = uri
	c.mu.Unlock()
}

// OnDiagnostics installs the handler for textDocument/publishDiagnostics. The
// handler runs on the client's read goroutine and must not block.
func (c *Client) OnDiagnostics(fn func(PublishDiagnosticsParams)) {
	c.mu.Lock()
	c.onDiagnostics = fn
	c.mu.Unlock()
}

// OnLog installs the handler for window/logMessage and window/showMessage.
func (c *Client) OnLog(fn func(string)) {
	c.mu.Lock()
	c.onLog = fn
	c.mu.Unlock()
}

// Err is the error that ended the connection, or nil while it is alive.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Done is closed when the connection ends, either because the server exited or
// because the client was closed. A caller that wants to notice an unexpected
// exit watches it and then reads Err.
func (c *Client) Done() <-chan struct{} { return c.done }

// Call sends a request and waits for its answer.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return nil, err
	}
	id := c.nextID
	c.nextID++
	ch := make(chan callResult, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	payload, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", id, method, params})
	if err != nil {
		c.forget(id)
		return nil, err
	}
	if err := c.writeFrame(payload); err != nil {
		c.forget(id)
		return nil, err
	}

	select {
	case answer := <-ch:
		return answer.result, answer.err
	case <-ctx.Done():
		c.forget(id)
		return nil, ctx.Err()
	case <-c.done:
		// The reader may have failed after the response was queued; prefer it.
		select {
		case answer := <-ch:
			return answer.result, answer.err
		default:
		}
		return nil, c.closedError()
	}
}

// Notify sends a notification and returns once it is written.
func (c *Client) Notify(method string, params any) error {
	payload, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", method, params})
	if err != nil {
		return err
	}
	return c.writeFrame(payload)
}

// Initialize performs the opening handshake.
func (c *Client) Initialize(ctx context.Context, params InitializeParams) (InitializeResult, error) {
	c.SetRootURI(params.RootURI)
	raw, err := c.Call(ctx, "initialize", params)
	if err != nil {
		return InitializeResult{}, err
	}
	var result InitializeResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return InitializeResult{}, fmt.Errorf("lsp: initialize result: %w", err)
	}
	return result, nil
}

// Initialized tells the server the handshake is complete.
func (c *Client) Initialized() error {
	return c.Notify("initialized", struct{}{})
}

// CallVoid is a request whose result is not needed, usually a notification
// sent as a request by a server that wants an answer.
func (c *Client) CallVoid(ctx context.Context, method string, params any) error {
	_, err := c.Call(ctx, method, params)
	return err
}

// Shutdown asks the server to stop, then closes the pipe.
func (c *Client) Shutdown(ctx context.Context) error {
	_, err := c.Call(ctx, "shutdown", nil)
	_ = c.Notify("exit", nil)
	closeErr := c.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// Close ends the connection and its process.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		if c.cmd != nil && c.cmd.Process != nil {
			killProcess(c.cmd)
		}
		if c.rwc != nil {
			err = c.rwc.Close()
		}
	})
	return err
}

// Stderr is what the server wrote to its error stream, kept for a startup
// failure message.
func (c *Client) Stderr() string {
	if c.stderr == nil {
		return ""
	}
	return c.stderr.String()
}

// writeFrame writes one JSON-RPC frame.
func (c *Client) writeFrame(payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := fmt.Fprintf(c.rwc, "Content-Length: %d\r\n\r\n", len(payload)); err != nil {
		return err
	}
	_, err := c.rwc.Write(payload)
	return err
}

func (c *Client) forget(id int) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *Client) closedError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return errors.New("lsp: connection closed")
}

func (c *Client) readLoop() {
	reader := bufio.NewReaderSize(c.rwc, 64*1024)
	for {
		body, err := readFrame(reader)
		if err != nil {
			c.fail(err)
			return
		}
		var message wireMessage
		if err := json.Unmarshal(body, &message); err != nil {
			continue
		}
		c.dispatch(message)
	}
}

func (c *Client) dispatch(message wireMessage) {
	if message.Method != "" {
		if len(message.ID) > 0 && string(message.ID) != "null" {
			c.answer(message)
			return
		}
		c.notify(message.Method, message.Params)
		return
	}
	key, err := strconv.Atoi(strings.TrimSpace(string(message.ID)))
	if err != nil {
		return
	}
	c.mu.Lock()
	ch := c.pending[key]
	delete(c.pending, key)
	c.mu.Unlock()
	if ch == nil {
		return
	}
	if message.Error != nil {
		ch <- callResult{err: message.Error}
		return
	}
	ch <- callResult{result: message.Result}
}

func (c *Client) notify(method string, params json.RawMessage) {
	c.mu.Lock()
	diagnostics, log := c.onDiagnostics, c.onLog
	c.mu.Unlock()
	switch method {
	case "textDocument/publishDiagnostics":
		if diagnostics != nil {
			var parsed PublishDiagnosticsParams
			if err := json.Unmarshal(params, &parsed); err == nil {
				diagnostics(parsed)
			}
		}
	case "window/logMessage":
		var message struct {
			Type    int    `json:"type"`
			Message string `json:"message"`
		}
		if log != nil && json.Unmarshal(params, &message) == nil && message.Message != "" {
			log(message.Message)
		}
	case "window/showMessage":
		var message struct {
			Message string `json:"message"`
		}
		if log != nil && json.Unmarshal(params, &message) == nil && message.Message != "" {
			log(message.Message)
		}
	case "$/progress", "telemetry/event":
		// Nothing in the editor reflects these yet.
	}
}

// answer replies to a request the server made. Every request gets an answer:
// a server that blocks on one would never publish diagnostics.
func (c *Client) answer(message wireMessage) {
	c.mu.Lock()
	root := c.rootURI
	c.mu.Unlock()
	var result any
	switch message.Method {
	case "workspace/configuration":
		var params struct {
			Items []json.RawMessage `json:"items"`
		}
		_ = json.Unmarshal(message.Params, &params)
		values := make([]any, len(params.Items))
		result = values
	case "workspace/workspaceFolders":
		if root != "" {
			result = []map[string]any{{"uri": root, "name": ""}}
		} else {
			result = []any{}
		}
	case "workspace/applyEdit":
		result = map[string]any{"applied": false}
	case "window/workDoneProgress/create":
		result = nil
	case "client/registerCapability", "client/unregisterCapability":
		result = nil
	case "window/showMessageRequest":
		result = nil
	default:
		result = nil
	}
	payload, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{"2.0", message.ID, result})
	if err != nil {
		return
	}
	_ = c.writeFrame(payload)
}

// fail records the first error and wakes every waiting caller. It is called
// from both the read loop and the process reaper, so it must be idempotent.
func (c *Client) fail(err error) {
	c.failOnce.Do(func() {
		c.mu.Lock()
		if c.err == nil {
			c.err = err
		}
		pending := c.pending
		c.pending = map[int]chan callResult{}
		c.mu.Unlock()
		close(c.done)
		for _, ch := range pending {
			ch <- callResult{err: err}
		}
	})
}

// readFrame reads one Content-Length framed JSON message.
func readFrame(reader *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			parsed, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || parsed < 0 || parsed > 64<<20 {
				return nil, fmt.Errorf("lsp: invalid Content-Length %q", value)
			}
			length = parsed
		}
	}
	if length < 0 {
		return nil, errors.New("lsp: message without Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, err
	}
	return body, nil
}

// stderrBuffer keeps the last few kilobytes a server wrote to stderr.
type stderrBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *stderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.data = append(b.data, p...)
	if len(b.data) > 8192 {
		b.data = append([]byte(nil), b.data[len(b.data)-8192:]...)
	}
	b.mu.Unlock()
	return len(p), nil
}

func (b *stderrBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

// Document methods.

// DidOpen tells a server a document exists.
func (c *Client) DidOpen(uri, languageID string, version int, text string) error {
	return c.Notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri": uri, "languageId": languageID, "version": version, "text": text,
		},
	})
}

// DidChange replaces a document's whole text.
func (c *Client) DidChange(uri string, version int, text string) error {
	return c.Notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": version},
		"contentChanges": []map[string]any{{"text": text}},
	})
}

// DidChangeIncremental sends ranged edits to a server that supports incremental sync.
func (c *Client) DidChangeIncremental(uri string, version int, changes []ContentChange) error {
	if len(changes) == 0 {
		return nil
	}
	return c.Notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": version},
		"contentChanges": changes,
	})
}

// DidSave tells a server the document was written to disk.
func (c *Client) DidSave(uri string) error {
	return c.Notify("textDocument/didSave", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
}

// DidClose tells a server the document is gone.
func (c *Client) DidClose(uri string) error {
	return c.Notify("textDocument/didClose", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
}

// Completion asks for completions at position.
func (c *Client) Completion(ctx context.Context, uri string, pos Position) ([]CompletionItem, error) {
	raw, err := c.Call(ctx, "textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	})
	if err != nil {
		return nil, err
	}
	return ParseCompletions(raw), nil
}

// ResolveCompletionItem asks the server to fill in deferred fields such as
// documentation or additionalTextEdits (auto-imports) for one completion item.
func (c *Client) ResolveCompletionItem(ctx context.Context, item CompletionItem) (CompletionItem, error) {
	raw, err := c.Call(ctx, "completionItem/resolve", item)
	if err != nil {
		return item, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return item, nil
	}
	var resolved CompletionItem
	if err := json.Unmarshal(raw, &resolved); err != nil {
		return item, err
	}
	return resolved, nil
}

// Hover asks what the text at position is.
func (c *Client) Hover(ctx context.Context, uri string, pos Position) (Hover, error) {
	raw, err := c.Call(ctx, "textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	})
	if err != nil {
		return Hover{}, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return Hover{}, nil
	}
	var hover Hover
	if err := json.Unmarshal(raw, &hover); err != nil {
		return Hover{}, err
	}
	return hover, nil
}

// Definition asks where the name at position is defined.
func (c *Client) Definition(ctx context.Context, uri string, pos Position) ([]Location, error) {
	raw, err := c.Call(ctx, "textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	})
	if err != nil {
		return nil, err
	}
	return ParseDefinition(raw), nil
}

// SignatureHelp asks for the signature of the call at position.
func (c *Client) SignatureHelp(ctx context.Context, uri string, pos Position) (Signature, error) {
	raw, err := c.Call(ctx, "textDocument/signatureHelp", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	})
	if err != nil {
		return Signature{}, err
	}
	return ParseSignature(raw), nil
}

// References asks where the name at position is used.
func (c *Client) References(ctx context.Context, uri string, pos Position, includeDeclaration bool) ([]Location, error) {
	raw, err := c.Call(ctx, "textDocument/references", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
		"context":      map[string]any{"includeDeclaration": includeDeclaration},
	})
	if err != nil {
		return nil, err
	}
	return ParseDefinition(raw), nil
}

// Rename asks for the edits that rename the name at position.
func (c *Client) Rename(ctx context.Context, uri string, pos Position, newName string) (WorkspaceEdit, error) {
	raw, err := c.Call(ctx, "textDocument/rename", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
		"newName":      newName,
	})
	if err != nil {
		return WorkspaceEdit{}, err
	}
	return ParseWorkspaceEdit(raw), nil
}

// Formatting asks for edits that format the whole document.
func (c *Client) Formatting(ctx context.Context, uri string, options FormattingOptions) ([]TextEdit, error) {
	raw, err := c.Call(ctx, "textDocument/formatting", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"options":      options,
	})
	if err != nil {
		return nil, err
	}
	return ParseFormatting(raw), nil
}

// RangeFormatting asks for edits that format a range of the document.
func (c *Client) RangeFormatting(ctx context.Context, uri string, at Range, options FormattingOptions) ([]TextEdit, error) {
	raw, err := c.Call(ctx, "textDocument/rangeFormatting", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        at,
		"options":      options,
	})
	if err != nil {
		return nil, err
	}
	return ParseFormatting(raw), nil
}

// CodeActions asks for the fixes the server offers over a range. only limits
// the answer to these kinds, as the protocol allows: organize imports is asked
// for as source.organizeImports rather than by reading every quick fix.
func (c *Client) CodeActions(ctx context.Context, uri string, at Range, only []string, diags ...Diagnostic) ([]CodeAction, error) {
	diagPayload := any([]any{})
	if len(diags) > 0 {
		diagPayload = diags
	}
	codeCtx := map[string]any{"diagnostics": diagPayload}
	if len(only) > 0 {
		codeCtx["only"] = only
	}
	raw, err := c.Call(ctx, "textDocument/codeAction", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        at,
		"context":      codeCtx,
	})
	if err != nil {
		return nil, err
	}
	return ParseCodeActions(raw), nil
}

// InlayHints asks for inline parameter/type hints over a visible range.
func (c *Client) InlayHints(ctx context.Context, uri string, at Range) ([]InlayHint, error) {
	raw, err := c.Call(ctx, "textDocument/inlayHint", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        at,
	})
	if err != nil {
		return nil, err
	}
	return ParseInlayHints(raw), nil
}

// DocumentSymbols lists the symbols defined inside one document.
func (c *Client) DocumentSymbols(ctx context.Context, uri string) ([]Symbol, error) {
	raw, err := c.Call(ctx, "textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
	if err != nil {
		return nil, err
	}
	return ParseDocumentSymbols(raw, uri), nil
}

// WorkspaceSymbols searches for symbols across the workspace matching query.
func (c *Client) WorkspaceSymbols(ctx context.Context, query string) ([]Symbol, error) {
	raw, err := c.Call(ctx, "workspace/symbol", map[string]any{
		"query": query,
	})
	if err != nil {
		return nil, err
	}
	return ParseWorkspaceSymbols(raw), nil
}

// DefaultTimeout is how long a request may take before the editor gives up.
const DefaultTimeout = 8 * time.Second

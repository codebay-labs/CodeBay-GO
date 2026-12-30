package lspapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// fakeLSP is an in-process language server that speaks the LSP base protocol
// over a net.Pipe pair. It records every request and notification and answers
// every query with deterministic fixtures, so tests never depend on a real
// gopls/clangd binary or on the network.
type fakeLSP struct {
	mu sync.Mutex

	connects int
	dirs     []string
	execs    []lsp.Executable

	requests      []fakeRequest
	notifications []fakeNotification

	// crashRemaining makes the next N connections exit right after the
	// initialize handshake, simulating a crashing server.
	crashRemaining int
	// syncKind selects the advertised textDocumentSync kind (2 = incremental).
	syncKind int
	// autoDiagnosticWord publishes a diagnostic covering the first occurrence
	// of the word after every didOpen/didChange.
	autoDiagnosticWord string
	// respond answers a request before the default fixture. Returning
	// handled=false falls back to the default response.
	respond func(method string, params json.RawMessage) (result any, handled bool)
	// onSynced runs after a document open/change notification has been applied.
	onSynced func(f *fakeLSP, conn net.Conn, uri string, version int, text string)
	// onRequest runs after a request was recorded and before it is answered.
	onRequest func(method string)

	conns    []net.Conn
	writeMu  sync.Mutex
	connDocs map[net.Conn]map[string]fakeDoc
}

type fakeDoc struct {
	version int
	text    string
}

type fakeRequest struct {
	method string
	params json.RawMessage
}

type fakeNotification struct {
	method string
	params json.RawMessage
}

func newFakeLSP(t *testing.T) *fakeLSP {
	t.Helper()
	return &fakeLSP{
		syncKind: 2,
		connDocs: map[net.Conn]map[string]fakeDoc{},
	}
}

// runner returns the Runner seam the manager uses to start a "process". Each
// call gets a fresh pipe pair and a fake server goroutine.
func (f *fakeLSP) runner() func(lsp.Executable, string) (*lsp.Client, error) {
	return func(exec lsp.Executable, dir string) (*lsp.Client, error) {
		f.mu.Lock()
		f.connects++
		f.dirs = append(f.dirs, dir)
		f.execs = append(f.execs, exec)
		f.mu.Unlock()
		clientConn, serverConn := net.Pipe()
		go f.serve(serverConn)
		return lsp.New(clientConn), nil
	}
}

func (f *fakeLSP) connectionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connects
}

// lastExec returns the executable passed to the most recent runner call.
func (f *fakeLSP) lastExec() (lsp.Executable, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.execs) == 0 {
		return lsp.Executable{}, false
	}
	return f.execs[len(f.execs)-1], true
}

// sendNotification writes a server-initiated notification on the newest
// connection, for example a diagnostics publish with a hand-crafted payload.
func (f *fakeLSP) sendNotification(method string, params any) error {
	f.mu.Lock()
	var conn net.Conn
	if len(f.conns) > 0 {
		conn = f.conns[len(f.conns)-1]
	}
	f.mu.Unlock()
	if conn == nil {
		return errors.New("fake: no connection")
	}
	return f.write(conn, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// latestDoc returns the document state the most recent connection that holds
// uri knows about. Workspaces have their own connections, so scanning from the
// newest is the only reliable way to find a document.
func (f *fakeLSP) latestDoc(uri string) (fakeDoc, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.conns) - 1; i >= 0; i-- {
		if doc, ok := f.connDocs[f.conns[i]][uri]; ok {
			return doc, true
		}
	}
	return fakeDoc{}, false
}

// killCurrent closes the newest server connection, simulating a crash.
func (f *fakeLSP) killCurrent() {
	f.mu.Lock()
	var conn net.Conn
	if len(f.conns) > 0 {
		conn = f.conns[len(f.conns)-1]
	}
	f.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (f *fakeLSP) setRespond(respond func(method string, params json.RawMessage) (any, bool)) {
	f.mu.Lock()
	f.respond = respond
	f.mu.Unlock()
}

func (f *fakeLSP) setCrashRemaining(count int) {
	f.mu.Lock()
	f.crashRemaining = count
	f.mu.Unlock()
}

func (f *fakeLSP) setOnSynced(fn func(f *fakeLSP, conn net.Conn, uri string, version int, text string)) {
	f.mu.Lock()
	f.onSynced = fn
	f.mu.Unlock()
}

func (f *fakeLSP) requestMethods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.requests))
	for i, req := range f.requests {
		out[i] = req.method
	}
	return out
}

func (f *fakeLSP) requestsOf(method string) []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []json.RawMessage
	for _, req := range f.requests {
		if req.method == method {
			out = append(out, req.params)
		}
	}
	return out
}

func (f *fakeLSP) notificationsOf(method string) []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []json.RawMessage
	for _, note := range f.notifications {
		if note.method == method {
			out = append(out, note.params)
		}
	}
	return out
}

func (f *fakeLSP) capabilities() map[string]any {
	sync := f.syncKind
	if sync == 0 {
		sync = 2
	}
	return map[string]any{
		"positionEncoding": "utf-16",
		"textDocumentSync": map[string]any{"openClose": true, "change": sync, "save": map[string]any{"includeText": false}},
		"completionProvider": map[string]any{
			"triggerCharacters": []string{"."},
			"resolveProvider":   true,
		},
		"hoverProvider":              true,
		"definitionProvider":         true,
		"referencesProvider":         true,
		"renameProvider":             true,
		"documentFormattingProvider": true,
		"rangeFormattingProvider":    true,
		"codeActionProvider":         true,
		"inlayHintProvider":          true,
		"documentSymbolProvider":     true,
		"workspaceSymbolProvider":    true,
		"signatureHelpProvider":      map[string]any{"triggerCharacters": []string{"(", ","}},
	}
}

func (f *fakeLSP) serve(conn net.Conn) {
	f.mu.Lock()
	f.conns = append(f.conns, conn)
	f.mu.Unlock()
	defer func() {
		_ = conn.Close()
		f.mu.Lock()
		delete(f.connDocs, conn)
		f.mu.Unlock()
	}()
	reader := bufio.NewReader(conn)
	for {
		body, err := readFakeFrame(reader)
		if err != nil {
			return
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(body, &message); err != nil {
			return
		}
		if message.Method == "" {
			continue
		}
		isRequest := len(message.ID) > 0 && string(message.ID) != "null"
		if isRequest {
			f.mu.Lock()
			f.requests = append(f.requests, fakeRequest{method: message.Method, params: message.Params})
			onRequest := f.onRequest
			respond := f.respond
			f.mu.Unlock()
			if onRequest != nil {
				onRequest(message.Method)
			}
			var result any
			handled := false
			if respond != nil {
				result, handled = respond(message.Method, message.Params)
			}
			if !handled {
				result = f.defaultResult(message.Method, message.Params)
			}
			if err := f.write(conn, map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result}); err != nil {
				return
			}
			continue
		}

		f.mu.Lock()
		f.notifications = append(f.notifications, fakeNotification{method: message.Method, params: message.Params})
		f.mu.Unlock()

		switch message.Method {
		case "initialized":
			f.mu.Lock()
			crash := f.crashRemaining > 0
			if crash {
				f.crashRemaining--
			}
			f.mu.Unlock()
			if crash {
				_ = conn.Close()
				return
			}
		case "textDocument/didOpen", "textDocument/didChange":
			f.applyDocumentNotification(conn, message.Method, message.Params)
		case "textDocument/didClose":
			var params struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			if json.Unmarshal(message.Params, &params) == nil {
				f.mu.Lock()
				if docs := f.connDocs[conn]; docs != nil {
					delete(docs, params.TextDocument.URI)
				}
				f.mu.Unlock()
			}
		case "exit":
			return
		}
	}
}

func (f *fakeLSP) applyDocumentNotification(conn net.Conn, method string, params json.RawMessage) {
	var payload struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
			Text    string `json:"text"`
		} `json:"textDocument"`
		ContentChanges []struct {
			Range *lsp.Range `json:"range"`
			Text  string     `json:"text"`
		} `json:"contentChanges"`
	}
	if err := json.Unmarshal(params, &payload); err != nil {
		return
	}
	uri := payload.TextDocument.URI
	f.mu.Lock()
	docs := f.connDocs[conn]
	if docs == nil {
		docs = map[string]fakeDoc{}
		f.connDocs[conn] = docs
	}
	doc := docs[uri]
	if method == "textDocument/didOpen" {
		doc = fakeDoc{version: payload.TextDocument.Version, text: payload.TextDocument.Text}
	} else if len(payload.ContentChanges) > 0 {
		for _, change := range payload.ContentChanges {
			if change.Range == nil {
				doc.text = change.Text
				continue
			}
			start := lsp.OffsetAt(doc.text, change.Range.Start)
			end := lsp.OffsetAt(doc.text, change.Range.End)
			if start < 0 || end < start || end > len(doc.text) {
				continue
			}
			doc.text = doc.text[:start] + change.Text + doc.text[end:]
		}
		doc.version = payload.TextDocument.Version
	}
	docs[uri] = doc
	word := f.autoDiagnosticWord
	onSynced := f.onSynced
	f.mu.Unlock()

	if word != "" {
		f.publishAutoDiagnostics(conn, uri, doc, word)
	}
	if onSynced != nil {
		onSynced(f, conn, uri, doc.version, doc.text)
	}
}

func (f *fakeLSP) publishAutoDiagnostics(conn net.Conn, uri string, doc fakeDoc, word string) {
	index := strings.Index(doc.text, word)
	if index < 0 {
		return
	}
	start := lsp.PositionAt(doc.text, index)
	end := lsp.PositionAt(doc.text, index+len(word))
	_ = f.write(conn, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/publishDiagnostics",
		"params": map[string]any{
			"uri":     uri,
			"version": doc.version,
			"diagnostics": []map[string]any{{
				"range":    testRange(start, end),
				"severity": 1,
				"source":   "fake-lsp",
				"message":  "the word bad is not allowed",
			}},
		},
	})
}

func testRange(start, end lsp.Position) map[string]any {
	return map[string]any{
		"start": map[string]any{"line": start.Line, "character": start.Character},
		"end":   map[string]any{"line": end.Line, "character": end.Character},
	}
}

func (f *fakeLSP) defaultResult(method string, params json.RawMessage) any {
	switch method {
	case "initialize":
		return map[string]any{
			"capabilities": f.capabilities(),
			"serverInfo":   map[string]any{"name": "fake-lsp", "version": "1.2.3"},
		}
	case "shutdown":
		return nil
	case "textDocument/completion":
		return map[string]any{
			"isIncomplete": false,
			"items": []map[string]any{
				{
					"label":         "Printf",
					"kind":          3,
					"detail":        "func Printf(format string, a ...any)",
					"documentation": map[string]any{"kind": "markdown", "value": "formats values"},
					"textEdit": map[string]any{
						"range":   testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 1}),
						"newText": "Printf",
					},
					"additionalTextEdits": []map[string]any{{
						"range":   testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 0}),
						"newText": "import \"fmt\"\n",
					}},
					"data": map[string]any{"resolve": "printf"},
					"labelDetails": map[string]any{
						"detail":      "(format string)",
						"description": "fmt",
					},
				},
				{
					"label":            "Sprintf",
					"kind":             3,
					"insertText":       "Sprintf(${1:format})",
					"insertTextFormat": 2,
					"filterText":       "Sprintf",
				},
			},
		}
	case "completionItem/resolve":
		var item map[string]any
		if json.Unmarshal(params, &item) == nil {
			item["documentation"] = map[string]any{"kind": "markdown", "value": "resolved documentation"}
			item["detail"] = "resolved detail"
			item["additionalTextEdits"] = []map[string]any{{
				"range":   testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 0}),
				"newText": "import \"fmt\"\n",
			}}
			return item
		}
		return nil
	case "textDocument/hover":
		return map[string]any{
			"contents": map[string]any{"kind": "markdown", "value": "```go\nfunc main()\n```"},
			"range":    testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 4}),
		}
	case "textDocument/definition":
		return []map[string]any{{
			"uri":   "file:///fallback.go",
			"range": testRange(lsp.Position{Line: 2, Character: 0}, lsp.Position{Line: 2, Character: 5}),
		}}
	case "textDocument/references":
		return []map[string]any{
			{
				"uri":   "file:///same.go",
				"range": testRange(lsp.Position{Line: 1, Character: 0}, lsp.Position{Line: 1, Character: 3}),
			},
			{
				"uri":   "file:///other.go",
				"range": testRange(lsp.Position{Line: 4, Character: 2}, lsp.Position{Line: 4, Character: 5}),
			},
		}
	case "textDocument/rename":
		var payload struct {
			NewName string `json:"newName"`
		}
		_ = json.Unmarshal(params, &payload)
		return map[string]any{
			"changes": map[string]any{
				"file:///same.go": []map[string]any{{
					"range":   testRange(lsp.Position{Line: 1, Character: 0}, lsp.Position{Line: 1, Character: 3}),
					"newText": payload.NewName,
				}},
			},
			"documentChanges": []map[string]any{{
				"textDocument": map[string]any{"uri": "file:///other.go", "version": nil},
				"edits": []map[string]any{{
					"range":   testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 1}),
					"newText": payload.NewName,
				}},
			}},
		}
	case "textDocument/formatting":
		return []map[string]any{{
			"range":   testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 4}),
			"newText": "package main",
		}}
	case "textDocument/rangeFormatting":
		return []map[string]any{{
			"range":   testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 1}),
			"newText": "P",
		}}
	case "textDocument/codeAction":
		return []map[string]any{
			{
				"title": "Fix it",
				"kind":  "quickfix",
				"edit": map[string]any{"changes": map[string]any{
					"file:///same.go": []map[string]any{{
						"range":   testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 1}),
						"newText": "fixed",
					}},
				}},
			},
			{"title": "No edit action", "kind": "quickfix"},
		}
	case "textDocument/inlayHint":
		return []map[string]any{
			{
				"position":     map[string]any{"line": 0, "character": 1},
				"label":        " : int",
				"kind":         1,
				"paddingLeft":  true,
				"paddingRight": true,
			},
			{
				"position": map[string]any{"line": 0, "character": 0},
				"label":    "x:",
			},
		}
	case "textDocument/signatureHelp":
		return map[string]any{
			"signatures": []map[string]any{{
				"label":         "func f(a int, b string)",
				"documentation": map[string]any{"kind": "markdown", "value": "f does things"},
				"parameters":    []map[string]any{{"label": "a int"}, {"label": "b string"}},
			}},
			"activeSignature": 0,
			"activeParameter": 1,
		}
	case "textDocument/documentSymbol":
		return []map[string]any{{
			"name":           "main",
			"detail":         "func main()",
			"kind":           12,
			"range":          testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 9, Character: 0}),
			"selectionRange": testRange(lsp.Position{Line: 0, Character: 5}, lsp.Position{Line: 0, Character: 9}),
			"children": []map[string]any{{
				"name":           "helper",
				"kind":           12,
				"range":          testRange(lsp.Position{Line: 2, Character: 0}, lsp.Position{Line: 4, Character: 0}),
				"selectionRange": testRange(lsp.Position{Line: 2, Character: 5}, lsp.Position{Line: 2, Character: 11}),
			}},
		}}
	case "workspace/symbol":
		return []map[string]any{
			{
				"name":          "Foo",
				"kind":          12,
				"containerName": "pkg",
				"location": map[string]any{
					"uri":   "file:///workspace.go",
					"range": testRange(lsp.Position{Line: 3, Character: 0}, lsp.Position{Line: 3, Character: 3}),
				},
			},
			{
				"name":          "Bar",
				"kind":          12,
				"containerName": "pkg",
				"location": map[string]any{
					"uri":   "file:///workspace.go",
					"range": testRange(lsp.Position{Line: 7, Character: 0}, lsp.Position{Line: 7, Character: 3}),
				},
			},
		}
	default:
		return nil
	}
}

func (f *fakeLSP) write(conn net.Conn, message map[string]any) error {
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	if _, err := fmt.Fprintf(conn, "Content-Length: %d\r\n\r\n", len(payload)); err != nil {
		return err
	}
	_, err = conn.Write(payload)
	return err
}

func readFakeFrame(reader *bufio.Reader) ([]byte, error) {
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
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			value := strings.TrimSpace(line[len("content-length:"):])
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return nil, err
			}
			length = parsed
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("missing content length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, err
	}
	return body, nil
}

// ---------------------------------------------------------------------------
// Event recording and polling helpers
// ---------------------------------------------------------------------------

type recordedEvent struct {
	kind    string
	payload json.RawMessage
}

type eventLog struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (l *eventLog) record(kind string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	l.mu.Lock()
	l.events = append(l.events, recordedEvent{kind: kind, payload: raw})
	l.mu.Unlock()
}

func (l *eventLog) ofKind(kind string) []json.RawMessage {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []json.RawMessage
	for _, event := range l.events {
		if event.kind == kind {
			out = append(out, event.payload)
		}
	}
	return out
}

func (l *eventLog) statuses(t *testing.T) []protocol.LSPStatusEvent {
	t.Helper()
	var out []protocol.LSPStatusEvent
	for _, raw := range l.ofKind(protocol.EventLSPStatus) {
		var event protocol.LSPStatusEvent
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Fatalf("decode status event: %v", err)
		}
		out = append(out, event)
	}
	return out
}

func (l *eventLog) diagnostics(t *testing.T) []protocol.LSPDiagnosticsEvent {
	t.Helper()
	var out []protocol.LSPDiagnosticsEvent
	for _, raw := range l.ofKind(protocol.EventLSPDiagnostics) {
		var event protocol.LSPDiagnosticsEvent
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Fatalf("decode diagnostics event: %v", err)
		}
		out = append(out, event)
	}
	return out
}

func (l *eventLog) installs(t *testing.T) []protocol.LSPInstallEvent {
	t.Helper()
	var out []protocol.LSPInstallEvent
	for _, raw := range l.ofKind(protocol.EventLSPInstall) {
		var event protocol.LSPInstallEvent
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Fatalf("decode install event: %v", err)
		}
		out = append(out, event)
	}
	return out
}

func (l *eventLog) waitStatus(t *testing.T, predicate func(protocol.LSPStatusEvent) bool) protocol.LSPStatusEvent {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, event := range l.statuses(t) {
			if predicate(event) {
				return event
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for status event; got %+v", l.statuses(t))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (l *eventLog) waitDiagnostics(t *testing.T, predicate func(protocol.LSPDiagnosticsEvent) bool) protocol.LSPDiagnosticsEvent {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, event := range l.diagnostics(t) {
			if predicate(event) {
				return event
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for diagnostics event; got %+v", l.diagnostics(t))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (l *eventLog) waitInstall(t *testing.T, predicate func(protocol.LSPInstallEvent) bool) protocol.LSPInstallEvent {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, event := range l.installs(t) {
			if predicate(event) {
				return event
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for install event; got %+v", l.installs(t))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func eventually(t *testing.T, timeout time.Duration, describe string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", describe)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------
// Harness
// ---------------------------------------------------------------------------

type harness struct {
	t      *testing.T
	root   string
	root2  string
	fake   *fakeLSP
	log    *eventLog
	mgr    *Manager
	svc    *Service
	opts   Options
	config *testConfigStore
}

// testConfigStore mimics the settings store's lsp subtree and records writes.
type testConfigStore struct {
	mu        sync.Mutex
	values    map[string]any
	saved     int
	saveError error
}

func newTestConfigStore() *testConfigStore {
	return &testConfigStore{values: map[string]any{
		"lsp": map[string]any{
			"servers": []any{
				map[string]any{"id": "fake", "name": "Fake LSP", "command": "fake-lsp", "extensions": []any{".go"}},
				map[string]any{"id": "fake2", "name": "Fake Two", "command": "fake-lsp2", "extensions": []any{".py"}},
			},
		},
	}}
}

func (c *testConfigStore) valuesSnapshot() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.values
}

func (c *testConfigStore) set(values map[string]any) {
	c.mu.Lock()
	c.values = values
	c.mu.Unlock()
}

func (c *testConfigStore) save(servers []protocol.LSPServerSetting, languages map[string]protocol.LSPLanguageSettings) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.saveError != nil {
		return c.saveError
	}
	c.saved++
	rows := make([]any, 0, len(servers))
	for _, server := range servers {
		row := map[string]any{
			"id":         server.ID,
			"name":       server.Name,
			"command":    server.Command,
			"extensions": server.Extensions,
		}
		if len(server.Args) > 0 {
			row["args"] = server.Args
		}
		if server.LanguageID != "" {
			row["languageId"] = server.LanguageID
		}
		rows = append(rows, row)
	}
	languageRows := map[string]any{}
	for key, value := range languages {
		row := map[string]any{}
		if value.Server != "" {
			row["server"] = value.Server
		}
		if value.Command != "" {
			row["command"] = value.Command
		}
		if len(value.Args) > 0 {
			row["args"] = value.Args
		}
		if len(value.Env) > 0 {
			row["env"] = value.Env
		}
		if value.Formatter != "" {
			row["formatter"] = value.Formatter
		}
		if value.FormatCommand != "" {
			row["formatCommand"] = value.FormatCommand
		}
		languageRows[key] = row
	}
	c.values = map[string]any{"lsp": map[string]any{"servers": rows, "languages": languageRows}}
	return nil
}

func newHarness(t *testing.T, mutate ...func(*harness)) *harness {
	t.Helper()
	root := t.TempDir()
	root2 := t.TempDir()
	for _, dir := range []string{root, root2} {
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatalf("create project marker: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root2, "b.py"), []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	config := newTestConfigStore()
	fake := newFakeLSP(t)
	log := &eventLog{}
	h := &harness{t: t, root: root, root2: root2, fake: fake, log: log, config: config}
	opts := Options{
		ProjectRoots: func() []string { return []string{h.root, h.root2} },
		SettingsValues: func() map[string]any {
			return h.config.valuesSnapshot()
		},
		SaveConfig: h.config.save,
		Broadcast:  log.record,
		Runner:     fake.runner(),
		Find: func(spec *lsp.ServerSpec) (lsp.Executable, bool) {
			if spec.ID == "fake" || spec.ID == "fake2" {
				return lsp.Executable{Spec: spec, Command: spec.Command, Args: spec.Args}, true
			}
			return lsp.Find(spec)
		},
		Installed: func(spec *lsp.ServerSpec) (lsp.Executable, bool) {
			if spec.ID == "fake" || spec.ID == "fake2" {
				return lsp.Executable{Spec: spec, Command: spec.Command, Args: spec.Args}, true
			}
			return lsp.Installed(spec)
		},
		InstallPlan: func(spec *lsp.ServerSpec) ([]string, bool) {
			if spec.ID == "fake" {
				return []string{"fake-installer", "install", spec.Command}, true
			}
			return nil, false
		},
		IdleTimeout:       -1,
		RequestTimeout:    2 * time.Second,
		InitTimeout:       2 * time.Second,
		CrashRestartDelay: 5 * time.Millisecond,
	}
	h.opts = opts
	for _, apply := range mutate {
		apply(h)
	}
	h.mgr = New(h.opts)
	h.svc = NewService(h.mgr)
	t.Cleanup(func() {
		h.mgr.Close()
		lsp.SetCustom(nil)
		lsp.SetLanguages(nil)
	})
	return h
}

// call invokes one service method with JSON-encoded params.
func call[T any](t *testing.T, svc *Service, method func(context.Context, json.RawMessage) (any, error), params any) (T, error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := method(ctx, raw)
	var zero T
	if err != nil {
		return zero, err
	}
	out, ok := result.(T)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	return out, nil
}

// mustCall invokes one service method and fails the test on error.
func mustCall[T any](t *testing.T, svc *Service, method func(context.Context, json.RawMessage) (any, error), params any) T {
	t.Helper()
	out, err := call[T](t, svc, method, params)
	if err != nil {
		t.Fatalf("rpc failed: %v", err)
	}
	return out
}

func wantErrorCode(t *testing.T, err error, code string) *protocol.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", code)
	}
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		t.Fatalf("expected *protocol.Error, got %T: %v", err, err)
	}
	if pe.Code != code {
		t.Fatalf("error code = %q (%v), want %q", pe.Code, pe, code)
	}
	return pe
}

func (h *harness) openDoc(relPath string, version int, text string) protocol.LSPDocumentOpenResult {
	h.t.Helper()
	return mustCall[protocol.LSPDocumentOpenResult](h.t, h.svc, h.svc.DocumentOpen, protocol.LSPDocumentOpenParams{
		Workspace: h.root,
		Path:      filepath.Join(h.root, relPath),
		SpecID:    "fake",
		Version:   version,
		Text:      text,
	})
}

package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPositionRoundTrip(t *testing.T) {
	text := "a😀中\nb"
	for _, offset := range []int{0, 1, 5, 8, 9, len(text)} {
		pos := PositionAt(text, offset)
		got := OffsetAt(text, pos)
		if got != offset {
			t.Fatalf("offset %d -> %+v -> %d", offset, pos, got)
		}
	}
	if pos := PositionAt(text, 5); pos.Line != 0 || pos.Character != 3 {
		t.Fatalf("emoji position = %+v, want line 0 character 3", pos)
	}
	if pos := PositionAt(text, len(text)); pos.Line != 1 || pos.Character != 1 {
		t.Fatalf("last line position = %+v, want line 1 character 1", pos)
	}
	if got := PathForURI(DocumentURI("/tmp/a b/中.go")); got != "/tmp/a b/中.go" {
		t.Fatalf("URI round trip = %q", got)
	}
}

func TestParseCompletions(t *testing.T) {
	raw := json.RawMessage(`{
		"isIncomplete": true,
		"items": [
			{"label": "Printf", "kind": 3, "detail": "func Printf",
			 "documentation": {"kind": "markdown", "value": "formats"},
			 "textEdit": {"newText": "fmt.Printf"}},
			{"label": "Println", "insertText": "Println${1:()}"}
		]
	}`)
	items := ParseCompletions(raw)
	if len(items) != 2 {
		t.Fatalf("got %d items", len(items))
	}
	if got := CompletionText(items[0]); got != "fmt.Printf" {
		t.Fatalf("text = %q", got)
	}
	if got := CompletionDocumentation(items[0]); got != "formats" {
		t.Fatalf("documentation = %q", got)
	}
	if got := CompletionText(items[1]); got != "Println()" {
		t.Fatalf("snippet text = %q", got)
	}
	if got := ParseCompletions(json.RawMessage(`[{"label":"x"}]`)); len(got) != 1 || got[0].Label != "x" {
		t.Fatalf("array form = %+v", got)
	}
}

func TestParseHoverAndDefinition(t *testing.T) {
	hover := ParseHover(json.RawMessage(`{"contents":{"kind":"plaintext","value":"func main()"}}`))
	if hover != "func main()" {
		t.Fatalf("hover = %q", hover)
	}
	raw := json.RawMessage(`[
		{"uri":"file:///a.go","range":{"start":{"line":1,"character":2},"end":{"line":1,"character":5}}},
		{"targetUri":"file:///b.go","targetRange":{"start":{"line":0,"character":0},"end":{"line":9,"character":0}},
		 "targetSelectionRange":{"start":{"line":3,"character":4},"end":{"line":3,"character":7}}}
	]`)
	locs := ParseDefinition(raw)
	if len(locs) != 2 || locs[0].URI != "file:///a.go" || locs[1].Range.Start.Line != 3 {
		t.Fatalf("definitions = %+v", locs)
	}
}

func TestInstallPlanAndOutputTail(t *testing.T) {
	if got := tailLines("a\nb\nc\nd", 2); got != "c · d" {
		t.Fatalf("tailLines kept %q", got)
	}
	spec := &ServerSpec{ID: "test", InstallCommand: []string{"/bin/sh", "-c", "true"}}
	if got, ok := InstallPlan(spec); !ok || got[0] != "/bin/sh" {
		t.Fatalf("InstallPlan = %v, %v", got, ok)
	}
	if _, ok := InstallPlan(&ServerSpec{ID: "none"}); ok {
		t.Fatal("InstallPlan invented a command")
	}
	if runtime.GOOS == "windows" {
		t.Skip("no /bin/sh")
	}
	if err := Install(context.Background(), []string{"/bin/sh", "-c", "true"}); err != nil {
		t.Fatalf("Install success = %v", err)
	}
	err := Install(context.Background(), []string{"/bin/sh", "-c", "printf 'first\\nlast detail\\n'; exit 3"})
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "last detail") {
		t.Fatalf("Install error = %v", err)
	}
}

func TestSpecsAndRoot(t *testing.T) {
	cases := map[string]string{
		"a.go": "go", "a.tsx": "typescriptreact", "a.js": "javascript",
		"a.py": "python", "a.rs": "rust", "a.cpp": "cpp", "a.mm": "objective-cpp",
	}
	for path, want := range cases {
		if got := LanguageIDForPath(path); got != want {
			t.Fatalf("%s language = %q, want %q", path, got, want)
		}
		if spec := SpecForPath(path); spec == nil {
			t.Fatalf("%s has no server", path)
		}
	}
	if spec := SpecForPath("a.txt"); spec != nil {
		t.Fatalf("a.txt got spec %v", spec.ID)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "pkg", "deep")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "x.go")
	spec := SpecForPath(file)
	if got := RootFor(spec, file, root); got != root {
		t.Fatalf("root = %q, want %q", got, root)
	}
}

// testServer answers the calls a client makes during a short session.
func testServer(t *testing.T, conn net.Conn) {
	t.Helper()
	reader := bufio.NewReader(conn)
	for {
		body, err := readFrame(reader)
		if err != nil {
			return
		}
		var message wireMessage
		if err := json.Unmarshal(body, &message); err != nil {
			t.Errorf("server read: %v", err)
			return
		}
		switch message.Method {
		case "initialize":
			writeTestMessage(t, conn, map[string]any{
				"id": message.ID,
				"result": map[string]any{"capabilities": map[string]any{
					"positionEncoding":   "utf-16",
					"completionProvider": map[string]any{"triggerCharacters": []string{"."}},
				}},
			})
			writeTestMessage(t, conn, map[string]any{
				"method": "textDocument/publishDiagnostics",
				"params": map[string]any{
					"uri": "file:///a.go",
					"diagnostics": []map[string]any{{
						"range": map[string]any{
							"start": map[string]any{"line": 0, "character": 1},
							"end":   map[string]any{"line": 0, "character": 2},
						},
						"severity": 1,
						"message":  "boom",
					}},
				},
			})
		case "textDocument/completion":
			writeTestMessage(t, conn, map[string]any{
				"id":     message.ID,
				"result": []map[string]any{{"label": "Printf", "insertText": "Printf"}},
			})
		case "shutdown":
			writeTestMessage(t, conn, map[string]any{"id": message.ID, "result": nil})
		case "exit":
			return
		default:
			if len(message.ID) > 0 && string(message.ID) != "null" {
				writeTestMessage(t, conn, map[string]any{"id": message.ID, "result": nil})
			}
		}
	}
}

func TestClientSession(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	client := New(clientConn)
	defer client.Close()

	diagnostics := make(chan PublishDiagnosticsParams, 1)
	client.OnDiagnostics(func(params PublishDiagnosticsParams) {
		select {
		case diagnostics <- params:
		default:
		}
	})
	go testServer(t, serverConn)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := client.Initialize(ctx, InitializeParams{
		RootURI:      "file:///tmp",
		ClientInfo:   ClientInfo{Name: "test"},
		Capabilities: ClientCapabilities{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Capabilities.PositionEncoding != "utf-16" {
		t.Fatalf("capabilities = %+v", result.Capabilities)
	}
	if err := client.Initialized(); err != nil {
		t.Fatal(err)
	}
	items, err := client.Completion(ctx, "file:///a.go", Position{Line: 0, Character: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Label != "Printf" {
		t.Fatalf("items = %+v", items)
	}
	select {
	case params := <-diagnostics:
		if len(params.Diagnostics) != 1 || params.Diagnostics[0].Message != "boom" {
			t.Fatalf("diagnostics = %+v", params)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no diagnostics")
	}
	if err := client.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func writeTestMessage(t *testing.T, conn net.Conn, message map[string]any) {
	t.Helper()
	payload, err := json.Marshal(message)
	if err != nil {
		t.Error(err)
		return
	}
	if _, err := fmt.Fprintf(conn, "Content-Length: %d\r\n\r\n", len(payload)); err != nil {
		t.Error(err)
		return
	}
	if _, err := conn.Write(payload); err != nil {
		t.Error(err)
	}
}

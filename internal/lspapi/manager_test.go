package lspapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// --- small assertions and decoding helpers ---------------------------------

func decodeRaw[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode notification: %v", err)
	}
	return out
}

func errorData(t *testing.T, pe *protocol.Error) map[string]any {
	t.Helper()
	data, ok := pe.Data.(map[string]any)
	if !ok {
		t.Fatalf("error data = %T (%v), want map", pe.Data, pe.Data)
	}
	return data
}

func errorReason(t *testing.T, pe *protocol.Error) string {
	t.Helper()
	reason, _ := errorData(t, pe)["reason"].(string)
	return reason
}

// waitNotifications waits until the fake server has recorded at least want
// notifications for method. Notifications are one-way, so the RPC that sent
// one can return before the fake server has parsed and recorded it.
func waitNotifications(t *testing.T, f *fakeLSP, method string, want int) []json.RawMessage {
	t.Helper()
	eventually(t, 2*time.Second, fmt.Sprintf("%d %s notifications", want, method), func() bool {
		return len(f.notificationsOf(method)) >= want
	})
	return f.notificationsOf(method)
}

type didOpenParams struct {
	TextDocument struct {
		URI        string `json:"uri"`
		LanguageID string `json:"languageId"`
		Version    int    `json:"version"`
		Text       string `json:"text"`
	} `json:"textDocument"`
}

type didChangeParams struct {
	TextDocument struct {
		URI     string `json:"uri"`
		Version int    `json:"version"`
	} `json:"textDocument"`
	ContentChanges []struct {
		Range *lsp.Range `json:"range"`
		Text  string     `json:"text"`
	} `json:"contentChanges"`
}

type documentRefParams struct {
	TextDocument struct {
		URI string `json:"uri"`
	} `json:"textDocument"`
}

func mustOpenWorkspace(t *testing.T, h *harness, workspace, path, specID string) protocol.LSPWorkspaceInfo {
	t.Helper()
	return mustCall[protocol.LSPWorkspaceInfo](t, h.svc, h.svc.WorkspaceOpen, protocol.LSPWorkspaceOpenParams{
		Workspace: workspace,
		Path:      path,
		SpecID:    specID,
	})
}

func workspaceList(t *testing.T, h *harness) []protocol.LSPWorkspaceInfo {
	t.Helper()
	return mustCall[protocol.LSPWorkspaceListResult](t, h.svc, h.svc.WorkspaceList, struct{}{}).Workspaces
}

// --- lifecycle -------------------------------------------------------------

func TestWorkspaceLifecycleAndReuse(t *testing.T) {
	h := newHarness(t)
	docPath := filepath.Join(h.root, "a.go")

	info := mustOpenWorkspace(t, h, h.root, docPath, "fake")
	if info.State != protocol.LSPStateRunning {
		t.Fatalf("state = %q, want running", info.State)
	}
	if info.Host != "" || info.Workspace != h.root || info.Root != h.root {
		t.Fatalf("workspace info = %+v", info)
	}
	if info.SpecID != "fake" || info.SpecName != "Fake LSP" {
		t.Fatalf("spec = %q/%q", info.SpecID, info.SpecName)
	}
	if info.SyncKind != 2 || !info.SupportsInlayHints || !info.SupportsResolve {
		t.Fatalf("capabilities = %+v", info)
	}
	if info.ServerName != "fake-lsp" || info.ServerVersion != "1.2.3" {
		t.Fatalf("server = %q/%q", info.ServerName, info.ServerVersion)
	}
	if info.StartedAt <= 0 || info.LastUsedAt <= 0 {
		t.Fatalf("timestamps = %d/%d", info.StartedAt, info.LastUsedAt)
	}
	if got := h.fake.connectionCount(); got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}
	exec, ok := h.fake.lastExec()
	if !ok || exec.Command != "fake-lsp" {
		t.Fatalf("runner exec = %+v, ok=%v", exec, ok)
	}
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateRunning && e.Reason == protocol.LSPReasonOpen && e.SpecID == "fake"
	})

	// Another file under the same project root reuses the running workspace.
	reused := mustOpenWorkspace(t, h, h.root, filepath.Join(h.root, "sub", "other.go"), "fake")
	if reused.Root != h.root || reused.StartedAt != info.StartedAt {
		t.Fatalf("expected shared workspace, got %+v", reused)
	}
	if got := h.fake.connectionCount(); got != 1 {
		t.Fatalf("connections after reuse = %d, want 1", got)
	}

	// A second project root gets its own server (selected by extension).
	info2 := mustOpenWorkspace(t, h, h.root2, filepath.Join(h.root2, "b.py"), "")
	if info2.Workspace != h.root2 || info2.SpecID != "fake2" {
		t.Fatalf("second workspace = %+v", info2)
	}
	if got := h.fake.connectionCount(); got != 2 {
		t.Fatalf("connections after second workspace = %d, want 2", got)
	}
	if list := workspaceList(t, h); len(list) != 2 {
		t.Fatalf("workspace list = %+v", list)
	}
	status := mustCall[protocol.LSPStatusResult](t, h.svc, h.svc.Status, protocol.LSPStatusParams{})
	if len(status.Workspaces) != 2 {
		t.Fatalf("status workspaces = %+v", status.Workspaces)
	}

	// Restart one workspace in place.
	restarted := mustCall[protocol.LSPWorkspaceRestartResult](t, h.svc, h.svc.WorkspaceRestart, protocol.LSPWorkspaceFilter{
		Workspace: h.root,
		SpecID:    "fake",
	})
	if restarted.Restarted != 1 || len(restarted.Workspaces) != 1 || restarted.Workspaces[0].State != protocol.LSPStateRunning {
		t.Fatalf("restart result = %+v", restarted)
	}
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateRunning && e.Reason == protocol.LSPReasonRestart && e.Workspace == h.root
	})
	if got := h.fake.connectionCount(); got != 3 {
		t.Fatalf("connections after restart = %d, want 3", got)
	}
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateRestarting && e.Reason == protocol.LSPReasonRestart && e.Workspace == h.root
	})

	// A filter that matches no workspace reports not_found.
	_, err := call[protocol.LSPWorkspaceRestartResult](t, h.svc, h.svc.WorkspaceRestart, protocol.LSPWorkspaceFilter{
		Workspace: h.root,
		SpecID:    "fake2",
	})
	pe := wantErrorCode(t, err, protocol.CodeNotFound)
	if reason := errorReason(t, pe); reason != "workspace_not_found" {
		t.Fatalf("restart miss reason = %q", reason)
	}

	// Close one workspace.
	closed := mustCall[protocol.LSPWorkspaceCloseResult](t, h.svc, h.svc.WorkspaceClose, protocol.LSPWorkspaceFilter{Workspace: h.root2})
	if closed.Closed != 1 {
		t.Fatalf("closed = %d, want 1", closed.Closed)
	}
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateStopped && e.Workspace == h.root2
	})
	if list := workspaceList(t, h); len(list) != 1 || list[0].Workspace != h.root {
		t.Fatalf("workspace list after close = %+v", list)
	}

	// Shutdown stops everything but the manager stays usable.
	shutdown := mustCall[protocol.LSPShutdownResult](t, h.svc, h.svc.Shutdown, struct{}{})
	if shutdown.Closed != 1 {
		t.Fatalf("shutdown closed = %d, want 1", shutdown.Closed)
	}
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateStopped && e.Workspace == h.root
	})
	if list := workspaceList(t, h); len(list) != 0 {
		t.Fatalf("workspace list after shutdown = %+v", list)
	}
	reopened := mustOpenWorkspace(t, h, h.root, docPath, "fake")
	if reopened.State != protocol.LSPStateRunning {
		t.Fatalf("reopened state = %q", reopened.State)
	}
	if got := h.fake.connectionCount(); got != 4 {
		t.Fatalf("connections after reopen = %d, want 4", got)
	}
}

func TestWorkspaceValidation(t *testing.T) {
	h := newHarness(t)
	docPath := filepath.Join(h.root, "a.go")

	if err := os.WriteFile(filepath.Join(h.root, "notes.txt"), []byte("plain"), 0o644); err != nil {
		t.Fatalf("write notes: %v", err)
	}

	cases := []struct {
		name   string
		params protocol.LSPWorkspaceOpenParams
		code   string
		reason string
	}{
		{
			name:   "remote host unsupported",
			params: protocol.LSPWorkspaceOpenParams{Host: "dev-server", Workspace: h.root, Path: docPath, SpecID: "fake"},
			code:   protocol.CodeHostUnavailable,
		},
		{
			name:   "missing workspace",
			params: protocol.LSPWorkspaceOpenParams{Path: docPath, SpecID: "fake"},
			code:   protocol.CodeInvalidParams,
		},
		{
			name:   "relative workspace",
			params: protocol.LSPWorkspaceOpenParams{Workspace: "relative/project", Path: docPath, SpecID: "fake"},
			code:   protocol.CodeInvalidParams,
		},
		{
			name:   "unregistered directory",
			params: protocol.LSPWorkspaceOpenParams{Workspace: t.TempDir(), Path: docPath, SpecID: "fake"},
			code:   protocol.CodeInvalidParams,
		},
		{
			name:   "missing directory",
			params: protocol.LSPWorkspaceOpenParams{Workspace: filepath.Join(h.root, "does-not-exist"), SpecID: "fake"},
			code:   protocol.CodeInvalidParams,
		},
		{
			name:   "relative document path",
			params: protocol.LSPWorkspaceOpenParams{Workspace: h.root, Path: "a.go", SpecID: "fake"},
			code:   protocol.CodeInvalidParams,
		},
		{
			name:   "document outside workspace",
			params: protocol.LSPWorkspaceOpenParams{Workspace: h.root, Path: filepath.Join(h.root2, "b.py"), SpecID: "fake"},
			code:   protocol.CodeInvalidParams,
		},
		{
			name:   "unknown server spec",
			params: protocol.LSPWorkspaceOpenParams{Workspace: h.root, Path: docPath, SpecID: "no-such-server"},
			code:   protocol.CodeNotFound,
			reason: "unknown_server",
		},
		{
			name:   "no server for extension",
			params: protocol.LSPWorkspaceOpenParams{Workspace: h.root, Path: filepath.Join(h.root, "notes.txt")},
			code:   protocol.CodeNotFound,
			reason: "no_server",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := call[protocol.LSPWorkspaceInfo](t, h.svc, h.svc.WorkspaceOpen, tc.params)
			pe := wantErrorCode(t, err, tc.code)
			if tc.reason != "" {
				if reason := errorReason(t, pe); reason != tc.reason {
					t.Fatalf("reason = %q, want %q", reason, tc.reason)
				}
			}
		})
	}

	if got := h.fake.connectionCount(); got != 0 {
		t.Fatalf("no server should have started, connections = %d", got)
	}
	if list := workspaceList(t, h); len(list) != 0 {
		t.Fatalf("workspace list = %+v", list)
	}

	// Document operations validate their target the same way.
	_, err := call[protocol.LSPDocumentOpenResult](t, h.svc, h.svc.DocumentOpen, protocol.LSPDocumentOpenParams{
		Host: "dev-server", Workspace: h.root, Path: docPath, SpecID: "fake", Version: 1, Text: "x",
	})
	wantErrorCode(t, err, protocol.CodeHostUnavailable)

	_, err = call[protocol.LSPDocumentOpenResult](t, h.svc, h.svc.DocumentOpen, protocol.LSPDocumentOpenParams{
		Workspace: t.TempDir(), Path: docPath, SpecID: "fake", Version: 1, Text: "x",
	})
	wantErrorCode(t, err, protocol.CodeInvalidParams)

	_, err = call[protocol.LSPDocumentOpenResult](t, h.svc, h.svc.DocumentOpen, protocol.LSPDocumentOpenParams{
		Workspace: h.root, Path: filepath.Join(h.root, "notes.txt"), Version: 1, Text: "x",
	})
	pe := wantErrorCode(t, err, protocol.CodeNotFound)
	if reason := errorReason(t, pe); reason != "no_server" {
		t.Fatalf("document open reason = %q", reason)
	}

	// Host-routed management calls reject unknown hosts up front.
	_, err = call[protocol.LSPStatusResult](t, h.svc, h.svc.Status, protocol.LSPStatusParams{Host: "dev-server"})
	wantErrorCode(t, err, protocol.CodeHostUnavailable)
	_, err = call[protocol.LSPReloadResult](t, h.svc, h.svc.Reload, protocol.LSPReloadParams{Host: "dev-server"})
	wantErrorCode(t, err, protocol.CodeHostUnavailable)
	_, err = call[protocol.LSPInstallStatusResult](t, h.svc, h.svc.InstallStatus, protocol.LSPInstallStatusParams{Host: "dev-server"})
	wantErrorCode(t, err, protocol.CodeHostUnavailable)
}

// --- documents and sync ----------------------------------------------------

func TestDocumentLifecycleAndSync(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	uri := lsp.DocumentURI(path)
	v1 := "package main\n\nfunc main() {}\n"
	v2 := "package main\n\nfunc main() { println(1) }\n"
	v3 := "package main\n\nfunc main() { println(2) }\n"
	v4 := "package main\n\nfunc main() { println(3) }\n"

	opened := h.openDoc("a.go", 1, v1)
	if opened.URI != uri || opened.Path != path || opened.Version != 1 {
		t.Fatalf("open result = %+v", opened)
	}
	if opened.Workspace.State != protocol.LSPStateRunning {
		t.Fatalf("open workspace state = %q", opened.Workspace.State)
	}
	opens := waitNotifications(t, h.fake, "textDocument/didOpen", 1)
	if len(opens) != 1 {
		t.Fatalf("didOpen count = %d, want 1", len(opens))
	}
	openParams := decodeRaw[didOpenParams](t, opens[0])
	if openParams.TextDocument.URI != uri || openParams.TextDocument.LanguageID != "go" ||
		openParams.TextDocument.Version != 1 || openParams.TextDocument.Text != v1 {
		t.Fatalf("didOpen params = %+v", openParams)
	}

	// Version 2 is sent as one incremental change.
	changed := mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 2, Text: v2,
	})
	if !changed.Applied || changed.Version != 2 || changed.URI != uri {
		t.Fatalf("change result = %+v", changed)
	}
	changes := waitNotifications(t, h.fake, "textDocument/didChange", 1)
	if len(changes) != 1 {
		t.Fatalf("didChange count = %d, want 1", len(changes))
	}
	changeParams := decodeRaw[didChangeParams](t, changes[0])
	if changeParams.TextDocument.Version != 2 || len(changeParams.ContentChanges) != 1 {
		t.Fatalf("didChange params = %+v", changeParams)
	}
	insert := changeParams.ContentChanges[0]
	if insert.Range == nil {
		t.Fatalf("expected incremental change with range, got full text %q", insert.Text)
	}
	if insert.Range.Start.Line != 2 || insert.Range.Start.Character != 13 ||
		insert.Range.End.Line != 2 || insert.Range.End.Character != 13 || insert.Text != " println(1) " {
		t.Fatalf("incremental change = %+v", insert)
	}
	eventually(t, 2*time.Second, "incremental change applied by fake server", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 2 && doc.text == v2
	})

	// Replaying the current version is an idempotent no-op.
	again := mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 2, Text: v2,
	})
	if again.Applied || again.Version != 2 {
		t.Fatalf("idempotent change = %+v", again)
	}
	if len(h.fake.notificationsOf("textDocument/didChange")) != 1 {
		t.Fatalf("idempotent change should not notify the server")
	}

	// Version conflicts map to protocol conflict errors with detail.
	_, err := call[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 1, Text: v1,
	})
	pe := wantErrorCode(t, err, protocol.CodeConflict)
	if reason := errorReason(t, pe); reason != "stale_version" {
		t.Fatalf("stale reason = %q", reason)
	}
	if current, _ := errorData(t, pe)["current_version"].(int); current != 2 {
		t.Fatalf("stale current_version = %v", errorData(t, pe)["current_version"])
	}

	_, err = call[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 2, Text: "package main\n",
	})
	pe = wantErrorCode(t, err, protocol.CodeConflict)
	if reason := errorReason(t, pe); reason != "version_reused" {
		t.Fatalf("reused reason = %q", reason)
	}

	// Version 3 continues incrementally.
	changed = mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 3, Text: v3,
	})
	if !changed.Applied || changed.Version != 3 {
		t.Fatalf("change v3 = %+v", changed)
	}

	// A forced sync with a stale version bumps the version and sends full text.
	synced := mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentSync, protocol.LSPDocumentSyncParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 0, Text: v4,
	})
	if !synced.Applied || synced.Version != 4 {
		t.Fatalf("sync result = %+v", synced)
	}
	changes = waitNotifications(t, h.fake, "textDocument/didChange", 3)
	if len(changes) != 3 {
		t.Fatalf("didChange count after sync = %d, want 3", len(changes))
	}
	full := decodeRaw[didChangeParams](t, changes[2])
	if full.TextDocument.Version != 4 || len(full.ContentChanges) != 1 || full.ContentChanges[0].Range != nil || full.ContentChanges[0].Text != v4 {
		t.Fatalf("full sync change = %+v", full)
	}
	eventually(t, 2*time.Second, "full sync applied by fake server", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 4 && doc.text == v4
	})

	// Syncing the same text/version is a no-op.
	synced = mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentSync, protocol.LSPDocumentSyncParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 4, Text: v4,
	})
	if synced.Applied {
		t.Fatalf("same sync should not apply: %+v", synced)
	}

	// Close removes the shadow document.
	closed := mustCall[protocol.LSPDocumentCloseResult](t, h.svc, h.svc.DocumentClose, protocol.LSPDocumentRef{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	if !closed.Closed || closed.URI != uri {
		t.Fatalf("close result = %+v", closed)
	}
	eventually(t, 2*time.Second, "didClose delivered", func() bool {
		return len(h.fake.notificationsOf("textDocument/didClose")) == 1
	})
	closes := h.fake.notificationsOf("textDocument/didClose")
	if closeParams := decodeRaw[documentRefParams](t, closes[0]); closeParams.TextDocument.URI != uri {
		t.Fatalf("didClose params = %+v", closeParams)
	}
	closedAgain := mustCall[protocol.LSPDocumentCloseResult](t, h.svc, h.svc.DocumentClose, protocol.LSPDocumentRef{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	if closedAgain.Closed {
		t.Fatalf("second close should report closed=false: %+v", closedAgain)
	}

	// Operations on a closed document report document_not_open.
	_, err = call[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 5, Text: v4,
	})
	pe = wantErrorCode(t, err, protocol.CodeNotFound)
	if reason := errorReason(t, pe); reason != "document_not_open" {
		t.Fatalf("change closed reason = %q", reason)
	}
	_, err = call[protocol.LSPDocumentSaveResult](t, h.svc, h.svc.DocumentSave, protocol.LSPDocumentRef{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	pe = wantErrorCode(t, err, protocol.CodeNotFound)
	if reason := errorReason(t, pe); reason != "document_not_open" {
		t.Fatalf("save closed reason = %q", reason)
	}

	// Reopen at version 1 and save.
	reopened := h.openDoc("a.go", 1, v1)
	if reopened.Version != 1 {
		t.Fatalf("reopen version = %d", reopened.Version)
	}
	saved := mustCall[protocol.LSPDocumentSaveResult](t, h.svc, h.svc.DocumentSave, protocol.LSPDocumentRef{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	if !saved.Saved || saved.URI != uri {
		t.Fatalf("save result = %+v", saved)
	}
	eventually(t, 2*time.Second, "didSave delivered", func() bool {
		return len(h.fake.notificationsOf("textDocument/didSave")) == 1
	})

	// Reopening with the same text at a higher version reattaches and bumps.
	reattached := h.openDoc("a.go", 2, v1)
	if reattached.Version != 2 {
		t.Fatalf("reattach version = %d, want 2", reattached.Version)
	}
	if got := len(waitNotifications(t, h.fake, "textDocument/didOpen", 2)); got != 2 {
		t.Fatalf("didOpen count after reattach = %d, want 2", got)
	}
	eventually(t, 2*time.Second, "reattach bump applied", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 2 && doc.text == v1
	})

	// Reopening with different text at the same version is a conflict.
	_, err = call[protocol.LSPDocumentOpenResult](t, h.svc, h.svc.DocumentOpen, protocol.LSPDocumentOpenParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 2, Text: v3,
	})
	pe = wantErrorCode(t, err, protocol.CodeConflict)
	if reason := errorReason(t, pe); reason != "text_mismatch" {
		t.Fatalf("text mismatch reason = %q", reason)
	}
}

func TestMultiWorkspaceAndClientSharing(t *testing.T) {
	h := newHarness(t)
	if err := os.WriteFile(filepath.Join(h.root2, "main.go"), []byte("package other\n"), 0o644); err != nil {
		t.Fatalf("write second project file: %v", err)
	}

	infoA := mustOpenWorkspace(t, h, h.root, filepath.Join(h.root, "a.go"), "fake")
	infoB := mustOpenWorkspace(t, h, h.root2, filepath.Join(h.root2, "main.go"), "fake")
	if infoA.Root != h.root || infoB.Root != h.root2 {
		t.Fatalf("workspace roots = %q / %q", infoA.Root, infoB.Root)
	}
	if got := h.fake.connectionCount(); got != 2 {
		t.Fatalf("connections = %d, want 2 (one per workspace)", got)
	}
	if list := workspaceList(t, h); len(list) != 2 {
		t.Fatalf("workspace list = %+v", list)
	}

	pathA := filepath.Join(h.root, "a.go")
	pathB := filepath.Join(h.root2, "main.go")
	uriA := lsp.DocumentURI(pathA)
	uriB := lsp.DocumentURI(pathB)

	a := h.openDoc("a.go", 1, "package main\n")
	if a.URI != uriA {
		t.Fatalf("doc A = %+v", a)
	}
	b := mustCall[protocol.LSPDocumentOpenResult](t, h.svc, h.svc.DocumentOpen, protocol.LSPDocumentOpenParams{
		Workspace: h.root2, Path: pathB, SpecID: "fake", Version: 1, Text: "package other\n",
	})
	if b.URI != uriB {
		t.Fatalf("doc B = %+v", b)
	}

	// Changing document B does not disturb document A.
	mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root2, Path: pathB, SpecID: "fake", Version: 2, Text: "package other\n\nfunc b() {}\n",
	})
	eventually(t, 2*time.Second, "document B change applied", func() bool {
		doc, ok := h.fake.latestDoc(uriB)
		return ok && doc.version == 2 && strings.Contains(doc.text, "func b()")
	})
	docA, ok := h.fake.latestDoc(uriA)
	if !ok || docA.version != 1 || docA.text != "package main\n" {
		t.Fatalf("document A changed unexpectedly: %+v ok=%v", docA, ok)
	}

	// Two clients attach to the same workspace and share the shadow document.
	pathA = filepath.Join(h.root, "a.go")
	first := mustCall[protocol.LSPDocumentOpenResult](t, h.svc, h.svc.DocumentOpen, protocol.LSPDocumentOpenParams{
		Workspace: h.root, Path: pathA, SpecID: "fake", Version: 1, Text: "package main\n",
	})
	second := mustCall[protocol.LSPDocumentOpenResult](t, h.svc, h.svc.DocumentOpen, protocol.LSPDocumentOpenParams{
		Workspace: h.root, Path: pathA, SpecID: "fake", Version: 1, Text: "package main\n",
	})
	if first.URI != second.URI || first.Version != 1 || second.Version != 1 {
		t.Fatalf("two clients disagree: %+v / %+v", first, second)
	}
	if got := len(waitNotifications(t, h.fake, "textDocument/didOpen", 2)); got != 2 {
		t.Fatalf("didOpen count = %d, want 2 (one per document, not per client)", got)
	}

	// Client B advances to version 2.
	mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: pathA, SpecID: "fake", Version: 2, Text: "package main\n\nfunc main() {}\n",
	})
	// Client A resynchronizes with its own view: a stale version is bumped
	// rather than rejected, so reconnecting clients converge on one document.
	resynced := mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentSync, protocol.LSPDocumentSyncParams{
		Workspace: h.root, Path: pathA, SpecID: "fake", Version: 2, Text: "package main\n\nfunc main() { /*a*/ }\n",
	})
	if !resynced.Applied || resynced.Version != 3 {
		t.Fatalf("resync result = %+v", resynced)
	}
	eventually(t, 2*time.Second, "resynced text applied", func() bool {
		doc, ok := h.fake.latestDoc(uriA)
		return ok && doc.version == 3 && strings.Contains(doc.text, "/*a*/")
	})
}

// --- diagnostics -----------------------------------------------------------

func TestDiagnosticsPushReplayAndStale(t *testing.T) {
	h := newHarness(t)
	h.fake.autoDiagnosticWord = "bad"
	path := filepath.Join(h.root, "a.go")
	uri := lsp.DocumentURI(path)
	text := "package main\n\nvar bad = 1\n"

	h.openDoc("a.go", 1, text)
	event := h.log.waitDiagnostics(t, func(e protocol.LSPDiagnosticsEvent) bool {
		return e.URI == uri && e.Version == 1 && len(e.Diagnostics) > 0
	})
	if event.Host != "" || event.Workspace != h.root || event.Root != h.root || event.SpecID != "fake" {
		t.Fatalf("diagnostics event target = %+v", event)
	}
	if event.Path != path || event.Truncated {
		t.Fatalf("diagnostics event = %+v", event)
	}
	diag := event.Diagnostics[0]
	if diag.Severity != 1 || diag.Source != "fake-lsp" || diag.Message != "the word bad is not allowed" {
		t.Fatalf("diagnostic = %+v", diag)
	}
	if diag.Range.Start.Line != 2 || diag.Range.Start.Character != 4 ||
		diag.Range.End.Line != 2 || diag.Range.End.Character != 7 {
		t.Fatalf("diagnostic range = %+v", diag.Range)
	}
	if diag.StartOffset != 18 || diag.EndOffset != 21 {
		t.Fatalf("diagnostic offsets = %d-%d, want 18-21", diag.StartOffset, diag.EndOffset)
	}

	// Pulling the cache returns the same snapshot.
	snapshot := mustCall[protocol.LSPDiagnosticsSnapshot](t, h.svc, h.svc.DiagnosticsGet, protocol.LSPDiagnosticsGetParams{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	if snapshot.Version != 1 || len(snapshot.Diagnostics) != 1 || snapshot.URI != uri || snapshot.Path != path {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if snapshot.Diagnostics[0].StartOffset != 18 || snapshot.Diagnostics[0].EndOffset != 21 {
		t.Fatalf("snapshot offsets = %+v", snapshot.Diagnostics[0])
	}

	// A client attaching later gets the cache replayed on open.
	replay := h.openDoc("a.go", 1, text)
	if replay.Diagnostics == nil || replay.Diagnostics.Version != 1 || len(replay.Diagnostics.Diagnostics) != 1 {
		t.Fatalf("replay diagnostics = %+v", replay.Diagnostics)
	}

	// Advancing the document republishes for the new version.
	text2 := "package main\n\nvar bad = 2\n"
	mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 2, Text: text2,
	})
	h.log.waitDiagnostics(t, func(e protocol.LSPDiagnosticsEvent) bool {
		return e.URI == uri && e.Version == 2 && len(e.Diagnostics) == 1
	})
	snapshot = mustCall[protocol.LSPDiagnosticsSnapshot](t, h.svc, h.svc.DiagnosticsGet, protocol.LSPDiagnosticsGetParams{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	if snapshot.Version != 2 || len(snapshot.Diagnostics) != 1 {
		t.Fatalf("snapshot after change = %+v", snapshot)
	}

	// A publish for an older version is dropped.
	if err := h.fake.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri": uri, "version": 1,
		"diagnostics": []map[string]any{{
			"range":    testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 1}),
			"severity": 2, "message": "stale publish",
		}},
	}); err != nil {
		t.Fatalf("send stale publish: %v", err)
	}
	// A publish for the current version with no diagnostics clears the cache.
	if err := h.fake.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri": uri, "version": 2, "diagnostics": []any{},
	}); err != nil {
		t.Fatalf("send clear publish: %v", err)
	}
	h.log.waitDiagnostics(t, func(e protocol.LSPDiagnosticsEvent) bool {
		return e.URI == uri && e.Version == 2 && len(e.Diagnostics) == 0
	})
	for _, got := range h.log.diagnostics(t) {
		for _, d := range got.Diagnostics {
			if d.Message == "stale publish" {
				t.Fatalf("stale diagnostics were not dropped: %+v", got)
			}
		}
	}
	snapshot = mustCall[protocol.LSPDiagnosticsSnapshot](t, h.svc, h.svc.DiagnosticsGet, protocol.LSPDiagnosticsGetParams{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	if snapshot.Version != 2 || len(snapshot.Diagnostics) != 0 {
		t.Fatalf("snapshot after clear = %+v", snapshot)
	}

	// Diagnostics for a closed document are ignored.
	mustCall[protocol.LSPDocumentCloseResult](t, h.svc, h.svc.DocumentClose, protocol.LSPDocumentRef{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	before := len(h.log.diagnostics(t))
	_ = h.fake.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri": uri, "version": 2,
		"diagnostics": []map[string]any{{
			"range":    testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 1}),
			"severity": 1, "message": "after close",
		}},
	})
	eventually(t, 2*time.Second, "publish after close ignored", func() bool {
		snap := mustCall[protocol.LSPDiagnosticsSnapshot](t, h.svc, h.svc.DiagnosticsGet, protocol.LSPDiagnosticsGetParams{
			Workspace: h.root, Path: path, SpecID: "fake",
		})
		return len(snap.Diagnostics) == 0 && len(h.log.diagnostics(t)) == before
	})

	// Unknown workspace answers an empty snapshot rather than an error.
	empty := mustCall[protocol.LSPDiagnosticsSnapshot](t, h.svc, h.svc.DiagnosticsGet, protocol.LSPDiagnosticsGetParams{
		Workspace: t.TempDir(), Path: path, SpecID: "fake",
	})
	if len(empty.Diagnostics) != 0 {
		t.Fatalf("empty snapshot = %+v", empty)
	}
}

func TestDiagnosticsLimits(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	uri := lsp.DocumentURI(path)
	h.openDoc("a.go", 1, "package main\n")
	lineRange := testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 1})

	// Too many diagnostics are capped at maxDiagnostics.
	many := make([]map[string]any, maxDiagnostics+100)
	for i := range many {
		many[i] = map[string]any{"range": lineRange, "severity": 1, "message": fmt.Sprintf("diagnostic %d", i)}
	}
	if err := h.fake.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri": uri, "version": 1, "diagnostics": many,
	}); err != nil {
		t.Fatalf("send many diagnostics: %v", err)
	}
	capped := h.log.waitDiagnostics(t, func(e protocol.LSPDiagnosticsEvent) bool {
		return e.URI == uri && len(e.Diagnostics) == maxDiagnostics
	})
	if !capped.Truncated {
		t.Fatalf("expected truncated diagnostics event: %+v", capped)
	}

	// Oversized messages are truncated to the rune cap.
	long := strings.Repeat("错", maxDiagnosticMessageRune+50)
	if err := h.fake.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri": uri, "version": 1,
		"diagnostics": []map[string]any{{"range": lineRange, "severity": 2, "message": long}},
	}); err != nil {
		t.Fatalf("send long diagnostic: %v", err)
	}
	single := h.log.waitDiagnostics(t, func(e protocol.LSPDiagnosticsEvent) bool {
		return e.URI == uri && len(e.Diagnostics) == 1 && e.Diagnostics[0].Severity == 2
	})
	got := single.Diagnostics[0].Message
	if utf8.RuneCountInString(got) != maxDiagnosticMessageRune+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("message rune count = %d, want %d plus ellipsis", utf8.RuneCountInString(got), maxDiagnosticMessageRune+1)
	}

	// A payload over the event byte budget is shrunk until it fits.
	bigMessage := strings.Repeat("错", maxDiagnosticMessageRune)
	big := make([]map[string]any, maxDiagnostics)
	for i := range big {
		big[i] = map[string]any{"range": lineRange, "severity": 1, "message": bigMessage}
	}
	if err := h.fake.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri": uri, "version": 1, "diagnostics": big,
	}); err != nil {
		t.Fatalf("send big diagnostics: %v", err)
	}
	shrunk := h.log.waitDiagnostics(t, func(e protocol.LSPDiagnosticsEvent) bool {
		return e.URI == uri && e.Truncated && len(e.Diagnostics) > 0 && len(e.Diagnostics) < maxDiagnostics
	})
	raw, err := json.Marshal(shrunk)
	if err != nil {
		t.Fatalf("marshal shrunk event: %v", err)
	}
	if len(raw) > maxDiagnosticsEventBytes {
		t.Fatalf("shrunk event is %d bytes, budget is %d", len(raw), maxDiagnosticsEventBytes)
	}
}

// --- crashes, timeouts and reaping -----------------------------------------

func TestCrashRestartResendsDocuments(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	uri := lsp.DocumentURI(path)
	text := "package main\n\nfunc main() {}\n"
	h.openDoc("a.go", 1, text)

	h.fake.killCurrent()
	crashed := h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateCrashed && e.Workspace == h.root
	})
	if crashed.SpecID != "fake" {
		t.Fatalf("crashed event = %+v", crashed)
	}
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateRunning && e.Reason == protocol.LSPReasonCrash && e.Workspace == h.root
	})
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateRestarting && e.Reason == protocol.LSPReasonCrash && e.Workspace == h.root
	})
	eventually(t, 2*time.Second, "crash restarted once", func() bool {
		return h.fake.connectionCount() == 2
	})

	// The restarted server receives the shadow document again.
	opens := waitNotifications(t, h.fake, "textDocument/didOpen", 2)
	if len(opens) != 2 {
		t.Fatalf("didOpen count = %d, want 2 (initial + resend after restart)", len(opens))
	}
	resend := decodeRaw[didOpenParams](t, opens[1])
	if resend.TextDocument.URI != uri || resend.TextDocument.Version != 1 || resend.TextDocument.Text != text {
		t.Fatalf("resent didOpen = %+v", resend)
	}
	eventually(t, 2*time.Second, "shadow doc resent to new server", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 1 && doc.text == text
	})

	// Incremental sync keeps working against the new connection.
	changed := "package main\n\nfunc main() { println(1) }\n"
	mustCall[protocol.LSPDocumentChangeResult](t, h.svc, h.svc.DocumentChange, protocol.LSPDocumentChangeParams{
		Workspace: h.root, Path: path, SpecID: "fake", Version: 2, Text: changed,
	})
	eventually(t, 2*time.Second, "change after restart applied", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 2 && doc.text == changed
	})
	info := workspaceList(t, h)[0]
	if info.State != protocol.LSPStateRunning || info.OpenDocuments != 1 {
		t.Fatalf("workspace after restart = %+v", info)
	}
}

func TestCrashLoopFails(t *testing.T) {
	h := newHarness(t)
	h.openDoc("a.go", 1, "package main\n")

	h.fake.setCrashRemaining(100)
	h.fake.killCurrent()

	failed := h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateFailed && e.Reason == protocol.LSPReasonCrash
	})
	if !strings.Contains(failed.Error, "exited repeatedly") {
		t.Fatalf("failed event error = %q", failed.Error)
	}
	eventually(t, 2*time.Second, "crash loop stops after maxCrashRestarts", func() bool {
		return h.fake.connectionCount() == 1+maxCrashRestarts
	})
	list := workspaceList(t, h)
	if len(list) != 1 || list[0].State != protocol.LSPStateFailed {
		t.Fatalf("workspace after crash loop = %+v", list)
	}
	// No further attempts after the loop gave up.
	time.Sleep(40 * time.Millisecond)
	if got := h.fake.connectionCount(); got != 1+maxCrashRestarts {
		t.Fatalf("connections grew after giving up: %d", got)
	}
}

func TestIdleReaping(t *testing.T) {
	h := newHarness(t, func(h *harness) {
		h.opts.IdleTimeout = 60 * time.Millisecond
		h.opts.ReapInterval = 10 * time.Millisecond
	})
	path := filepath.Join(h.root, "a.go")
	h.openDoc("a.go", 1, "package main\n")

	// A workspace with an open document is never reaped.
	time.Sleep(150 * time.Millisecond)
	list := workspaceList(t, h)
	if len(list) != 1 || list[0].State != protocol.LSPStateRunning {
		t.Fatalf("workspace with open document was reaped: %+v", list)
	}
	if got := h.fake.connectionCount(); got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}

	// Closing the last document lets the idle reaper stop the server.
	mustCall[protocol.LSPDocumentCloseResult](t, h.svc, h.svc.DocumentClose, protocol.LSPDocumentRef{
		Workspace: h.root, Path: path, SpecID: "fake",
	})
	stopped := h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateStopped && e.Reason == protocol.LSPReasonIdle && e.Workspace == h.root
	})
	if stopped.SpecID != "fake" {
		t.Fatalf("idle stop event = %+v", stopped)
	}
	eventually(t, 2*time.Second, "workspace evicted after idle timeout", func() bool {
		return len(workspaceList(t, h)) == 0
	})

	// A workspace opened without documents is reaped too.
	mustOpenWorkspace(t, h, h.root2, filepath.Join(h.root2, "b.py"), "")
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateStopped && e.Reason == protocol.LSPReasonIdle && e.Workspace == h.root2
	})
	eventually(t, 2*time.Second, "documentless workspace evicted", func() bool {
		return len(workspaceList(t, h)) == 0
	})
}

func TestRequestTimeout(t *testing.T) {
	release := make(chan struct{})
	h := newHarness(t, func(h *harness) {
		h.opts.RequestTimeout = 80 * time.Millisecond
	})
	defer close(release)
	h.fake.setRespond(func(method string, params json.RawMessage) (any, bool) {
		if method == "textDocument/hover" {
			<-release
		}
		return nil, false
	})
	h.openDoc("a.go", 1, "package main\n")

	raw, err := json.Marshal(protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{
			Workspace: h.root, Path: filepath.Join(h.root, "a.go"), SpecID: "fake",
		},
		Position: protocol.LSPPosition{Line: 0, Character: 0},
	})
	if err != nil {
		t.Fatalf("marshal hover params: %v", err)
	}
	start := time.Now()
	_, err = h.svc.Hover(context.Background(), raw)
	elapsed := time.Since(start)
	pe := wantErrorCode(t, err, protocol.CodeInternal)
	if reason := errorReason(t, pe); reason != "timeout" {
		t.Fatalf("timeout reason = %q (err=%v)", reason, pe)
	}
	if elapsed > time.Second {
		t.Fatalf("hover took %v, expected the request timeout to fire quickly", elapsed)
	}
}

func TestRequestCancel(t *testing.T) {
	release := make(chan struct{})
	h := newHarness(t)
	defer close(release)
	h.fake.setRespond(func(method string, params json.RawMessage) (any, bool) {
		if method == "textDocument/hover" {
			<-release
		}
		return nil, false
	})
	h.openDoc("a.go", 1, "package main\n")

	raw, err := json.Marshal(protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{
			Workspace: h.root, Path: filepath.Join(h.root, "a.go"), SpecID: "fake",
		},
		Position: protocol.LSPPosition{Line: 0, Character: 0},
	})
	if err != nil {
		t.Fatalf("marshal hover params: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	_, err = h.svc.Hover(ctx, raw)
	pe := wantErrorCode(t, err, protocol.CodeInternal)
	if reason := errorReason(t, pe); reason != "canceled" {
		t.Fatalf("cancel reason = %q (err=%v)", reason, pe)
	}
}

// --- configuration, servers and install ------------------------------------

func TestServersAndConfigSet(t *testing.T) {
	h := newHarness(t)
	servers := mustCall[protocol.LSPServersResult](t, h.svc, h.svc.Servers, struct{}{})
	fakeInfo := findServerInfo(t, servers.Servers, "fake")
	if !fakeInfo.Custom || !fakeInfo.Installed || fakeInfo.Executable != "fake-lsp" {
		t.Fatalf("fake server info = %+v", fakeInfo)
	}
	if fakeInfo.Command != "fake-lsp" || fakeInfo.Name != "Fake LSP" {
		t.Fatalf("fake server identity = %+v", fakeInfo)
	}
	if got := strings.Join(fakeInfo.InstallCommand, " "); got != "fake-installer install fake-lsp" {
		t.Fatalf("fake install command = %q", got)
	}
	fake2Info := findServerInfo(t, servers.Servers, "fake2")
	if !fake2Info.Custom || len(fake2Info.InstallCommand) != 0 {
		t.Fatalf("fake2 server info = %+v", fake2Info)
	}
	// Built-in servers are still listed alongside custom ones.
	if findServerInfo(t, servers.Servers, "gopls").ID != "gopls" {
		t.Fatalf("builtin gopls missing from servers: %+v", servers.Servers)
	}

	pyLang := findLanguageInfo(t, servers.Languages, "py")
	if !pyLang.Custom || !containsString(pyLang.Candidates, "fake2") || !containsString(pyLang.Extensions, ".py") {
		t.Fatalf("py language info = %+v", pyLang)
	}

	// ConfigSet validates, persists through SaveConfig and reconciles.
	result := mustCall[protocol.LSPServersResult](t, h.svc, h.svc.ConfigSet, protocol.LSPConfigSetParams{
		Servers: []protocol.LSPServerSetting{{
			ID: "custom-z", Name: "Zed LSP", Command: "zed-lsp", Args: []string{"--stdio"},
			Extensions: []string{".zed"}, LanguageID: "zed",
		}},
		Languages: map[string]protocol.LSPLanguageSettings{
			"zed": {Server: "custom-z", Formatter: "lsp", FormatCommand: "zed-fmt {file}"},
		},
	})
	zed := findServerInfo(t, result.Servers, "custom-z")
	if !zed.Custom || zed.Name != "Zed LSP" || zed.Command != "zed-lsp" || !containsString(zed.Args, "--stdio") {
		t.Fatalf("custom server info = %+v", zed)
	}
	for _, server := range result.Servers {
		if server.ID == "fake" || server.ID == "fake2" {
			t.Fatalf("expected fake servers to be replaced by the new list: %+v", result.Servers)
		}
	}
	zedLang := findLanguageInfo(t, result.Languages, "zed")
	if !zedLang.Custom || zedLang.Settings.Server != "custom-z" || zedLang.Settings.FormatCommand != "zed-fmt {file}" {
		t.Fatalf("zed language info = %+v", zedLang)
	}
	if h.config.saved != 1 {
		t.Fatalf("save calls = %d, want 1", h.config.saved)
	}
	stored, ok := h.config.valuesSnapshot()["lsp"].(map[string]any)
	if !ok {
		t.Fatalf("saved config missing lsp subtree: %+v", h.config.valuesSnapshot())
	}
	rows, _ := stored["servers"].([]any)
	if len(rows) != 1 {
		t.Fatalf("saved server rows = %+v", stored["servers"])
	}
	row, _ := rows[0].(map[string]any)
	if row["id"] != "custom-z" || row["command"] != "zed-lsp" {
		t.Fatalf("saved server row = %+v", row)
	}

	// Invalid configuration is rejected before touching the store.
	invalid := []protocol.LSPConfigSetParams{
		{Servers: []protocol.LSPServerSetting{{ID: "bad", Extensions: []string{".x"}}}},
		{Servers: []protocol.LSPServerSetting{
			{ID: "dup", Command: "a", Extensions: []string{".x"}},
			{ID: "dup", Command: "b", Extensions: []string{".y"}},
		}},
		{Servers: []protocol.LSPServerSetting{{ID: "bad", Command: "a", Extensions: []string{".x"}, Args: []string{strings.Repeat("a", maxSettingText+1)}}}},
		{Languages: map[string]protocol.LSPLanguageSettings{"go": {Env: []string{"NOT_A_PAIR"}}}},
		{Languages: map[string]protocol.LSPLanguageSettings{"go": {Server: "spaces are bad"}}},
	}
	for i, params := range invalid {
		_, err := call[protocol.LSPServersResult](t, h.svc, h.svc.ConfigSet, params)
		wantErrorCode(t, err, protocol.CodeInvalidParams)
		if h.config.saved != 1 {
			t.Fatalf("case %d persisted invalid config (saves=%d)", i, h.config.saved)
		}
	}

	// A persistence failure surfaces as internal.
	h.config.saveError = errors.New("disk full")
	_, err := call[protocol.LSPServersResult](t, h.svc, h.svc.ConfigSet, protocol.LSPConfigSetParams{
		Servers: []protocol.LSPServerSetting{{ID: "custom-z", Name: "Zed LSP", Command: "zed-lsp", Extensions: []string{".zed"}}},
	})
	pe := wantErrorCode(t, err, protocol.CodeInternal)
	if !strings.Contains(pe.Message, "disk full") {
		t.Fatalf("save failure message = %q", pe.Message)
	}
	h.config.saveError = nil
}

func TestConfigSetRestartsAndReloadCloses(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	uri := lsp.DocumentURI(path)
	text := "package main\n\nfunc main() {}\n"
	h.openDoc("a.go", 1, text)

	// Changing the command of a running server restarts its workspace and
	// resends the shadow document.
	updatedServers := []protocol.LSPServerSetting{
		{ID: "fake", Name: "Fake LSP", Command: "fake-lsp-v2", Extensions: []string{".go"}},
		{ID: "fake2", Name: "Fake Two", Command: "fake-lsp2", Extensions: []string{".py"}},
	}
	mustCall[protocol.LSPServersResult](t, h.svc, h.svc.ConfigSet, protocol.LSPConfigSetParams{Servers: updatedServers})
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateRunning && e.Reason == protocol.LSPReasonConfigChanged && e.Workspace == h.root
	})
	eventually(t, 2*time.Second, "restarted with the new executable", func() bool {
		exec, ok := h.fake.lastExec()
		return h.fake.connectionCount() == 2 && ok && exec.Command == "fake-lsp-v2"
	})
	if got := len(waitNotifications(t, h.fake, "textDocument/didOpen", 2)); got != 2 {
		t.Fatalf("didOpen count after config restart = %d, want 2", got)
	}
	eventually(t, 2*time.Second, "document resent after config restart", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 1 && doc.text == text
	})

	// Reload reads the settings store directly and restarts on a command change.
	h.config.set(map[string]any{"lsp": map[string]any{"servers": []any{
		map[string]any{"id": "fake", "name": "Fake LSP", "command": "fake-lsp-v3", "extensions": []any{".go"}},
		map[string]any{"id": "fake2", "name": "Fake Two", "command": "fake-lsp2", "extensions": []any{".py"}},
	}}})
	reloaded := mustCall[protocol.LSPReloadResult](t, h.svc, h.svc.Reload, protocol.LSPReloadParams{})
	if len(reloaded.Workspaces) != 1 || reloaded.Workspaces[0].State != protocol.LSPStateRunning {
		t.Fatalf("reload result = %+v", reloaded)
	}
	eventually(t, 2*time.Second, "reloaded with the new executable", func() bool {
		exec, ok := h.fake.lastExec()
		return h.fake.connectionCount() == 3 && ok && exec.Command == "fake-lsp-v3"
	})

	// Removing the server for the project closes its workspace.
	h.config.set(map[string]any{"lsp": map[string]any{"servers": []any{
		map[string]any{"id": "unrelated", "name": "Unrelated", "command": "other-lsp", "extensions": []any{".zzz"}},
	}}})
	reloaded = mustCall[protocol.LSPReloadResult](t, h.svc, h.svc.Reload, protocol.LSPReloadParams{})
	if len(reloaded.Workspaces) != 0 {
		t.Fatalf("workspaces after removing server = %+v", reloaded.Workspaces)
	}
	h.log.waitStatus(t, func(e protocol.LSPStatusEvent) bool {
		return e.State == protocol.LSPStateStopped && e.Reason == protocol.LSPReasonConfigChanged && e.Workspace == h.root
	})
}

func TestInstallEventsAndConflict(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	h := newHarness(t, func(h *harness) {
		h.opts.InstallRunner = func(ctx context.Context, argv []string) error {
			close(started)
			<-release
			return nil
		}
	})
	defer unblock()

	result := mustCall[protocol.LSPInstallParamsResult](t, h.svc, h.svc.Install, protocol.LSPInstallParams{SpecID: "fake"})
	install := result.Install
	if install.State != protocol.LSPInstallInstalling || install.SpecID != "fake" || install.SpecName != "Fake LSP" {
		t.Fatalf("install state = %+v", install)
	}
	if got := strings.Join(install.Command, " "); got != "fake-installer install fake-lsp" {
		t.Fatalf("install command = %q", got)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatalf("install runner did not start")
	}

	// A second install while one is in flight is a conflict.
	_, err := call[protocol.LSPInstallParamsResult](t, h.svc, h.svc.Install, protocol.LSPInstallParams{SpecID: "fake"})
	pe := wantErrorCode(t, err, protocol.CodeConflict)
	if reason := errorReason(t, pe); reason != "install_in_progress" {
		t.Fatalf("install conflict reason = %q", reason)
	}
	status := mustCall[protocol.LSPInstallStatusResult](t, h.svc, h.svc.InstallStatus, protocol.LSPInstallStatusParams{SpecID: "fake"})
	if len(status.Installs) != 1 || status.Installs[0].State != protocol.LSPInstallInstalling {
		t.Fatalf("install status = %+v", status.Installs)
	}

	unblock()
	done := h.log.waitInstall(t, func(e protocol.LSPInstallEvent) bool {
		return e.SpecID == "fake" && e.State == protocol.LSPInstallInstalled
	})
	if done.Progress != 100 || done.Error != "" {
		t.Fatalf("installed event = %+v", done)
	}
	status = mustCall[protocol.LSPInstallStatusResult](t, h.svc, h.svc.InstallStatus, protocol.LSPInstallStatusParams{})
	if len(status.Installs) != 1 || status.Installs[0].State != protocol.LSPInstallInstalled {
		t.Fatalf("final install status = %+v", status.Installs)
	}

	// Unknown servers and servers without an install plan are rejected.
	_, err = call[protocol.LSPInstallParamsResult](t, h.svc, h.svc.Install, protocol.LSPInstallParams{SpecID: "missing"})
	wantErrorCode(t, err, protocol.CodeNotFound)
	_, err = call[protocol.LSPInstallParamsResult](t, h.svc, h.svc.Install, protocol.LSPInstallParams{SpecID: "fake2"})
	pe = wantErrorCode(t, err, protocol.CodeInvalidParams)
	if reason := errorReason(t, pe); reason != "no_installer" {
		t.Fatalf("no_installer reason = %q", reason)
	}
	_, err = call[protocol.LSPInstallParamsResult](t, h.svc, h.svc.Install, protocol.LSPInstallParams{Host: "dev-server", SpecID: "fake"})
	wantErrorCode(t, err, protocol.CodeHostUnavailable)
}

func TestInstallFailure(t *testing.T) {
	h := newHarness(t, func(h *harness) {
		h.opts.InstallRunner = func(ctx context.Context, argv []string) error {
			return errors.New("download failed")
		}
	})
	result := mustCall[protocol.LSPInstallParamsResult](t, h.svc, h.svc.Install, protocol.LSPInstallParams{SpecID: "fake"})
	if result.Install.State != protocol.LSPInstallInstalling {
		t.Fatalf("initial install state = %+v", result.Install)
	}
	failed := h.log.waitInstall(t, func(e protocol.LSPInstallEvent) bool {
		return e.SpecID == "fake" && e.State == protocol.LSPInstallFailed
	})
	if !strings.Contains(failed.Error, "download failed") {
		t.Fatalf("failed event = %+v", failed)
	}
	status := mustCall[protocol.LSPInstallStatusResult](t, h.svc, h.svc.InstallStatus, protocol.LSPInstallStatusParams{SpecID: "fake"})
	if len(status.Installs) != 1 || status.Installs[0].State != protocol.LSPInstallFailed || !strings.Contains(status.Installs[0].Error, "download failed") {
		t.Fatalf("install status after failure = %+v", status.Installs)
	}
}

// --- lookup helpers --------------------------------------------------------

func findServerInfo(t *testing.T, servers []protocol.LSPServerInfo, id string) protocol.LSPServerInfo {
	t.Helper()
	for _, server := range servers {
		if server.ID == id {
			return server
		}
	}
	t.Fatalf("server %q not found in %+v", id, servers)
	return protocol.LSPServerInfo{}
}

func findLanguageInfo(t *testing.T, languages []protocol.LSPLanguageInfo, key string) protocol.LSPLanguageInfo {
	t.Helper()
	for _, language := range languages {
		if language.Key == key {
			return language
		}
	}
	t.Fatalf("language %q not found in %+v", key, languages)
	return protocol.LSPLanguageInfo{}
}

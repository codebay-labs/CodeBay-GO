// Package aiapi exposes the AI features over the control plane. It holds no
// state except injectable seams: settings and the key stay where the client put
// them, and the reply is returned as data the client decides how to use.
package aiapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers ai.* methods. The API key, upstream HTTP calls and the
// per-server FIM availability state all live here so every client platform
// shares one implementation.
type Service struct {
	reader           *gitread.Reader
	keyStore         ai.KeyStore
	client           *ai.Client
	completionClient *completion.Client
	// fimMu guards fimUnavailable, which is keyed by the FIM endpoint URL so
	// switching the server in settings never reuses a stale 404/405 verdict.
	fimMu          sync.Mutex
	fimUnavailable map[string]bool
}

// New returns a service. A missing git only disables commit messages; the
// plugin author feature needs no repository.
func New() *Service {
	svc := &Service{
		keyStore:         ai.NewKeyStore(),
		client:           ai.NewClient(),
		completionClient: completion.NewClient(),
		fimUnavailable:   map[string]bool{},
	}
	if reader, err := gitread.New(); err == nil {
		svc.reader = reader
	}
	return svc
}

// KeyStoreFor binds a different key location, for tests.
func (s *Service) KeyStoreFor(store ai.KeyStore) { s.keyStore = store }

// ClientFor binds a different client, for tests.
func (s *Service) ClientFor(client *ai.Client) { s.client = client }

// CompletionClientFor binds a different completion client, for tests.
func (s *Service) CompletionClientFor(client *completion.Client) { s.completionClient = client }

// completeParams is the request body of ai.complete.
type completeParams struct {
	// Mode is "commit_message", "rewrite" or "plugin".
	Mode string `json:"mode"`
	// Directory is the repository whose staged changes are described.
	Directory string `json:"directory,omitempty"`
	// Settings carries the user's endpoint and model; the client owns settings
	// until settings.patch lands.
	Settings ai.Settings `json:"settings"`
	// Language is the reply language for the plugin author flow.
	Language string `json:"language,omitempty"`
	// Request is the plugin request text.
	Request string `json:"request,omitempty"`
	// Evidence is what the machine reported about the command: its path, its
	// --help, and the session stores that exist. The model runs nothing itself.
	Evidence *ai.PluginEvidence `json:"evidence,omitempty"`
	// Draft is the prompt to rewrite, for mode "rewrite".
	Draft string `json:"draft,omitempty"`
	// Attachments are paths the draft refers to: they travel as names, because
	// "look at this" is not something a rewrite can find in the words alone.
	Attachments []string `json:"attachments,omitempty"`
}

// completeResult is what a client renders. Truncated and Files exist so a client
// can say "described 12 of 50 files" instead of pretending the list was whole.
type completeResult struct {
	Text      string `json:"text"`
	Files     int    `json:"files,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Complete answers ai.complete.
func (s *Service) Complete(ctx context.Context, raw json.RawMessage) (any, error) {
	var p completeParams
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if !p.Settings.IsConfigured() {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "ai settings are not configured")
	}
	key := s.keyStore.Load()
	if strings.TrimSpace(key) == "" {
		return nil, protocol.Errorf(protocol.CodeUnauthorized, "no AI key on this machine")
	}

	switch p.Mode {
	case "commit_message":
		return s.commitMessage(ctx, p, key)
	case "rewrite":
		if strings.TrimSpace(p.Draft) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "draft is required")
		}
		draft, truncated := ai.TrimDraft(p.Draft)
		context := ai.Context{}
		if p.Directory != "" {
			context = ai.ReadContext(ctx, p.Directory)
		}
		user := ai.RewriteMessage(draft, p.Attachments, context)
		reply, err := s.client.Complete(ctx, p.Settings, ai.PromptRewriteInstructions, user, key)
		if err != nil {
			return nil, clientError(err)
		}
		return completeResult{Text: reply, Truncated: truncated}, nil
	case "plugin":
		if strings.TrimSpace(p.Request) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "request is required")
		}
		var evidence ai.PluginEvidence
		if p.Evidence != nil {
			evidence = *p.Evidence
		}
		user := ai.PluginAuthorMessageWithEvidence(p.Request, p.Language, ai.Context{}, evidence)
		reply, err := s.client.Complete(ctx, p.Settings, ai.PluginAuthorInstructions, user, key)
		if err != nil {
			return nil, clientError(err)
		}
		return completeResult{Text: reply}, nil
	case "":
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "mode is required")
	default:
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "unknown mode %q", p.Mode)
	}
}

func (s *Service) commitMessage(ctx context.Context, p completeParams, key string) (any, error) {
	if s.reader == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "git is unavailable on this machine")
	}
	if p.Directory == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	status, err := s.reader.ReadStatus(ctx, p.Directory)
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "read status: %v", err)
	}
	staged := make([]gitread.FileChange, 0, len(status.Changes))
	for _, change := range status.Changes {
		if change.Area == gitread.Staged {
			staged = append(staged, change)
		}
	}
	if len(staged) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "nothing is staged")
	}
	// One git process for the whole index; splitting it by file is cheaper than a
	// patch read per row and keeps the per-file order stable.
	patches := map[string]string{}
	if whole, err := s.reader.StagedPatch(ctx, p.Directory); err == nil {
		patches = splitPatchByFile(whole)
	}
	changes := make([]ai.StagedChange, 0, len(staged))
	for _, change := range staged {
		changes = append(changes, ai.StagedChange{
			Path: change.Path, Kind: string(change.Kind), Patch: patches[change.Path],
		})
	}
	prepared, truncated := ai.PrepareChanges(changes)
	projectContext := ai.ReadContext(ctx, p.Directory)
	user := ai.CommitMessageMessage(prepared, projectContext)
	reply, err := s.client.Complete(ctx, p.Settings, ai.CommitMessageInstructions, user, key)
	if err != nil {
		return nil, clientError(err)
	}
	return completeResult{Text: reply, Files: len(staged), Truncated: truncated}, nil
}

// splitPatchByFile cuts one multi-file patch into its per-file sections, keyed
// by the path the diff writes. A section with no readable destination (a pure
// deletion) is keyed by its source.
func splitPatchByFile(whole string) map[string]string {
	sections := map[string]string{}
	var (
		current strings.Builder
		path    string
	)
	flush := func() {
		if path != "" && current.Len() > 0 {
			sections[path] = current.String()
		}
		current.Reset()
		path = ""
	}
	for _, line := range strings.Split(whole, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			path = diffTarget(line)
		}
		current.WriteString(line)
		current.WriteByte('\n')
	}
	flush()
	return sections
}

// diffTarget reads the destination path from a "diff --git a/x b/x" header,
// which quotes a path with spaces; the b/ side is what a rename writes.
func diffTarget(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	// Find the b/ side from the right: a path may itself contain " b/".
	if index := strings.LastIndex(rest, " b/"); index >= 0 {
		return unquotePath(rest[index+3:])
	}
	if index := strings.LastIndex(rest, " a/"); index >= 0 {
		return unquotePath(rest[index+3:])
	}
	return ""
}

func unquotePath(path string) string {
	path = strings.TrimSpace(path)
	if len(path) >= 2 && path[0] == '"' && path[len(path)-1] == '"' {
		return strings.Trim(path, "\"")
	}
	return path
}

// clientError maps the AI client's own classification onto the control plane's
// fixed codes; a client switches on these, so a bare 500 would lose the reason.
func clientError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return protocol.Errorf(protocol.CodeTimeout, "%v", err)
	}
	var aiErr *ai.Error
	if !errors.As(err, &aiErr) {
		return protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
	switch aiErr.Kind {
	case ai.ErrorNotConfigured, ai.ErrorMissingKey, ai.ErrorInvalidURL:
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", aiErr)
	case ai.ErrorTimeout:
		return protocol.Errorf(protocol.CodeTimeout, "%v", aiErr)
	default:
		return protocol.Errorf(protocol.CodeInternal, "%v", aiErr)
	}
}

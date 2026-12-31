package app

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// lspRequestTimeout is how long an editor query waits for the daemon's
// language server. Remote hosts ride an SSH tunnel, so they get longer.
func lspHostTimeout(host string) time.Duration {
	if host != "" {
		return 8 * time.Second
	}
	return 4 * time.Second
}

// lspErrorData pulls the machine-readable code and structured data out of a
// daemon error. Host routing and IPC round trips deliver *protocol.Error, and
// its Data arrives as decoded JSON objects.
func lspErrorData(err error) (code string, data map[string]any) {
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		return "", nil
	}
	code = pe.Code
	if m, ok := pe.Data.(map[string]any); ok {
		return code, m
	}
	return code, nil
}

// lspServerMissing is the daemon's server_missing error: the file has a
// language server spec, but its executable is not installed on that host.
type lspServerMissing struct {
	SpecID           string
	SpecName         string
	InstallHint      string
	InstallAvailable bool
}

// lspMissingFromError extracts the server_missing payload from an error.
func lspMissingFromError(err error) (lspServerMissing, bool) {
	code, data := lspErrorData(err)
	if code != protocol.CodeNotFound || data == nil || data["reason"] != "server_missing" {
		return lspServerMissing{}, false
	}
	missing := lspServerMissing{
		SpecID:           stringValue(data["spec_id"]),
		SpecName:         stringValue(data["spec_name"]),
		InstallHint:      stringValue(data["install_hint"]),
		InstallAvailable: boolValue(data["install_available"]),
	}
	return missing, missing.SpecID != "" || missing.InstallHint != ""
}

// lspIsNotFoundReason reports whether err is a coded not_found with reason.
func lspIsNotFoundReason(err error, reason string) bool {
	code, data := lspErrorData(err)
	if code != protocol.CodeNotFound {
		return false
	}
	return data != nil && data["reason"] == reason
}

// lspRPC calls one daemon lsp.* method with the host routing field. For a
// remote host it makes sure the app's backend link exists first, because the
// local daemon routes the call over that tunnel. Every parameter map carries
// host explicitly so the app's HostRoute middleware sees it even in tests.
func (a *App) lspRPC(ctx context.Context, host, method string, params map[string]any, out any) error {
	if params == nil {
		params = map[string]any{}
	}
	params["host"] = host
	if host != "" {
		if _, err := a.ensureRemoteBackend(host); err != nil {
			return err
		}
	}
	return a.daemonCall(ctx, method, params, out)
}

// lspDocumentURI turns an absolute path into the file URI the daemon uses for
// a document. It matches internal/lsp's encoding so shadow docs and events
// line up.
func lspDocumentURI(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	slash := filepath.ToSlash(absolute)
	if !strings.HasPrefix(slash, "/") {
		// Windows paths are /C:/... in a file URI.
		slash = "/" + slash
	}
	return "file://" + (&url.URL{Path: slash}).EscapedPath()
}

// lspPathForURI is the inverse of lspDocumentURI. It answers "" for a URI
// that is not a local file.
func lspPathForURI(uri string) string {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" {
		return ""
	}
	path := parsed.Path
	if path == "" {
		path = parsed.Opaque
	}
	// A Windows drive arrives as /C:/..., which filepath does not know.
	if len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	return filepath.FromSlash(path)
}

// lspUTF16Column converts a byte column in line to the UTF-16 code-unit
// column LSP counts. A byte column past the line's end is the line's end.
func lspUTF16Column(line string, byteColumn int) int {
	if byteColumn < 0 {
		return 0
	}
	if byteColumn > len(line) {
		byteColumn = len(line)
	}
	units := 0
	for index, r := range line {
		if index >= byteColumn {
			break
		}
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return units
}

// lspByteColumn is the inverse of lspUTF16Column. A character inside a
// surrogate pair lands after the rune, as a server has no place inside one.
func lspByteColumn(line string, character int) int {
	if character <= 0 {
		return 0
	}
	units := 0
	for index, r := range line {
		width := 1
		if r > 0xFFFF {
			width = 2
		}
		if units+width > character {
			return index
		}
		units += width
		if units == character {
			return index + len(string(r))
		}
	}
	return len(line)
}

// lspPositionAt is the LSP position of a byte offset in text.
func lspPositionAt(text string, offset int) protocol.LSPPosition {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	line := strings.Count(text[:offset], "\n")
	lineStart := strings.LastIndexByte(text[:offset], '\n') + 1
	return protocol.LSPPosition{Line: line, Character: lspUTF16Column(text[lineStart:offset], offset-lineStart)}
}

// lspOffsetAt is the byte offset of an LSP position in text.
func lspOffsetAt(text string, pos protocol.LSPPosition) int {
	if pos.Line <= 0 {
		return lspByteColumn(text, pos.Character)
	}
	line := 0
	start := 0
	for index := 0; index < len(text); index++ {
		if text[index] != '\n' {
			continue
		}
		line++
		start = index + 1
		if line == pos.Line {
			end := strings.IndexByte(text[start:], '\n')
			if end < 0 {
				end = len(text)
			} else {
				end += start
			}
			return start + lspByteColumn(text[start:end], pos.Character)
		}
	}
	if line == pos.Line {
		return start + lspByteColumn(text[start:], pos.Character)
	}
	return len(text)
}

// lspRangeOffsets converts an LSP range to byte offsets clamped to text.
func lspRangeOffsets(text string, rng protocol.LSPRange) (int, int) {
	start := lspOffsetAt(text, rng.Start)
	end := lspOffsetAt(text, rng.End)
	if start < 0 {
		start = 0
	}
	if end > len(text) {
		end = len(text)
	}
	if start > end {
		start, end = end, start
	}
	return start, end
}

// stringValue reads a string out of decoded JSON error data.
func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// boolValue reads a bool out of decoded JSON error data.
func boolValue(v any) bool {
	b, _ := v.(bool)
	return b
}

// intValue reads an integer out of decoded JSON error data.
func intValue(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

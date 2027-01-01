// Package htmlbundle captures immutable, bounded static HTML demos. Published
// bytes remain independently verifiable without the originating project.
package htmlbundle

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	Kind         = "html_bundle"
	MIME         = "application/vnd.codebay.html-bundle+zip"
	MaxArchive   = 16 << 20
	MaxAsset     = 8 << 20
	MaxFiles     = 256
	manifestPath = "manifest.json"
)

type File struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
	MIME   string `json:"mime"`
}
type Manifest struct {
	Version  int      `json:"version"`
	Entry    string   `json:"entry"`
	Files    []File   `json:"files"`
	Warnings []string `json:"warnings,omitempty"`
}
type Bundle struct {
	Manifest Manifest
	Assets   map[string][]byte
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// AssetMIME is deliberately an extension allowlist, not MIME sniffing.
func AssetMIME(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".json":
		return "application/json"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".ico":
		return "image/x-icon"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mp3":
		return "audio/mpeg"
	case ".ogg":
		return "audio/ogg"
	}
	return ""
}

func sensitiveSegment(part string) bool {
	low := strings.ToLower(part)
	if strings.HasPrefix(part, ".") || low == "node_modules" || low == "vendor" || low == "codebay-inbox" || low == "__macosx" {
		return true
	}
	base := strings.TrimSuffix(low, path.Ext(low))
	switch base {
	case "credentials", "credential", "secrets", "secret", "tokens", "token", "api-key", "api_key", "apikey", "password", "passwords", "passwd", "private-key", "private_key", "privatekey", "id_rsa", "id_ed25519", "auth-token", "auth_token", "config.local", "settings.local":
		return true
	}
	return strings.HasPrefix(base, "secret-") || strings.HasPrefix(base, "secrets-") || strings.HasPrefix(base, "credentials-") || strings.HasPrefix(low, ".env")
}

func validPath(name string) bool {
	if name == "." || len(name) > 512 || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00\r\n?#%") || !utf8.ValidString(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if sensitiveSegment(part) {
			return false
		}
	}
	return true
}
func validAsset(name string) bool {
	return validPath(name) && !strings.EqualFold(name, manifestPath) && AssetMIME(name) != ""
}
func htmlName(name string) bool { return AssetMIME(name) == "text/html; charset=utf-8" }
func textual(mime string) bool {
	return strings.HasPrefix(mime, "text/") || mime == "image/svg+xml" || mime == "application/json"
}

// This is deliberately conservative and high-confidence, not a claim that
// arbitrary secrets embedded under ordinary names can always be detected.
// A publishable demo must not contain live credentials or private data.
var secretMarker = regexp.MustCompile(`(?i)-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:ghp_|gho_|ghu_|ghs_|ghr_)[A-Za-z0-9]{30,}\b|\bgithub_pat_[A-Za-z0-9_]{25,}\b|\bsk-(?:proj-)?[A-Za-z0-9_-]{32,}\b|\bAIza[A-Za-z0-9_-]{30,}\b|\bAKIA[0-9A-Z]{16}\b`)

func hasSecret(mime string, b []byte) bool { return textual(mime) && secretMarker.Match(b) }

// Open verifies every immutable byte and the complete manifest. ZIP storage
// only means a published archive cannot become a decompression bomb.
func Open(raw []byte) (*Bundle, error) {
	if len(raw) == 0 || len(raw) > MaxArchive {
		return nil, errors.New("HTML bundle exceeds 16 MiB")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, errors.New("invalid HTML bundle archive")
	}
	if len(zr.File) < 2 || len(zr.File) > MaxFiles+1 {
		return nil, errors.New("invalid HTML bundle file count")
	}
	entries := map[string][]byte{}
	seen := map[string]bool{}
	total := 0
	for _, f := range zr.File {
		name := f.Name
		if name != manifestPath && !validAsset(name) {
			return nil, errors.New("invalid HTML bundle asset path")
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, errors.New("duplicate HTML bundle asset")
		}
		seen[key] = true
		if !f.Mode().IsRegular() || f.Method != zip.Store || f.Flags&1 != 0 || f.UncompressedSize64 != f.CompressedSize64 || f.UncompressedSize64 > MaxAsset {
			return nil, errors.New("invalid HTML bundle entry")
		}
		if name == manifestPath && f.UncompressedSize64 > 256<<10 {
			return nil, errors.New("HTML bundle manifest too large")
		}
		total += int(f.UncompressedSize64)
		if total > MaxArchive {
			return nil, errors.New("HTML bundle exceeds total size")
		}
		r, err := f.Open()
		if err != nil {
			return nil, errors.New("invalid HTML bundle entry")
		}
		b, err := io.ReadAll(io.LimitReader(r, MaxAsset+1))
		closeErr := r.Close()
		if err != nil || closeErr != nil || len(b) != int(f.UncompressedSize64) {
			return nil, errors.New("invalid HTML bundle entry bytes")
		}
		entries[name] = b
	}
	var m Manifest
	manifest, ok := entries[manifestPath]
	if !ok {
		return nil, errors.New("HTML bundle manifest missing")
	}
	decoder := json.NewDecoder(bytes.NewReader(manifest))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&m) != nil || m.Version != 1 || len(m.Files) != len(entries)-1 || len(m.Files) > MaxFiles || !validAsset(m.Entry) || !htmlName(m.Entry) || len(m.Warnings) > MaxFiles {
		return nil, errors.New("invalid HTML bundle manifest")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, errors.New("invalid HTML bundle manifest")
	}
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(canonical, manifest) {
		return nil, errors.New("non-canonical HTML bundle manifest")
	}
	delete(entries, manifestPath)
	seen = map[string]bool{}
	for _, f := range m.Files {
		b, ok := entries[f.Path]
		if !ok || seen[f.Path] || !validAsset(f.Path) || f.MIME != AssetMIME(f.Path) || f.Size != len(b) || f.SHA256 != digest(b) || textual(f.MIME) && !utf8.Valid(b) || hasSecret(f.MIME, b) {
			return nil, errors.New("HTML bundle manifest verification failed")
		}
		seen[f.Path] = true
	}
	if !seen[m.Entry] {
		return nil, errors.New("HTML bundle entrypoint missing")
	}
	for _, warning := range m.Warnings {
		if len(warning) > 512 || strings.ContainsAny(warning, "\x00\r\n") {
			return nil, errors.New("invalid HTML bundle warning")
		}
	}
	return &Bundle{Manifest: m, Assets: entries}, nil
}
func Validate(raw []byte) error { _, err := Open(raw); return err }

func single(data []byte) (*Bundle, error) {
	if len(data) == 0 || len(data) > MaxArchive || !utf8.Valid(data) {
		return nil, errors.New("invalid UTF-8 HTML artifact")
	}
	name := "index.html"
	b := append([]byte(nil), data...)
	return &Bundle{Manifest: Manifest{Version: 1, Entry: name, Files: []File{{Path: name, Size: len(b), SHA256: digest(b), MIME: AssetMIME(name)}}}, Assets: map[string][]byte{name: b}}, nil
}

// Capture uses os.Root and checks every component for symlinks. A directory
// explicitly selects all allowed static assets. An HTML file only selects
// its own literal dependencies, not unrelated source files in its parent.
func Capture(cwd, selected string) ([]byte, []string, error) {
	if !validPath(selected) {
		return nil, nil, errors.New("expected a safe relative HTML file or demo directory")
	}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	info, err := safeInfo(root, selected)
	if err != nil {
		return nil, nil, err
	}
	base, entry := selected, "index.html"
	directory := info.IsDir()
	if !directory {
		if !info.Mode().IsRegular() || !htmlName(selected) {
			return nil, nil, errors.New("expected an HTML file or demo directory")
		}
		base, entry = path.Dir(selected), path.Base(selected)
	}
	files := map[string][]byte{}
	visited := map[string]bool{}
	seenFold := map[string]bool{}
	warn := map[string]bool{}
	total := 0
	var capture func(string) error
	capture = func(name string) error {
		if visited[name] {
			return nil
		}
		visited[name] = true
		if !validAsset(name) {
			return fmt.Errorf("unsafe or unsupported demo asset: %s", name)
		}
		key := strings.ToLower(name)
		if seenFold[key] {
			return errors.New("case-insensitive duplicate demo asset")
		}
		seenFold[key] = true
		if len(files) >= MaxFiles {
			return errors.New("HTML demo exceeds 256 assets")
		}
		full := path.Join(base, name)
		info, err := safeInfo(root, full)
		if err != nil {
			return fmt.Errorf("cannot read required demo asset %s: %w", name, err)
		}
		if !info.Mode().IsRegular() || info.Size() > MaxAsset || info.Size() < 0 {
			return errors.New("demo assets must be regular files up to 8 MiB")
		}
		if total+int(info.Size()) > MaxArchive {
			return errors.New("HTML demo exceeds 16 MiB")
		}
		f, err := root.Open(full)
		if err != nil {
			return err
		}
		current, statErr := f.Stat()
		if statErr != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) {
			f.Close()
			return errors.New("demo asset changed while opening")
		}
		data, err := io.ReadAll(io.LimitReader(f, MaxAsset+1))
		after, afterErr := f.Stat()
		f.Close()
		if err != nil || afterErr != nil || !os.SameFile(info, after) || !after.ModTime().Equal(info.ModTime()) || after.Size() != info.Size() || len(data) > MaxAsset || len(data) != int(info.Size()) {
			return errors.New("demo asset changed or exceeded size")
		}
		if hasSecret(AssetMIME(name), data) {
			return errors.New("demo contains possible live credentials; remove them before publishing")
		}
		if textual(AssetMIME(name)) && !utf8.Valid(data) {
			return errors.New("demo text assets must use UTF-8")
		}
		total += len(data)
		if total > MaxArchive {
			return errors.New("HTML demo exceeds 16 MiB")
		}
		files[name] = data
		refs, warning := references(name, data)
		if warning {
			warn["Some dynamic or external resources are blocked; use local static assets."] = true
		}
		for _, ref := range refs {
			dep, blocked, err := resolveReference(name, ref)
			if err != nil {
				return err
			}
			if blocked {
				warn["Some dynamic or external resources are blocked; use local static assets."] = true
			}
			if dep != "" {
				if err := capture(dep); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if directory {
		walked := 0
		if err := fs.WalkDir(root.FS(), base, func(full string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			walked++
			if walked > 2048 {
				return errors.New("HTML demo contains too many directory entries")
			}
			if full == base {
				return nil
			}
			name := strings.TrimPrefix(full, base+"/")
			if len(name) > 512 || strings.Count(name, "/") > 32 {
				return errors.New("HTML demo directory path too deep")
			}
			part := path.Base(name)
			if sensitiveSegment(part) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return errors.New("HTML demo directory contains symbolic link")
			}
			if d.IsDir() {
				return nil
			}
			if !validAsset(name) {
				return nil
			}
			return capture(name)
		}); err != nil {
			return nil, nil, err
		}
	}
	if err := capture(entry); err != nil {
		return nil, nil, err
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	m := Manifest{Version: 1, Entry: entry}
	for warning := range warn {
		m.Warnings = append(m.Warnings, warning)
	}
	sort.Strings(m.Warnings)
	for _, name := range names {
		b := files[name]
		m.Files = append(m.Files, File{Path: name, Size: len(b), SHA256: digest(b), MIME: AssetMIME(name)})
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte) error {
		header := &zip.FileHeader{Name: name, Method: zip.Store}
		header.SetMode(0644)
		w, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	manifest, _ := json.Marshal(m)
	if err := add(manifestPath, manifest); err != nil {
		return nil, nil, err
	}
	for _, name := range names {
		if err := add(name, files[name]); err != nil {
			return nil, nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, nil, err
	}
	if buf.Len() > MaxArchive {
		return nil, nil, errors.New("HTML bundle exceeds 16 MiB including manifest")
	}
	data := buf.Bytes()
	return data, m.Warnings, Validate(data)
}

// safeInfo rejects every symbolic-link component before any file is opened.
func safeInfo(root *os.Root, name string) (fs.FileInfo, error) {
	if !validPath(name) {
		return nil, errors.New("invalid local demo path")
	}
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		info, err := root.Lstat(strings.Join(parts[:i], "/"))
		if err != nil || !info.IsDir() {
			return nil, errors.New("invalid directory or symbolic link")
		}
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("symbolic links are not allowed in HTML demos")
	}
	return info, nil
}

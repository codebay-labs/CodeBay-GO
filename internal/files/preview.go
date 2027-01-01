package files

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// PreviewLineRadius is the number of context lines kept around an anchor.
	PreviewLineRadius = 150
	// PreviewWindowLines is the default number of lines returned per page.
	PreviewWindowLines = PreviewLineRadius*2 + 1
	// PreviewTextBudget caps the bytes of text returned in one response.
	PreviewTextBudget = 200 << 10
	// PreviewTextJSONBudget caps the JSON-encoded size of returned text so
	// control characters and invalid UTF-8 cannot expand past the 1 MiB cap.
	PreviewTextJSONBudget = 512 << 10
	// PreviewImageBudget caps the base64 payload of an image response.
	PreviewImageBudget = 420 << 10
	// PreviewImageMaxSide caps the longest image edge before encoding.
	PreviewImageMaxSide = 1600
	// PreviewImageQuality is the JPEG quality used for large images.
	PreviewImageQuality = 72
	// previewSniffBytes is the prefix inspected for binary and image magic.
	previewSniffBytes = 8 << 10
	// previewRawImageBudget keeps small originals without re-encoding.
	previewRawImageBudget = 160 << 10
	// previewMaxPathBytes bounds incoming path strings.
	previewMaxPathBytes = 4096
	// previewMaxLine bounds line and offset values.
	previewMaxLine = 10_000_000
	// previewScanBudget bounds bytes scanned past the requested window.
	previewScanBudget = 4 << 20
	// previewMaxImagePixels rejects decompression bombs before decoding.
	previewMaxImagePixels = 40_000_000
	// previewMaxImageSide bounds each image edge before decoding.
	previewMaxImageSide = 16_384
)

// ErrInvalid reports a malformed preview request.
var ErrInvalid = errors.New("files: invalid request")

// PreviewRequest describes a bounded file preview lookup.
type PreviewRequest struct {
	Roots   []string `json:"roots"`
	Path    string   `json:"path"`
	Line    int      `json:"line,omitempty"`
	EndLine int      `json:"end_line,omitempty"`
	Offset  int      `json:"offset,omitempty"`
}

// Preview is a bounded text, image or binary file preview response.
type Preview struct {
	Path          string `json:"path"`
	Name          string `json:"name"`
	Remote        string `json:"remote,omitempty"`
	Source        string `json:"source,omitempty"`
	Digest        string `json:"digest,omitempty"`
	Kind          string `json:"kind"`
	MimeType      string `json:"mime_type,omitempty"`
	Bytes         int64  `json:"bytes"`
	ModTime       int64  `json:"mod_time"`
	Text          string `json:"text,omitempty"`
	StartLine     int    `json:"start_line,omitempty"`
	EndLine       int    `json:"end_line,omitempty"`
	TotalLines    int    `json:"total_lines,omitempty"`
	TargetLine    int    `json:"target_line,omitempty"`
	TargetEndLine int    `json:"target_end_line,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
	HasMore       bool   `json:"has_more,omitempty"`
	NextOffset    int    `json:"next_offset,omitempty"`
	Data          string `json:"data,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
}

type imagePreview struct {
	MimeType string
	Data     string
	Width    int
	Height   int
}

// Preview reads a bounded preview of a file that must stay inside one root.
func (s *Service) Preview(ctx context.Context, req PreviewRequest) (Preview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Preview{}, err
	}
	if len(req.Roots) == 0 {
		return Preview{}, fmt.Errorf("%w: no roots", ErrInvalid)
	}
	if req.Line < 0 || req.EndLine < 0 || req.Offset < 0 || req.Line > previewMaxLine || req.EndLine > previewMaxLine || req.Offset > previewMaxLine {
		return Preview{}, fmt.Errorf("%w: invalid line range", ErrInvalid)
	}
	full, relative, err := resolvePreviewPath(req.Roots, req.Path)
	if err != nil {
		return Preview{}, err
	}
	file, err := os.Open(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Preview{}, fmt.Errorf("%w: %s", ErrNotFound, req.Path)
		}
		return Preview{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Preview{}, err
	}
	if info.IsDir() {
		return Preview{}, fmt.Errorf("%w: %s", ErrNotAFile, req.Path)
	}
	if !info.Mode().IsRegular() {
		return Preview{}, fmt.Errorf("%w: %s", ErrNotAFile, req.Path)
	}

	return renderPreview(ctx, req, file, info, relative)
}

// renderPreview is shared by local and SFTP readers. Both callers must resolve
// and validate the file before handing over its already-open handle.
func renderPreview(ctx context.Context, req PreviewRequest, file io.ReadSeeker, info os.FileInfo, relative string) (Preview, error) {
	out := Preview{
		Path:    relative,
		Name:    filepath.Base(relative),
		Bytes:   info.Size(),
		ModTime: info.ModTime().UnixMilli(),
	}
	headLen := int(info.Size())
	if headLen > previewSniffBytes {
		headLen = previewSniffBytes
	}
	if headLen < 0 {
		headLen = 0
	}
	head := make([]byte, headLen)
	if headLen > 0 {
		if _, err := io.ReadFull(file, head); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return Preview{}, err
		}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Preview{}, err
	}
	binary := bytes.IndexByte(head, 0) >= 0
	if mime := previewImageMime(head); mime != "" {
		if img, ok := previewImage(file, info.Size(), mime); ok {
			out.Kind = "image"
			out.MimeType = img.MimeType
			out.Data = img.Data
			out.Width = img.Width
			out.Height = img.Height
			return out, nil
		}
		out.Kind = "binary"
		out.MimeType = mime
		return out, nil
	}
	if binary {
		out.Kind = "binary"
		out.MimeType = sniffPreviewMime(head)
		return out, nil
	}

	out.Kind = "text"
	out.MimeType = "text/plain; charset=utf-8"
	target, targetEnd := previewTargetRange(req.Line, req.EndLine)
	start, end := previewWindow(req.Offset, target, targetEnd)
	text, total, endLine, budgetHit, partialTotal, err := readPreviewWindow(ctx, file, start, end)
	if err != nil {
		return Preview{}, err
	}
	if total == 0 {
		total = 1
	}
	out.TotalLines = total
	out.TargetLine = target
	out.TargetEndLine = targetEnd
	if endLine == 0 {
		// The requested offset is past the end of the file.
		out.StartLine = total
		out.EndLine = total
		return out, nil
	}
	out.StartLine = start
	out.EndLine = endLine
	out.Text = text
	out.HasMore = endLine < total || partialTotal
	out.Truncated = out.HasMore || budgetHit
	if out.HasMore {
		out.NextOffset = endLine + 1
	}
	return out, nil
}

func previewTargetRange(line, endLine int) (int, int) {
	if line < 1 {
		line = 1
	}
	if endLine < line {
		endLine = line
	}
	return line, endLine
}

func previewWindow(offset, target, targetEnd int) (int, int) {
	if offset > 0 {
		return offset, offset + PreviewWindowLines - 1
	}
	start := target - PreviewLineRadius
	if start < 1 {
		start = 1
	}
	end := targetEnd + PreviewLineRadius
	if end < start {
		end = start
	}
	return start, end
}

func sniffPreviewMime(head []byte) string {
	mime := strings.TrimSpace(strings.Split(http.DetectContentType(head), ";")[0])
	if mime == "" {
		return "application/octet-stream"
	}
	return mime
}

func previewImageMime(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF:
		return "image/jpeg"
	case bytes.HasPrefix(head, []byte("GIF87a")) || bytes.HasPrefix(head, []byte("GIF89a")):
		return "image/gif"
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return "image/webp"
	default:
		return ""
	}
}

func previewImage(file io.Reader, size int64, mime string) (imagePreview, bool) {
	if size <= 0 || size > MaxAttachmentBytes {
		return imagePreview{}, false
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxAttachmentBytes+1))
	if err != nil || len(data) == 0 || len(data) > MaxAttachmentBytes {
		return imagePreview{}, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return imagePreview{}, false
	}
	if cfg.Width > previewMaxImageSide || cfg.Height > previewMaxImageSide ||
		int64(cfg.Width)*int64(cfg.Height) > previewMaxImagePixels {
		return imagePreview{}, false
	}
	if len(data) <= previewRawImageBudget && cfg.Width <= PreviewImageMaxSide && cfg.Height <= PreviewImageMaxSide {
		return imagePreview{
			MimeType: mime,
			Data:     base64.StdEncoding.EncodeToString(data),
			Width:    cfg.Width,
			Height:   cfg.Height,
		}, true
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return imagePreview{}, false
	}
	attempts := []struct {
		side    int
		quality int
	}{
		{PreviewImageMaxSide, PreviewImageQuality},
		{1280, 68},
		{1024, 62},
		{800, 55},
		{640, 50},
	}
	for _, attempt := range attempts {
		encoded, width, height, ok := encodePreviewJPEG(src, attempt.side, attempt.quality)
		if !ok {
			continue
		}
		b64 := base64.StdEncoding.EncodeToString(encoded)
		if len(b64) > PreviewImageBudget {
			continue
		}
		return imagePreview{
			MimeType: "image/jpeg",
			Data:     b64,
			Width:    width,
			Height:   height,
		}, true
	}
	return imagePreview{}, false
}

func encodePreviewJPEG(src image.Image, maxSide, quality int) ([]byte, int, int, bool) {
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return nil, 0, 0, false
	}
	if maxSide > 0 {
		if width > maxSide || height > maxSide {
			if width >= height {
				height = height * maxSide / width
				width = maxSide
			} else {
				width = width * maxSide / height
				height = maxSide
			}
		}
	}
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	stddraw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, stddraw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, xdraw.Over, nil)
	var buf bytes.Buffer
	if quality < 1 {
		quality = 1
	}
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, 0, false
	}
	return buf.Bytes(), width, height, true
}

type previewCountingReader struct {
	r io.Reader
	n int64
}

func (c *previewCountingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func readPreviewWindow(ctx context.Context, r io.Reader, start, end int) (text string, total, endLine int, budgetHit, partialTotal bool, err error) {
	counter := &previewCountingReader{r: r}
	reader := bufio.NewReaderSize(counter, 32<<10)
	startLine := start
	if startLine < 1 {
		startLine = 1
	}
	if end < startLine {
		end = startLine
	}
	rawBudget := PreviewTextBudget
	jsonBudget := PreviewTextJSONBudget
	var captured []string
	for {
		if total%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return "", 0, 0, false, false, err
			}
		}
		lineNo := total + 1
		sepRaw, sepJSON := 0, 0
		if len(captured) > 0 {
			sepRaw, sepJSON = 1, 2
		}
		keep := lineNo >= startLine && lineNo <= end && !budgetHit &&
			rawBudget > sepRaw && jsonBudget > sepJSON
		keepLimit := 0
		if keep {
			keepLimit = rawBudget - sepRaw
			if keepLimit > PreviewTextBudget {
				keepLimit = PreviewTextBudget
			}
		}
		discardLimit := 0
		if lineNo > end {
			if counter.n >= previewScanBudget {
				partialTotal = true
				break
			}
			discardLimit = previewScanBudget - int(counter.n)
		}
		line, truncated, newline, hasData, eof, readErr := readPreviewLine(reader, keepLimit, discardLimit)
		if readErr != nil {
			return "", 0, 0, false, false, readErr
		}
		if !hasData && !newline {
			break
		}
		total = lineNo
		if keep {
			if truncated {
				line = trimPartialRune(line)
				budgetHit = true
			}
			availableRaw := rawBudget - sepRaw
			if len(line) > availableRaw {
				line = trimPartialRune(line[:availableRaw])
				budgetHit = true
			}
			if cost := previewJSONCost(line); cost > jsonBudget-sepJSON {
				line = trimToJSONBudget(line, jsonBudget-sepJSON)
				budgetHit = true
			}
			captured = append(captured, line)
			endLine = lineNo
			rawBudget -= sepRaw + len(line)
			jsonBudget -= sepJSON + previewJSONCost(line)
			if rawBudget <= 0 || jsonBudget <= 0 {
				budgetHit = true
			}
		}
		if eof {
			if discardLimit > 0 && truncated {
				partialTotal = true
			}
			break
		}
		if lineNo >= end {
			if _, peekErr := reader.Peek(1); peekErr != nil {
				break
			}
			if counter.n >= previewScanBudget {
				partialTotal = true
				break
			}
		}
	}
	if len(captured) == 0 {
		return "", total, 0, false, partialTotal, nil
	}
	return strings.Join(captured, "\n"), total, endLine, budgetHit, partialTotal, nil
}

func readPreviewLine(r *bufio.Reader, keepLimit, discardLimit int) (content string, truncated, newline, hasData, eof bool, err error) {
	var b strings.Builder
	if keepLimit > 0 {
		b.Grow(min(keepLimit, 4096))
	}
	readBytes := 0
	for {
		frag, readErr := r.ReadSlice('\n')
		if len(frag) > 0 {
			hasData = true
			readBytes += len(frag)
		}
		if keepLimit > 0 && b.Len() < keepLimit {
			remaining := keepLimit - b.Len()
			if len(frag) <= remaining {
				b.Write(frag)
			} else {
				b.Write(frag[:remaining])
				truncated = true
			}
		} else if len(frag) > 0 {
			truncated = true
		}
		if readErr == nil {
			newline = true
			break
		}
		if errors.Is(readErr, bufio.ErrBufferFull) {
			if keepLimit == 0 && discardLimit > 0 && readBytes > discardLimit {
				truncated = true
				eof = true
				break
			}
			continue
		}
		if errors.Is(readErr, io.EOF) {
			eof = true
			break
		}
		return "", false, false, false, false, readErr
	}
	if keepLimit == 0 && discardLimit > 0 && readBytes > discardLimit && !eof {
		truncated = true
		eof = true
	}
	s := b.String()
	if newline && strings.HasSuffix(s, "\n") {
		s = strings.TrimSuffix(s, "\n")
	}
	if truncated {
		s = trimPartialRune(s)
	}
	return s, truncated, newline, hasData, eof, nil
}

func trimPartialRune(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	// Only drop bytes of an incomplete trailing UTF-8 sequence.
	for i := 1; i <= 3 && i <= len(s); i++ {
		if utf8.RuneStart(s[len(s)-i]) {
			return s[:len(s)-i]
		}
	}
	return s
}

// previewJSONCost returns the JSON-encoded byte size of s excluding quotes,
// counting control characters, HTML-escaped bytes and invalid UTF-8.
func previewJSONCost(s string) int {
	n := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		n += previewJSONRuneCost(r, size)
		i += size
	}
	return n
}

func previewJSONRuneCost(r rune, size int) int {
	if r == utf8.RuneError && size == 1 {
		return 6
	}
	switch r {
	case '"', '\\', '\b', '\f', '\n', '\r', '\t':
		return 2
	case '<', '>', '&', '\u2028', '\u2029':
		return 6
	}
	if r < 0x20 {
		return 6
	}
	return size
}

func trimToJSONBudget(s string, max int) string {
	if max <= 0 {
		return ""
	}
	used := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		cost := previewJSONRuneCost(r, size)
		if used+cost > max {
			return s[:i]
		}
		used += cost
		i += size
	}
	return s
}

func resolvePreviewPath(roots []string, rawPath string) (full, relative string, err error) {
	if rawPath == "" || len(rawPath) > previewMaxPathBytes || !utf8.ValidString(rawPath) {
		return "", "", fmt.Errorf("%w: invalid path", ErrInvalid)
	}
	if strings.IndexFunc(rawPath, unicode.IsControl) >= 0 {
		return "", "", fmt.Errorf("%w: invalid path", ErrInvalid)
	}
	normalized := strings.ReplaceAll(rawPath, "\\", "/")
	for _, part := range strings.Split(normalized, "/") {
		if part == ".." {
			return "", "", fmt.Errorf("%w: %s", ErrOutsideRoot, rawPath)
		}
	}
	cleaned := filepath.Clean(filepath.FromSlash(normalized))
	if cleaned == "." || cleaned == string(filepath.Separator) {
		return "", "", fmt.Errorf("%w: %s", ErrNotAFile, rawPath)
	}
	absolute := filepath.IsAbs(cleaned)

	type resolvedRoot struct {
		abs  string
		real string
	}
	seen := map[string]bool{}
	var resolved []resolvedRoot
	for _, raw := range roots {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		abs, absErr := filepath.Abs(raw)
		if absErr != nil {
			continue
		}
		real, evalErr := filepath.EvalSymlinks(abs)
		if evalErr != nil {
			continue
		}
		info, statErr := os.Stat(real)
		if statErr != nil || !info.IsDir() {
			continue
		}
		if seen[real] {
			continue
		}
		seen[real] = true
		resolved = append(resolved, resolvedRoot{abs: abs, real: real})
	}
	if len(resolved) == 0 {
		return "", "", fmt.Errorf("%w: no readable roots", ErrInvalid)
	}

	var notFound error
	var outside error
	var lastErr error
	for _, root := range resolved {
		var candidate string
		if absolute {
			if !pathWithin(root.abs, cleaned) && !pathWithin(root.real, cleaned) {
				outside = fmt.Errorf("%w: %s", ErrOutsideRoot, rawPath)
				continue
			}
			candidate = cleaned
		} else {
			candidate = filepath.Join(root.real, cleaned)
		}
		realCandidate, evalErr := filepath.EvalSymlinks(candidate)
		if evalErr != nil {
			if errors.Is(evalErr, os.ErrNotExist) {
				notFound = fmt.Errorf("%w: %s", ErrNotFound, rawPath)
				continue
			}
			lastErr = evalErr
			continue
		}
		if !pathWithin(root.real, realCandidate) {
			return "", "", fmt.Errorf("%w: %s", ErrOutsideRoot, rawPath)
		}
		info, statErr := os.Stat(realCandidate)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				notFound = fmt.Errorf("%w: %s", ErrNotFound, rawPath)
				continue
			}
			lastErr = statErr
			continue
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return "", "", fmt.Errorf("%w: %s", ErrNotAFile, rawPath)
		}
		rel, relErr := filepath.Rel(root.real, realCandidate)
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", fmt.Errorf("%w: %s", ErrOutsideRoot, rawPath)
		}
		return realCandidate, filepath.ToSlash(rel), nil
	}
	if notFound != nil {
		return "", "", notFound
	}
	if outside != nil {
		return "", "", outside
	}
	if lastErr != nil {
		return "", "", lastErr
	}
	return "", "", fmt.Errorf("%w: %s", ErrNotFound, rawPath)
}

func pathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

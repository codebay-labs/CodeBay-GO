package files

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPreviewTextWindowAndPagination(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	write(t, filepath.Join(root, "main.go"), b.String())
	service := New()

	got, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "main.go", Line: 250})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "text" || got.StartLine != 100 || got.EndLine != 400 || got.TotalLines != 500 {
		t.Fatalf("unexpected window: %+v", got)
	}
	if got.TargetLine != 250 || got.TargetEndLine != 250 || !got.HasMore || !got.Truncated || got.NextOffset != 401 {
		t.Fatalf("unexpected flags: %+v", got)
	}
	if !strings.HasPrefix(got.Text, "line 100\n") || !strings.HasSuffix(got.Text, "\nline 400") {
		t.Fatalf("unexpected slice bounds: %q...%q", got.Text[:12], got.Text[len(got.Text)-12:])
	}
	if got.Path != "main.go" || got.Name != "main.go" {
		t.Fatalf("unexpected path metadata: %q %q", got.Path, got.Name)
	}

	next, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "main.go", Offset: 401})
	if err != nil {
		t.Fatal(err)
	}
	if next.StartLine != 401 || next.EndLine != 500 || next.HasMore || next.NextOffset != 0 || next.Truncated {
		t.Fatalf("unexpected next page: %+v", next)
	}
	if !strings.HasPrefix(next.Text, "line 401\n") || !strings.HasSuffix(next.Text, "\nline 500") {
		t.Fatalf("unexpected next slice: %q", next.Text)
	}

	tail, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "main.go", Line: 260, EndLine: 270})
	if err != nil {
		t.Fatal(err)
	}
	if tail.StartLine != 110 || tail.EndLine != 420 || tail.TargetEndLine != 270 {
		t.Fatalf("unexpected ranged window: %+v", tail)
	}
}

func TestPreviewSmallAndEmptyFiles(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "small.txt"), "one\ntwo\nthree\n")
	write(t, filepath.Join(root, "empty.txt"), "")
	service := New()

	small, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "small.txt", Line: 99})
	if err != nil {
		t.Fatal(err)
	}
	if small.StartLine != 1 || small.EndLine != 3 || small.TotalLines != 3 || small.HasMore || small.Truncated {
		t.Fatalf("unexpected small preview: %+v", small)
	}
	if small.Text != "one\ntwo\nthree" {
		t.Fatalf("unexpected text: %q", small.Text)
	}

	empty, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "empty.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Kind != "text" || empty.TotalLines != 1 || empty.Text != "" {
		t.Fatalf("unexpected empty preview: %+v", empty)
	}

	beyond, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "small.txt", Offset: 50})
	if err != nil {
		t.Fatal(err)
	}
	if beyond.StartLine != 3 || beyond.EndLine != 3 || beyond.Text != "" || beyond.HasMore {
		t.Fatalf("unexpected beyond preview: %+v", beyond)
	}
}

func TestPreviewPathBoundaries(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	write(t, filepath.Join(root, "src", "main.go"), "package main\n")
	write(t, filepath.Join(outside, "secret.txt"), "secret\n")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	service := New()
	ctx := context.Background()

	cases := []struct {
		name string
		path string
		want error
	}{
		{"parent traversal", "../secret.txt", ErrOutsideRoot},
		{"nested traversal", "src/../../secret.txt", ErrOutsideRoot},
		{"absolute outside", filepath.Join(outside, "secret.txt"), ErrOutsideRoot},
		{"symlink file escape", "link.txt", ErrOutsideRoot},
		{"symlink dir escape", "linked/secret.txt", ErrOutsideRoot},
		{"missing", "src/none.go", ErrNotFound},
		{"directory", "src", ErrNotAFile},
		{"root itself", ".", ErrNotAFile},
		{"empty", "", ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := service.Preview(ctx, PreviewRequest{Roots: []string{root}, Path: tc.path})
			if !errors.Is(err, tc.want) {
				t.Fatalf("path %q: got %v, want %v", tc.path, err, tc.want)
			}
		})
	}

	absolute, err := service.Preview(ctx, PreviewRequest{Roots: []string{root}, Path: filepath.Join(root, "src", "main.go")})
	if err != nil {
		t.Fatalf("absolute inside root failed: %v", err)
	}
	if absolute.Path != "src/main.go" || absolute.Name != "main.go" || !strings.Contains(absolute.Text, "package main") {
		t.Fatalf("unexpected absolute preview: %+v", absolute)
	}

	// Multi-root lookup picks the second root when the first lacks the file.
	other := t.TempDir()
	write(t, filepath.Join(other, "only.txt"), "only\n")
	two, err := service.Preview(ctx, PreviewRequest{Roots: []string{root, other}, Path: "only.txt"})
	if err != nil || two.Text != "only" {
		t.Fatalf("second root failed: %+v err=%v", two, err)
	}
}

func TestPreviewBinaryMetadata(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "blob.bin"), "head\x00body")
	service := New()
	got, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "blob.bin"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "binary" || got.Text != "" || got.Data != "" || got.Bytes != int64(len("head\x00body")) || got.MimeType == "" {
		t.Fatalf("unexpected binary preview: %+v", got)
	}
}

func TestPreviewImageBounded(t *testing.T) {
	root := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 1800, 1200))
	rng := rand.New(rand.NewSource(7))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1800; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(rng.Intn(256)),
				G: uint8(rng.Intn(256)),
				B: uint8(rng.Intn(256)),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if buf.Len() > MaxAttachmentBytes {
		t.Fatalf("fixture too big: %d", buf.Len())
	}
	write(t, filepath.Join(root, "photo.png"), buf.String())
	service := New()
	got, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "photo.png"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "image" || got.Data == "" || got.Width <= 0 || got.Height <= 0 {
		t.Fatalf("unexpected image preview: %+v", got)
	}
	if len(got.Data) > PreviewImageBudget {
		t.Fatalf("image payload %d exceeds budget %d", len(got.Data), PreviewImageBudget)
	}
	if got.Width > PreviewImageMaxSide || got.Height > PreviewImageMaxSide {
		t.Fatalf("image not downscaled: %dx%d", got.Width, got.Height)
	}
	raw, err := base64.StdEncoding.DecodeString(got.Data)
	if err != nil {
		t.Fatalf("invalid base64: %v", err)
	}
	if _, _, err := image.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("preview image is not decodable: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "photo.png"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Bytes != info.Size() {
		t.Fatalf("bytes=%d want %d", got.Bytes, info.Size())
	}
}

func TestPreviewTextBudgetAndUTF8(t *testing.T) {
	root := t.TempDir()
	huge := strings.Repeat("a", PreviewTextBudget+4096)
	write(t, filepath.Join(root, "huge.txt"), huge)
	write(t, filepath.Join(root, "utf8.txt"), strings.Repeat("中文🙂", PreviewTextBudget/4))
	service := New()

	got, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "huge.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Text) > PreviewTextBudget || !got.Truncated || got.HasMore {
		t.Fatalf("text budget not enforced: len=%d truncated=%v hasMore=%v", len(got.Text), got.Truncated, got.HasMore)
	}
	utf8Got, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "utf8.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(utf8Got.Text) {
		t.Fatal("preview text broke a utf-8 rune")
	}
	if len(utf8Got.Text) > PreviewTextBudget {
		t.Fatalf("utf8 text exceeded budget: %d", len(utf8Got.Text))
	}
}

func TestPreviewRespectsCanceledContext(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.txt"), "hello\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New().Preview(ctx, PreviewRequest{Roots: []string{root}, Path: "a.txt"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func pngWithDimensions(width, height uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8
	ihdr[9] = 2
	var chunk bytes.Buffer
	_ = binary.Write(&chunk, binary.BigEndian, uint32(len(ihdr)))
	chunk.WriteString("IHDR")
	chunk.Write(ihdr)
	crc := crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...))
	_ = binary.Write(&chunk, binary.BigEndian, crc)
	b.Write(chunk.Bytes())
	b.Write([]byte{0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xAE, 0x42, 0x60, 0x82})
	return b.Bytes()
}

func TestPreviewRejectsImageDecompressionBomb(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name          string
		width, height uint32
	}{
		{"pixel bomb", 20000, 20000},
		{"wide bomb", 20000, 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := pngWithDimensions(tc.width, tc.height)
			write(t, filepath.Join(root, tc.name+".png"), string(data))
			got, err := New().Preview(context.Background(), PreviewRequest{
				Roots: []string{root}, Path: tc.name + ".png",
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.Kind != "binary" || got.Data != "" || got.Width != 0 || got.Height != 0 {
				t.Fatalf("oversized image was decoded: %+v", got)
			}
			if got.MimeType != "image/png" || got.Bytes != int64(len(data)) {
				t.Fatalf("unexpected metadata: %+v", got)
			}
		})
	}
}

func TestPreviewNoTrailingNewlinePagination(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "note.txt"), "one\ntwo\nthree")
	service := New()

	got, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "note.txt", Line: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalLines != 3 || got.StartLine != 1 || got.EndLine != 3 || got.Text != "one\ntwo\nthree" || got.HasMore || got.Truncated {
		t.Fatalf("unexpected preview: %+v", got)
	}

	tail, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "note.txt", Offset: 3})
	if err != nil {
		t.Fatal(err)
	}
	if tail.TotalLines != 3 || tail.StartLine != 3 || tail.EndLine != 3 || tail.Text != "three" || tail.HasMore {
		t.Fatalf("last line without newline not loaded: %+v", tail)
	}

	beyond, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "note.txt", Offset: 4})
	if err != nil {
		t.Fatal(err)
	}
	if beyond.TotalLines != 3 || beyond.StartLine != 3 || beyond.EndLine != 3 || beyond.Text != "" || beyond.HasMore {
		t.Fatalf("unexpected beyond preview: %+v", beyond)
	}
}

func TestPreviewMultiLineBudgetExact(t *testing.T) {
	line := strings.Repeat("x", 1024)
	var b strings.Builder
	for i := 0; i < 260; i++ {
		b.WriteString(line)
		if i < 259 {
			b.WriteByte('\n')
		}
	}
	text, total, endLine, budgetHit, _, err := readPreviewWindow(context.Background(), strings.NewReader(b.String()), 1, 400)
	if err != nil {
		t.Fatal(err)
	}
	if !budgetHit {
		t.Fatal("expected budget hit")
	}
	if len(text) > PreviewTextBudget {
		t.Fatalf("budget exceeded by %d bytes", len(text)-PreviewTextBudget)
	}
	if len(text) != PreviewTextBudget {
		t.Fatalf("text length = %d, want exact budget %d", len(text), PreviewTextBudget)
	}
	if endLine <= 0 || endLine > total {
		t.Fatalf("bad line range: end=%d total=%d", endLine, total)
	}
	if strings.Count(text, "\n")+1 != endLine {
		t.Fatalf("line count mismatch: newlines=%d end=%d", strings.Count(text, "\n"), endLine)
	}
}

func TestPreviewJSONBudgetBoundsControlAndInvalidBytes(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "control.txt"), strings.Repeat("\x01", PreviewTextBudget+1024))
	write(t, filepath.Join(root, "invalid.txt"), strings.Repeat("\x80\x81", PreviewTextBudget/2+1024))
	service := New()
	for _, name := range []string{"control.txt", "invalid.txt"} {
		t.Run(name, func(t *testing.T) {
			got, err := service.Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: name})
			if err != nil {
				t.Fatal(err)
			}
			if got.Kind != "text" || len(got.Text) > PreviewTextBudget || !got.Truncated {
				t.Fatalf("unexpected preview: kind=%s len=%d truncated=%v", got.Kind, len(got.Text), got.Truncated)
			}
			cost := previewJSONCost(got.Text)
			if cost > PreviewTextJSONBudget {
				t.Fatalf("json text cost %d exceeds budget %d", cost, PreviewTextJSONBudget)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if len(encoded) > 1<<20 {
				t.Fatalf("encoded preview %d exceeds 1MiB", len(encoded))
			}
		})
	}
}

func TestPreviewHugeFileStopsScanning(t *testing.T) {
	root := t.TempDir()
	const line = "abcdefgh\n"
	content := strings.Repeat(line, (6<<20)/len(line))
	write(t, filepath.Join(root, "huge.log"), content)
	got, err := New().Preview(context.Background(), PreviewRequest{Roots: []string{root}, Path: "huge.log", Line: 1})
	if err != nil {
		t.Fatal(err)
	}
	actual := strings.Count(content, "\n")
	if got.Kind != "text" || !got.HasMore || got.NextOffset != got.EndLine+1 {
		t.Fatalf("unexpected huge preview flags: %+v", got)
	}
	if got.EndLine != PreviewLineRadius+1 {
		t.Fatalf("end line = %d, want %d", got.EndLine, PreviewLineRadius+1)
	}
	if got.TotalLines <= 0 || got.TotalLines >= actual {
		t.Fatalf("total lines = %d, expected partial scan under %d", got.TotalLines, actual)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewMultiRootAbsoluteNotFoundWins(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	write(t, filepath.Join(rootB, "present.txt"), "ok\n")
	service := New()

	_, err := service.Preview(context.Background(), PreviewRequest{
		Roots: []string{rootA, rootB}, Path: filepath.Join(rootB, "missing.txt"),
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing absolute file in second root: got %v, want ErrNotFound", err)
	}
	got, err := service.Preview(context.Background(), PreviewRequest{
		Roots: []string{rootA, rootB}, Path: filepath.Join(rootB, "present.txt"),
	})
	if err != nil || got.Path != "present.txt" || got.Text != "ok" {
		t.Fatalf("present absolute file in second root: %+v err=%v", got, err)
	}
	_, err = service.Preview(context.Background(), PreviewRequest{
		Roots: []string{rootA, rootB}, Path: filepath.Join(os.TempDir(), "definitely-missing.txt"),
	})
	if !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("outside absolute path: got %v, want ErrOutsideRoot", err)
	}
}

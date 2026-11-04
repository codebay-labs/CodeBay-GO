package agentscan

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// HeadWindow is a bounded read of a transcript's head.
type HeadWindow struct {
	Text string
	// End is the offset a caller resumes reading at.
	End int64
	// Cut says the window stopped inside a line; Text then ends at a newline.
	Cut bool
}

// ReadWindow reads at most limit bytes at from. Text stops at the last newline
// when the window ends mid-line, so callers parse only whole records.
func ReadWindow(r io.ReaderAt, from int64, limit int) (HeadWindow, bool) {
	if limit <= 0 {
		return HeadWindow{}, false
	}
	buf := make([]byte, limit)
	n, err := r.ReadAt(buf, from)
	if n == 0 || (err != nil && err != io.EOF) {
		return HeadWindow{}, false
	}
	data := buf[:n]
	end := from + int64(n)
	if n != limit || data[n-1] == '\n' {
		return HeadWindow{Text: decodeText(data), End: end}, true
	}
	last := bytes.LastIndexByte(data, '\n')
	if last < 0 {
		return HeadWindow{Text: decodeText(data), End: end}, true
	}
	return HeadWindow{Text: decodeText(data[:last]), End: end, Cut: true}, true
}

// ReadHead is ReadWindow from the start of a file.
func ReadHead(path string, limit int) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer file.Close()
	window, ok := ReadWindow(file, 0, limit)
	return window.Text, ok
}

// EndOfLine is the offset just past the newline closing the line that from sits
// inside; false when the file ends first or the line runs past skipLimit.
func EndOfLine(r io.ReaderAt, from int64, skipLimit int) (int64, bool) {
	buf := make([]byte, 16*1024)
	var scanned int64
	for scanned < int64(skipLimit) {
		want := int64(len(buf))
		if remaining := int64(skipLimit) - scanned; remaining < want {
			want = remaining
		}
		n, err := r.ReadAt(buf[:want], from+scanned)
		if n == 0 {
			return 0, false
		}
		if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
			return from + scanned + int64(i) + 1, true
		}
		scanned += int64(n)
		if err != nil {
			return 0, false
		}
	}
	return 0, false
}

// decodeText replaces a rune split by the byte limit, so callers always get
// valid UTF-8.
func decodeText(data []byte) string {
	return strings.ToValidUTF8(string(data), "\uFFFD")
}

// UUIDFromFileName is the UUID suffix of "<timestamp>_<uuid>.jsonl", which some
// agents also accept as a resume id. Only a real UUID qualifies.
func UUIDFromFileName(path string) (string, bool) {
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	separator := strings.LastIndexByte(stem, '_')
	if separator < 0 {
		return "", false
	}
	candidate := stem[separator+1:]
	if !agentsession.IsUUID(candidate) {
		return "", false
	}
	return candidate, true
}

// ProjectPath decides project membership with an injectable cleaner and
// separator, so Windows paths can be judged from any platform. Zero values use
// the host's.
type ProjectPath struct {
	Clean func(string) string
	Sep   byte
}

// Contains reports whether cwd is projectPath or lies inside it. An empty cwd
// never matches, and a sibling sharing a name prefix does not either.
func (p ProjectPath) Contains(cwd, projectPath string) bool {
	if cwd == "" {
		return false
	}
	clean := p.Clean
	if clean == nil {
		clean = filepath.Clean
	}
	sep := p.Sep
	if sep == 0 {
		sep = filepath.Separator
	}
	cwd, project := clean(cwd), clean(projectPath)
	if cwd == project {
		return true
	}
	prefix := project
	if !strings.HasSuffix(prefix, string(sep)) {
		prefix += string(sep)
	}
	return strings.HasPrefix(cwd, prefix)
}

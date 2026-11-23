package lsp

import (
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// fileURI turns an absolute path into a file URI. LSP numbers characters in
// UTF-16 code units, and this package keeps that conversion next to the URI
// helpers so a call site never has to think about it.
func fileURI(path string) string {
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

// PathForURI is the inverse of DocumentURI. It answers "" for a URI that is
// not a local file.
func PathForURI(uri string) string {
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

// UTF16Column converts a byte column in line to the UTF-16 code-unit column
// LSP counts. A byte column past the line's end is the line's end.
func UTF16Column(line string, byteColumn int) int {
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

// ByteColumn is the inverse of UTF16Column. A character inside a surrogate
// pair lands after the rune, as a server has no place inside one.
func ByteColumn(line string, character int) int {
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

// PositionAt is the LSP position of a byte offset in text.
func PositionAt(text string, offset int) Position {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	line := strings.Count(text[:offset], "\n")
	lineStart := strings.LastIndexByte(text[:offset], '\n') + 1
	return Position{Line: line, Character: UTF16Column(text[lineStart:offset], offset-lineStart)}
}

// OffsetAt is the byte offset of an LSP position in text.
func OffsetAt(text string, pos Position) int {
	if pos.Line <= 0 {
		return ByteColumn(text, pos.Character)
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
			return start + ByteColumn(text[start:end], pos.Character)
		}
	}
	return len(text)
}

// utf16Length is the length of text in UTF-16 code units, for tests and for
// servers that do not send a range.
func utf16Length(text string) int {
	units := 0
	for _, r := range text {
		units += len(utf16.Encode([]rune{r}))
	}
	return units
}

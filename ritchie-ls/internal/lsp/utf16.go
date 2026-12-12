package lsp

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// LineIndex maps between UTF-8 byte offsets and LSP (0-based line, UTF-16 column) positions.
type LineIndex struct {
	text       string
	lineStarts []int
}

func NewLineIndex(text string) *LineIndex {
	starts := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return &LineIndex{text: text, lineStarts: starts}
}

func (li *LineIndex) LineCount() int {
	return len(li.lineStarts)
}

func (li *LineIndex) LineText(line int) string {
	if line < 0 || line >= len(li.lineStarts) {
		return ""
	}
	start := li.lineStarts[line]
	end := len(li.text)
	if line+1 < len(li.lineStarts) {
		end = li.lineStarts[line+1]
	}
	return strings.TrimRight(li.text[start:end], "\r\n")
}

// OffsetToPosition converts a UTF-8 byte offset to an LSP Position (UTF-16 character offset).
func (li *LineIndex) OffsetToPosition(offset int) Position {
	if offset < 0 {
		offset = 0
	}
	if offset > len(li.text) {
		offset = len(li.text)
	}
	// Binary search for line
	lo, hi := 0, len(li.lineStarts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if li.lineStarts[mid] <= offset {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	lineStart := li.lineStarts[lo]
	col := 0
	for i := lineStart; i < offset; {
		r, size := utf8.DecodeRuneInString(li.text[i:offset])
		if r == utf8.RuneError && size == 0 {
			break
		}
		col += utf16.RuneLen(r)
		i += size
	}
	return Position{Line: lo, Character: col}
}

// PositionToOffset converts an LSP Position (UTF-16 character offset) to a UTF-8 byte offset.
func (li *LineIndex) PositionToOffset(pos Position) int {
	if pos.Line < 0 {
		return 0
	}
	if pos.Line >= len(li.lineStarts) {
		return len(li.text)
	}
	lineStart := li.lineStarts[pos.Line]
	lineEnd := len(li.text)
	if pos.Line+1 < len(li.lineStarts) {
		lineEnd = li.lineStarts[pos.Line+1] - 1
	}
	if lineEnd > lineStart && li.text[lineEnd-1] == '\r' {
		lineEnd--
	}
	col := 0
	i := lineStart
	for i < lineEnd && col < pos.Character {
		r, size := utf8.DecodeRuneInString(li.text[i:lineEnd])
		if r == utf8.RuneError && size == 0 {
			break
		}
		col += utf16.RuneLen(r)
		i += size
	}
	return i
}

// RangeFromOffsets returns an LSP Range for a [start, end) byte span.
func (li *LineIndex) RangeFromOffsets(start, end int) Range {
	return Range{
		Start: li.OffsetToPosition(start),
		End:   li.OffsetToPosition(end),
	}
}

// URIToPath converts a file:// URI to a local filesystem path.
func URIToPath(rawURI string) string {
	if !strings.HasPrefix(rawURI, "file://") {
		return rawURI
	}
	u, err := url.Parse(rawURI)
	if err != nil {
		return strings.TrimPrefix(rawURI, "file://")
	}
	p, err := url.PathUnescape(u.Path)
	if err != nil {
		p = u.Path
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(p, "/") && len(p) >= 3 && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

// PathToURI converts a local filesystem path to a file:// URI.
func PathToURI(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{Scheme: "file", Path: slashed}
	return u.String()
}

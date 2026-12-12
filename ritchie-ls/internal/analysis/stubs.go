package analysis

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/lsp"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/parser"
)

//go:embed stubs/builtin.ri
var builtinStubSource string

//go:embed stubs/r.ri
var rStubSource string

// StubIndex materializes read-only built-in stub .ri files on disk and indexes
// exact LSP Locations so Go-to-Definition (`M-.`) and Type-Definition work on
// every Ritchie built-in type, function, method, field, catalog error, and `r::` symbol.
type StubIndex struct {
	Dir       string
	Locations map[string]lsp.Location // key -> Location (e.g. "print", "Decimal", "Decimal.fromInt", "r::Clock.sleep")
	StubURIs  map[string]bool
}

// LoadStubs materializes the embedded stub .ri files into cacheDir (or ~/.cache/ritchie-ls/stubs)
// with read-only permissions (0444) and indexes all symbol locations.
func LoadStubs(cacheDir string) *StubIndex {
	if cacheDir == "" {
		if base, err := os.UserCacheDir(); err == nil && base != "" {
			cacheDir = filepath.Join(base, "ritchie-ls", "stubs")
		} else {
			cacheDir = filepath.Join(os.TempDir(), "ritchie-ls-stubs")
		}
	}
	idx := &StubIndex{
		Dir:       cacheDir,
		Locations: make(map[string]lsp.Location),
		StubURIs:  make(map[string]bool),
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return idx
	}

	idx.materializeAndIndex("builtin.ri", builtinStubSource, "")
	idx.materializeAndIndex("r.ri", rStubSource, "r")
	return idx
}

func (s *StubIndex) materializeAndIndex(filename, content, modulePrefix string) {
	fullPath := filepath.Join(s.Dir, filename)
	writeReadOnlyIfChanged(fullPath, content)

	uri := lsp.PathToURI(fullPath)
	s.StubURIs[uri] = true

	li := lsp.NewLineIndex(content)
	file := parser.Parse(content)

	prefix := ""
	if modulePrefix != "" {
		prefix = modulePrefix + "::"
	}

	for _, d := range file.Decls {
		loc := lsp.Location{
			URI:   uri,
			Range: li.RangeFromOffsets(d.NameSpan.Start, d.NameSpan.End),
		}
		key := prefix + d.FullName
		if _, exists := s.Locations[key]; !exists {
			s.Locations[key] = loc
		}
		// Alias `Byte.fromString` also as `Byte[].fromString`
		if d.FullName == "Byte.fromString" {
			s.Locations["Byte[].fromString"] = loc
		}
		// Index built-in struct/error fields (e.g. `Error!.history`, `ErrorStep.typ`)
		for _, f := range d.Fields {
			fLoc := lsp.Location{
				URI:   uri,
				Range: li.RangeFromOffsets(f.NameSpan.Start, f.NameSpan.End),
			}
			s.Locations[prefix+d.Name+"."+f.Name] = fLoc
		}
	}
}

func writeReadOnlyIfChanged(path, content string) {
	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		return
	}
	// Make writable temporarily if updating an existing 0444 stub
	_ = os.Chmod(path, 0o644)
	if err := os.WriteFile(path, []byte(content), 0o644); err == nil {
		_ = os.Chmod(path, 0o444)
	}
}

// IsStubURI reports whether uri points to a generated read-only built-in stub file.
func (s *StubIndex) IsStubURI(uri string) bool {
	if s == nil {
		return false
	}
	if s.StubURIs[uri] {
		return true
	}
	if s.Dir == "" {
		return false
	}
	p := lsp.URIToPath(uri)
	rel, err := filepath.Rel(s.Dir, p)
	return err == nil && !strings.HasPrefix(rel, "..")
}

// Lookup returns the stub definition location for key, if present.
func (s *StubIndex) Lookup(key string) (lsp.Location, bool) {
	if s == nil {
		return lsp.Location{}, false
	}
	loc, ok := s.Locations[key]
	return loc, ok
}

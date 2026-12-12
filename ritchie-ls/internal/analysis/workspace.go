package analysis

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/lsp"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/parser"
)

// Document holds parsed state for one .ri file.
type Document struct {
	URI        string
	Path       string
	Module     string // module name from *.ritchie.toml, or "" for standalone
	Version    int
	Text       string
	LineIndex  *lsp.LineIndex
	AST        *parser.File
	Dirty      bool // open in editor with potentially unsaved changes
}

// ProjectManifest represents a parsed *.ritchie.toml file.
type ProjectManifest struct {
	Path    string
	RootDir string
	Modules map[string]string // module name -> absolute directory path
}

// Workspace tracks open documents, project manifests, and indexed module files.
type Workspace struct {
	RootDir  string
	Manifest *ProjectManifest
	Docs     map[string]*Document // URI -> Document
}

func NewWorkspace(rootDir string) *Workspace {
	ws := &Workspace{
		RootDir: rootDir,
		Docs:    make(map[string]*Document),
	}
	if rootDir != "" {
		ws.DiscoverProject(rootDir)
	}
	return ws
}

// DiscoverProject searches rootDir and parent directories for a *.ritchie.toml manifest
// and indexes module .ri files on disk.
func (ws *Workspace) DiscoverProject(dir string) {
	manifest := FindManifest(dir)
	if manifest == nil {
		return
	}
	ws.Manifest = manifest
	ws.RootDir = manifest.RootDir
	for modName, modDir := range manifest.Modules {
		_ = filepath.WalkDir(modDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".ri") {
				return nil
			}
			uri := lsp.PathToURI(path)
			if existing, ok := ws.Docs[uri]; ok && existing.Dirty {
				existing.Module = modName
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			ws.putDoc(uri, path, modName, 0, string(data), false)
			return nil
		})
	}
}

func (ws *Workspace) OpenOrUpdate(uri string, version int, text string, dirty bool) *Document {
	path := lsp.URIToPath(uri)
	if ws.Manifest == nil && path != "" {
		ws.DiscoverProject(filepath.Dir(path))
	}
	mod := ws.ModuleForPath(path)
	return ws.putDoc(uri, path, mod, version, text, dirty)
}

func (ws *Workspace) Close(uri string) {
	doc, ok := ws.Docs[uri]
	if !ok {
		return
	}
	doc.Dirty = false
	// Reload from disk if it belongs to the project; otherwise drop
	if ws.Manifest != nil && doc.Module != "" {
		if data, err := os.ReadFile(doc.Path); err == nil {
			ws.putDoc(uri, doc.Path, doc.Module, 0, string(data), false)
			return
		}
	}
	delete(ws.Docs, uri)
}

func (ws *Workspace) putDoc(uri, path, module string, version int, text string, dirty bool) *Document {
	doc := &Document{
		URI:       uri,
		Path:      path,
		Module:    module,
		Version:   version,
		Text:      text,
		LineIndex: lsp.NewLineIndex(text),
		AST:       parser.Parse(text),
		Dirty:     dirty,
	}
	ws.Docs[uri] = doc
	return doc
}

func (ws *Workspace) ModuleForPath(path string) string {
	if ws.Manifest == nil || path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	for mod, dir := range ws.Manifest.Modules {
		rel, err := filepath.Rel(dir, abs)
		if err == nil && !strings.HasPrefix(rel, "..") {
			return mod
		}
	}
	return ""
}

// FindManifest locates the nearest enclosing directory containing exactly one *.ritchie.toml.
func FindManifest(startDir string) *ProjectManifest {
	if startDir == "" {
		return nil
	}
	dir, err := filepath.Abs(startDir)
	if err != nil {
		dir = startDir
	}
	for {
		matches, _ := filepath.Glob(filepath.Join(dir, "*.ritchie.toml"))
		if len(matches) == 1 {
			m := parseManifest(matches[0], dir)
			if m != nil {
				return m
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}

func parseManifest(path, rootDir string) *ProjectManifest {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	m := &ProjectManifest{
		Path:    path,
		RootDir: rootDir,
		Modules: make(map[string]string),
	}
	inModules := false
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section := strings.TrimSpace(line[1 : len(line)-1])
			inModules = (section == "modules")
			continue
		}
		if inModules {
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if k != "" && v != "" {
				abs := v
				if !filepath.IsAbs(abs) {
					abs = filepath.Join(rootDir, v)
				}
				m.Modules[k] = abs
			}
		}
	}
	return m
}

// DeclEntry pairs a declaration with its source Document.
type DeclEntry struct {
	Doc  *Document
	Decl *parser.Decl
}

// AllDeclsInModule returns all declarations in the given module (or in the single doc if standalone).
func (ws *Workspace) AllDeclsInModule(doc *Document) []DeclEntry {
	var out []DeclEntry
	if doc == nil {
		return out
	}
	if doc.Module == "" {
		for _, d := range doc.AST.Decls {
			out = append(out, DeclEntry{Doc: doc, Decl: d})
		}
		return out
	}
	for _, other := range ws.Docs {
		if other.Module == doc.Module {
			for _, d := range other.AST.Decls {
				out = append(out, DeclEntry{Doc: other, Decl: d})
			}
		}
	}
	return out
}

// PublishedDeclsInModule returns declarations reachable via `mod::` from another module.
// Per Ritchie's module rules: only types with at least one non-'_' method, those methods,
// error types, and services cross module boundaries.
func (ws *Workspace) PublishedDeclsInModule(modName string) []DeclEntry {
	hasPublicMethod := make(map[string]bool)
	var all []DeclEntry
	for _, doc := range ws.Docs {
		if doc.Module != modName {
			continue
		}
		for _, d := range doc.AST.Decls {
			all = append(all, DeclEntry{Doc: doc, Decl: d})
			if d.Kind == parser.DeclMethod && !strings.HasPrefix(d.Name, "_") {
				hasPublicMethod[d.Receiver] = true
			}
		}
	}
	var pub []DeclEntry
	for _, entry := range all {
		d := entry.Decl
		switch d.Kind {
		case parser.DeclService, parser.DeclServiceMethod, parser.DeclError:
			pub = append(pub, entry)
		case parser.DeclStruct, parser.DeclEnum:
			if hasPublicMethod[d.Name] {
				pub = append(pub, entry)
			}
		case parser.DeclMethod:
			if !strings.HasPrefix(d.Name, "_") {
				pub = append(pub, entry)
			}
		}
	}
	return pub
}

// EnclosingDecl returns the top-level declaration whose span contains offset.
func EnclosingDecl(doc *Document, offset int) *parser.Decl {
	if doc == nil {
		return nil
	}
	for _, d := range doc.AST.Decls {
		if d.Span.Contains(offset) {
			return d
		}
	}
	return nil
}

// TokenAt returns the token covering offset and its index in doc.AST.Tokens.
func TokenAt(doc *Document, offset int) (parser.Token, int) {
	if doc == nil {
		return parser.Token{Kind: parser.TokEOF}, -1
	}
	toks := doc.AST.Tokens
	for i, t := range toks {
		if t.Kind == parser.TokEOF || t.Kind == parser.TokNewline {
			continue
		}
		if offset >= t.Start && offset <= t.End {
			// If cursor is right on the boundary between two adjacent tokens (e.g. `foo(`),
			// prefer an identifier-like token over punctuation.
			if offset == t.End && i+1 < len(toks) && toks[i+1].Start == offset && isIdentToken(toks[i+1].Kind) && !isIdentToken(t.Kind) {
				return toks[i+1], i + 1
			}
			return t, i
		}
	}
	return parser.Token{Kind: parser.TokEOF}, -1
}

func isIdentToken(k parser.TokenKind) bool {
	switch k {
	case parser.TokIdent, parser.TokTypeIdent, parser.TokConstIdent, parser.TokServiceIdent, parser.TokErrorIdent:
		return true
	}
	return false
}

// PrevNonTrivia returns the nearest non-newline/non-comment token before index idx.
func PrevNonTrivia(toks []parser.Token, idx int) (parser.Token, int) {
	for i := idx - 1; i >= 0; i-- {
		if toks[i].Kind != parser.TokNewline && toks[i].Kind != parser.TokComment {
			return toks[i], i
		}
	}
	return parser.Token{Kind: parser.TokEOF}, -1
}

// NextNonTrivia returns the nearest non-newline/non-comment token after index idx.
func NextNonTrivia(toks []parser.Token, idx int) (parser.Token, int) {
	for i := idx + 1; i < len(toks); i++ {
		if toks[i].Kind != parser.TokNewline && toks[i].Kind != parser.TokComment {
			return toks[i], i
		}
	}
	return parser.Token{Kind: parser.TokEOF}, -1
}

// VisibleLocals returns local variables/params visible at offset inside doc.
func VisibleLocals(doc *Document, offset int) []parser.LocalVar {
	enc := EnclosingDecl(doc, offset)
	if enc == nil {
		return nil
	}
	var out []parser.LocalVar
	seen := make(map[string]bool)
	// Iterate in reverse so innermost shadowed binding wins
	for i := len(enc.Locals) - 1; i >= 0; i-- {
		lv := enc.Locals[i]
		if lv.ScopeSpan.Contains(offset) && lv.NameSpan.Start <= offset {
			if !seen[lv.Name] {
				seen[lv.Name] = true
				out = append(out, lv)
			}
		}
	}
	return out
}

// ResolveLocal finds the local variable/parameter named `name` visible at offset.
func ResolveLocal(doc *Document, offset int, name string) *parser.LocalVar {
	for _, lv := range VisibleLocals(doc, offset) {
		if lv.Name == name {
			cp := lv
			return &cp
		}
	}
	return nil
}

// FormatDeclSignature builds a concise Ritchie signature string for hover & completion details.
func FormatDeclSignature(d *parser.Decl) string {
	switch d.Kind {
	case parser.DeclError:
		if len(d.Fields) == 0 {
			return d.Name + " {}"
		}
		var fs []string
		for _, f := range d.Fields {
			fs = append(fs, f.Type+" "+f.Name)
		}
		return fmt.Sprintf("%s { %s }", d.Name, strings.Join(fs, ", "))
	case parser.DeclService:
		return d.Name + " {}  // service"
	case parser.DeclStruct:
		return fmt.Sprintf("struct %s { %d fields }", d.Name, len(d.Fields))
	case parser.DeclEnum:
		var ms []string
		for _, m := range d.EnumMembers {
			ms = append(ms, m.Name)
		}
		return fmt.Sprintf("%s { %s }", d.Name, strings.Join(ms, ", "))
	case parser.DeclTypeAlias:
		return fmt.Sprintf("%s = %s", d.Name, d.AliasType)
	case parser.DeclConstant:
		if d.ValueText != "" {
			return fmt.Sprintf("%s %s = %s", d.AliasType, d.Name, d.ValueText)
		}
		return fmt.Sprintf("%s %s", d.AliasType, d.Name)
	case parser.DeclFunction, parser.DeclMethod, parser.DeclServiceMethod:
		var ps []string
		for _, p := range d.Params {
			s := p.Type + " " + p.Name
			if p.DefaultText != "" {
				s += " = " + p.DefaultText
			}
			ps = append(ps, s)
		}
		sig := fmt.Sprintf("%s(%s)", d.FullName, strings.Join(ps, ", "))
		if d.ReturnType != "" {
			sig += " -> " + d.ReturnType
			for _, e := range d.Errors {
				sig += " | " + e
			}
		}
		return sig
	}
	return d.FullName
}

// SortedKeys returns sorted map keys for deterministic completions.
func SortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

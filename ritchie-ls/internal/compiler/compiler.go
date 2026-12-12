package compiler

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/analysis"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/lsp"
)

// RawDiagnostic matches one JSONL line emitted by `ritchie --diagnostics=jsonl`.
type RawDiagnostic struct {
	Reason   string   `json:"reason"`
	Severity string   `json:"severity"`
	Path     string   `json:"path"`
	Span     *RawSpan `json:"span,omitempty"`
	Message  string   `json:"message"`
}

type RawSpan struct {
	Start RawPos `json:"start"`
	End   RawPos `json:"end"`
}

type RawPos struct {
	Byte   int `json:"byte"`
	Line   int `json:"line"`   // 1-based
	Column int `json:"column"` // 1-based
}

// KernelInfo captures concurrency lowering details extracted from `ritchie kernel print`.
type KernelInfo struct {
	RawIR     string
	Futures   map[string]string // var name -> "future<T>"
	SendTargets map[string]string // target var name -> "@Service.method" (or expr)
	WaitVars  map[string]bool   // var names explicitly awaited via `wait x`
	HasJoin   bool
}

// CheckResult holds the output of one compiler check pass.
type CheckResult struct {
	DiagnosticsByURI map[string][]lsp.Diagnostic
	Kernel           *KernelInfo
	Available        bool
	Err              error
}

// Runner invokes the local `ritchie` compiler binary.
type Runner struct {
	Binary string
	Debug  bool
}

func NewRunner(binary string, debug bool) *Runner {
	if binary == "" {
		binary = "ritchie"
	}
	return &Runner{Binary: binary, Debug: debug}
}

// Check runs `ritchie kernel print --diagnostics=jsonl` against a temporary overlay
// containing any dirty unsaved buffers in the workspace.
func (r *Runner) Check(ctx context.Context, ws *analysis.Workspace, focus *analysis.Document) CheckResult {
	res := CheckResult{
		DiagnosticsByURI: make(map[string][]lsp.Diagnostic),
	}
	binPath, err := exec.LookPath(r.Binary)
	if err != nil {
		res.Available = false
		res.Err = err
		return res
	}
	res.Available = true

	tmpDir, err := os.MkdirTemp("", "ritchie-ls-*")
	if err != nil {
		res.Err = err
		return res
	}
	defer os.RemoveAll(tmpDir)

	var targetArg string
	pathRemap := make(map[string]string) // tmpPath -> realURI

	if ws.Manifest != nil {
		// Mirror project manifest and files
		manifestBase := filepath.Base(ws.Manifest.Path)
		tmpManifest := filepath.Join(tmpDir, manifestBase)
		if data, err := os.ReadFile(ws.Manifest.Path); err == nil {
			_ = os.WriteFile(tmpManifest, data, 0o600)
		}
		for _, modDir := range ws.Manifest.Modules {
			relDir, err := filepath.Rel(ws.Manifest.RootDir, modDir)
			if err != nil {
				continue
			}
			_ = filepath.WalkDir(modDir, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() || !strings.HasSuffix(path, ".ri") {
					return nil
				}
				relFile, err := filepath.Rel(ws.Manifest.RootDir, path)
				if err != nil {
					return nil
				}
				dst := filepath.Join(tmpDir, relFile)
				_ = os.MkdirAll(filepath.Dir(dst), 0o700)
				uri := lsp.PathToURI(path)
				pathRemap[dst] = uri
				if doc, ok := ws.Docs[uri]; ok && doc.Dirty {
					_ = os.WriteFile(dst, []byte(doc.Text), 0o600)
				} else {
					if err := os.Symlink(path, dst); err != nil {
						if data, rerr := os.ReadFile(path); rerr == nil {
							_ = os.WriteFile(dst, data, 0o600)
						}
					}
				}
				return nil
			})
			_ = relDir
		}
		targetArg = tmpManifest
	} else if focus != nil {
		base := filepath.Base(focus.Path)
		if base == "" || !strings.HasSuffix(base, ".ri") {
			base = "buffer.ri"
		}
		tmpFile := filepath.Join(tmpDir, base)
		if err := os.WriteFile(tmpFile, []byte(focus.Text), 0o600); err != nil {
			res.Err = err
			return res
		}
		pathRemap[tmpFile] = focus.URI
		targetArg = tmpFile
	} else {
		return res
	}

	// Ensure all mapped URIs start with an empty slice so stale diagnostics get cleared.
	for _, uri := range pathRemap {
		res.DiagnosticsByURI[uri] = []lsp.Diagnostic{}
	}
	if focus != nil {
		res.DiagnosticsByURI[focus.URI] = []lsp.Diagnostic{}
	}

	args := []string{"kernel", "print", "--diagnostics=jsonl"}
	if r.Debug {
		args = append(args, "--debug")
	}
	args = append(args, targetArg)

	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binPath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	// Parse JSONL diagnostics from stderr (and stdout if command failed with JSON there)
	diagText := stderr.String()
	if strings.TrimSpace(diagText) == "" && runErr != nil {
		diagText = stdout.String()
	}
	for _, line := range strings.Split(diagText, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var raw RawDiagnostic
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		uri := resolveDiagURI(raw.Path, pathRemap, focus)
		doc := ws.Docs[uri]
		diag := convertDiagnostic(raw, doc)
		res.DiagnosticsByURI[uri] = append(res.DiagnosticsByURI[uri], diag)
	}

	if runErr == nil && stdout.Len() > 0 {
		res.Kernel = ParseKernelIR(stdout.String())
	}
	return res
}

func resolveDiagURI(rawPath string, remap map[string]string, focus *analysis.Document) string {
	if rawPath != "" {
		if uri, ok := remap[rawPath]; ok {
			return uri
		}
		clean := filepath.Clean(rawPath)
		if uri, ok := remap[clean]; ok {
			return uri
		}
		// Match by suffix in case of symlink / /private/var resolution
		for tmp, uri := range remap {
			if filepath.Base(tmp) == filepath.Base(clean) {
				return uri
			}
		}
		return lsp.PathToURI(rawPath)
	}
	if focus != nil {
		return focus.URI
	}
	return ""
}

func convertDiagnostic(raw RawDiagnostic, doc *analysis.Document) lsp.Diagnostic {
	sev := lsp.DiagnosticSeverityError
	switch strings.ToLower(raw.Severity) {
	case "warning":
		sev = lsp.DiagnosticSeverityWarning
	case "info", "information":
		sev = lsp.DiagnosticSeverityInformation
	case "hint":
		sev = lsp.DiagnosticSeverityHint
	}
	var rng lsp.Range
	if raw.Span != nil {
		if doc != nil && raw.Span.Start.Byte >= 0 && raw.Span.End.Byte >= raw.Span.Start.Byte && raw.Span.End.Byte <= len(doc.Text) {
			rng = doc.LineIndex.RangeFromOffsets(raw.Span.Start.Byte, raw.Span.End.Byte)
		} else {
			sl := max(0, raw.Span.Start.Line-1)
			sc := max(0, raw.Span.Start.Column-1)
			el := max(0, raw.Span.End.Line-1)
			ec := max(0, raw.Span.End.Column-1)
			if el < sl || (el == sl && ec <= sc) {
				el = sl
				ec = sc + 1
			}
			rng = lsp.Range{
				Start: lsp.Position{Line: sl, Character: sc},
				End:   lsp.Position{Line: el, Character: ec},
			}
		}
	}
	return lsp.Diagnostic{
		Range:    rng,
		Severity: sev,
		Code:     raw.Reason,
		Source:   "ritchie",
		Message:  raw.Message,
	}
}

var (
	reFutureDecl = regexp.MustCompile(`^\s*(future<[^>]+>)\s+([a-z_][A-Za-z0-9_,\s]*)$`)
	reSendAssign = regexp.MustCompile(`^\s*([a-z_][A-Za-z0-9_]*)\s*=\s*send\s+([^\s{]+)`)
	reWaitVar    = regexp.MustCompile(`\bwait\s+([a-z_][A-Za-z0-9_]*)`)
)

// ParseKernelIR extracts lowered futures, async send sites, wait variables, and joins
// from `ritchie kernel print` output.
func ParseKernelIR(ir string) *KernelInfo {
	info := &KernelInfo{
		RawIR:       ir,
		Futures:     make(map[string]string),
		SendTargets: make(map[string]string),
		WaitVars:    make(map[string]bool),
	}
	for _, line := range strings.Split(ir, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "join" {
			info.HasJoin = true
		}
		if m := reFutureDecl.FindStringSubmatch(line); len(m) == 3 {
			futType := m[1]
			for _, v := range strings.Split(m[2], ",") {
				name := strings.TrimSpace(v)
				if name != "" {
					info.Futures[name] = futType
				}
			}
		}
		if m := reSendAssign.FindStringSubmatch(line); len(m) == 3 {
			info.SendTargets[m[1]] = m[2]
		}
		for _, m := range reWaitVar.FindAllStringSubmatch(line, -1) {
			if len(m) == 2 {
				info.WaitVars[m[1]] = true
			}
		}
	}
	return info
}

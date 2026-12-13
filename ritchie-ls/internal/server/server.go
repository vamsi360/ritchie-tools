package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/analysis"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/compiler"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/lsp"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/parser"
)

const ServerVersion = "0.1.0"

// Options configures the Ritchie language server.
type Options struct {
	RitchieBin string
	Debug      bool
	InlayHints bool
	DebounceMS int
	StubsDir   string
	LogWriter  io.Writer
}

type Server struct {
	transport *lsp.Transport
	opts      Options
	logger    *log.Logger
	runner    *compiler.Runner
	stubs     *analysis.StubIndex

	mu                sync.RWMutex
	ws                *analysis.Workspace
	kernelByURI       map[string]*compiler.KernelInfo
	diagTimers        map[string]*time.Timer
	shutdownReq       bool
	inlayHintsOn      bool
	inlayRefresh      bool
	nextServerReqID   int
}

func New(r io.Reader, w io.Writer, opts Options) *Server {
	if opts.LogWriter == nil {
		opts.LogWriter = io.Discard
	}
	if opts.DebounceMS <= 0 {
		opts.DebounceMS = 80
	}
	return &Server{
		transport:    lsp.NewTransport(r, w),
		opts:         opts,
		logger:       log.New(opts.LogWriter, "[ritchie-ls] ", log.LstdFlags),
		runner:       compiler.NewRunner(opts.RitchieBin, opts.Debug),
		stubs:        analysis.LoadStubs(opts.StubsDir),
		ws:           analysis.NewWorkspace(""),
		kernelByURI:  make(map[string]*compiler.KernelInfo),
		diagTimers:   make(map[string]*time.Timer),
		inlayHintsOn: opts.InlayHints,
	}
}

// Serve runs the JSON-RPC loop until EOF or `exit`.
func (s *Server) Serve(ctx context.Context) error {
	for {
		msg, err := s.transport.ReadMessage()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if msg.Method == "" {
			continue
		}
		if msg.Method == "exit" {
			return nil
		}
		s.handleMessage(ctx, msg)
	}
}

func (s *Server) handleMessage(ctx context.Context, msg *lsp.RPCMessage) {
	s.logger.Printf("<- %s", msg.Method)

	isRequest := len(msg.ID) > 0 && string(msg.ID) != "null"

	var (
		res any
		err error
	)

	switch msg.Method {
	case "initialize":
		res, err = s.handleInitialize(msg.Params)
	case "initialized":
		return
	case "shutdown":
		s.mu.Lock()
		s.shutdownReq = true
		s.mu.Unlock()
		res = nil
	case "textDocument/didOpen":
		s.handleDidOpen(ctx, msg.Params)
		return
	case "textDocument/didChange":
		s.handleDidChange(ctx, msg.Params)
		return
	case "textDocument/didSave":
		s.handleDidSave(ctx, msg.Params)
		return
	case "textDocument/didClose":
		s.handleDidClose(msg.Params)
		return
	case "textDocument/hover":
		res, err = s.handleHover(msg.Params)
	case "textDocument/completion":
		res, err = s.handleCompletion(msg.Params)
	case "textDocument/signatureHelp":
		res, err = s.handleSignatureHelp(msg.Params)
	case "textDocument/definition":
		res, err = s.handleDefinition(msg.Params)
	case "textDocument/typeDefinition":
		res, err = s.handleTypeDefinition(msg.Params)
	case "textDocument/references":
		res, err = s.handleReferences(msg.Params)
	case "textDocument/documentSymbol":
		res, err = s.handleDocumentSymbol(msg.Params)
	case "workspace/symbol":
		res, err = s.handleWorkspaceSymbol(msg.Params)
	case "textDocument/prepareRename":
		res, err = s.handlePrepareRename(msg.Params)
	case "textDocument/rename":
		res, err = s.handleRename(msg.Params)
	case "textDocument/codeAction":
		res, err = s.handleCodeAction(msg.Params)
	case "textDocument/formatting":
		res, err = s.handleFormatting(msg.Params)
	case "textDocument/semanticTokens/full":
		res, err = s.handleSemanticTokens(msg.Params)
	case "textDocument/inlayHint":
		res, err = s.handleInlayHints(msg.Params)
	case "$/cancelRequest", "workspace/didChangeConfiguration", "workspace/didChangeWatchedFiles":
		return
	default:
		if isRequest {
			_ = s.transport.SendError(msg.ID, lsp.ErrCodeMethodNotFound, fmt.Sprintf("method not found: %s", msg.Method))
		}
		return
	}

	if isRequest {
		if err != nil {
			_ = s.transport.SendError(msg.ID, lsp.ErrCodeInternalError, err.Error())
		} else {
			_ = s.transport.SendResponse(msg.ID, res)
		}
	}
}

func (s *Server) handleInitialize(raw json.RawMessage) (*lsp.InitializeResult, error) {
	var params lsp.InitializeParams
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &params)
	}

	rootDir := ""
	if params.RootURI != "" {
		rootDir = lsp.URIToPath(params.RootURI)
	} else if params.RootPath != "" {
		rootDir = params.RootPath
	} else if len(params.WorkspaceFolders) > 0 {
		rootDir = lsp.URIToPath(params.WorkspaceFolders[0].URI)
	}

	// Optional initializationOptions: {"inlayHints": true, "debug": false, "ritchieBin": "ritchie"}
	if len(params.InitializationOptions) > 0 {
		var initOpts struct {
			InlayHints *bool  `json:"inlayHints"`
			Debug      *bool  `json:"debug"`
			RitchieBin string `json:"ritchieBin"`
		}
		if json.Unmarshal(params.InitializationOptions, &initOpts) == nil {
			if initOpts.InlayHints != nil {
				s.inlayHintsOn = *initOpts.InlayHints
			}
			if initOpts.Debug != nil {
				s.runner.Debug = *initOpts.Debug
			}
			if initOpts.RitchieBin != "" {
				s.runner.Binary = initOpts.RitchieBin
			}
		}
	}

	// Check client capabilities for workspace/inlayHint/refresh support
	if len(params.Capabilities) > 0 {
		var caps struct {
			Workspace struct {
				InlayHint struct {
					RefreshSupport bool `json:"refreshSupport"`
				} `json:"inlayHint"`
			} `json:"workspace"`
		}
		if json.Unmarshal(params.Capabilities, &caps) == nil && caps.Workspace.InlayHint.RefreshSupport {
			s.mu.Lock()
			s.inlayRefresh = true
			s.mu.Unlock()
		}
	}

	s.mu.Lock()
	s.ws = analysis.NewWorkspace(rootDir)
	s.mu.Unlock()

	return &lsp.InitializeResult{
		ServerInfo: &lsp.ServerInfo{
			Name:    "ritchie-ls",
			Version: ServerVersion,
		},
		Capabilities: lsp.ServerCapabilities{
			TextDocumentSync: &lsp.TextDocumentSyncOptions{
				OpenClose: true,
				Change:    1, // Full sync for rock-solid accuracy
				Save:      &lsp.SaveOptions{IncludeText: true},
			},
			HoverProvider: true,
			CompletionProvider: &lsp.CompletionOptions{
				TriggerCharacters: []string{".", ":", "@", "!"},
			},
			SignatureHelpProvider: &lsp.SignatureHelpOptions{
				TriggerCharacters:   []string{"(", ","},
				RetriggerCharacters: []string{","},
			},
			DefinitionProvider:         true,
			TypeDefinitionProvider:     true,
			ReferencesProvider:         true,
			DocumentSymbolProvider:     true,
			WorkspaceSymbolProvider:    true,
			DocumentFormattingProvider: true,
			InlayHintProvider:          true,
			RenameProvider:             &lsp.RenameOptions{PrepareProvider: true},
			CodeActionProvider: &lsp.CodeActionOptions{
				CodeActionKinds: []string{"quickfix"},
			},
			SemanticTokensProvider: &lsp.SemanticTokensOptions{
				Legend: SemanticTokensLegend,
				Full:   true,
			},
		},
	}, nil
}

func (s *Server) handleDidOpen(ctx context.Context, raw json.RawMessage) {
	var p lsp.DidOpenTextDocumentParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	s.mu.Lock()
	s.ws.OpenOrUpdate(p.TextDocument.URI, p.TextDocument.Version, p.TextDocument.Text, true)
	s.mu.Unlock()
	s.runDiagnosticsNow(ctx, p.TextDocument.URI)
}

func (s *Server) handleDidChange(ctx context.Context, raw json.RawMessage) {
	var p lsp.DidChangeTextDocumentParams
	if err := json.Unmarshal(raw, &p); err != nil || len(p.ContentChanges) == 0 {
		return
	}
	s.mu.Lock()
	curText := ""
	if existing, ok := s.ws.Docs[p.TextDocument.URI]; ok {
		curText = existing.Text
	}
	for _, change := range p.ContentChanges {
		if change.Range == nil {
			curText = change.Text
		} else {
			li := lsp.NewLineIndex(curText)
			start := li.PositionToOffset(change.Range.Start)
			end := li.PositionToOffset(change.Range.End)
			if start <= end && end <= len(curText) {
				curText = curText[:start] + change.Text + curText[end:]
			}
		}
	}
	s.ws.OpenOrUpdate(p.TextDocument.URI, p.TextDocument.Version, curText, true)
	s.mu.Unlock()

	s.scheduleDiagnostics(ctx, p.TextDocument.URI)
}

func (s *Server) handleDidSave(ctx context.Context, raw json.RawMessage) {
	var p lsp.DidSaveTextDocumentParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	s.mu.Lock()
	if p.Text != nil {
		ver := 0
		if d, ok := s.ws.Docs[p.TextDocument.URI]; ok {
			ver = d.Version
		}
		s.ws.OpenOrUpdate(p.TextDocument.URI, ver, *p.Text, false)
	} else if d, ok := s.ws.Docs[p.TextDocument.URI]; ok {
		d.Dirty = false
	}
	s.mu.Unlock()
	s.runDiagnosticsNow(ctx, p.TextDocument.URI)
}

func (s *Server) handleDidClose(raw json.RawMessage) {
	var p lsp.DidCloseTextDocumentParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	s.mu.Lock()
	if t, ok := s.diagTimers[p.TextDocument.URI]; ok {
		t.Stop()
		delete(s.diagTimers, p.TextDocument.URI)
	}
	s.ws.Close(p.TextDocument.URI)
	delete(s.kernelByURI, p.TextDocument.URI)
	s.mu.Unlock()

	_ = s.transport.SendNotification("textDocument/publishDiagnostics", lsp.PublishDiagnosticsParams{
		URI:         p.TextDocument.URI,
		Diagnostics: []lsp.Diagnostic{},
	})
}

func (s *Server) scheduleDiagnostics(ctx context.Context, uri string) {
	s.mu.Lock()
	if t, ok := s.diagTimers[uri]; ok {
		t.Stop()
	}
	delay := time.Duration(s.opts.DebounceMS) * time.Millisecond
	s.diagTimers[uri] = time.AfterFunc(delay, func() {
		s.runDiagnosticsNow(ctx, uri)
	})
	s.mu.Unlock()
}

func (s *Server) runDiagnosticsNow(ctx context.Context, uri string) {
	if s.stubs != nil && s.stubs.IsStubURI(uri) {
		_ = s.transport.SendNotification("textDocument/publishDiagnostics", lsp.PublishDiagnosticsParams{
			URI:         uri,
			Diagnostics: []lsp.Diagnostic{},
		})
		return
	}
	s.mu.RLock()
	doc, ok := s.ws.Docs[uri]
	if !ok {
		s.mu.RUnlock()
		return
	}
	// Snapshot workspace view for compiler check
	wsSnap := &analysis.Workspace{
		RootDir:  s.ws.RootDir,
		Manifest: s.ws.Manifest,
		Docs:     make(map[string]*analysis.Document, len(s.ws.Docs)),
	}
	for k, v := range s.ws.Docs {
		wsSnap.Docs[k] = v
	}
	s.mu.RUnlock()

	res := s.runner.Check(ctx, wsSnap, doc)

	// Append lightweight value-semantics lint warnings (e.g. bare `sort(xs)` / `append(xs, v)`)
	if diags, exists := res.DiagnosticsByURI[uri]; exists {
		res.DiagnosticsByURI[uri] = append(diags, computeValueSemanticsLints(doc)...)
	}

	shouldRefresh := false
	var reqID int
	if res.Kernel != nil {
		s.mu.Lock()
		prev := s.kernelByURI[uri]
		changed := prev == nil || prev.RawIR != res.Kernel.RawIR
		s.kernelByURI[uri] = res.Kernel
		if changed && s.inlayHintsOn && s.inlayRefresh {
			shouldRefresh = true
			s.nextServerReqID++
			reqID = s.nextServerReqID
		}
		s.mu.Unlock()
	}

	for diagURI, diags := range res.DiagnosticsByURI {
		if diagURI == "" {
			continue
		}
		if diags == nil {
			diags = []lsp.Diagnostic{}
		}
		_ = s.transport.SendNotification("textDocument/publishDiagnostics", lsp.PublishDiagnosticsParams{
			URI:         diagURI,
			Diagnostics: diags,
		})
	}

	if shouldRefresh {
		idRaw, _ := json.Marshal(fmt.Sprintf("ritchie-ls-refresh-%d", reqID))
		go func() {
			_ = s.transport.SendNotificationWithID(idRaw, "workspace/inlayHint/refresh", json.RawMessage("null"))
		}()
	}
}

// computeValueSemanticsLints warns when pure array/string/dict functions are called
// as bare statements (discarding the returned copy).
func computeValueSemanticsLints(doc *analysis.Document) []lsp.Diagnostic {
	pureMutators := map[string]bool{
		"append": true, "insert": true, "removeAt": true, "concat": true,
		"reverse": true, "sort": true, "remove": true,
		"replace": true, "trim": true, "toUpper": true, "toLower": true,
	}
	var out []lsp.Diagnostic
	toks := doc.AST.Tokens
	prevLine := -1
	stmtStart := true
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == parser.TokNewline || t.Kind == parser.TokComment {
			continue
		}
		if t.Line != prevLine {
			stmtStart = true
		}
		if stmtStart && t.Kind == parser.TokIdent && pureMutators[t.Text] {
			next, _ := analysis.NextNonTrivia(toks, i)
			if next.Kind == parser.TokLParen {
				out = append(out, lsp.Diagnostic{
					Range:    doc.LineIndex.RangeFromOffsets(t.Start, t.End),
					Severity: lsp.DiagnosticSeverityWarning,
					Code:     "ritchie-ls.discarded-value",
					Source:   "ritchie-ls",
					Message:  fmt.Sprintf("`%s(...)` returns a new value and does not mutate its argument in place. Assign the result back (e.g. `xs = %s(...)`).", t.Text, t.Text),
				})
			}
		}
		prevLine = t.Line
		stmtStart = (t.Kind == parser.TokSemicolon || t.Kind == parser.TokLBrace)
	}
	return out
}

// Unused import guard helper
var _ = strings.TrimSpace

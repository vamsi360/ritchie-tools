package server_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/lsp"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/server"
)

type testClient struct {
	t         *testing.T
	transport *lsp.Transport
	nextID    int
	diagsCh   chan lsp.PublishDiagnosticsParams
	respCh    map[int]chan *lsp.RPCMessage
	closeFn   func()
}

func startTestServer(t *testing.T) *testClient {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	srv := server.New(c2sR, s2cW, server.Options{
		RitchieBin: "ritchie",
		InlayHints: true,
		DebounceMS: 20,
		StubsDir:   t.TempDir(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_ = srv.Serve(ctx)
	}()

	tc := &testClient{
		t:         t,
		transport: lsp.NewTransport(s2cR, c2sW),
		diagsCh:   make(chan lsp.PublishDiagnosticsParams, 16),
		respCh:    make(map[int]chan *lsp.RPCMessage),
		closeFn: func() {
			cancel()
			_ = c2sW.Close()
			_ = s2cR.Close()
		},
	}

	// Reader goroutine dispatching responses & notifications
	go func() {
		for {
			msg, err := tc.transport.ReadMessage()
			if err != nil {
				return
			}
			if msg.Method == "textDocument/publishDiagnostics" {
				var p lsp.PublishDiagnosticsParams
				if json.Unmarshal(msg.Params, &p) == nil {
					tc.diagsCh <- p
				}
				continue
			}
			if len(msg.ID) > 0 {
				var id int
				if json.Unmarshal(msg.ID, &id) == nil {
					if ch, ok := tc.respCh[id]; ok {
						ch <- msg
					}
				}
			}
		}
	}()

	t.Cleanup(tc.closeFn)
	return tc
}

func (tc *testClient) request(method string, params any) json.RawMessage {
	tc.t.Helper()
	tc.nextID++
	id := tc.nextID
	ch := make(chan *lsp.RPCMessage, 1)
	tc.respCh[id] = ch

	rawParams, err := json.Marshal(params)
	if err != nil {
		tc.t.Fatalf("marshal params: %v", err)
	}
	idRaw, _ := json.Marshal(id)
	// Write request manually via SendNotification-like framing
	type reqEnvelope struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	_ = idRaw
	// Reuse transport SendResponse? No, write proper request via custom helper:
	if err := tc.sendReq(id, method, rawParams); err != nil {
		tc.t.Fatalf("send request %s: %v", method, err)
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			tc.t.Fatalf("LSP error for %s: %d %s", method, resp.Error.Code, resp.Error.Message)
		}
		b, _ := json.Marshal(resp.Result)
		return b
	case <-time.After(5 * time.Second):
		tc.t.Fatalf("timeout waiting for response to %s", method)
		return nil
	}
}

func (tc *testClient) requestExpectError(method string, params any) *lsp.RPCError {
	tc.t.Helper()
	tc.nextID++
	id := tc.nextID
	ch := make(chan *lsp.RPCMessage, 1)
	tc.respCh[id] = ch

	rawParams, _ := json.Marshal(params)
	if err := tc.sendReq(id, method, rawParams); err != nil {
		tc.t.Fatalf("send request %s: %v", method, err)
	}
	select {
	case resp := <-ch:
		return resp.Error
	case <-time.After(5 * time.Second):
		tc.t.Fatalf("timeout waiting for error response to %s", method)
		return nil
	}
}

func (tc *testClient) sendReq(id int, method string, params json.RawMessage) error {
	idRaw, _ := json.Marshal(id)
	// Use a dedicated notification/request writer on transport
	return tc.transport.SendNotificationWithID(idRaw, method, params)
}

func (tc *testClient) notify(method string, params any) {
	tc.t.Helper()
	if err := tc.transport.SendNotification(method, params); err != nil {
		tc.t.Fatalf("notify %s: %v", method, err)
	}
}

func (tc *testClient) waitDiagnostics() lsp.PublishDiagnosticsParams {
	tc.t.Helper()
	select {
	case d := <-tc.diagsCh:
		return d
	case <-time.After(5 * time.Second):
		tc.t.Fatalf("timeout waiting for publishDiagnostics")
		return lsp.PublishDiagnosticsParams{}
	}
}

func TestCatalogEndToEnd(t *testing.T) {
	catalogPath, err := filepath.Abs(filepath.Join("..", "..", "..", "catalog.ri"))
	if err != nil {
		t.Fatalf("abs path: %v", err)
	}
	contentBytes, err := os.ReadFile(catalogPath)
	if err != nil {
		t.Fatalf("read catalog.ri: %v", err)
	}
	content := string(contentBytes)
	uri := lsp.PathToURI(catalogPath)

	tc := startTestServer(t)

	// 1. Initialize
	initRaw := tc.request("initialize", lsp.InitializeParams{
		RootURI: lsp.PathToURI(filepath.Dir(catalogPath)),
	})
	var initRes lsp.InitializeResult
	if err := json.Unmarshal(initRaw, &initRes); err != nil {
		t.Fatalf("unmarshal initialize: %v", err)
	}
	if !initRes.Capabilities.HoverProvider || !initRes.Capabilities.InlayHintProvider {
		t.Fatalf("expected hover and inlayHint capabilities, got %+v", initRes.Capabilities)
	}
	tc.notify("initialized", struct{}{})

	// 2. Open catalog.ri -> expect clean 0 diagnostics
	tc.notify("textDocument/didOpen", lsp.DidOpenTextDocumentParams{
		TextDocument: lsp.TextDocumentItem{
			URI:        uri,
			LanguageID: "ritchie",
			Version:    1,
			Text:       content,
		},
	})
	diags := tc.waitDiagnostics()
	if len(diags.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics for valid catalog.ri, got: %+v", diags.Diagnostics)
	}

	// 3. Hover on `tea` inside f-string on line 17 (0-based) -> Decimal tea + future<Decimal>!
	hoverRaw := tc.request("textDocument/hover", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     lsp.Position{Line: 17, Character: 20}, // `tea` in `print(f"total {tea + scone + cake}")`
	})
	var hov lsp.Hover
	if err := json.Unmarshal(hoverRaw, &hov); err != nil {
		t.Fatalf("unmarshal hover: %v", err)
	}
	if !strings.Contains(hov.Contents.Value, "Decimal tea") || !strings.Contains(hov.Contents.Value, "future<Decimal>") {
		t.Fatalf("expected hover on tea to include Decimal tea and future<Decimal>, got:\n%s", hov.Contents.Value)
	}

	// Hover on `@Catalog.price` call on line 14 (0-based)
	hoverPriceRaw := tc.request("textDocument/hover", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     lsp.Position{Line: 14, Character: 20}, // `price`
	})
	var hovPrice lsp.Hover
	_ = json.Unmarshal(hoverPriceRaw, &hovPrice)
	if !strings.Contains(hovPrice.Contents.Value, "@Catalog.price(String item) -> Decimal | Missing!") {
		t.Fatalf("expected service method signature on hover, got:\n%s", hovPrice.Contents.Value)
	}

	// 4. Go to definition on `price` in `@Catalog.price("tea")` (line 14, col 20) -> line 3 (0-based)
	defRaw := tc.request("textDocument/definition", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     lsp.Position{Line: 14, Character: 20},
	})
	var defLoc lsp.Location
	if err := json.Unmarshal(defRaw, &defLoc); err != nil {
		t.Fatalf("unmarshal definition: %v", err)
	}
	if defLoc.Range.Start.Line != 3 {
		t.Fatalf("expected @Catalog.price definition on line 3, got line %d", defLoc.Range.Start.Line)
	}

	// 5. Find references on `tea` -> 3 occurrences (decl, assign, f-string)
	refRaw := tc.request("textDocument/references", lsp.ReferenceParams{
		TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     lsp.Position{Line: 11, Character: 11},
		},
		Context: lsp.ReferenceContext{IncludeDeclaration: true},
	})
	var refs []lsp.Location
	_ = json.Unmarshal(refRaw, &refs)
	if len(refs) != 3 {
		t.Fatalf("expected 3 references to tea, got %d: %+v", len(refs), refs)
	}

	// 6. Document symbols -> Missing!, @Catalog, @Catalog.price, main
	symRaw := tc.request("textDocument/documentSymbol", lsp.DocumentSymbolParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
	})
	var syms []lsp.DocumentSymbol
	_ = json.Unmarshal(symRaw, &syms)
	if len(syms) != 4 {
		t.Fatalf("expected 4 document symbols, got %d: %+v", len(syms), syms)
	}

	// 7. Inlay hints -> 3 `⚡ send ` hints + 1 `⏳ wait(tea, scone, cake)` hint!
	hintRaw := tc.request("textDocument/inlayHint", lsp.InlayHintParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Range:        lsp.Range{Start: lsp.Position{Line: 0}, End: lsp.Position{Line: 25}},
	})
	var hints []lsp.InlayHint
	_ = json.Unmarshal(hintRaw, &hints)
	sendCount, waitCount := 0, 0
	for _, h := range hints {
		if strings.Contains(h.Label, "send") {
			sendCount++
		}
		if strings.Contains(h.Label, "wait(") && strings.Contains(h.Label, "tea") {
			waitCount++
		}
	}
	if sendCount != 3 || waitCount != 1 {
		t.Fatalf("expected 3 send hints and 1 wait hint, got send=%d wait=%d: %+v", sendCount, waitCount, hints)
	}

	// 8. Signature help inside `@Catalog.price("tea")` (line 14, col 26)
	sigRaw := tc.request("textDocument/signatureHelp", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     lsp.Position{Line: 14, Character: 26},
	})
	var sig lsp.SignatureHelp
	_ = json.Unmarshal(sigRaw, &sig)
	if len(sig.Signatures) != 1 || !strings.Contains(sig.Signatures[0].Label, "@Catalog.price(String item)") {
		t.Fatalf("unexpected signature help: %+v", sig)
	}

	// 9. Semantic tokens
	stRaw := tc.request("textDocument/semanticTokens/full", lsp.SemanticTokensParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
	})
	var st lsp.SemanticTokens
	_ = json.Unmarshal(stRaw, &st)
	if len(st.Data) == 0 || len(st.Data)%5 != 0 {
		t.Fatalf("expected non-empty semantic tokens divisible by 5, got len=%d", len(st.Data))
	}

	// 10. Completions for `@Catalog.`, `r::Clock.`, `prices.`, `handle `
	compTest := content + "\nhelper() {\n  @Catalog.\n  r::Clock.\n  [String: Decimal] prices = [:]\n  prices.\n}\n"
	tc.notify("textDocument/didChange", lsp.DidChangeTextDocumentParams{
		TextDocument:   lsp.VersionedTextDocumentIdentifier{URI: uri, Version: 2},
		ContentChanges: []lsp.TextDocumentContentChangeEvent{{Text: compTest}},
	})
	_ = tc.waitDiagnostics()

	lines := strings.Split(compTest, "\n")
	findLine := func(needle string) int {
		for i, l := range lines {
			if strings.TrimSpace(l) == needle {
				return i
			}
		}
		t.Fatalf("line %q not found", needle)
		return -1
	}

	// @Catalog. -> price
	lCat := findLine("@Catalog.")
	compRaw := tc.request("textDocument/completion", lsp.CompletionParams{
		TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     lsp.Position{Line: lCat, Character: len(lines[lCat])},
		},
	})
	var cl lsp.CompletionList
	_ = json.Unmarshal(compRaw, &cl)
	foundPrice := false
	for _, it := range cl.Items {
		if it.Label == "price" {
			foundPrice = true
		}
	}
	if !foundPrice {
		t.Fatalf("expected `price` completion after `@Catalog.`, got: %+v", cl.Items)
	}

	// r::Clock. -> sleep, time
	lClock := findLine("r::Clock.")
	compRaw = tc.request("textDocument/completion", lsp.CompletionParams{
		TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     lsp.Position{Line: lClock, Character: len(lines[lClock])},
		},
	})
	cl = lsp.CompletionList{}
	_ = json.Unmarshal(compRaw, &cl)
	if len(cl.Items) < 2 {
		t.Fatalf("expected sleep & time completions after r::Clock., got: %+v", cl.Items)
	}

	// prices. -> get
	lPrices := findLine("prices.")
	compRaw = tc.request("textDocument/completion", lsp.CompletionParams{
		TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     lsp.Position{Line: lPrices, Character: len(lines[lPrices])},
		},
	})
	cl = lsp.CompletionList{}
	_ = json.Unmarshal(compRaw, &cl)
	foundGet := false
	for _, it := range cl.Items {
		if it.Label == "get" {
			foundGet = true
		}
	}
	if !foundGet {
		t.Fatalf("expected `get` completion after `prices.`, got: %+v", cl.Items)
	}

	// 11. Diagnostics + Quick Fixes on bad Ritchie code
	badCode := "main() {\n  Int N = 1\n  print(N)\n}\n"
	tc.notify("textDocument/didChange", lsp.DidChangeTextDocumentParams{
		TextDocument:   lsp.VersionedTextDocumentIdentifier{URI: uri, Version: 3},
		ContentChanges: []lsp.TextDocumentContentChangeEvent{{Text: badCode}},
	})
	badDiags := tc.waitDiagnostics()
	if len(badDiags.Diagnostics) == 0 || badDiags.Diagnostics[0].Code != "name.unexpected-class" {
		t.Fatalf("expected name.unexpected-class diagnostic, got: %+v", badDiags.Diagnostics)
	}
	caRaw := tc.request("textDocument/codeAction", lsp.CodeActionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Range:        badDiags.Diagnostics[0].Range,
		Context:      lsp.CodeActionContext{Diagnostics: badDiags.Diagnostics},
	})
	var actions []lsp.CodeAction
	_ = json.Unmarshal(caRaw, &actions)
	if len(actions) == 0 || !strings.Contains(actions[0].Title, "Rename `N` to `n`") {
		t.Fatalf("expected quick fix to rename N to n, got: %+v", actions)
	}

	// 12. Rename validation rejects invalid Ritchie identifier class
	tc.notify("textDocument/didChange", lsp.DidChangeTextDocumentParams{
		TextDocument:   lsp.VersionedTextDocumentIdentifier{URI: uri, Version: 4},
		ContentChanges: []lsp.TextDocumentContentChangeEvent{{Text: content}},
	})
	_ = tc.waitDiagnostics()

	rpcErr := tc.requestExpectError("textDocument/rename", lsp.RenameParams{
		TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     lsp.Position{Line: 11, Character: 11}, // `tea`
		},
		NewName: "Tea", // invalid! local var must start lowercase
	})
	if rpcErr == nil {
		t.Fatalf("expected rename to reject uppercase local var `Tea`")
	}

	renameRaw := tc.request("textDocument/rename", lsp.RenameParams{
		TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     lsp.Position{Line: 11, Character: 11}, // `tea`
		},
		NewName: "greenTea",
	})
	var edit lsp.WorkspaceEdit
	_ = json.Unmarshal(renameRaw, &edit)
	if len(edit.Changes[uri]) != 3 {
		t.Fatalf("expected 3 rename edits for tea -> greenTea, got %d", len(edit.Changes[uri]))
	}

	// 13. Go-to-Definition on built-ins in catalog.ri (`print`, `Decimal`, `has`, `r::Clock`, `r::Clock.sleep`)
	checkBuiltinDef := func(name string, pos lsp.Position, wantFileSuffix string) lsp.Location {
		t.Helper()
		raw := tc.request("textDocument/definition", lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     pos,
		})
		var loc lsp.Location
		if err := json.Unmarshal(raw, &loc); err != nil {
			t.Fatalf("unmarshal def for %s: %v", name, err)
		}
		if !strings.HasSuffix(loc.URI, wantFileSuffix) {
			t.Fatalf("expected %s definition in *%s, got %+v", name, wantFileSuffix, loc)
		}
		// Verify materialized stub file exists on disk and is readable
		p := lsp.URIToPath(loc.URI)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("stub file %s not readable: %v", p, err)
		}
		li := lsp.NewLineIndex(string(data))
		lineText := li.LineText(loc.Range.Start.Line)
		if !strings.Contains(lineText, name) {
			t.Fatalf("expected stub line for %s to contain %q, got %q", name, name, lineText)
		}
		return loc
	}

	// Line 11: `  Decimal tea, scone, cake` -> `Decimal` at col 4
	decimalLoc := checkBuiltinDef("Decimal", lsp.Position{Line: 11, Character: 4}, "/builtin.ri")
	// Line 17: `    print(f"total {tea + scone + cake}")` -> `print` at col 6
	checkBuiltinDef("print", lsp.Position{Line: 17, Character: 6}, "/builtin.ri")
	// Line 6: `  if has(prices, item) { return prices[item] }` -> `has` at col 6
	checkBuiltinDef("has", lsp.Position{Line: 6, Character: 6}, "/builtin.ri")
	// Line 4: `  r::Clock.sleep(50ms)` -> `Clock` at col 7, `sleep` at col 13
	checkBuiltinDef("Clock", lsp.Position{Line: 4, Character: 7}, "/r.ri")
	checkBuiltinDef("sleep", lsp.Position{Line: 4, Character: 13}, "/r.ri")

	// 14. Go-to-Type-Definition on `tea` (line 17, col 20) -> jumps to `Decimal` in builtin.ri!
	typeDefRaw := tc.request("textDocument/typeDefinition", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     lsp.Position{Line: 17, Character: 20},
	})
	var typeDefLoc lsp.Location
	if err := json.Unmarshal(typeDefRaw, &typeDefLoc); err != nil {
		t.Fatalf("unmarshal typeDefinition: %v", err)
	}
	if typeDefLoc.URI != decimalLoc.URI || typeDefLoc.Range.Start.Line != decimalLoc.Range.Start.Line {
		t.Fatalf("expected typeDefinition(tea) == Decimal stub %+v, got %+v", decimalLoc, typeDefLoc)
	}

	// 15. Opening builtin.ri stub produces 0 diagnostics (compiler skipped for stub files)
	stubBytes, _ := os.ReadFile(lsp.URIToPath(decimalLoc.URI))
	tc.notify("textDocument/didOpen", lsp.DidOpenTextDocumentParams{
		TextDocument: lsp.TextDocumentItem{
			URI:        decimalLoc.URI,
			LanguageID: "ritchie",
			Version:    1,
			Text:       string(stubBytes),
		},
	})
	stubDiags := tc.waitDiagnostics()
	if len(stubDiags.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics when opening stub builtin.ri, got: %+v", stubDiags.Diagnostics)
	}
}

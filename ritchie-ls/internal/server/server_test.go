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
			if msg.Method == "workspace/inlayHint/refresh" && len(msg.ID) > 0 {
				id := msg.ID
				go func() {
					_ = tc.transport.SendResponse(id, nil)
				}()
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

func findTokenPos(t *testing.T, content, lineNeedle, tokenNeedle string) lsp.Position {
	t.Helper()
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if strings.Contains(line, lineNeedle) {
			col := strings.Index(line, tokenNeedle)
			if col < 0 {
				t.Fatalf("token %q not found on line %d (%q)", tokenNeedle, i, line)
			}
			return lsp.Position{Line: i, Character: col}
		}
	}
	t.Fatalf("line containing %q not found", lineNeedle)
	return lsp.Position{}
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

	// 3. Hover on `tea` inside f-string -> Decimal tea + future<Decimal>!
	teaInTotalPos := findTokenPos(t, content, `print(f"total`, "tea")
	hoverRaw := tc.request("textDocument/hover", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     teaInTotalPos,
	})
	var hov lsp.Hover
	if err := json.Unmarshal(hoverRaw, &hov); err != nil {
		t.Fatalf("unmarshal hover: %v", err)
	}
	if !strings.Contains(hov.Contents.Value, "Decimal tea") || !strings.Contains(hov.Contents.Value, "future<Decimal>") {
		t.Fatalf("expected hover on tea to include Decimal tea and future<Decimal>, got:\n%s", hov.Contents.Value)
	}

	// Hover on `@Catalog.price` call
	priceCallPos := findTokenPos(t, content, `@Catalog.price("tea")`, "price")
	hoverPriceRaw := tc.request("textDocument/hover", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     priceCallPos,
	})
	var hovPrice lsp.Hover
	_ = json.Unmarshal(hoverPriceRaw, &hovPrice)
	if !strings.Contains(hovPrice.Contents.Value, "@Catalog.price(String item) -> Decimal | Missing!") {
		t.Fatalf("expected service method signature on hover, got:\n%s", hovPrice.Contents.Value)
	}

	// 4. Go to definition on `price` in `@Catalog.price("tea")` -> `@Catalog.price` decl line
	priceDeclPos := findTokenPos(t, content, `@Catalog.price(String item)`, "price")
	defRaw := tc.request("textDocument/definition", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     priceCallPos,
	})
	var defLoc lsp.Location
	if err := json.Unmarshal(defRaw, &defLoc); err != nil {
		t.Fatalf("unmarshal definition: %v", err)
	}
	if defLoc.Range.Start.Line != priceDeclPos.Line {
		t.Fatalf("expected @Catalog.price definition on line %d, got line %d", priceDeclPos.Line, defLoc.Range.Start.Line)
	}

	// 5. Find references on `tea` -> 3 occurrences (decl, assign, f-string)
	teaDeclPos := findTokenPos(t, content, `Decimal tea, scone, cake`, "tea")
	refRaw := tc.request("textDocument/references", lsp.ReferenceParams{
		TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     teaDeclPos,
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

	// 7. Inlay hints -> 3 `⚡ send ` hints + wait hints matching catalog.ri's barriers
	hintRaw := tc.request("textDocument/inlayHint", lsp.InlayHintParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Range:        lsp.Range{Start: lsp.Position{Line: 0}, End: lsp.Position{Line: 30}},
	})
	var hints []lsp.InlayHint
	_ = json.Unmarshal(hintRaw, &hints)
	sendCount := 0
	waitByLine := make(map[int]string)
	for _, h := range hints {
		if strings.Contains(h.Label, "send") {
			sendCount++
		}
		if strings.Contains(h.Label, "wait(") {
			waitByLine[h.Position.Line] = h.Label
		}
	}
	if sendCount != 3 {
		t.Fatalf("expected 3 send hints, got %d: %+v", sendCount, hints)
	}
	if strings.Contains(content, `print("tea is computed")`) {
		printTeaLine := findTokenPos(t, content, `print("tea is computed")`, "print").Line
		printTotalLine := findTokenPos(t, content, `print(f"total`, "print").Line
		if waitByLine[printTeaLine] != "⏳ wait(tea)" {
			t.Fatalf("expected `⏳ wait(tea)` on line %d (`print(\"tea is computed\")`), got %q (all hints: %+v)", printTeaLine, waitByLine[printTeaLine], hints)
		}
		if waitByLine[printTotalLine] != "⏳ wait(scone, cake)" {
			t.Fatalf("expected `⏳ wait(scone, cake)` on line %d (`print(f\"total ...\")`), got %q (all hints: %+v)", printTotalLine, waitByLine[printTotalLine], hints)
		}
		if len(waitByLine) != 2 {
			t.Fatalf("expected exactly 2 wait hints, got %d: %+v", len(waitByLine), waitByLine)
		}
	} else {
		printTotalLine := findTokenPos(t, content, `print(f"total`, "print").Line
		if waitByLine[printTotalLine] != "⏳ wait(tea, scone, cake)" {
			t.Fatalf("expected `⏳ wait(tea, scone, cake)` on line %d, got %q (all hints: %+v)", printTotalLine, waitByLine[printTotalLine], hints)
		}
	}

	// 8. Signature help inside `@Catalog.price("tea")`
	sigPos := findTokenPos(t, content, `@Catalog.price("tea")`, `"tea"`)
	sigRaw := tc.request("textDocument/signatureHelp", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     sigPos,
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
			Position:     teaDeclPos, // `tea`
		},
		NewName: "Tea", // invalid! local var must start lowercase
	})
	if rpcErr == nil {
		t.Fatalf("expected rename to reject uppercase local var `Tea`")
	}

	renameRaw := tc.request("textDocument/rename", lsp.RenameParams{
		TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri},
			Position:     teaDeclPos, // `tea`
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

	decimalLoc := checkBuiltinDef("Decimal", findTokenPos(t, content, `Decimal tea, scone, cake`, "Decimal"), "/builtin.ri")
	checkBuiltinDef("print", findTokenPos(t, content, `print(f"total`, "print"), "/builtin.ri")
	checkBuiltinDef("has", findTokenPos(t, content, `if has(prices, item)`, "has"), "/builtin.ri")
	checkBuiltinDef("Clock", findTokenPos(t, content, `r::Clock.sleep(50ms)`, "Clock"), "/r.ri")
	checkBuiltinDef("sleep", findTokenPos(t, content, `r::Clock.sleep(50ms)`, "sleep"), "/r.ri")

	// 14. Go-to-Type-Definition on `tea` -> jumps to `Decimal` in builtin.ri!
	typeDefRaw := tc.request("textDocument/typeDefinition", lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri},
		Position:     teaInTotalPos,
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

func TestConcurrencyInlayHints(t *testing.T) {
	type lineExpect struct {
		lineNeedle string
		wantSend   bool
		wantWait   string // e.g. "⏳ wait(tea)", or "" for none
	}

	cases := []struct {
		name      string
		src       string
		wantTotal int // total number of hints (send + wait)
		checks    []lineExpect
	}{
		{
			name: "catalog_print_barrier_after_tea",
			src: `Missing! { String item }
@Catalog {}
@Catalog.price(String item) -> Decimal | Missing! {
    r::Clock.sleep(50ms)
    [String: Decimal] prices = ["tea": 3.50, "cake": 4.25]
    if has(prices, item) { return prices[item] }
    return Missing! { item: item }
}
main() {
    Decimal tea, scone, cake
    {
        tea = @Catalog.price("tea")
        print("tea is computed")
        scone = @Catalog.price("scone")
        cake = @Catalog.price("cake")
        print(f"total {tea + scone + cake}")
    } handle Missing! => 0.00
}
`,
			wantTotal: 5,
			checks: []lineExpect{
				{lineNeedle: `tea = @Catalog.price("tea")`, wantSend: true},
				{lineNeedle: `print("tea is computed")`, wantWait: "⏳ wait(tea)"},
				{lineNeedle: `scone = @Catalog.price("scone")`, wantSend: true},
				{lineNeedle: `cake = @Catalog.price("cake")`, wantSend: true},
				{lineNeedle: `print(f"total`, wantWait: "⏳ wait(scone, cake)"},
			},
		},
		{
			name: "catalog_all_concurrent",
			src: `Missing! { String item }
@Catalog {}
@Catalog.price(String item) -> Decimal | Missing! {
    r::Clock.sleep(50ms)
    [String: Decimal] prices = ["tea": 3.50, "cake": 4.25]
    if has(prices, item) { return prices[item] }
    return Missing! { item: item }
}
main() {
    Decimal tea, scone, cake
    {
        tea = @Catalog.price("tea")
        scone = @Catalog.price("scone")
        cake = @Catalog.price("cake")
        print(f"total {tea + scone + cake}")
    } handle Missing! => 0.00
}
`,
			wantTotal: 4,
			checks: []lineExpect{
				{lineNeedle: `tea = @Catalog.price("tea")`, wantSend: true},
				{lineNeedle: `scone = @Catalog.price("scone")`, wantSend: true},
				{lineNeedle: `cake = @Catalog.price("cake")`, wantSend: true},
				{lineNeedle: `print(f"total`, wantWait: "⏳ wait(tea, scone, cake)"},
			},
		},
		{
			name: "inline_futures_and_expr_waits",
			src: `@Svc {}
@Svc.get(Int x) -> Int { r::Clock.sleep(10ms); return x }
main() {
    Int a = @Svc.get(1)
    Int b = @Svc.get(2)
    Int c = a + 10
    Int d = @Svc.get(3)
    Int e = b + d + c
    print(e)
}
`,
			wantTotal: 5,
			checks: []lineExpect{
				{lineNeedle: `Int a = @Svc.get(1)`, wantSend: true},
				{lineNeedle: `Int b = @Svc.get(2)`, wantSend: true},
				{lineNeedle: `Int c = a + 10`, wantWait: "⏳ wait(a)"},
				{lineNeedle: `Int d = @Svc.get(3)`, wantSend: true},
				{lineNeedle: `Int e = b + d + c`, wantWait: "⏳ wait(b, d)"},
				{lineNeedle: `print(e)`, wantWait: ""},
			},
		},
		{
			name: "sleep_and_print_barriers",
			src: `@Svc {}
@Svc.get(Int x) -> Int { r::Clock.sleep(10ms); return x }
main() {
    print("start")
    Int a = @Svc.get(1)
    print("after a")
    Int b = @Svc.get(2)
    r::Clock.sleep(5ms)
    Int c = @Svc.get(3)
    print(a + b + c)
}
`,
			wantTotal: 6,
			checks: []lineExpect{
				{lineNeedle: `print("start")`, wantWait: ""},
				{lineNeedle: `Int a = @Svc.get(1)`, wantSend: true},
				{lineNeedle: `print("after a")`, wantWait: "⏳ wait(a)"},
				{lineNeedle: `Int b = @Svc.get(2)`, wantSend: true},
				{lineNeedle: `r::Clock.sleep(5ms)`, wantWait: "⏳ wait(b)"},
				{lineNeedle: `Int c = @Svc.get(3)`, wantSend: true},
				{lineNeedle: `print(a + b + c)`, wantWait: "⏳ wait(c)"},
			},
		},
		{
			name: "fifo_wait_b_before_a",
			src: `@Svc {}
@Svc.get(Int x) -> Int { r::Clock.sleep(10ms); return x }
main() {
    Int a = @Svc.get(1)
    Int b = @Svc.get(2)
    Int x = b + 1
    Int y = a + 1
    print(x + y)
}
`,
			wantTotal: 3,
			checks: []lineExpect{
				{lineNeedle: `Int a = @Svc.get(1)`, wantSend: true},
				{lineNeedle: `Int b = @Svc.get(2)`, wantSend: true},
				{lineNeedle: `Int x = b + 1`, wantWait: "⏳ wait(a, b)"},
				{lineNeedle: `Int y = a + 1`, wantWait: ""},
				{lineNeedle: `print(x + y)`, wantWait: ""},
			},
		},
		{
			name: "send_with_wait_on_same_line",
			src: `@Gauge {}
@Gauge.level(Int id) -> Int { r::Clock.sleep(10ms); return id }
@Gauge.trend(Int lv) -> Int { r::Clock.sleep(10ms); return lv * 2 }
reading(Int id) -> Int {
    Int lv = @Gauge.level(id)
    Int tr = @Gauge.trend(lv)
    return lv + tr
}
main() {
    print(reading(1))
}
`,
			wantTotal: 4,
			checks: []lineExpect{
				{lineNeedle: `Int lv = @Gauge.level(id)`, wantSend: true},
				{lineNeedle: `Int tr = @Gauge.trend(lv)`, wantSend: true, wantWait: "⏳ wait(lv)"},
				{lineNeedle: `return lv + tr`, wantWait: "⏳ wait(tr)"},
			},
		},
		{
			name: "duplicate_identical_print_statements",
			src: `@Svc {}
@Svc.get(Int x) -> Int { r::Clock.sleep(10ms); return x }
main() {
    print("step")
    Int a = @Svc.get(1)
    print("step")
    Int b = @Svc.get(2)
    print("step")
    print(a + b)
}
`,
			wantTotal: 4,
		},
		{
			name: "array_of_futures_in_loop",
			src: `@Svc {}
@Svc.get(Int x) -> Int { r::Clock.sleep(10ms); return x }
main() {
    Int[] xs = []
    for i in range(3) {
        xs = append(xs, @Svc.get(i))
    }
    print(count(xs))
    print(xs[0] + xs[1] + xs[2])
}
`,
			wantTotal: 2,
			checks: []lineExpect{
				{lineNeedle: `xs = append(xs, @Svc.get(i))`, wantSend: true},
				{lineNeedle: `print(count(xs))`, wantWait: "⏳ wait(xs)"},
				{lineNeedle: `print(xs[0] + xs[1] + xs[2])`, wantWait: ""},
			},
		},
		{
			name: "fn_value_barrier",
			src: `@Svc {}
@Svc.get(Int x) -> Int { r::Clock.sleep(10ms); return x }
main() {
    (Int) -> Int f = x => x + 1
    Int a = @Svc.get(1)
    Int y = f(2)
    Int b = @Svc.get(3)
    print(a + b + y)
}
`,
			wantTotal: 4,
			checks: []lineExpect{
				{lineNeedle: `Int a = @Svc.get(1)`, wantSend: true},
				{lineNeedle: `Int y = f(2)`, wantWait: "⏳ wait(a)"},
				{lineNeedle: `Int b = @Svc.get(3)`, wantSend: true},
				{lineNeedle: `print(a + b + y)`, wantWait: "⏳ wait(b)"},
			},
		},
		{
			name: "if_else_branches",
			src: `@Svc {}
@Svc.get(Int x) -> Int { r::Clock.sleep(10ms); return x }
main() {
    Int a = @Svc.get(1)
    Int b = @Svc.get(2)
    if a > 0 {
        Int c = @Svc.get(3)
        print(c)
    } else {
        Int d = @Svc.get(4)
        print(d)
    }
    print(b)
}
`,
			wantTotal: 7,
			checks: []lineExpect{
				{lineNeedle: `Int a = @Svc.get(1)`, wantSend: true},
				{lineNeedle: `Int b = @Svc.get(2)`, wantSend: true},
				{lineNeedle: `if a > 0 {`, wantWait: "⏳ wait(a)"},
				{lineNeedle: `Int c = @Svc.get(3)`, wantSend: true},
				{lineNeedle: `print(c)`, wantWait: "⏳ wait(b, c)"},
				{lineNeedle: `Int d = @Svc.get(4)`, wantSend: true},
				{lineNeedle: `print(d)`, wantWait: "⏳ wait(b, d)"},
				{lineNeedle: `print(b)`, wantWait: ""},
			},
		},
		{
			name: "discarded_sends_and_two_funcs",
			src: `@Svc {}
@Svc.ping(Int x) { r::Clock.sleep(10ms) }
helper() {
    @Svc.ping(1)
    @Svc.ping(2)
    print("done")
}
main() {
    helper()
}
`,
			wantTotal: 3,
			checks: []lineExpect{
				{lineNeedle: `@Svc.ping(1)`, wantSend: true},
				{lineNeedle: `@Svc.ping(2)`, wantSend: true},
				{lineNeedle: `print("done")`, wantWait: "⏳ wait(@Svc.ping)"},
			},
		},
		{
			name: "effectful_handle_waits_for_prior_send",
			src: `Bad! {}
@Svc {}
@Svc.get(Int x) -> Int | Bad! {
    r::Clock.sleep(10ms)
    if x < 0 { return Bad! }
    return x
}
main() {
    Int x = @Svc.get(1) handle Bad! => 0
    Int a = @Svc.get(2) handle Bad! => { print("err"); resume 0 }
    print(x + a)
}
`,
			wantTotal: 2,
			checks: []lineExpect{
				{lineNeedle: `Int x = @Svc.get(1)`, wantSend: true},
				{lineNeedle: `Int a = @Svc.get(2)`, wantSend: false, wantWait: "⏳ wait(x)"},
				{lineNeedle: `print(x + a)`, wantWait: ""},
			},
		},
	}

	tmpDir := t.TempDir()
	tc := startTestServer(t)
	tc.request("initialize", lsp.InitializeParams{
		RootURI:      lsp.PathToURI(tmpDir),
		Capabilities: json.RawMessage(`{"workspace":{"inlayHint":{"refreshSupport":true}}}`),
	})
	tc.notify("initialized", struct{}{})

	for idx, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			filePath := filepath.Join(tmpDir, c.name+".ri")
			uri := lsp.PathToURI(filePath)
			tc.notify("textDocument/didOpen", lsp.DidOpenTextDocumentParams{
				TextDocument: lsp.TextDocumentItem{
					URI:        uri,
					LanguageID: "ritchie",
					Version:    idx + 1,
					Text:       c.src,
				},
			})
			diags := tc.waitDiagnostics()
			if len(diags.Diagnostics) != 0 {
				t.Fatalf("expected 0 diagnostics, got: %+v", diags.Diagnostics)
			}

			lines := strings.Split(c.src, "\n")
			hintRaw := tc.request("textDocument/inlayHint", lsp.InlayHintParams{
				TextDocument: lsp.TextDocumentIdentifier{URI: uri},
				Range:        lsp.Range{Start: lsp.Position{Line: 0}, End: lsp.Position{Line: len(lines)}},
			})
			var hints []lsp.InlayHint
			if err := json.Unmarshal(hintRaw, &hints); err != nil {
				t.Fatalf("unmarshal hints: %v", err)
			}

			if len(hints) != c.wantTotal {
				t.Fatalf("expected %d total hints, got %d: %+v", c.wantTotal, len(hints), hints)
			}

			sendLines := make(map[int]bool)
			waitLines := make(map[int]string)
			for _, h := range hints {
				if strings.Contains(h.Label, "send") {
					sendLines[h.Position.Line] = true
				}
				if strings.Contains(h.Label, "wait(") {
					waitLines[h.Position.Line] = h.Label
				}
			}

			for _, chk := range c.checks {
				line := findTokenPos(t, c.src, chk.lineNeedle, chk.lineNeedle).Line
				if sendLines[line] != chk.wantSend {
					t.Errorf("line %d (%q): send hint=%v, want %v (all hints: %+v)", line, chk.lineNeedle, sendLines[line], chk.wantSend, hints)
				}
				if waitLines[line] != chk.wantWait {
					t.Errorf("line %d (%q): wait hint=%q, want %q (all hints: %+v)", line, chk.lineNeedle, waitLines[line], chk.wantWait, hints)
				}
			}

			// Extra check for duplicate_identical_print_statements:
			// line 3 (`print("step")` before send) has no wait; line 5 has wait(a); line 7 has wait(b).
			if c.name == "duplicate_identical_print_statements" {
				if waitLines[3] != "" {
					t.Errorf("first print(\"step\") before send should have no wait, got %q", waitLines[3])
				}
				if waitLines[5] != "⏳ wait(a)" {
					t.Errorf("second print(\"step\") should have `⏳ wait(a)`, got %q", waitLines[5])
				}
				if waitLines[7] != "⏳ wait(b)" {
					t.Errorf("third print(\"step\") should have `⏳ wait(b)`, got %q", waitLines[7])
				}
			}
		})
	}
}

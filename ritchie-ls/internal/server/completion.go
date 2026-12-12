package server

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/analysis"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/lsp"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/parser"
)

func (s *Server) handleCompletion(raw json.RawMessage) (*lsp.CompletionList, error) {
	var p lsp.CompletionParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	doc, ok := s.ws.Docs[p.TextDocument.URI]
	if !ok {
		return &lsp.CompletionList{Items: []lsp.CompletionItem{}}, nil
	}

	offset := doc.LineIndex.PositionToOffset(p.Position)
	lineText := doc.LineIndex.LineText(p.Position.Line)
	// Extract text before cursor on current line (byte-safe clamp)
	lineStart := doc.LineIndex.PositionToOffset(lsp.Position{Line: p.Position.Line, Character: 0})
	prefixLine := ""
	if offset >= lineStart && offset <= len(doc.Text) {
		prefixLine = doc.Text[lineStart:offset]
	}
	_ = lineText

	var items []lsp.CompletionItem

	// 1. After `mod::` -> stdlib or cross-module published symbols
	if modName, ok := extractModulePrefix(prefixLine); ok {
		items = s.completeModuleMembers(modName)
		return &lsp.CompletionList{IsIncomplete: false, Items: items}, nil
	}

	// 2. After `expr.` -> service methods, static methods, instance fields/methods, enum members
	if recvExpr, ok := extractDotReceiver(prefixLine); ok {
		items = s.completeDotMembers(doc, offset, recvExpr)
		return &lsp.CompletionList{IsIncomplete: false, Items: items}, nil
	}

	// 3. After `@` -> services in scope
	if strings.HasSuffix(strings.TrimRight(prefixLine, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_"), "@") {
		items = s.completeServices(doc)
		return &lsp.CompletionList{IsIncomplete: false, Items: items}, nil
	}

	// 4. Error context: after `handle ` or `| ` in return signature
	if isErrorContractContext(prefixLine) {
		// In `-> T | ...`, catalog errors are disallowed by Ritchie!
		items = s.completeErrors(doc, false)
		return &lsp.CompletionList{IsIncomplete: false, Items: items}, nil
	}
	if isHandleContext(prefixLine) {
		items = s.completeErrors(doc, true)
		return &lsp.CompletionList{IsIncomplete: false, Items: items}, nil
	}

	// 5. General scope completion: locals, module decls, builtins, types, keywords, modules
	items = s.completeGeneral(doc, offset)
	return &lsp.CompletionList{IsIncomplete: false, Items: items}, nil
}

func extractModulePrefix(before string) (string, bool) {
	trimmed := strings.TrimRight(before, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_@!")
	if !strings.HasSuffix(trimmed, "::") {
		return "", false
	}
	head := trimmed[:len(trimmed)-2]
	i := len(head)
	for i > 0 && isIdentByte(head[i-1]) {
		i--
	}
	mod := head[i:]
	if mod == "" {
		return "", false
	}
	return mod, true
}

func extractDotReceiver(before string) (string, bool) {
	trimmed := strings.TrimRight(before, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_")
	if !strings.HasSuffix(trimmed, ".") {
		return "", false
	}
	head := trimmed[:len(trimmed)-1]
	i := len(head)
	for i > 0 && (isIdentByte(head[i-1]) || head[i-1] == '@' || head[i-1] == ':') {
		i--
	}
	recv := head[i:]
	if recv == "" {
		return "", false
	}
	return recv, true
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isErrorContractContext(before string) bool {
	return strings.Contains(before, "->") && strings.Contains(before, "|") && !strings.Contains(before, "{")
}

func isHandleContext(before string) bool {
	t := strings.TrimSpace(before)
	return strings.HasSuffix(t, "handle") || strings.Contains(t, "handle ")
}

func (s *Server) completeModuleMembers(modName string) []lsp.CompletionItem {
	var items []lsp.CompletionItem
	if std, ok := analysis.StdlibModuleMembers[modName]; ok {
		for _, b := range std {
			items = append(items, builtinToCompletion(b))
		}
		return items
	}
	for _, entry := range s.ws.PublishedDeclsInModule(modName) {
		d := entry.Decl
		if d.Receiver != "" {
			continue
		}
		items = append(items, declToCompletion(d))
	}
	return items
}

func (s *Server) completeDotMembers(doc *analysis.Document, offset int, recv string) []lsp.CompletionItem {
	var items []lsp.CompletionItem
	seen := make(map[string]bool)
	add := func(it lsp.CompletionItem) {
		if !seen[it.Label] {
			seen[it.Label] = true
			items = append(items, it)
		}
	}

	// Qualified receiver: r::Clock., r::Random., stock::@Depot., stock::Item.
	if mod, sym, ok := strings.Cut(recv, "::"); ok {
		for _, b := range analysis.TypeStaticMethods[recv] {
			add(builtinToCompletion(b))
		}
		for _, entry := range s.ws.PublishedDeclsInModule(mod) {
			d := entry.Decl
			if d.Receiver == sym {
				add(callableMethodCompletion(d))
			}
		}
		return items
	}

	// Service methods: @Catalog.
	if strings.HasPrefix(recv, "@") {
		for _, entry := range s.ws.AllDeclsInModule(doc) {
			d := entry.Decl
			if d.Kind == parser.DeclServiceMethod && d.Receiver == recv {
				add(callableMethodCompletion(d))
			}
		}
		return items
	}

	// Type static methods or enum members: Int., DateTime., Figure., Point.
	if recv[0] >= 'A' && recv[0] <= 'Z' {
		for _, b := range analysis.TypeStaticMethods[recv] {
			add(builtinToCompletion(b))
		}
		for _, entry := range s.ws.AllDeclsInModule(doc) {
			d := entry.Decl
			if d.Kind == parser.DeclMethod && d.Receiver == recv {
				add(callableMethodCompletion(d))
			}
			if d.Kind == parser.DeclEnum && d.Name == recv {
				for _, em := range d.EnumMembers {
					add(lsp.CompletionItem{
						Label:  em.Name,
						Kind:   lsp.CompletionItemKindEnumMember,
						Detail: recv + "." + em.Name,
					})
				}
			}
		}
		return items
	}

	// Local variable or `self` instance members
	recvTok := parser.Token{Kind: parser.TokIdent, Text: recv}
	if recv == "self" {
		recvTok.Kind = parser.TokKeyword
	}
	recvType := strings.TrimSuffix(s.resolveReceiverType(doc, offset, recvTok), "?")
	if recvType == "" {
		return items
	}

	if strings.HasPrefix(recvType, "[") && strings.Contains(recvType, ":") {
		for _, b := range analysis.TypeInstanceMethods["Map"] {
			add(builtinToCompletion(b))
		}
	}
	for _, b := range analysis.TypeInstanceMethods[recvType] {
		add(builtinToCompletion(b))
	}
	for _, b := range analysis.TypeFields[recvType] {
		add(builtinToCompletion(b))
	}
	for _, entry := range s.ws.AllDeclsInModule(doc) {
		d := entry.Decl
		if (d.Kind == parser.DeclStruct || d.Kind == parser.DeclError) && d.Name == recvType {
			for _, f := range d.Fields {
				add(lsp.CompletionItem{
					Label:  f.Name,
					Kind:   lsp.CompletionItemKindField,
					Detail: f.Type,
				})
			}
		}
		if d.Kind == parser.DeclMethod && d.Receiver == recvType {
			add(callableMethodCompletion(d))
		}
	}
	return items
}

func (s *Server) completeServices(doc *analysis.Document) []lsp.CompletionItem {
	var items []lsp.CompletionItem
	for _, entry := range s.ws.AllDeclsInModule(doc) {
		if entry.Decl.Kind == parser.DeclService {
			it := declToCompletion(entry.Decl)
			// Strip leading '@' from InsertText since user already typed '@'
			it.InsertText = strings.TrimPrefix(entry.Decl.Name, "@")
			items = append(items, it)
		}
	}
	return items
}

func (s *Server) completeErrors(doc *analysis.Document, includeCatalog bool) []lsp.CompletionItem {
	var items []lsp.CompletionItem
	for _, entry := range s.ws.AllDeclsInModule(doc) {
		if entry.Decl.Kind == parser.DeclError {
			items = append(items, declToCompletion(entry.Decl))
		}
	}
	if includeCatalog {
		for _, k := range analysis.SortedKeys(analysis.CatalogErrors) {
			items = append(items, builtinToCompletion(analysis.CatalogErrors[k]))
		}
	}
	return items
}

func (s *Server) completeGeneral(doc *analysis.Document, offset int) []lsp.CompletionItem {
	var items []lsp.CompletionItem
	seen := make(map[string]bool)
	add := func(it lsp.CompletionItem) {
		if !seen[it.Label] {
			seen[it.Label] = true
			items = append(items, it)
		}
	}

	// 1. Visible locals & params (highest priority)
	for _, lv := range analysis.VisibleLocals(doc, offset) {
		add(lsp.CompletionItem{
			Label:    lv.Name,
			Kind:     lsp.CompletionItemKindVariable,
			Detail:   lv.Type,
			SortText: "0_" + lv.Name,
		})
	}

	// 2. Module declarations
	for _, entry := range s.ws.AllDeclsInModule(doc) {
		d := entry.Decl
		if d.Receiver != "" {
			continue
		}
		it := declToCompletion(d)
		it.SortText = "1_" + it.Label
		add(it)
	}

	// 3. Builtin functions
	for _, k := range analysis.SortedKeys(analysis.BuiltinFunctions) {
		it := builtinToCompletion(analysis.BuiltinFunctions[k])
		it.SortText = "2_" + it.Label
		add(it)
	}

	// 4. Builtin types & stdlib `r`
	for _, k := range analysis.SortedKeys(analysis.BuiltinTypes) {
		it := builtinToCompletion(analysis.BuiltinTypes[k])
		it.SortText = "3_" + it.Label
		add(it)
	}
	add(lsp.CompletionItem{
		Label:         "r",
		Kind:          lsp.CompletionItemKindModule,
		Detail:        "standard library module (r::Clock, r::Random)",
		InsertText:    "r::",
		SortText:      "3_r",
	})
	if s.ws.Manifest != nil {
		for _, mod := range analysis.SortedKeys(s.ws.Manifest.Modules) {
			if mod != doc.Module {
				add(lsp.CompletionItem{
					Label:      mod,
					Kind:       lsp.CompletionItemKindModule,
					Detail:     "project module",
					InsertText: mod + "::",
					SortText:   "3_" + mod,
				})
			}
		}
	}

	// 5. Catalog errors
	for _, k := range analysis.SortedKeys(analysis.CatalogErrors) {
		it := builtinToCompletion(analysis.CatalogErrors[k])
		it.SortText = "4_" + it.Label
		add(it)
	}

	// 6. Common keywords
	for _, kw := range []string{"if", "else", "match", "case", "any", "for", "in", "return", "break", "continue", "handle", "resume", "and", "or", "not", "true", "false", "none", "self"} {
		add(lsp.CompletionItem{
			Label:    kw,
			Kind:     lsp.CompletionItemKindKeyword,
			SortText: "5_" + kw,
		})
	}
	return items
}

func declToCompletion(d *parser.Decl) lsp.CompletionItem {
	kind := lsp.CompletionItemKindFunction
	switch d.Kind {
	case parser.DeclService:
		kind = lsp.CompletionItemKindInterface
	case parser.DeclServiceMethod, parser.DeclMethod:
		kind = lsp.CompletionItemKindMethod
	case parser.DeclStruct, parser.DeclTypeAlias:
		kind = lsp.CompletionItemKindStruct
	case parser.DeclEnum:
		kind = lsp.CompletionItemKindEnum
	case parser.DeclError:
		kind = lsp.CompletionItemKindEvent
	case parser.DeclConstant:
		kind = lsp.CompletionItemKindConstant
	}
	it := lsp.CompletionItem{
		Label:  d.Name,
		Kind:   kind,
		Detail: analysis.FormatDeclSignature(d),
	}
	if d.Doc != "" {
		it.Documentation = &lsp.MarkupContent{Kind: "markdown", Value: d.Doc}
	}
	if d.Kind == parser.DeclFunction {
		it.InsertText = buildCallableSnippet(d.Name, d.Params)
		it.InsertTextFormat = lsp.InsertTextFormatSnippet
	}
	return it
}

func callableMethodCompletion(d *parser.Decl) lsp.CompletionItem {
	it := lsp.CompletionItem{
		Label:            d.Name,
		Kind:             lsp.CompletionItemKindMethod,
		Detail:           analysis.FormatDeclSignature(d),
		InsertText:       buildCallableSnippet(d.Name, d.Params),
		InsertTextFormat: lsp.InsertTextFormatSnippet,
	}
	if d.Doc != "" {
		it.Documentation = &lsp.MarkupContent{Kind: "markdown", Value: d.Doc}
	}
	return it
}

func buildCallableSnippet(name string, params []parser.Param) string {
	if len(params) == 0 {
		return name + "()"
	}
	var parts []string
	for i, p := range params {
		parts = append(parts, fmt.Sprintf("${%d:%s}", i+1, p.Name))
	}
	return fmt.Sprintf("%s(%s)", name, strings.Join(parts, ", "))
}

func builtinToCompletion(b analysis.BuiltinItem) lsp.CompletionItem {
	kind := lsp.CompletionItemKindFunction
	switch b.Kind {
	case "type":
		kind = lsp.CompletionItemKindStruct
	case "method":
		kind = lsp.CompletionItemKindMethod
	case "error":
		kind = lsp.CompletionItemKindEvent
	}
	it := lsp.CompletionItem{
		Label:  b.Name,
		Kind:   kind,
		Detail: b.Signature,
	}
	if b.Doc != "" {
		it.Documentation = &lsp.MarkupContent{Kind: "markdown", Value: b.Doc}
	}
	if b.InsertText != "" {
		it.InsertText = b.InsertText
		it.InsertTextFormat = lsp.InsertTextFormatSnippet
	}
	return it
}

// ------------------------------------------------------------------
// Signature Help
// ------------------------------------------------------------------

func (s *Server) handleSignatureHelp(raw json.RawMessage) (*lsp.SignatureHelp, error) {
	var p lsp.TextDocumentPositionParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	doc, ok := s.ws.Docs[p.TextDocument.URI]
	if !ok {
		return nil, nil
	}
	offset := doc.LineIndex.PositionToOffset(p.Position)

	// Walk backward in tokens to find enclosing '(' and count commas at depth 0
	toks := doc.AST.Tokens
	tokIdx := len(toks) - 1
	for i, t := range toks {
		if t.Start >= offset {
			tokIdx = i - 1
			break
		}
	}
	depth := 0
	activeParam := 0
	openParenIdx := -1
	for i := tokIdx; i >= 0; i-- {
		k := toks[i].Kind
		if k == parser.TokRParen {
			depth++
		} else if k == parser.TokLParen {
			if depth == 0 {
				openParenIdx = i
				break
			}
			depth--
		} else if k == parser.TokComma && depth == 0 {
			activeParam++
		}
	}
	if openParenIdx < 1 {
		return nil, nil
	}

	callee, calleeIdx := analysis.PrevNonTrivia(toks, openParenIdx)
	if callee.Kind != parser.TokIdent {
		return nil, nil
	}
	prev, prevIdx := analysis.PrevNonTrivia(toks, calleeIdx)

	// Check member call: `@Catalog.price(`, `r::Clock.sleep(`, `Point.shift(`
	if prev.Kind == parser.TokDot {
		recv, recvIdx := analysis.PrevNonTrivia(toks, prevIdx)
		// r::Clock.sleep
		if recvIdx >= 2 {
			p1, p1Idx := analysis.PrevNonTrivia(toks, recvIdx)
			if p1.Kind == parser.TokColonColon {
				modTok, _ := analysis.PrevNonTrivia(toks, p1Idx)
				qual := modTok.Text + "::" + recv.Text
				for _, b := range analysis.TypeStaticMethods[qual] {
					if b.Name == callee.Text {
						return builtinSignatureHelp(b, activeParam), nil
					}
				}
			}
		}
		for _, b := range analysis.TypeStaticMethods[recv.Text] {
			if b.Name == callee.Text {
				return builtinSignatureHelp(b, activeParam), nil
			}
		}
		for _, entry := range s.ws.AllDeclsInModule(doc) {
			d := entry.Decl
			if d.Receiver == recv.Text && d.Name == callee.Text {
				return declSignatureHelp(d, activeParam), nil
			}
		}
	}

	// Free function in module
	for _, entry := range s.ws.AllDeclsInModule(doc) {
		if entry.Decl.Kind == parser.DeclFunction && entry.Decl.Name == callee.Text {
			return declSignatureHelp(entry.Decl, activeParam), nil
		}
	}
	// Builtin free function
	if b, ok := analysis.BuiltinFunctions[callee.Text]; ok {
		return builtinSignatureHelp(b, activeParam), nil
	}
	return nil, nil
}

func declSignatureHelp(d *parser.Decl, active int) *lsp.SignatureHelp {
	var params []lsp.ParameterInformation
	for _, p := range d.Params {
		lbl := p.Type + " " + p.Name
		if p.DefaultText != "" {
			lbl += " = " + p.DefaultText
		}
		params = append(params, lsp.ParameterInformation{Label: lbl})
	}
	if active >= len(params) && len(params) > 0 {
		active = len(params) - 1
	}
	sig := lsp.SignatureInformation{
		Label:      analysis.FormatDeclSignature(d),
		Parameters: params,
	}
	if d.Doc != "" {
		sig.Documentation = &lsp.MarkupContent{Kind: "markdown", Value: d.Doc}
	}
	return &lsp.SignatureHelp{
		Signatures:      []lsp.SignatureInformation{sig},
		ActiveSignature: 0,
		ActiveParameter: active,
	}
}

func builtinSignatureHelp(b analysis.BuiltinItem, active int) *lsp.SignatureHelp {
	var params []lsp.ParameterInformation
	for _, p := range b.Params {
		params = append(params, lsp.ParameterInformation{Label: p})
	}
	if active >= len(params) && len(params) > 0 {
		active = len(params) - 1
	}
	return &lsp.SignatureHelp{
		Signatures: []lsp.SignatureInformation{{
			Label:         b.Signature,
			Documentation: &lsp.MarkupContent{Kind: "markdown", Value: b.Doc},
			Parameters:    params,
		}},
		ActiveSignature: 0,
		ActiveParameter: active,
	}
}

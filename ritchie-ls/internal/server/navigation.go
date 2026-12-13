package server

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/analysis"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/lsp"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/parser"
)

func (s *Server) handleHover(raw json.RawMessage) (*lsp.Hover, error) {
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
	tok, idx := analysis.TokenAt(doc, offset)
	if idx < 0 || tok.Kind == parser.TokEOF {
		return nil, nil
	}

	rng := doc.LineIndex.RangeFromOffsets(tok.Start, tok.End)
	prev, prevIdx := analysis.PrevNonTrivia(doc.AST.Tokens, idx)
	kernel := s.kernelByURI[doc.URI]

	// 1. Member access: X.member (e.g. @Catalog.price, r::Clock.sleep, prices.get, p.shift, Figure.CIRCLE)
	if prev.Kind == parser.TokDot {
		recv, recvIdx := analysis.PrevNonTrivia(doc.AST.Tokens, prevIdx)
		if h := s.hoverMember(doc, offset, recv, recvIdx, tok); h != nil {
			h.Range = &rng
			return h, nil
		}
	}

	// 2. Qualified symbol: mod::Name (e.g. r::Clock, stock::Item, stock::@Depot)
	if prev.Kind == parser.TokColonColon {
		modTok, _ := analysis.PrevNonTrivia(doc.AST.Tokens, prevIdx)
		if modTok.Kind == parser.TokIdent {
			if h := s.hoverQualified(modTok.Text, tok.Text); h != nil {
				h.Range = &rng
				return h, nil
			}
		}
	}

	// 3. Local variable / parameter / loop var / handle binding
	if tok.Kind == parser.TokIdent {
		if lv := analysis.ResolveLocal(doc, offset, tok.Text); lv != nil {
			kindLabel := "local"
			if lv.IsParam {
				kindLabel = "parameter"
			} else if lv.IsLoopVar {
				kindLabel = "loop variable"
			} else if lv.IsBinding {
				kindLabel = "error binding"
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "```ritchie\n%s %s\n```\n*(%s)*", lv.Type, lv.Name, kindLabel)
			if kernel != nil {
				futures := kernel.Futures
				sendTargets := kernel.SendTargets
				waitVars := kernel.WaitVars
				if enc := analysis.EnclosingDecl(doc, offset); enc != nil {
					if kf := kernel.FuncFor(enc.FullName, filepath.Base(doc.Path)); kf != nil {
						futures = kf.Futures
						sendTargets = kf.SendTargets
						waitVars = kf.WaitVars
					}
				}
				if futType, ok := futures[lv.Name]; ok {
					fmt.Fprintf(&sb, "\n\n⚡ **Async Future**: lowered to `%s`", futType)
					if target, ok := sendTargets[lv.Name]; ok {
						fmt.Fprintf(&sb, " via `send %s`", target)
					}
					if waitVars[lv.Name] {
						sb.WriteString(" (awaited at first use or barrier)")
					}
				}
			}
			return &lsp.Hover{
				Contents: lsp.MarkupContent{Kind: "markdown", Value: sb.String()},
				Range:    &rng,
			}, nil
		}
	}

	// 4. Module declarations (services, errors, structs, enums, functions, constants, aliases)
	for _, entry := range s.ws.AllDeclsInModule(doc) {
		d := entry.Decl
		if d.Name == tok.Text && d.Receiver == "" {
			return &lsp.Hover{
				Contents: lsp.MarkupContent{Kind: "markdown", Value: formatDeclHover(d)},
				Range:    &rng,
			}, nil
		}
	}

	// 5. Builtin free functions, types, and catalog errors
	if b, ok := analysis.BuiltinFunctions[tok.Text]; ok {
		return &lsp.Hover{Contents: formatBuiltinHover(b), Range: &rng}, nil
	}
	if b, ok := analysis.BuiltinTypes[tok.Text]; ok {
		return &lsp.Hover{Contents: formatBuiltinHover(b), Range: &rng}, nil
	}
	if b, ok := analysis.CatalogErrors[tok.Text]; ok {
		return &lsp.Hover{Contents: formatBuiltinHover(b), Range: &rng}, nil
	}

	return nil, nil
}

func (s *Server) hoverMember(doc *analysis.Document, offset int, recv parser.Token, recvIdx int, member parser.Token) *lsp.Hover {
	// Check `r::Clock.sleep` / `mod::Type.method`
	if recvIdx >= 2 {
		p1, p1Idx := analysis.PrevNonTrivia(doc.AST.Tokens, recvIdx)
		if p1.Kind == parser.TokColonColon {
			modTok, _ := analysis.PrevNonTrivia(doc.AST.Tokens, p1Idx)
			if modTok.Kind == parser.TokIdent {
				qual := modTok.Text + "::" + recv.Text
				for _, m := range analysis.TypeStaticMethods[qual] {
					if m.Name == member.Text {
						return &lsp.Hover{Contents: formatBuiltinHover(m)}
					}
				}
				// Cross-module published method
				for _, entry := range s.ws.PublishedDeclsInModule(modTok.Text) {
					if entry.Decl.Receiver == recv.Text && entry.Decl.Name == member.Text {
						return &lsp.Hover{Contents: lsp.MarkupContent{Kind: "markdown", Value: formatDeclHover(entry.Decl)}}
					}
				}
			}
		}
	}

	// Service method: `@Catalog.price`
	if recv.Kind == parser.TokServiceIdent {
		for _, entry := range s.ws.AllDeclsInModule(doc) {
			if entry.Decl.Kind == parser.DeclServiceMethod && entry.Decl.Receiver == recv.Text && entry.Decl.Name == member.Text {
				return &lsp.Hover{Contents: lsp.MarkupContent{Kind: "markdown", Value: formatDeclHover(entry.Decl)}}
			}
		}
	}

	// Static method or enum variant on a type: `Point.origin`, `Int.fromString`, `Figure.CIRCLE`
	if recv.Kind == parser.TokTypeIdent {
		for _, m := range analysis.TypeStaticMethods[recv.Text] {
			if m.Name == member.Text {
				return &lsp.Hover{Contents: formatBuiltinHover(m)}
			}
		}
		for _, entry := range s.ws.AllDeclsInModule(doc) {
			if entry.Decl.Kind == parser.DeclMethod && entry.Decl.Receiver == recv.Text && entry.Decl.Name == member.Text {
				return &lsp.Hover{Contents: lsp.MarkupContent{Kind: "markdown", Value: formatDeclHover(entry.Decl)}}
			}
			if entry.Decl.Kind == parser.DeclEnum && entry.Decl.Name == recv.Text {
				for _, em := range entry.Decl.EnumMembers {
					if em.Name == member.Text {
						return &lsp.Hover{Contents: lsp.MarkupContent{
							Kind:  "markdown",
							Value: fmt.Sprintf("```ritchie\n%s.%s\n```\n*(enum member)*", recv.Text, em.Name),
						}}
					}
				}
			}
		}
	}

	// Instance field or method on a local variable (or `self`)
	recvType := s.resolveReceiverType(doc, offset, recv)
	if recvType != "" {
		baseType := strings.TrimSuffix(recvType, "?")
		if strings.HasPrefix(baseType, "[") && strings.Contains(baseType, ":") {
			for _, m := range analysis.TypeInstanceMethods["Map"] {
				if m.Name == member.Text {
					return &lsp.Hover{Contents: formatBuiltinHover(m)}
				}
			}
		}
		for _, m := range analysis.TypeInstanceMethods[baseType] {
			if m.Name == member.Text {
				return &lsp.Hover{Contents: formatBuiltinHover(m)}
			}
		}
		for _, f := range analysis.TypeFields[baseType] {
			if f.Name == member.Text {
				return &lsp.Hover{Contents: formatBuiltinHover(f)}
			}
		}
		for _, entry := range s.ws.AllDeclsInModule(doc) {
			d := entry.Decl
			if d.Kind == parser.DeclMethod && d.Receiver == baseType && d.Name == member.Text {
				return &lsp.Hover{Contents: lsp.MarkupContent{Kind: "markdown", Value: formatDeclHover(d)}}
			}
			if (d.Kind == parser.DeclStruct || d.Kind == parser.DeclError) && d.Name == baseType {
				for _, f := range d.Fields {
					if f.Name == member.Text {
						return &lsp.Hover{Contents: lsp.MarkupContent{
							Kind:  "markdown",
							Value: fmt.Sprintf("```ritchie\n%s %s.%s\n```\n*(field)*", f.Type, d.Name, f.Name),
						}}
					}
				}
			}
		}
	}
	return nil
}

func (s *Server) hoverQualified(modName, symName string) *lsp.Hover {
	if members, ok := analysis.StdlibModuleMembers[modName]; ok {
		for _, m := range members {
			if m.Name == symName {
				return &lsp.Hover{Contents: formatBuiltinHover(m)}
			}
		}
	}
	for _, entry := range s.ws.PublishedDeclsInModule(modName) {
		if entry.Decl.Name == symName && entry.Decl.Receiver == "" {
			return &lsp.Hover{Contents: lsp.MarkupContent{Kind: "markdown", Value: formatDeclHover(entry.Decl)}}
		}
	}
	return nil
}

func (s *Server) resolveReceiverType(doc *analysis.Document, offset int, recv parser.Token) string {
	if recv.Kind == parser.TokKeyword && recv.Text == "self" {
		if enc := analysis.EnclosingDecl(doc, offset); enc != nil {
			return enc.Receiver
		}
	}
	if recv.Kind == parser.TokIdent {
		if lv := analysis.ResolveLocal(doc, offset, recv.Text); lv != nil {
			return lv.Type
		}
	}
	if recv.Kind == parser.TokConstIdent {
		for _, e := range s.ws.AllDeclsInModule(doc) {
			if e.Decl.Kind == parser.DeclConstant && e.Decl.Name == recv.Text {
				return e.Decl.AliasType
			}
		}
	}
	return ""
}

func formatDeclHover(d *parser.Decl) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "```ritchie\n%s\n```", analysis.FormatDeclSignature(d))
	if d.Doc != "" {
		sb.WriteString("\n\n")
		sb.WriteString(d.Doc)
	}
	if d.Kind == parser.DeclServiceMethod {
		sb.WriteString("\n\n*(service method — calls run asynchronously as futures)*")
	}
	return sb.String()
}

func formatBuiltinHover(b analysis.BuiltinItem) lsp.MarkupContent {
	val := fmt.Sprintf("```ritchie\n%s\n```", b.Signature)
	if b.Doc != "" {
		val += "\n\n" + b.Doc
	}
	return lsp.MarkupContent{Kind: "markdown", Value: val}
}

// ------------------------------------------------------------------
// Go to Definition
// ------------------------------------------------------------------

func (s *Server) handleDefinition(raw json.RawMessage) (any, error) {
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
	tok, idx := analysis.TokenAt(doc, offset)
	if idx < 0 {
		return nil, nil
	}
	prev, prevIdx := analysis.PrevNonTrivia(doc.AST.Tokens, idx)

	// Member: @Catalog.price, Point.shift, Figure.CIRCLE, p.x, stock::@Depot.level, r::Clock.sleep, Decimal.fromInt, prices.get
	if prev.Kind == parser.TokDot {
		recv, recvIdx := analysis.PrevNonTrivia(doc.AST.Tokens, prevIdx)
		// Cross-module or stdlib: mod::Recv.member (e.g. r::Clock.sleep, stock::@Depot.level)
		if recvIdx >= 2 {
			p1, p1Idx := analysis.PrevNonTrivia(doc.AST.Tokens, recvIdx)
			if p1.Kind == parser.TokColonColon {
				modTok, _ := analysis.PrevNonTrivia(doc.AST.Tokens, p1Idx)
				for _, entry := range s.ws.PublishedDeclsInModule(modTok.Text) {
					if entry.Decl.Receiver == recv.Text && entry.Decl.Name == tok.Text {
						return declLocation(entry.Doc, entry.Decl.NameSpan), nil
					}
				}
				if loc, ok := s.stubs.Lookup(modTok.Text + "::" + recv.Text + "." + tok.Text); ok {
					return loc, nil
				}
			}
		}
		// Same module service/type method or enum member
		if recv.Kind == parser.TokServiceIdent || recv.Kind == parser.TokTypeIdent {
			for _, entry := range s.ws.AllDeclsInModule(doc) {
				d := entry.Decl
				if d.Receiver == recv.Text && d.Name == tok.Text {
					return declLocation(entry.Doc, d.NameSpan), nil
				}
				if d.Kind == parser.DeclEnum && d.Name == recv.Text {
					for _, em := range d.EnumMembers {
						if em.Name == tok.Text {
							return declLocation(entry.Doc, em.NameSpan), nil
						}
					}
				}
			}
			// Built-in static method / field (e.g. Decimal.fromInt, Int.fromString, DateTime.fromUnix)
			if loc, ok := s.stubs.Lookup(recv.Text + "." + tok.Text); ok {
				return loc, nil
			}
		}
		// Byte[].fromString
		if recv.Kind == parser.TokRBracket {
			if loc, ok := s.stubs.Lookup("Byte[]." + tok.Text); ok {
				return loc, nil
			}
		}
		// Instance field or method
		recvType := strings.TrimSuffix(s.resolveReceiverType(doc, offset, recv), "?")
		if recvType != "" {
			for _, entry := range s.ws.AllDeclsInModule(doc) {
				d := entry.Decl
				if d.Kind == parser.DeclMethod && d.Receiver == recvType && d.Name == tok.Text {
					return declLocation(entry.Doc, d.NameSpan), nil
				}
				if (d.Kind == parser.DeclStruct || d.Kind == parser.DeclError) && d.Name == recvType {
					for _, f := range d.Fields {
						if f.Name == tok.Text {
							return declLocation(entry.Doc, f.NameSpan), nil
						}
					}
				}
			}
			// Built-in instance method or field (e.g. prices.get, start.withOffset, err.history)
			if strings.HasPrefix(recvType, "[") && strings.Contains(recvType, ":") {
				if loc, ok := s.stubs.Lookup("Map." + tok.Text); ok {
					return loc, nil
				}
			}
			if loc, ok := s.stubs.Lookup(recvType + "." + tok.Text); ok {
				return loc, nil
			}
		}
	}

	// Qualified: mod::Symbol (e.g. r::Clock, r::Random, r::report, stock::Item)
	if prev.Kind == parser.TokColonColon {
		modTok, _ := analysis.PrevNonTrivia(doc.AST.Tokens, prevIdx)
		for _, entry := range s.ws.PublishedDeclsInModule(modTok.Text) {
			if entry.Decl.Name == tok.Text && entry.Decl.Receiver == "" {
				return declLocation(entry.Doc, entry.Decl.NameSpan), nil
			}
		}
		if loc, ok := s.stubs.Lookup(modTok.Text + "::" + tok.Text); ok {
			return loc, nil
		}
	}

	// Local variable / parameter
	if tok.Kind == parser.TokIdent {
		if lv := analysis.ResolveLocal(doc, offset, tok.Text); lv != nil {
			return declLocation(doc, lv.NameSpan), nil
		}
	}

	// Top-level declaration in module
	for _, entry := range s.ws.AllDeclsInModule(doc) {
		if entry.Decl.Name == tok.Text && entry.Decl.Receiver == "" {
			return declLocation(entry.Doc, entry.Decl.NameSpan), nil
		}
	}

	// Built-in types, free functions, and catalog errors (`Decimal`, `print`, `has`, `MissingKey!`, ...)
	if loc, ok := s.stubs.Lookup(tok.Text); ok {
		return loc, nil
	}
	return nil, nil
}

// ------------------------------------------------------------------
// Go to Type Definition
// ------------------------------------------------------------------

func (s *Server) handleTypeDefinition(raw json.RawMessage) (any, error) {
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
	tok, idx := analysis.TokenAt(doc, offset)
	if idx < 0 {
		return nil, nil
	}

	typeName := ""
	switch tok.Kind {
	case parser.TokIdent:
		if lv := analysis.ResolveLocal(doc, offset, tok.Text); lv != nil {
			typeName = lv.Type
		}
	case parser.TokConstIdent:
		for _, entry := range s.ws.AllDeclsInModule(doc) {
			if entry.Decl.Kind == parser.DeclConstant && entry.Decl.Name == tok.Text {
				typeName = entry.Decl.AliasType
				break
			}
		}
	case parser.TokTypeIdent, parser.TokErrorIdent:
		prev, prevIdx := analysis.PrevNonTrivia(doc.AST.Tokens, idx)
		if prev.Kind == parser.TokColonColon {
			modTok, _ := analysis.PrevNonTrivia(doc.AST.Tokens, prevIdx)
			typeName = modTok.Text + "::" + tok.Text
		} else {
			typeName = tok.Text
		}
	}

	if typeName == "" {
		return nil, nil
	}

	// Unwrap nullable / array suffixes to base named type (e.g. `Decimal?`, `Int[]`, `Byte[32]`)
	base := unwrapNamedType(typeName)
	if base == "" {
		return nil, nil
	}

	// Cross-module type: `mod::Type`
	if mod, sym, ok := strings.Cut(base, "::"); ok {
		for _, entry := range s.ws.PublishedDeclsInModule(mod) {
			if entry.Decl.Name == sym && entry.Decl.Receiver == "" {
				return declLocation(entry.Doc, entry.Decl.NameSpan), nil
			}
		}
		if loc, ok := s.stubs.Lookup(base); ok {
			return loc, nil
		}
		return nil, nil
	}

	// User type in module
	for _, entry := range s.ws.AllDeclsInModule(doc) {
		if entry.Decl.Name == base && entry.Decl.Receiver == "" {
			return declLocation(entry.Doc, entry.Decl.NameSpan), nil
		}
	}

	// Built-in stub type
	if loc, ok := s.stubs.Lookup(base); ok {
		return loc, nil
	}
	return nil, nil
}

func unwrapNamedType(t string) string {
	t = strings.TrimSpace(t)
	for strings.HasSuffix(t, "?") {
		t = strings.TrimSuffix(t, "?")
	}
	for strings.HasSuffix(t, "]") {
		open := strings.LastIndex(t, "[")
		if open <= 0 {
			break
		}
		t = t[:open]
	}
	// If it's a dictionary `[K: V]`, unwrap to the value type `V`
	if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
		if _, val, ok := strings.Cut(t[1:len(t)-1], ":"); ok {
			return unwrapNamedType(val)
		}
	}
	return strings.TrimSpace(t)
}

func declLocation(doc *analysis.Document, span parser.Span) lsp.Location {
	return lsp.Location{
		URI:   doc.URI,
		Range: doc.LineIndex.RangeFromOffsets(span.Start, span.End),
	}
}

// ------------------------------------------------------------------
// Find References
// ------------------------------------------------------------------

func (s *Server) handleReferences(raw json.RawMessage) ([]lsp.Location, error) {
	var p lsp.ReferenceParams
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
	tok, idx := analysis.TokenAt(doc, offset)
	if idx < 0 || !isSymbolToken(tok.Kind) {
		return nil, nil
	}

	// If local variable/param, search only inside its scope span in this doc.
	if tok.Kind == parser.TokIdent {
		prev, _ := analysis.PrevNonTrivia(doc.AST.Tokens, idx)
		if prev.Kind != parser.TokDot {
			if lv := analysis.ResolveLocal(doc, offset, tok.Text); lv != nil {
				return collectTokenRefsInSpan(doc, tok.Text, tok.Kind, lv.ScopeSpan, lv.NameSpan, p.Context.IncludeDeclaration), nil
			}
		}
	}

	// Otherwise search across workspace docs.
	var locs []lsp.Location
	for _, other := range s.ws.Docs {
		for i, t := range other.AST.Tokens {
			if t.Text == tok.Text && t.Kind == tok.Kind {
				_ = i
				locs = append(locs, declLocation(other, parser.Span{Start: t.Start, End: t.End}))
			}
		}
	}
	return locs, nil
}

func collectTokenRefsInSpan(doc *analysis.Document, name string, kind parser.TokenKind, scope, declSpan parser.Span, includeDecl bool) []lsp.Location {
	var locs []lsp.Location
	for i, t := range doc.AST.Tokens {
		if t.Start < scope.Start || t.End > scope.End {
			continue
		}
		if t.Text != name || t.Kind != kind {
			continue
		}
		prev, _ := analysis.PrevNonTrivia(doc.AST.Tokens, i)
		if prev.Kind == parser.TokDot {
			continue // member property, not local var
		}
		if !includeDecl && t.Start == declSpan.Start && t.End == declSpan.End {
			continue
		}
		locs = append(locs, declLocation(doc, parser.Span{Start: t.Start, End: t.End}))
	}
	return locs
}

func isSymbolToken(k parser.TokenKind) bool {
	switch k {
	case parser.TokIdent, parser.TokTypeIdent, parser.TokConstIdent, parser.TokServiceIdent, parser.TokErrorIdent:
		return true
	}
	return false
}

// ------------------------------------------------------------------
// Document Symbols & Workspace Symbols
// ------------------------------------------------------------------

func (s *Server) handleDocumentSymbol(raw json.RawMessage) ([]lsp.DocumentSymbol, error) {
	var p lsp.DocumentSymbolParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	doc, ok := s.ws.Docs[p.TextDocument.URI]
	if !ok {
		return []lsp.DocumentSymbol{}, nil
	}

	var syms []lsp.DocumentSymbol
	for _, d := range doc.AST.Decls {
		ds := lsp.DocumentSymbol{
			Name:           d.FullName,
			Detail:         analysis.FormatDeclSignature(d),
			Kind:           declToSymbolKind(d.Kind),
			Range:          doc.LineIndex.RangeFromOffsets(d.Span.Start, d.Span.End),
			SelectionRange: doc.LineIndex.RangeFromOffsets(d.NameSpan.Start, d.NameSpan.End),
		}
		for _, f := range d.Fields {
			ds.Children = append(ds.Children, lsp.DocumentSymbol{
				Name:           f.Name,
				Detail:         f.Type,
				Kind:           lsp.SymbolKindField,
				Range:          doc.LineIndex.RangeFromOffsets(f.Span.Start, f.Span.End),
				SelectionRange: doc.LineIndex.RangeFromOffsets(f.NameSpan.Start, f.NameSpan.End),
			})
		}
		for _, em := range d.EnumMembers {
			ds.Children = append(ds.Children, lsp.DocumentSymbol{
				Name:           em.Name,
				Kind:           lsp.SymbolKindEnumMember,
				Range:          doc.LineIndex.RangeFromOffsets(em.Span.Start, em.Span.End),
				SelectionRange: doc.LineIndex.RangeFromOffsets(em.NameSpan.Start, em.NameSpan.End),
			})
		}
		syms = append(syms, ds)
	}
	if syms == nil {
		syms = []lsp.DocumentSymbol{}
	}
	return syms, nil
}

func (s *Server) handleWorkspaceSymbol(raw json.RawMessage) ([]lsp.SymbolInformation, error) {
	var p lsp.WorkspaceSymbolParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	q := strings.ToLower(p.Query)
	var out []lsp.SymbolInformation
	for _, doc := range s.ws.Docs {
		for _, d := range doc.AST.Decls {
			if q == "" || strings.Contains(strings.ToLower(d.FullName), q) {
				out = append(out, lsp.SymbolInformation{
					Name:          d.FullName,
					Kind:          declToSymbolKind(d.Kind),
					Location:      declLocation(doc, d.NameSpan),
					ContainerName: doc.Module,
				})
			}
		}
	}
	if out == nil {
		out = []lsp.SymbolInformation{}
	}
	return out, nil
}

func declToSymbolKind(k parser.DeclKind) int {
	switch k {
	case parser.DeclService:
		return lsp.SymbolKindInterface
	case parser.DeclServiceMethod, parser.DeclMethod:
		return lsp.SymbolKindMethod
	case parser.DeclStruct:
		return lsp.SymbolKindStruct
	case parser.DeclEnum:
		return lsp.SymbolKindEnum
	case parser.DeclError:
		return lsp.SymbolKindClass
	case parser.DeclConstant:
		return lsp.SymbolKindConstant
	case parser.DeclTypeAlias:
		return lsp.SymbolKindStruct
	default:
		return lsp.SymbolKindFunction
	}
}

// ------------------------------------------------------------------
// Rename & PrepareRename (enforcing Ritchie naming rules!)
// ------------------------------------------------------------------

func (s *Server) handlePrepareRename(raw json.RawMessage) (*lsp.Range, error) {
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
	tok, idx := analysis.TokenAt(doc, offset)
	if idx < 0 || !isSymbolToken(tok.Kind) {
		return nil, nil
	}
	rng := doc.LineIndex.RangeFromOffsets(tok.Start, tok.End)
	return &rng, nil
}

func (s *Server) handleRename(raw json.RawMessage) (*lsp.WorkspaceEdit, error) {
	var p lsp.RenameParams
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
	tok, idx := analysis.TokenAt(doc, offset)
	if idx < 0 || !isSymbolToken(tok.Kind) {
		return nil, fmt.Errorf("cannot rename symbol at cursor")
	}
	if err := validateRenameTarget(tok.Kind, p.NewName); err != nil {
		return nil, err
	}

	changes := make(map[string][]lsp.TextEdit)
	// Local scoped rename
	if tok.Kind == parser.TokIdent {
		prev, _ := analysis.PrevNonTrivia(doc.AST.Tokens, idx)
		if prev.Kind != parser.TokDot {
			if lv := analysis.ResolveLocal(doc, offset, tok.Text); lv != nil {
				locs := collectTokenRefsInSpan(doc, tok.Text, tok.Kind, lv.ScopeSpan, lv.NameSpan, true)
				for _, loc := range locs {
					changes[loc.URI] = append(changes[loc.URI], lsp.TextEdit{Range: loc.Range, NewText: p.NewName})
				}
				return &lsp.WorkspaceEdit{Changes: changes}, nil
			}
		}
	}

	// Workspace rename
	for _, other := range s.ws.Docs {
		for _, t := range other.AST.Tokens {
			if t.Text == tok.Text && t.Kind == tok.Kind {
				changes[other.URI] = append(changes[other.URI], lsp.TextEdit{
					Range:   other.LineIndex.RangeFromOffsets(t.Start, t.End),
					NewText: p.NewName,
				})
			}
		}
	}
	return &lsp.WorkspaceEdit{Changes: changes}, nil
}

func validateRenameTarget(kind parser.TokenKind, newName string) error {
	if newName == "" {
		return fmt.Errorf("new name cannot be empty")
	}
	if parser.Keywords[newName] {
		return fmt.Errorf("%q is a Ritchie keyword", newName)
	}
	switch kind {
	case parser.TokIdent:
		if !(newName[0] >= 'a' && newName[0] <= 'z') && newName[0] != '_' {
			return fmt.Errorf("Ritchie value/function name %q must start with a lowercase letter or '_'", newName)
		}
	case parser.TokServiceIdent:
		if !strings.HasPrefix(newName, "@") || len(newName) < 3 {
			return fmt.Errorf("Ritchie service name %q must start with '@' followed by a PascalCase name", newName)
		}
	case parser.TokErrorIdent:
		if !strings.HasSuffix(newName, "!") || newName[0] < 'A' || newName[0] > 'Z' {
			return fmt.Errorf("Ritchie error type %q must be PascalCase ending with '!'", newName)
		}
	case parser.TokConstIdent:
		if len(newName) < 2 || strings.ToUpper(newName) != newName {
			return fmt.Errorf("Ritchie constant %q must be ALL_CAPS with at least 2 characters", newName)
		}
	}
	return nil
}

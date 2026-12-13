package server

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/analysis"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/compiler"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/lsp"
	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/parser"
)

// SemanticTokensLegend defines token types/modifiers negotiated with Emacs Eglot / lsp-mode.
var SemanticTokensLegend = lsp.SemanticTokensLegend{
	TokenTypes: []string{
		"namespace", // 0: r::, stock::
		"type",      // 1: Decimal, String, Point
		"class",     // 2: Error! types (Missing!)
		"enum",      // 3: Enum names
		"interface", // 4: @Service (@Catalog)
		"enumMember",// 5: CIRCLE, SQUARE
		"function",  // 6: free functions
		"method",    // 7: @Catalog.price, Point.shift, r::Clock.sleep
		"parameter", // 8: parameters
		"variable",  // 9: locals
		"property",  // 10: struct/error fields
		"keyword",   // 11: keywords
		"string",    // 12: strings
		"number",    // 13: ints, floats, durations
		"comment",   // 14: comments
		"operator",  // 15: operators
	},
	TokenModifiers: []string{
		"declaration",    // bit 0 (1)
		"readonly",       // bit 1 (2): constants
		"async",          // bit 2 (4): futures / service calls!
		"defaultLibrary", // bit 3 (8): builtins / stdlib
	},
}

const (
	stNamespace  = 0
	stType       = 1
	stClass      = 2
	stEnum       = 3
	stInterface  = 4
	stEnumMember = 5
	stFunction   = 6
	stMethod     = 7
	stParameter  = 8
	stVariable   = 9
	stProperty   = 10
	stKeyword    = 11
	stString     = 12
	stNumber     = 13
	stComment    = 14
	stOperator   = 15

	modDecl     = 1 << 0
	modReadonly = 1 << 1
	modAsync    = 1 << 2
	modStdlib   = 1 << 3
)

func (s *Server) handleSemanticTokens(raw json.RawMessage) (*lsp.SemanticTokens, error) {
	var p lsp.SemanticTokensParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	doc, ok := s.ws.Docs[p.TextDocument.URI]
	if !ok {
		return &lsp.SemanticTokens{Data: []uint32{}}, nil
	}
	kernel := s.kernelByURI[doc.URI]

	var data []uint32
	prevLine, prevChar := 0, 0

	toks := doc.AST.Tokens
	for i, tok := range toks {
		if tok.Kind == parser.TokEOF || tok.Kind == parser.TokNewline {
			continue
		}
		// Skip multi-line tokens (LSP semanticTokens require single-line spans)
		if strings.Contains(tok.Text, "\n") {
			continue
		}
		tt, mod, ok := classifySemanticToken(doc, toks, i, kernel)
		if !ok {
			continue
		}
		rng := doc.LineIndex.RangeFromOffsets(tok.Start, tok.End)
		if rng.Start.Line != rng.End.Line {
			continue
		}
		length := rng.End.Character - rng.Start.Character
		if length <= 0 {
			continue
		}
		deltaLine := rng.Start.Line - prevLine
		deltaStart := rng.Start.Character
		if deltaLine == 0 {
			deltaStart = rng.Start.Character - prevChar
		}
		data = append(data, uint32(deltaLine), uint32(deltaStart), uint32(length), uint32(tt), uint32(mod))
		prevLine = rng.Start.Line
		prevChar = rng.Start.Character
	}

	if data == nil {
		data = []uint32{}
	}
	return &lsp.SemanticTokens{Data: data}, nil
}

func classifySemanticToken(doc *analysis.Document, toks []parser.Token, i int, kernel *compiler.KernelInfo) (int, int, bool) {
	tok := toks[i]
	prev, _ := analysis.PrevNonTrivia(toks, i)
	next, _ := analysis.NextNonTrivia(toks, i)

	switch tok.Kind {
	case parser.TokComment:
		return stComment, 0, true
	case parser.TokKeyword:
		return stKeyword, 0, true
	case parser.TokString, parser.TokRawString, parser.TokFStringPart, parser.TokDate, parser.TokTime:
		return stString, 0, true
	case parser.TokInt, parser.TokFloat, parser.TokDuration:
		return stNumber, 0, true
	case parser.TokServiceIdent:
		return stInterface, modAsync, true
	case parser.TokErrorIdent:
		mod := 0
		if _, isCat := analysis.CatalogErrors[tok.Text]; isCat {
			mod |= modStdlib
		}
		return stClass, mod, true
	case parser.TokTypeIdent:
		mod := 0
		if _, isBuiltin := analysis.BuiltinTypes[tok.Text]; isBuiltin {
			mod |= modStdlib
		}
		return stType, mod, true
	case parser.TokConstIdent:
		if prev.Kind == parser.TokDot {
			return stEnumMember, modReadonly, true
		}
		return stVariable, modReadonly, true
	case parser.TokIdent:
		if next.Kind == parser.TokColonColon {
			mod := 0
			if tok.Text == "r" {
				mod |= modStdlib
			}
			return stNamespace, mod, true
		}
		if prev.Kind == parser.TokDot {
			if next.Kind == parser.TokLParen {
				return stMethod, 0, true
			}
			return stProperty, 0, true
		}
		if next.Kind == parser.TokLParen {
			mod := 0
			if _, isBuiltin := analysis.BuiltinFunctions[tok.Text]; isBuiltin {
				mod |= modStdlib
			}
			return stFunction, mod, true
		}
		if lv := analysis.ResolveLocal(doc, tok.Start, tok.Text); lv != nil {
			mod := 0
			if kernel != nil {
				futures := kernel.Futures
				if enc := analysis.EnclosingDecl(doc, tok.Start); enc != nil {
					if kf := kernel.FuncFor(enc.FullName, filepath.Base(doc.Path)); kf != nil {
						futures = kf.Futures
					}
				}
				if _, isFut := futures[tok.Text]; isFut {
					mod |= modAsync
				}
			}
			if lv.IsParam {
				return stParameter, mod, true
			}
			return stVariable, mod, true
		}
		return stVariable, 0, true
	}
	return 0, 0, false
}

// ------------------------------------------------------------------
// Concurrency Inlay Hints (powered by `ritchie kernel print`!)
// ------------------------------------------------------------------

func (s *Server) handleInlayHints(raw json.RawMessage) ([]lsp.InlayHint, error) {
	var p lsp.InlayHintParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	if !s.inlayHintsOn {
		return []lsp.InlayHint{}, nil
	}
	doc, ok := s.ws.Docs[p.TextDocument.URI]
	if !ok {
		return []lsp.InlayHint{}, nil
	}
	kernel := s.kernelByURI[doc.URI]
	if kernel == nil {
		return []lsp.InlayHint{}, nil
	}

	var hints []lsp.InlayHint
	fileBase := filepath.Base(doc.Path)

	// Walk each function/method in this document and align its lowered Kernel IR events
	// (async `send` dispatches, `join` synchronization barriers, and FIFO `wait` points)
	// in source order against the function's statements.
	for _, decl := range doc.AST.Decls {
		switch decl.Kind {
		case parser.DeclFunction, parser.DeclServiceMethod, parser.DeclMethod:
		default:
			continue
		}
		if decl.BodySpan.End <= decl.BodySpan.Start {
			continue
		}
		kf := kernel.FuncFor(decl.FullName, fileBase)
		if kf == nil || len(kf.Events) == 0 {
			continue
		}

		stmts := splitSourceStmts(doc, decl.BodySpan)
		cursor := 0
		for _, ev := range kf.Events {
			if ev.IsBlockEnd {
				if ev.HasWait && len(ev.Awaited) > 0 {
					endPos := doc.LineIndex.OffsetToPosition(decl.BodySpan.End)
					if endPos.Line >= p.Range.Start.Line && endPos.Line <= p.Range.End.Line {
						hints = append(hints, lsp.InlayHint{
							Position:    endPos,
							Label:       fmt.Sprintf("⏳ wait(%s)", strings.Join(ev.Awaited, ", ")),
							Kind:        lsp.InlayHintKindType,
							PaddingLeft: true,
							Tooltip: &lsp.MarkupContent{
								Kind:  "markdown",
								Value: fmt.Sprintf("Ritchie compiler inserts a `join` at scope exit, waiting for remaining in-flight futures: `%s`.", strings.Join(ev.Awaited, "`, `")),
							},
						})
					}
				}
				continue
			}

			idx := matchKernelEventToStmt(stmts, cursor, ev)
			if idx < 0 {
				continue
			}
			cursor = idx + 1
			st := stmts[idx]

			// 1. Annotate non-blocking async dispatch (`⚡ send `) right before the call expression
			if ev.HasSend && !ev.WaitSend {
				if callTok, found := findCallStartToken(st.Tokens, ev.SendTarget); found {
					pos := doc.LineIndex.OffsetToPosition(callTok.Start)
					if pos.Line >= p.Range.Start.Line && pos.Line <= p.Range.End.Line {
						futType := ev.SendFutType
						if futType == "" {
							futType = "future"
						}
						hints = append(hints, lsp.InlayHint{
							Position:     pos,
							Label:        "⚡ send ",
							Kind:         lsp.InlayHintKindType,
							PaddingRight: true,
							Tooltip: &lsp.MarkupContent{
								Kind:  "markdown",
								Value: fmt.Sprintf("Dispatched asynchronously by Ritchie compiler as `%s` (`send %s`). Does not block subsequent statements.", futType, ev.SendTarget),
							},
						})
					}
				}
			}

			// 2. Annotate synchronization point (`⏳ wait(...)`) for actually in-flight futures
			if ev.HasWait && len(ev.Awaited) > 0 {
				pos := doc.LineIndex.OffsetToPosition(st.WaitOffset)
				if pos.Line >= p.Range.Start.Line && pos.Line <= p.Range.End.Line {
					tooltip := fmt.Sprintf("Ritchie compiler inserts synchronization (`wait`) here for futures: `%s`.", strings.Join(ev.Awaited, "`, `"))
					if ev.IsJoin {
						tooltip = fmt.Sprintf("Ritchie compiler inserts a synchronization barrier (`join`) before this statement, waiting for in-flight futures: `%s`.", strings.Join(ev.Awaited, "`, `"))
					}
					hints = append(hints, lsp.InlayHint{
						Position:    pos,
						Label:       fmt.Sprintf("⏳ wait(%s)", strings.Join(ev.Awaited, ", ")),
						Kind:        lsp.InlayHintKindType,
						PaddingLeft: true,
						Tooltip: &lsp.MarkupContent{
							Kind:  "markdown",
							Value: tooltip,
						},
					})
				}
			}
		}
	}

	if hints == nil {
		hints = []lsp.InlayHint{}
	}
	return hints, nil
}

type sourceStmt struct {
	Tokens     []parser.Token
	NormTokens []string
	WaitOffset int // byte offset where a `⏳ wait(...)` hint should be placed
}

// splitSourceStmts partitions a function/method body into ordered statements suitable for
// forward alignment with lowered Kernel IR events.
func splitSourceStmts(doc *analysis.Document, bodySpan parser.Span) []sourceStmt {
	// Collect tokens strictly inside `{ ... }`, skipping comments and EOF.
	var body []parser.Token
	for _, t := range doc.AST.Tokens {
		if t.Start <= bodySpan.Start {
			continue
		}
		if t.End >= bodySpan.End {
			break
		}
		if t.Kind == parser.TokComment || t.Kind == parser.TokEOF {
			continue
		}
		body = append(body, t)
	}

	var stmts []sourceStmt
	var cur []parser.Token
	parenDepth, bracketDepth, structBraceDepth := 0, 0, 0

	flush := func(trailingBraceEnd int) {
		if len(cur) == 0 {
			return
		}
		norm := normalizeSourceStmt(cur)
		waitOff := cur[len(cur)-1].End
		if trailingBraceEnd > 0 {
			waitOff = trailingBraceEnd
		}
		stmts = append(stmts, sourceStmt{
			Tokens:     cur,
			NormTokens: norm,
			WaitOffset: waitOff,
		})
		cur = nil
	}

	for i := 0; i < len(body); i++ {
		t := body[i]
		if parenDepth == 0 && bracketDepth == 0 && structBraceDepth == 0 {
			if t.Kind == parser.TokNewline || t.Kind == parser.TokSemicolon {
				flush(0)
				continue
			}
			if t.Kind == parser.TokLBrace {
				// Distinguish struct/error literal `{ field: val }` from block opener `{`
				if len(cur) > 0 && (cur[len(cur)-1].Kind == parser.TokTypeIdent || cur[len(cur)-1].Kind == parser.TokErrorIdent) &&
					!startsWithControlKeyword(cur) {
					structBraceDepth++
					cur = append(cur, t)
					continue
				}
				// Block opener ends a control-flow header (`if ... {`, `for ... {`, `match ... {`, `handle {`)
				trailingBrace := 0
				if len(cur) > 0 && isEndOfLineToken(body, i) {
					trailingBrace = t.End
				}
				flush(trailingBrace)
				continue
			}
			if t.Kind == parser.TokRBrace {
				flush(0)
				continue
			}
		}

		switch t.Kind {
		case parser.TokLParen:
			parenDepth++
		case parser.TokRParen:
			if parenDepth > 0 {
				parenDepth--
			}
		case parser.TokLBracket:
			bracketDepth++
		case parser.TokRBracket:
			if bracketDepth > 0 {
				bracketDepth--
			}
		case parser.TokLBrace:
			if structBraceDepth > 0 {
				structBraceDepth++
			}
		case parser.TokRBrace:
			if structBraceDepth > 0 {
				structBraceDepth--
			}
		}
		if t.Kind != parser.TokNewline {
			cur = append(cur, t)
		}
	}
	flush(0)
	return stmts
}

func startsWithControlKeyword(toks []parser.Token) bool {
	if len(toks) == 0 || toks[0].Kind != parser.TokKeyword {
		return false
	}
	switch toks[0].Text {
	case "if", "else", "for", "match", "case", "any":
		return true
	}
	return false
}

func isEndOfLineToken(body []parser.Token, idx int) bool {
	if idx+1 >= len(body) {
		return true
	}
	return body[idx+1].Kind == parser.TokNewline || body[idx+1].Line > body[idx].Line
}

// normalizeSourceStmt produces a canonical token text slice matching compiler.KernelEvent.NormTokens.
func normalizeSourceStmt(toks []parser.Token) []string {
	// Strip leading `else`, `if`, `case` (and optional loop label `name:`)
	start := 0
	if len(toks) >= 2 && toks[0].Kind == parser.TokIdent && toks[1].Kind == parser.TokColon {
		start = 2
	}
	for start < len(toks) && toks[start].Kind == parser.TokKeyword &&
		(toks[start].Text == "else" || toks[start].Text == "if" || toks[start].Text == "case") {
		start++
	}

	var out []string
	parenDepth, bracketDepth := 0, 0
	for i := start; i < len(toks); i++ {
		t := toks[i]
		if parenDepth == 0 && bracketDepth == 0 {
			// Stop before trailing inline `handle ...` or arm arrow `=>`
			if t.Kind == parser.TokKeyword && t.Text == "handle" {
				break
			}
			if t.Kind == parser.TokFatArrow {
				break
			}
		}
		switch t.Kind {
		case parser.TokLParen:
			parenDepth++
		case parser.TokRParen:
			if parenDepth > 0 {
				parenDepth--
			}
		case parser.TokLBracket:
			bracketDepth++
		case parser.TokRBracket:
			if bracketDepth > 0 {
				bracketDepth--
			}
		}
		out = append(out, t.Text)
	}
	return out
}

func matchKernelEventToStmt(stmts []sourceStmt, cursor int, ev compiler.KernelEvent) int {
	// Tier 1: Exact normalized token sequence match
	if len(ev.NormTokens) > 0 {
		for i := cursor; i < len(stmts); i++ {
			if slicesEqual(stmts[i].NormTokens, ev.NormTokens) {
				return i
			}
		}
	}
	// Tier 2: Call expression token subslice match (e.g. `total += reading(id)` vs `Int t = wait send reading(id)`,
	// or `Int a = @Svc.get(2) handle ...` vs `match wait send @Svc.get(2)`)
	if len(ev.CallTokens) > 0 {
		for i := cursor; i < len(stmts); i++ {
			if containsSubslice(stmts[i].NormTokens, ev.CallTokens) {
				return i
			}
		}
	}
	// Tier 3: Subslice containment on NormTokens
	if len(ev.NormTokens) > 0 {
		for i := cursor; i < len(stmts); i++ {
			if len(stmts[i].NormTokens) > 0 &&
				(containsSubslice(stmts[i].NormTokens, ev.NormTokens) || containsSubslice(ev.NormTokens, stmts[i].NormTokens)) {
				return i
			}
		}
	}
	return -1
}

// findCallStartToken locates the first token of `sendTarget` (e.g. `@Catalog` for `@Catalog.price`,
// `stock` for `stock::@Depot.level`, or `reading` for `reading`) inside `toks`.
func findCallStartToken(toks []parser.Token, sendTarget string) (parser.Token, bool) {
	if sendTarget == "" {
		return parser.Token{}, false
	}
	// Tokenize sendTarget so we match `@Catalog` `.` `price` or `stock` `::` `@Depot` `.` `level` cleanly
	targetToks := parser.Lex(sendTarget)
	var want []string
	for _, t := range targetToks {
		if t.Kind != parser.TokEOF && t.Kind != parser.TokNewline {
			want = append(want, t.Text)
		}
	}
	if len(want) == 0 {
		return parser.Token{}, false
	}
	for i := 0; i+len(want) <= len(toks); i++ {
		match := true
		for j := 0; j < len(want); j++ {
			if toks[i+j].Text != want[j] {
				match = false
				break
			}
		}
		if match {
			return toks[i], true
		}
	}
	return parser.Token{}, false
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsSubslice(haystack, needle []string) bool {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return false
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		ok := true
		for j := 0; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// ------------------------------------------------------------------
// Code Actions (Quick Fixes for Ritchie compiler diagnostics & lints)
// ------------------------------------------------------------------

var (
	reErrorTypeInMsg = regexp.MustCompile(`\b([A-Z][A-Za-z0-9_]*!)`)
)

func (s *Server) handleCodeAction(raw json.RawMessage) ([]lsp.CodeAction, error) {
	var p lsp.CodeActionParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	doc, ok := s.ws.Docs[p.TextDocument.URI]
	if !ok {
		return []lsp.CodeAction{}, nil
	}

	var actions []lsp.CodeAction
	for _, diag := range p.Context.Diagnostics {
		switch diag.Code {
		case "name.unexpected-class":
			// Lowercase a misnamed local variable (e.g. `Int N = 1` -> `Int n = 1`)
			startOff := doc.LineIndex.PositionToOffset(diag.Range.Start)
			endOff := doc.LineIndex.PositionToOffset(diag.Range.End)
			if startOff < endOff && endOff <= len(doc.Text) {
				badName := doc.Text[startOff:endOff]
				fixed := strings.ToLower(badName[:1]) + badName[1:]
				if fixed != badName {
					actions = append(actions, lsp.CodeAction{
						Title:       fmt.Sprintf("Rename `%s` to `%s` (lowercase local)", badName, fixed),
						Kind:        "quickfix",
						Diagnostics: []lsp.Diagnostic{diag},
						IsPreferred: true,
						Edit: &lsp.WorkspaceEdit{
							Changes: map[string][]lsp.TextEdit{
								doc.URI: {{Range: diag.Range, NewText: fixed}},
							},
						},
					})
				}
			}

		case "contract.undeclared-error":
			// Add `| Error!` to enclosing function/method signature
			if m := reErrorTypeInMsg.FindStringSubmatch(diag.Message); len(m) == 2 {
				errName := m[1]
				off := doc.LineIndex.PositionToOffset(diag.Range.Start)
				if enc := analysis.EnclosingDecl(doc, off); enc != nil && enc.BodySpan.Start > 0 {
					// Insert before opening '{' of body
					bracePos := doc.LineIndex.OffsetToPosition(enc.BodySpan.Start)
					insert := fmt.Sprintf("| %s ", errName)
					if enc.ReturnType == "" {
						insert = fmt.Sprintf("-> none | %s ", errName)
					}
					actions = append(actions, lsp.CodeAction{
						Title:       fmt.Sprintf("Declare `| %s` in `%s` signature", errName, enc.FullName),
						Kind:        "quickfix",
						Diagnostics: []lsp.Diagnostic{diag},
						IsPreferred: true,
						Edit: &lsp.WorkspaceEdit{
							Changes: map[string][]lsp.TextEdit{
								doc.URI: {{
									Range:   lsp.Range{Start: bracePos, End: bracePos},
									NewText: insert,
								}},
							},
						},
					})
				}
			}

		case "ritchie-ls.discarded-value":
			// `sort(xs)` -> `xs = sort(xs)`
			lineStr := doc.LineIndex.LineText(diag.Range.Start.Line)
			trimmed := strings.TrimSpace(lineStr)
			indent := lineStr[:len(lineStr)-len(trimmed)]
			if openIdx := strings.Index(trimmed, "("); openIdx > 0 {
				rest := trimmed[openIdx+1:]
				argEnd := strings.IndexAny(rest, ",)")
				if argEnd > 0 {
					firstArg := strings.TrimSpace(rest[:argEnd])
					if firstArg != "" && isSimpleIdent(firstArg) {
						lineStart := lsp.Position{Line: diag.Range.Start.Line, Character: 0}
						lineEnd := lsp.Position{Line: diag.Range.Start.Line, Character: len(lineStr)}
						actions = append(actions, lsp.CodeAction{
							Title:       fmt.Sprintf("Assign result back: `%s = %s`", firstArg, trimmed),
							Kind:        "quickfix",
							Diagnostics: []lsp.Diagnostic{diag},
							IsPreferred: true,
							Edit: &lsp.WorkspaceEdit{
								Changes: map[string][]lsp.TextEdit{
									doc.URI: {{
										Range:   lsp.Range{Start: lineStart, End: lineEnd},
										NewText: fmt.Sprintf("%s%s = %s", indent, firstArg, trimmed),
									}},
								},
							},
						})
					}
				}
			}
		}
	}

	if actions == nil {
		actions = []lsp.CodeAction{}
	}
	return actions, nil
}

func isSimpleIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isIdentByte(s[i]) {
			return false
		}
	}
	return true
}

// ------------------------------------------------------------------
// Canonical Formatting
// ------------------------------------------------------------------

func (s *Server) handleFormatting(raw json.RawMessage) ([]lsp.TextEdit, error) {
	var p lsp.DocumentFormattingParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	doc, ok := s.ws.Docs[p.TextDocument.URI]
	if !ok {
		return []lsp.TextEdit{}, nil
	}

	tabSize := p.Options.TabSize
	if tabSize <= 0 {
		tabSize = 2
	}
	indentUnit := strings.Repeat(" ", tabSize)
	if !p.Options.InsertSpaces {
		indentUnit = "\t"
	}

	formatted := formatRitchie(doc.Text, indentUnit)
	if formatted == doc.Text {
		return []lsp.TextEdit{}, nil
	}
	fullRange := doc.LineIndex.RangeFromOffsets(0, len(doc.Text))
	return []lsp.TextEdit{{Range: fullRange, NewText: formatted}}, nil
}

// formatRitchie normalizes indentation, trailing whitespace, and trailing newline
// while respecting strings, raw strings, and comments.
func formatRitchie(src, indentUnit string) string {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []string
	depth := 0
	inRawString := false
	inBlockComment := false

	for _, raw := range lines {
		if inRawString {
			out = append(out, raw)
			if strings.Count(raw, "`")%2 == 1 {
				inRawString = false
			}
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			out = append(out, "")
			continue
		}

		// Dedent lines beginning with closing brace/bracket/paren
		leadClose := 0
		for _, ch := range trimmed {
			if ch == '}' || ch == ']' || ch == ')' {
				leadClose++
			} else {
				break
			}
		}
		lineDepth := depth - leadClose
		if lineDepth < 0 {
			lineDepth = 0
		}
		out = append(out, strings.Repeat(indentUnit, lineDepth)+trimmed)

		// Update net brace depth ignoring strings & comments
		delta := 0
		inStr := false
		for i := 0; i < len(trimmed); i++ {
			c := trimmed[i]
			if inBlockComment {
				if c == '*' && i+1 < len(trimmed) && trimmed[i+1] == '/' {
					inBlockComment = false
					i++
				}
				continue
			}
			if inStr {
				if c == '\\' {
					i++
					continue
				}
				if c == '"' {
					inStr = false
				}
				continue
			}
			if c == '/' && i+1 < len(trimmed) && trimmed[i+1] == '/' {
				break
			}
			if c == '/' && i+1 < len(trimmed) && trimmed[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
			if c == '"' {
				inStr = true
				continue
			}
			if c == '`' {
				inRawString = !inRawString
				continue
			}
			switch c {
			case '{', '[', '(':
				delta++
			case '}', ']', ')':
				delta--
			}
		}
		depth += delta
		if depth < 0 {
			depth = 0
		}
	}

	// Ensure single trailing newline
	res := strings.Join(out, "\n")
	res = strings.TrimRight(res, "\n") + "\n"
	return res
}

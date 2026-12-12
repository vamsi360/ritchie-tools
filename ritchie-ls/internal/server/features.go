package server

import (
	"encoding/json"
	"fmt"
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
				if _, isFut := kernel.Futures[tok.Text]; isFut {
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
	if kernel == nil || (len(kernel.Futures) == 0 && len(kernel.SendTargets) == 0) {
		return []lsp.InlayHint{}, nil
	}

	var hints []lsp.InlayHint
	seenSendLine := make(map[int]bool)
	seenWaitLine := make(map[int]bool)

	// Walk tokens in requested range to annotate:
	//  1. Async service call dispatch sites (`tea = @Catalog.price("tea")` -> `⚡ send`)
	//  2. First materialization / await lines (`print(f"total {tea + scone + cake}")` -> `⏳ awaits: tea, scone, cake`)
	toks := doc.AST.Tokens
	for i, tok := range toks {
		if tok.Line < p.Range.Start.Line || tok.Line > p.Range.End.Line {
			continue
		}
		// 1. Annotate `var = @Service.method(...)` where `var` is in kernel.SendTargets
		if tok.Kind == parser.TokIdent && !seenSendLine[tok.Line] {
			if target, isSend := kernel.SendTargets[tok.Text]; isSend {
				next, nextIdx := analysis.NextNonTrivia(toks, i)
				if next.Kind == parser.TokAssign {
					rhs, _ := analysis.NextNonTrivia(toks, nextIdx)
					if rhs.Kind == parser.TokServiceIdent || rhs.Kind == parser.TokIdent {
						seenSendLine[tok.Line] = true
						futType := kernel.Futures[tok.Text]
						if futType == "" {
							futType = "future"
						}
						// Place hint right before `rhs` (e.g. `tea = ⚡ send @Catalog.price(...)`)
						pos := doc.LineIndex.OffsetToPosition(rhs.Start)
						hints = append(hints, lsp.InlayHint{
							Position:     pos,
							Label:        "⚡ send ",
							Kind:         lsp.InlayHintKindType,
							PaddingRight: true,
							Tooltip: &lsp.MarkupContent{
								Kind:  "markdown",
								Value: fmt.Sprintf("Dispatched asynchronously by Ritchie compiler as `%s` (`send %s`). Does not block subsequent statements.", futType, target),
							},
						})
					}
				}
			}
		}
	}

	// 2. Annotate lines that materialize awaited future variables
	for line := p.Range.Start.Line; line <= p.Range.End.Line && line < doc.LineIndex.LineCount(); line++ {
		if seenSendLine[line] || seenWaitLine[line] {
			continue
		}
		var awaited []string
		seenVar := make(map[string]bool)
		for i, tok := range toks {
			if tok.Line != line || tok.Kind != parser.TokIdent {
				continue
			}
			if !kernel.WaitVars[tok.Text] || seenVar[tok.Text] {
				continue
			}
			// Skip declaration lines (`Decimal tea, scone, cake`)
			prev, _ := analysis.PrevNonTrivia(toks, i)
			if prev.Kind == parser.TokTypeIdent || prev.Kind == parser.TokComma {
				// Check if line starts with a type declaration
				first := firstTokenOnLine(toks, line)
				if first.Kind == parser.TokTypeIdent || first.Kind == parser.TokLBracket {
					continue
				}
			}
			seenVar[tok.Text] = true
			awaited = append(awaited, tok.Text)
		}
		if len(awaited) > 0 {
			seenWaitLine[line] = true
			lineStr := doc.LineIndex.LineText(line)
			// Place before trailing comment or at end of code on line
			codePart := lineStr
			if cIdx := strings.Index(lineStr, "//"); cIdx >= 0 {
				codePart = strings.TrimRight(lineStr[:cIdx], " \t")
			}
			lineStartOff := doc.LineIndex.PositionToOffset(lsp.Position{Line: line, Character: 0})
			pos := doc.LineIndex.OffsetToPosition(lineStartOff + len(codePart))
			hints = append(hints, lsp.InlayHint{
				Position:    pos,
				Label:       fmt.Sprintf("⏳ wait(%s)", strings.Join(awaited, ", ")),
				Kind:        lsp.InlayHintKindType,
				PaddingLeft: true,
				Tooltip: &lsp.MarkupContent{
					Kind:  "markdown",
					Value: fmt.Sprintf("Ritchie compiler inserts synchronization (`wait`) here for futures: `%s`.", strings.Join(awaited, "`, `")),
				},
			})
		}
	}

	if hints == nil {
		hints = []lsp.InlayHint{}
	}
	return hints, nil
}

func firstTokenOnLine(toks []parser.Token, line int) parser.Token {
	for _, t := range toks {
		if t.Line == line && t.Kind != parser.TokNewline && t.Kind != parser.TokComment {
			return t
		}
	}
	return parser.Token{Kind: parser.TokEOF}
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

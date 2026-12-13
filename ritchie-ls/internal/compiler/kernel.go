package compiler

import (
	"path/filepath"
	"strings"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/parser"
)

// KernelEvent describes concurrency operations attached to one statement (or block end)
// in a lowered Kernel IR function body.
type KernelEvent struct {
	// NormTokens is the normalized token signature of the corresponding source statement
	// (with Kernel IR sugar like `future<T>`, `send`, `wait`, `case ... =>` stripped).
	NormTokens []string
	// CallTokens is the normalized token slice of the `send` call expression itself
	// (e.g. `["@Catalog", ".", "price", "(", "\"tea\"", ")"]`) for fallback alignment.
	CallTokens []string

	// Send information (when this statement dispatches an async/service call)
	HasSend     bool
	SendVar     string // target variable name (e.g. "tea", "xs"), or "" for discarded send
	SendTarget  string // e.g. "@Catalog.price", "stock::@Depot.level", "reading"
	SendFutType string // e.g. "future<Decimal>", "future<Int>[]"
	WaitSend    bool   // true if lowered as blocking `wait send ...`

	// Wait information (when this statement blocks waiting for in-flight futures)
	HasWait bool
	IsJoin  bool     // true if triggered by a `join` barrier before this statement
	Awaited []string // ordered names of in-flight futures actually awaited here

	// IsBlockEnd is true when a `join` appears immediately before a closing `}` with no following statement.
	IsBlockEnd bool
}

// KernelFunc holds per-function concurrency metadata and ordered events from `ritchie kernel print`.
type KernelFunc struct {
	FullName    string            // e.g. "main", "@Catalog.price", "Point.shift", "reading"
	FileHint    string            // basename from preceding `// path/to/file.ri` comment if present
	Futures     map[string]string // var name -> "future<T>" or "future<T>[]"
	SendTargets map[string]string // var name -> "@Service.method"
	WaitVars    map[string]bool   // var names explicitly appearing in `wait x`
	HasJoin     bool
	Events      []KernelEvent // ordered concurrency events in execution/source order
}

// FuncFor resolves the lowered KernelFunc matching a declaration's FullName and optional file basename.
func (k *KernelInfo) FuncFor(fullName, fileBase string) *KernelFunc {
	if k == nil {
		return nil
	}
	if fileBase != "" {
		for _, fn := range k.Funcs {
			if fn.FullName == fullName && fn.FileHint == fileBase {
				return fn
			}
		}
	}
	if fn, ok := k.FuncsByName[fullName]; ok {
		return fn
	}
	return nil
}

// ParseKernelIR extracts lowered futures, async send sites, wait variables, joins,
// and per-function ordered concurrency events from `ritchie kernel print` output.
func ParseKernelIR(ir string) *KernelInfo {
	info := &KernelInfo{
		RawIR:       ir,
		Futures:     make(map[string]string),
		SendTargets: make(map[string]string),
		WaitVars:    make(map[string]bool),
		FuncsByName: make(map[string]*KernelFunc),
	}

	ast := parser.Parse(ir)
	fileHints := collectFileHints(ast.Tokens)

	for _, decl := range ast.Decls {
		switch decl.Kind {
		case parser.DeclFunction, parser.DeclServiceMethod, parser.DeclMethod:
		default:
			continue
		}
		if decl.BodySpan.End <= decl.BodySpan.Start {
			continue
		}

		fn := &KernelFunc{
			FullName:    decl.FullName,
			FileHint:    fileHintAt(fileHints, decl.Span.Start),
			Futures:     make(map[string]string),
			SendTargets: make(map[string]string),
			WaitVars:    make(map[string]bool),
		}

		bodyToks := sliceBodyTokens(ast.Tokens, decl.BodySpan)
		w := &kernelWalker{
			ir: ir,
			fn: fn,
		}
		w.walkBlock(bodyToks, nil)

		info.Funcs = append(info.Funcs, fn)
		if _, exists := info.FuncsByName[fn.FullName]; !exists {
			info.FuncsByName[fn.FullName] = fn
		}
		if fn.HasJoin {
			info.HasJoin = true
		}
		for k, v := range fn.Futures {
			info.Futures[k] = v
		}
		for k, v := range fn.SendTargets {
			info.SendTargets[k] = v
		}
		for k, v := range fn.WaitVars {
			if v {
				info.WaitVars[k] = true
			}
		}
	}

	return info
}

type fileHintMark struct {
	offset int
	base   string
}

func collectFileHints(toks []parser.Token) []fileHintMark {
	var marks []fileHintMark
	for _, t := range toks {
		if t.Kind == parser.TokComment && strings.HasPrefix(t.Text, "//") {
			p := strings.TrimSpace(strings.TrimPrefix(t.Text, "//"))
			if strings.HasSuffix(p, ".ri") && !strings.ContainsAny(p, " \t") {
				marks = append(marks, fileHintMark{offset: t.Start, base: filepath.Base(p)})
			}
		}
	}
	return marks
}

func fileHintAt(marks []fileHintMark, offset int) string {
	best := ""
	for _, m := range marks {
		if m.offset <= offset {
			best = m.base
		} else {
			break
		}
	}
	return best
}

// sliceBodyTokens returns all non-comment tokens strictly inside `{ ... }` of bodySpan.
func sliceBodyTokens(all []parser.Token, bodySpan parser.Span) []parser.Token {
	var out []parser.Token
	for _, t := range all {
		if t.Start <= bodySpan.Start {
			continue
		}
		if t.End >= bodySpan.End {
			break
		}
		if t.Kind == parser.TokComment || t.Kind == parser.TokEOF {
			continue
		}
		out = append(out, t)
	}
	return out
}

type kernelWalker struct {
	ir string
	fn *KernelFunc
}

// walkBlock walks a sequence of Kernel IR statements inside a `{ ... }` block,
// tracking currently in-flight (unawaited) futures in FIFO send order.
func (w *kernelWalker) walkBlock(toks []parser.Token, pending []string) []string {
	pending = cloneStrings(pending)
	pendingJoin := false
	i := 0
	for i < len(toks) {
		// Skip empty newlines and semicolons
		if toks[i].Kind == parser.TokNewline || toks[i].Kind == parser.TokSemicolon {
			i++
			continue
		}

		// Plain nested block `{ ... }`
		if toks[i].Kind == parser.TokLBrace {
			endIdx := findMatchingBrace(toks, i)
			inner := toks[i+1 : endIdx]
			if pendingJoin && len(pending) > 0 {
				// Propagate pendingJoin to first statement inside nested block?
				// Usually `join` is emitted inside the block right before the statement.
				// If a `join` immediately preceded `{`, materialize it on the block entry.
				w.fn.Events = append(w.fn.Events, KernelEvent{
					HasWait: true,
					IsJoin:  true,
					Awaited: cloneStrings(pending),
				})
				pending = nil
				pendingJoin = false
			}
			pending = w.walkBlock(inner, pending)
			i = endIdx + 1
			continue
		}

		// Optional loop label: `label: for ...`
		if toks[i].Kind == parser.TokIdent && i+2 < len(toks) && toks[i+1].Kind == parser.TokColon &&
			toks[i+2].Kind == parser.TokKeyword && toks[i+2].Text == "for" {
			i += 2
		}

		// `for <header> { <body> }`
		if toks[i].Kind == parser.TokKeyword && toks[i].Text == "for" {
			braceIdx := findStmtBrace(toks, i)
			if braceIdx < 0 {
				break
			}
			endIdx := findMatchingBrace(toks, braceIdx)
			header := stripNewlines(toks[i:braceIdx])
			pending = w.processSimpleStmt(header, pending, &pendingJoin, false)

			beforeLoop := cloneStrings(pending)
			afterBody := w.walkBlock(toks[braceIdx+1:endIdx], beforeLoop)
			// A loop may run 0 or >=1 times; keep the union of in-flight futures.
			pending = unionPending(beforeLoop, afterBody)
			i = endIdx + 1
			continue
		}

		// `match [header] { arms... }`
		if toks[i].Kind == parser.TokKeyword && toks[i].Text == "match" {
			braceIdx := findStmtBrace(toks, i)
			if braceIdx < 0 {
				break
			}
			endIdx := findMatchingBrace(toks, braceIdx)
			header := stripNewlines(toks[i:braceIdx])
			body := toks[braceIdx+1 : endIdx]
			pending = w.walkMatch(header, body, pending, &pendingJoin)
			i = endIdx + 1
			continue
		}

		// Normal statement (possibly ending with a `send ... { case ... }` handler block)
		stmtToks, nextIdx := readSimpleStmt(toks, i)
		i = nextIdx
		if len(stmtToks) == 0 {
			continue
		}

		// Standalone `join`
		if len(stmtToks) == 1 && stmtToks[0].Kind == parser.TokIdent && stmtToks[0].Text == "join" {
			w.fn.HasJoin = true
			pendingJoin = true
			continue
		}

		pending = w.processSimpleStmt(stmtToks, pending, &pendingJoin, true)
	}

	// Trailing `join` immediately before `}` (e.g. end of function with fire-and-forget sends)
	if pendingJoin && len(pending) > 0 {
		w.fn.Events = append(w.fn.Events, KernelEvent{
			HasWait:    true,
			IsJoin:     true,
			Awaited:    cloneStrings(pending),
			IsBlockEnd: true,
		})
		pending = nil
	}

	return pending
}

// walkMatch handles `match [header] { case ... => { ... } ... [any => { ... }] }`.
func (w *kernelWalker) walkMatch(header, body []parser.Token, pending []string, pendingJoin *bool) []string {
	// Special case: `match wait send @Svc.call(...) { case T v => ... case Err! e => ... }`
	// lowered from a service call with an effectful `handle` arm.
	if sendIdx, isWaitSend := findSendToken(header); sendIdx >= 0 && isWaitSend {
		target, callToks := extractSendCall(header, sendIdx, w.fn.Futures)
		var awaited []string
		isJoin := false
		if *pendingJoin {
			*pendingJoin = false
			if len(pending) > 0 {
				awaited = append(awaited, pending...)
				pending = nil
				isJoin = true
			}
		}
		// Evaluate any waits in call arguments, then `wait send` waits for all prior pending sends too.
		waitedVars := extractWaitVars(header, w.fn.Futures, pending)
		for _, v := range waitedVars {
			w.fn.WaitVars[v] = true
		}
		if len(pending) > 0 {
			awaited = appendUnique(awaited, pending...)
			pending = nil
		}
		if len(awaited) > 0 {
			w.fn.Events = append(w.fn.Events, KernelEvent{
				NormTokens: normalizeKernelTokens(header, w.fn.Futures),
				CallTokens: callToks,
				HasSend:    true,
				SendTarget: target,
				WaitSend:   true,
				HasWait:    true,
				IsJoin:     isJoin,
				Awaited:    awaited,
			})
		}
		// Walk each arm starting from empty pending
		return w.walkMatchArms(body, pending, pendingJoin)
	}

	// Regular `match <subject> { ... }` (where subject is non-empty)
	if len(header) > 1 {
		pending = w.processSimpleStmt(header, pending, pendingJoin, false)
	}
	return w.walkMatchArms(body, pending, pendingJoin)
}

func (w *kernelWalker) walkMatchArms(body []parser.Token, pending []string, pendingJoin *bool) []string {
	curCondPending := cloneStrings(pending)
	var armExits [][]string
	hasAny := false

	i := 0
	for i < len(body) {
		if body[i].Kind == parser.TokNewline || body[i].Kind == parser.TokSemicolon {
			i++
			continue
		}
		if body[i].Kind == parser.TokKeyword && (body[i].Text == "case" || body[i].Text == "any") {
			isAny := body[i].Text == "any"
			if isAny {
				hasAny = true
			}
			// Find `=>`
			arrowIdx := -1
			for j := i + 1; j < len(body); j++ {
				if body[j].Kind == parser.TokFatArrow {
					arrowIdx = j
					break
				}
			}
			if arrowIdx < 0 {
				break
			}
			condToks := stripNewlines(body[i+1 : arrowIdx])
			if !isAny && len(condToks) > 0 {
				// Evaluate condition against curCondPending (conditions in `if / else if` evaluate sequentially)
				curCondPending = w.processCondition(condToks, curCondPending, pendingJoin)
			}

			// Arm body: `{ ... }` or single expression
			bStart := arrowIdx + 1
			for bStart < len(body) && body[bStart].Kind == parser.TokNewline {
				bStart++
			}
			if bStart < len(body) && body[bStart].Kind == parser.TokLBrace {
				bEnd := findMatchingBrace(body, bStart)
				armOut := w.walkBlock(body[bStart+1:bEnd], curCondPending)
				armExits = append(armExits, armOut)
				i = bEnd + 1
			} else {
				stmtToks, nextIdx := readSimpleStmt(body, bStart)
				armOut := w.walkBlock(stmtToks, curCondPending)
				armExits = append(armExits, armOut)
				i = nextIdx
			}
			continue
		}
		i++
	}

	if !hasAny {
		// Implicit fallthrough branch when there is no `any`/`else`
		armExits = append(armExits, curCondPending)
	}
	return unionPending(armExits...)
}

func (w *kernelWalker) processCondition(condToks []parser.Token, pending []string, pendingJoin *bool) []string {
	waitedVars := extractWaitVars(condToks, w.fn.Futures, pending)
	for _, v := range waitedVars {
		w.fn.WaitVars[v] = true
	}

	var awaited []string
	isJoin := false
	if *pendingJoin {
		*pendingJoin = false
		if len(pending) > 0 {
			awaited = append(awaited, pending...)
			pending = nil
			isJoin = true
		}
	}
	if len(waitedVars) > 0 {
		consumed, rest := consumePendingFIFO(pending, waitedVars)
		awaited = appendUnique(awaited, consumed...)
		pending = rest
	}
	if len(awaited) > 0 {
		w.fn.Events = append(w.fn.Events, KernelEvent{
			NormTokens: normalizeKernelTokens(condToks, w.fn.Futures),
			HasWait:    true,
			IsJoin:     isJoin,
			Awaited:    awaited,
		})
	}
	return pending
}

// processSimpleStmt analyzes one Kernel IR statement, updating fn.Futures / fn.SendTargets /
// fn.WaitVars and emitting a KernelEvent when the statement sends and/or waits.
func (w *kernelWalker) processSimpleStmt(stmtToks []parser.Token, pending []string, pendingJoin *bool, allowSend bool) []string {
	// Strip any trailing `{ case ... }` handler block attached to `send ... { ... }`
	headToks := stripTrailingSendHandler(stmtToks)

	// 1. Check for `future<T>[...] var1, var2 [= ...]` declaration
	if futType, vars, ok := parseFutureDecl(w.ir, headToks); ok {
		for _, v := range vars {
			w.fn.Futures[v] = futType
		}
	}

	// 2. Extract any explicit `wait <var>` uses (excluding `wait send`)
	waitedVars := extractWaitVars(headToks, w.fn.Futures, pending)
	for _, v := range waitedVars {
		w.fn.WaitVars[v] = true
	}

	// 3. Check for `send` / `wait send`
	sendIdx, isWaitSend := -1, false
	if allowSend {
		sendIdx, isWaitSend = findSendToken(headToks)
	}

	// 4. Resolve waits BEFORE executing send (because `join` precedes the stmt, and
	// call arguments like `send @Gauge.trend(wait lv)` evaluate before dispatch!)
	var awaited []string
	isJoin := false
	if *pendingJoin {
		*pendingJoin = false
		if len(pending) > 0 {
			awaited = append(awaited, pending...)
			pending = nil
			isJoin = true
		}
	}
	if len(waitedVars) > 0 {
		consumed, rest := consumePendingFIFO(pending, waitedVars)
		awaited = appendUnique(awaited, consumed...)
		pending = rest
	}
	if isWaitSend && len(pending) > 0 {
		// Blocking `wait send` also awaits all earlier in-flight futures in FIFO order.
		awaited = appendUnique(awaited, pending...)
		pending = nil
	}

	// 5. Handle `send` dispatch
	var (
		hasSend     bool
		sendVar     string
		sendTarget  string
		sendFutType string
		callToks    []string
	)
	if sendIdx >= 0 {
		hasSend = true
		sendTarget, callToks = extractSendCall(headToks, sendIdx, w.fn.Futures)
		sendVar = extractSendLHS(headToks, sendIdx)
		if sendVar != "" {
			if !isWaitSend {
				w.fn.SendTargets[sendVar] = sendTarget
			}
			sendFutType = w.fn.Futures[sendVar]
		}
		if !isWaitSend {
			// Record newly dispatched future at the tail of FIFO `pending`
			key := sendVar
			if key == "" {
				key = sendTarget
			}
			pending = pushPending(pending, key)
		}
	}

	// 6. Emit event if anything happened on this statement
	if hasSend || len(awaited) > 0 {
		w.fn.Events = append(w.fn.Events, KernelEvent{
			NormTokens:  normalizeKernelTokens(headToks, w.fn.Futures),
			CallTokens:  callToks,
			HasSend:     hasSend,
			SendVar:     sendVar,
			SendTarget:  sendTarget,
			SendFutType: sendFutType,
			WaitSend:    isWaitSend,
			HasWait:     len(awaited) > 0,
			IsJoin:      isJoin,
			Awaited:     awaited,
		})
	}

	return pending
}

// ------------------------------------------------------------------
// Token & Statement Helpers for Kernel IR
// ------------------------------------------------------------------

func readSimpleStmt(toks []parser.Token, start int) ([]parser.Token, int) {
	var out []parser.Token
	parenDepth, bracketDepth, braceDepth := 0, 0, 0
	i := start
	for i < len(toks) {
		t := toks[i]
		if parenDepth == 0 && bracketDepth == 0 && braceDepth == 0 {
			if t.Kind == parser.TokNewline || t.Kind == parser.TokSemicolon {
				i++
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
		case parser.TokLBrace:
			braceDepth++
		case parser.TokRBrace:
			if braceDepth > 0 {
				braceDepth--
				if braceDepth == 0 && parenDepth == 0 && bracketDepth == 0 {
					out = append(out, t)
					i++
					return stripNewlines(out), i
				}
			}
		}
		out = append(out, t)
		i++
	}
	return stripNewlines(out), i
}

func stripNewlines(toks []parser.Token) []parser.Token {
	out := make([]parser.Token, 0, len(toks))
	for _, t := range toks {
		if t.Kind != parser.TokNewline {
			out = append(out, t)
		}
	}
	return out
}

func findStmtBrace(toks []parser.Token, start int) int {
	parenDepth, bracketDepth := 0, 0
	for i := start; i < len(toks); i++ {
		switch toks[i].Kind {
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
			if parenDepth == 0 && bracketDepth == 0 {
				return i
			}
		}
	}
	return -1
}

func findMatchingBrace(toks []parser.Token, openIdx int) int {
	depth := 0
	for i := openIdx; i < len(toks); i++ {
		switch toks[i].Kind {
		case parser.TokLBrace:
			depth++
		case parser.TokRBrace:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(toks) - 1
}

// stripTrailingSendHandler removes a `{ case ... }` block attached to the end of a `send` statement.
func stripTrailingSendHandler(toks []parser.Token) []parser.Token {
	if len(toks) == 0 || toks[len(toks)-1].Kind != parser.TokRBrace {
		return toks
	}
	// Walk backward from the closing `}` to find its matching `{`
	depth := 0
	openIdx := -1
	for i := len(toks) - 1; i >= 0; i-- {
		if toks[i].Kind == parser.TokRBrace {
			depth++
		} else if toks[i].Kind == parser.TokLBrace {
			depth--
			if depth == 0 {
				openIdx = i
				break
			}
		}
	}
	if openIdx <= 0 {
		return toks
	}
	// Only strip if the statement contains a `send` before `{`
	if idx, _ := findSendToken(toks[:openIdx]); idx >= 0 {
		return toks[:openIdx]
	}
	return toks
}

// parseFutureDecl checks for `future<T>[...] name1, name2 [= ...]`.
func parseFutureDecl(ir string, toks []parser.Token) (futType string, vars []string, ok bool) {
	if len(toks) < 5 {
		return "", nil, false
	}
	if toks[0].Kind != parser.TokIdent || toks[0].Text != "future" {
		return "", nil, false
	}
	if toks[1].Kind != parser.TokOp || toks[1].Text != "<" {
		return "", nil, false
	}
	gtIdx := findMatchingAngle(toks, 1)
	if gtIdx < 0 {
		return "", nil, false
	}
	typeEnd := gtIdx + 1
	// Include array / nullable suffixes like `future<Int>[]` or `future<Int>?`
	for typeEnd < len(toks) {
		if toks[typeEnd].Kind == parser.TokLBracket {
			for typeEnd < len(toks) && toks[typeEnd].Kind != parser.TokRBracket {
				typeEnd++
			}
			if typeEnd < len(toks) {
				typeEnd++
			}
			continue
		}
		if toks[typeEnd].Kind == parser.TokQuestion {
			typeEnd++
			continue
		}
		break
	}
	if typeEnd >= len(toks) {
		return "", nil, false
	}
	futType = ir[toks[0].Start:toks[typeEnd-1].End]

	// Collect declared variable names before `=` (or end of stmt)
	for i := typeEnd; i < len(toks); i++ {
		if toks[i].Kind == parser.TokAssign {
			break
		}
		if toks[i].Kind == parser.TokIdent {
			vars = append(vars, toks[i].Text)
		}
	}
	return futType, vars, len(vars) > 0
}

func findMatchingAngle(toks []parser.Token, openIdx int) int {
	depth := 0
	for i := openIdx; i < len(toks); i++ {
		if toks[i].Kind == parser.TokOp {
			if toks[i].Text == "<" {
				depth++
			} else if toks[i].Text == ">" {
				depth--
				if depth == 0 {
					return i
				}
			}
		}
	}
	return -1
}

// findSendToken finds a Kernel IR `send` keyword token (and whether it is preceded by `wait`).
func findSendToken(toks []parser.Token) (idx int, isWaitSend bool) {
	for i, t := range toks {
		if t.Kind != parser.TokIdent || t.Text != "send" {
			continue
		}
		if i+1 >= len(toks) {
			continue
		}
		nxt := toks[i+1]
		// In Kernel IR, `send` is followed by `@Service...`, `mod::@Service...`, or `fn(...)`
		isCall := nxt.Kind == parser.TokServiceIdent ||
			(nxt.Kind == parser.TokIdent && i+2 < len(toks) &&
				(toks[i+2].Kind == parser.TokColonColon || toks[i+2].Kind == parser.TokLParen || toks[i+2].Kind == parser.TokDot))
		if !isCall {
			continue
		}
		waitBefore := i > 0 && toks[i-1].Kind == parser.TokIdent && toks[i-1].Text == "wait"
		return i, waitBefore
	}
	return -1, false
}

// extractSendCall extracts the callee target string (e.g. "@Catalog.price", "stock::@Depot.level", "reading")
// and normalized call expression tokens starting right after `send`.
func extractSendCall(toks []parser.Token, sendIdx int, futures map[string]string) (target string, callNorm []string) {
	var sb strings.Builder
	parenIdx := -1
	for i := sendIdx + 1; i < len(toks); i++ {
		if toks[i].Kind == parser.TokLParen {
			parenIdx = i
			break
		}
		sb.WriteString(toks[i].Text)
	}
	target = sb.String()
	if parenIdx < 0 {
		return target, normalizeKernelTokens(toks[sendIdx+1:], futures)
	}
	// Find matching `)` of call
	depth := 0
	endIdx := parenIdx
	for i := parenIdx; i < len(toks); i++ {
		if toks[i].Kind == parser.TokLParen {
			depth++
		} else if toks[i].Kind == parser.TokRParen {
			depth--
			if depth == 0 {
				endIdx = i
				break
			}
		}
	}
	return target, normalizeKernelTokens(toks[sendIdx+1:endIdx+1], futures)
}

// extractSendLHS extracts the variable name assigned by a `send` statement, if any.
// Handles `tea = send ...`, `future<Int> a = send ...`, `xs = append(xs, send ...)`, `xs[i] = send ...`.
func extractSendLHS(toks []parser.Token, sendIdx int) string {
	assignIdx := -1
	for i := 0; i < sendIdx; i++ {
		if toks[i].Kind == parser.TokAssign {
			assignIdx = i
			break
		}
	}
	if assignIdx <= 0 {
		return ""
	}
	// If LHS is an index target like `xs[i] = ...`, take the base variable `xs`
	for i := 0; i < assignIdx; i++ {
		if toks[i].Kind == parser.TokLBracket && i > 0 && toks[i-1].Kind == parser.TokIdent {
			return toks[i-1].Text
		}
	}
	// Otherwise take the last identifier immediately before `=`
	for i := assignIdx - 1; i >= 0; i-- {
		if toks[i].Kind == parser.TokIdent {
			return toks[i].Text
		}
	}
	return ""
}

// extractWaitVars collects all variable names `v` appearing in `wait v` (excluding `wait send`).
func extractWaitVars(toks []parser.Token, futures map[string]string, pending []string) []string {
	var out []string
	seen := make(map[string]bool)
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Kind != parser.TokIdent || toks[i].Text != "wait" {
			continue
		}
		nxt := toks[i+1]
		if nxt.Kind != parser.TokIdent || nxt.Text == "send" {
			continue
		}
		if futures[nxt.Text] == "" && !containsString(pending, nxt.Text) {
			continue
		}
		if !seen[nxt.Text] {
			seen[nxt.Text] = true
			out = append(out, nxt.Text)
		}
	}
	return out
}

// normalizeKernelTokens strips Kernel IR lowering tokens (`future<T>` -> `T`, `send`, `wait`)
// so the resulting token slice matches the normalized source statement.
func normalizeKernelTokens(toks []parser.Token, futures map[string]string) []string {
	var out []string
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == parser.TokNewline || t.Kind == parser.TokComment || t.Kind == parser.TokSemicolon {
			continue
		}
		// Unwrap `future<T>` -> `T`
		if t.Kind == parser.TokIdent && t.Text == "future" && i+1 < len(toks) && toks[i+1].Kind == parser.TokOp && toks[i+1].Text == "<" {
			if gt := findMatchingAngle(toks, i+1); gt > i+1 {
				for j := i + 2; j < gt; j++ {
					if toks[j].Kind != parser.TokNewline {
						out = append(out, toks[j].Text)
					}
				}
				i = gt
				continue
			}
		}
		// Strip `wait` before `send` or before a known future identifier
		if t.Kind == parser.TokIdent && t.Text == "wait" && i+1 < len(toks) && toks[i+1].Kind == parser.TokIdent {
			nxt := toks[i+1].Text
			if nxt == "send" || futures[nxt] != "" {
				continue
			}
		}
		// Strip `send` before a call target
		if t.Kind == parser.TokIdent && t.Text == "send" && i+1 < len(toks) {
			nxt := toks[i+1]
			isCall := nxt.Kind == parser.TokServiceIdent ||
				(nxt.Kind == parser.TokIdent && i+2 < len(toks) &&
					(toks[i+2].Kind == parser.TokColonColon || toks[i+2].Kind == parser.TokLParen || toks[i+2].Kind == parser.TokDot))
			if isCall {
				continue
			}
		}
		out = append(out, t.Text)
	}
	return out
}

// ------------------------------------------------------------------
// FIFO Pending Queue Helpers
// ------------------------------------------------------------------

func pushPending(pending []string, key string) []string {
	// If key is already in pending (e.g. reassigned variable or array appended in loop),
	// move it to the tail to reflect the latest send position.
	out := make([]string, 0, len(pending)+1)
	for _, p := range pending {
		if p != key {
			out = append(out, p)
		}
	}
	return append(out, key)
}

// consumePendingFIFO implements Ritchie's FIFO wait rule:
// awaiting any future `v` awaits `v` AND every call sent before `v`.
func consumePendingFIFO(pending []string, waitedVars []string) (awaited, remaining []string) {
	maxIdx := -1
	for _, v := range waitedVars {
		for idx, p := range pending {
			if p == v && idx > maxIdx {
				maxIdx = idx
			}
		}
	}
	if maxIdx < 0 {
		return nil, pending
	}
	return cloneStrings(pending[:maxIdx+1]), cloneStrings(pending[maxIdx+1:])
}

func unionPending(branches ...[]string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, br := range branches {
		for _, v := range br {
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	return out
}

func cloneStrings(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	cp := make([]string, len(s))
	copy(cp, s)
	return cp
}

func containsString(s []string, target string) bool {
	for _, v := range s {
		if v == target {
			return true
		}
	}
	return false
}

func appendUnique(dst []string, items ...string) []string {
	for _, it := range items {
		if !containsString(dst, it) {
			dst = append(dst, it)
		}
	}
	return dst
}

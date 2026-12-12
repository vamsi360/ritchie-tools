package parser

import "strings"

// Parse builds a fault-tolerant AST of Ritchie top-level declarations and local bindings.
func Parse(src string) *File {
	rawTokens := Lex(src)
	p := &fileParser{
		src:       src,
		allTokens: rawTokens,
	}
	// Build filtered token slice (excluding newlines and comments) while preserving index mapping.
	for i, tok := range rawTokens {
		if tok.Kind == TokNewline || tok.Kind == TokComment {
			continue
		}
		p.toks = append(p.toks, tok)
		p.rawIdx = append(p.rawIdx, i)
	}
	f := &File{
		Source: src,
		Tokens: rawTokens,
	}
	p.parseTopLevel(f)
	return f
}

type fileParser struct {
	src       string
	allTokens []Token
	toks      []Token
	rawIdx    []int
	pos       int
}

func (p *fileParser) cur() Token {
	if p.pos >= len(p.toks) {
		return Token{Kind: TokEOF, Start: len(p.src), End: len(p.src)}
	}
	return p.toks[p.pos]
}

func (p *fileParser) peek(offset int) Token {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.toks) {
		return Token{Kind: TokEOF, Start: len(p.src), End: len(p.src)}
	}
	return p.toks[idx]
}

func (p *fileParser) advance() Token {
	t := p.cur()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *fileParser) leadingDoc(tokIdx int) string {
	if tokIdx >= len(p.rawIdx) {
		return ""
	}
	ri := p.rawIdx[tokIdx]
	targetLine := p.allTokens[ri].Line
	var lines []string
	expectLine := targetLine - 1
	for i := ri - 1; i >= 0; i-- {
		t := p.allTokens[i]
		if t.Kind == TokNewline {
			continue
		}
		if t.Kind == TokComment && t.Line == expectLine {
			lines = append([]string{cleanComment(t.Text)}, lines...)
			expectLine--
			continue
		}
		break
	}
	// Also check trailing inline comment on same line if no leading doc
	if len(lines) == 0 {
		for i := ri + 1; i < len(p.allTokens); i++ {
			t := p.allTokens[i]
			if t.Line > targetLine {
				break
			}
			if t.Kind == TokComment {
				lines = append(lines, cleanComment(t.Text))
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

func cleanComment(raw string) string {
	if strings.HasPrefix(raw, "//") {
		return strings.TrimSpace(raw[2:])
	}
	if strings.HasPrefix(raw, "/*") && strings.HasSuffix(raw, "*/") {
		return strings.TrimSpace(raw[2 : len(raw)-2])
	}
	return strings.TrimSpace(raw)
}

func (p *fileParser) parseTopLevel(f *File) {
	for p.cur().Kind != TokEOF {
		startPos := p.pos
		decl := p.tryParseDecl()
		if decl != nil {
			f.Decls = append(f.Decls, decl)
		}
		if p.pos == startPos {
			// Fault-tolerant recovery: advance past unrecognized token
			p.advance()
		}
	}
}

func (p *fileParser) tryParseDecl() *Decl {
	startIdx := p.pos
	t0 := p.cur()
	doc := p.leadingDoc(startIdx)

	switch t0.Kind {
	case TokErrorIdent:
		// Missing! { String item } | High! {} | Low!
		nameTok := p.advance()
		d := &Decl{
			Kind:     DeclError,
			Name:     nameTok.Text,
			FullName: nameTok.Text,
			NameSpan: Span{nameTok.Start, nameTok.End},
			Span:     Span{nameTok.Start, nameTok.End},
			Doc:      doc,
		}
		if p.cur().Kind == TokLBrace {
			fields, bodySpan := p.parseFieldList()
			d.Fields = fields
			d.BodySpan = bodySpan
			d.Span.End = bodySpan.End
		}
		return d

	case TokServiceIdent:
		// @Catalog {} or @Catalog.price(...) -> ... { ... }
		svcTok := p.advance()
		if p.cur().Kind == TokLBrace {
			bodySpan := p.skipBalanced(TokLBrace, TokRBrace)
			return &Decl{
				Kind:     DeclService,
				Name:     svcTok.Text,
				FullName: svcTok.Text,
				NameSpan: Span{svcTok.Start, svcTok.End},
				Span:     Span{svcTok.Start, bodySpan.End},
				BodySpan: bodySpan,
				Doc:      doc,
			}
		}
		if p.cur().Kind == TokDot && p.peek(1).Kind == TokIdent {
			p.advance() // '.'
			methTok := p.advance()
			return p.finishCallable(DeclServiceMethod, svcTok.Text, methTok, svcTok.Start, doc)
		}
		return nil

	case TokIdent:
		// Function: main() { ... } or greet(String name) -> String { ... }
		if p.peek(1).Kind == TokLParen {
			nameTok := p.advance()
			return p.finishCallable(DeclFunction, "", nameTok, nameTok.Start, doc)
		}
		// Might be a qualified constant type like `mod::Type CONST = ...`
		return p.tryParseConstant(startIdx, doc)

	case TokTypeIdent:
		// Could be:
		//   1. Type alias: Step = (Int) -> Int
		//   2. Method: Point.shift(Int dx) { ... }
		//   3. Struct or Enum: Point { ... } | Figure { CIRCLE, SQUARE }
		//   4. Constant: Int LIMIT = 42 | Int[] MISS = [-1]
		if p.peek(1).Kind == TokAssign {
			nameTok := p.advance()
			p.advance() // '='
			typStr, typSpan := p.parseType()
			return &Decl{
				Kind:      DeclTypeAlias,
				Name:      nameTok.Text,
				FullName:  nameTok.Text,
				NameSpan:  Span{nameTok.Start, nameTok.End},
				Span:      Span{nameTok.Start, typSpan.End},
				AliasType: typStr,
				Doc:       doc,
			}
		}
		if p.peek(1).Kind == TokDot && p.peek(2).Kind == TokIdent && p.peek(3).Kind == TokLParen {
			recvTok := p.advance()
			p.advance() // '.'
			methTok := p.advance()
			return p.finishCallable(DeclMethod, recvTok.Text, methTok, recvTok.Start, doc)
		}
		if p.peek(1).Kind == TokLBrace {
			nameTok := p.advance()
			if p.peek(1).Kind == TokConstIdent {
				members, bodySpan := p.parseEnumList()
				return &Decl{
					Kind:        DeclEnum,
					Name:        nameTok.Text,
					FullName:    nameTok.Text,
					NameSpan:    Span{nameTok.Start, nameTok.End},
					Span:        Span{nameTok.Start, bodySpan.End},
					BodySpan:    bodySpan,
					EnumMembers: members,
					Doc:         doc,
				}
			}
			fields, bodySpan := p.parseFieldList()
			return &Decl{
				Kind:     DeclStruct,
				Name:     nameTok.Text,
				FullName: nameTok.Text,
				NameSpan: Span{nameTok.Start, nameTok.End},
				Span:     Span{nameTok.Start, bodySpan.End},
				BodySpan: bodySpan,
				Fields:   fields,
				Doc:      doc,
			}
		}
		return p.tryParseConstant(startIdx, doc)

	case TokLBracket, TokLParen:
		// Map or function-type constant: [String: Int] RANK = ...
		return p.tryParseConstant(startIdx, doc)
	}
	return nil
}

func (p *fileParser) tryParseConstant(startIdx int, doc string) *Decl {
	save := p.pos
	typStr, typSpan := p.parseType()
	if typStr != "" && p.cur().Kind == TokConstIdent {
		nameTok := p.advance()
		valStart := nameTok.End
		valEnd := nameTok.End
		if p.cur().Kind == TokAssign {
			p.advance()
			valStart = p.cur().Start
			valEnd = p.skipExprToLineEnd()
		}
		return &Decl{
			Kind:      DeclConstant,
			Name:      nameTok.Text,
			FullName:  nameTok.Text,
			NameSpan:  Span{nameTok.Start, nameTok.End},
			Span:      Span{typSpan.Start, valEnd},
			AliasType: typStr,
			ValueText: strings.TrimSpace(p.src[valStart:valEnd]),
			Doc:       doc,
		}
	}
	p.pos = save
	return nil
}

func (p *fileParser) finishCallable(kind DeclKind, receiver string, nameTok Token, startByte int, doc string) *Decl {
	fullName := nameTok.Text
	if receiver != "" {
		fullName = receiver + "." + nameTok.Text
	}
	params := p.parseParamList()
	retType, errs := p.parseReturnClause()

	d := &Decl{
		Kind:       kind,
		Name:       nameTok.Text,
		Receiver:   receiver,
		FullName:   fullName,
		NameSpan:   Span{nameTok.Start, nameTok.End},
		Span:       Span{startByte, nameTok.End},
		Doc:        doc,
		Params:     params,
		ReturnType: retType,
		Errors:     errs,
	}

	if p.cur().Kind == TokLBrace {
		bodyStartIdx := p.pos
		bodySpan := p.skipBalanced(TokLBrace, TokRBrace)
		d.BodySpan = bodySpan
		d.Span.End = bodySpan.End

		// Add params as locals scoped to body
		for _, param := range params {
			d.Locals = append(d.Locals, LocalVar{
				Name:      param.Name,
				NameSpan:  param.NameSpan,
				Type:      param.Type,
				ScopeSpan: bodySpan,
				IsParam:   true,
			})
		}
		// Scan body tokens for local variable declarations, loop vars, and handle bindings
		p.extractLocalsInRange(bodyStartIdx, p.pos, bodySpan, &d.Locals)
	}
	return d
}

func (p *fileParser) parseParamList() []Param {
	if p.cur().Kind != TokLParen {
		return nil
	}
	p.advance() // '('
	var params []Param
	for p.cur().Kind != TokEOF && p.cur().Kind != TokRParen {
		pStart := p.cur().Start
		typStr, typSpan := p.parseType()
		if typStr == "" {
			p.advance()
			continue
		}
		if p.cur().Kind != TokIdent {
			continue
		}
		nameTok := p.advance()
		pEnd := nameTok.End
		var defText string
		if p.cur().Kind == TokAssign {
			p.advance()
			dStart := p.cur().Start
			dEnd := p.skipDefaultValue()
			pEnd = dEnd
			defText = strings.TrimSpace(p.src[dStart:dEnd])
		}
		params = append(params, Param{
			Name:        nameTok.Text,
			NameSpan:    Span{nameTok.Start, nameTok.End},
			Type:        typStr,
			TypeSpan:    typSpan,
			DefaultText: defText,
			Span:        Span{pStart, pEnd},
		})
		if p.cur().Kind == TokComma {
			p.advance()
		}
	}
	if p.cur().Kind == TokRParen {
		p.advance()
	}
	return params
}

func (p *fileParser) parseReturnClause() (string, []string) {
	if p.cur().Kind != TokArrow {
		return "", nil
	}
	p.advance() // '->'
	var retType string
	if p.cur().Kind == TokKeyword && p.cur().Text == "none" {
		retType = "none"
		p.advance()
	} else {
		retType, _ = p.parseType()
	}
	var errs []string
	for p.cur().Kind == TokPipe {
		p.advance() // '|'
		if p.cur().Kind == TokIdent && p.peek(1).Kind == TokColonColon && p.peek(2).Kind == TokErrorIdent {
			mod := p.advance().Text
			p.advance() // '::'
			en := p.advance().Text
			errs = append(errs, mod+"::"+en)
		} else if p.cur().Kind == TokErrorIdent {
			errs = append(errs, p.advance().Text)
		} else {
			break
		}
	}
	return retType, errs
}

func (p *fileParser) parseFieldList() ([]Field, Span) {
	start := p.cur().Start
	if p.cur().Kind != TokLBrace {
		return nil, Span{start, start}
	}
	p.advance() // '{'
	var fields []Field
	for p.cur().Kind != TokEOF && p.cur().Kind != TokRBrace {
		fStart := p.cur().Start
		typStr, typSpan := p.parseType()
		if typStr == "" || p.cur().Kind != TokIdent {
			p.advance()
			continue
		}
		nameTok := p.advance()
		fEnd := nameTok.End
		var defText string
		if p.cur().Kind == TokAssign {
			p.advance()
			dStart := p.cur().Start
			dEnd := p.skipFieldDefault()
			fEnd = dEnd
			defText = strings.TrimSpace(p.src[dStart:dEnd])
		}
		fields = append(fields, Field{
			Name:        nameTok.Text,
			NameSpan:    Span{nameTok.Start, nameTok.End},
			Type:        typStr,
			TypeSpan:    typSpan,
			DefaultText: defText,
			Span:        Span{fStart, fEnd},
		})
		if p.cur().Kind == TokComma || p.cur().Kind == TokSemicolon {
			p.advance()
		}
	}
	end := p.cur().End
	if p.cur().Kind == TokRBrace {
		end = p.advance().End
	}
	return fields, Span{start, end}
}

func (p *fileParser) parseEnumList() ([]EnumMember, Span) {
	start := p.cur().Start
	p.advance() // '{'
	var members []EnumMember
	for p.cur().Kind != TokEOF && p.cur().Kind != TokRBrace {
		if p.cur().Kind == TokConstIdent {
			mTok := p.advance()
			end := mTok.End
			if p.cur().Kind == TokAssign {
				p.advance()
				end = p.skipFieldDefault()
			}
			members = append(members, EnumMember{
				Name:     mTok.Text,
				NameSpan: Span{mTok.Start, mTok.End},
				Span:     Span{mTok.Start, end},
			})
			if p.cur().Kind == TokComma {
				p.advance()
			}
		} else {
			p.advance()
		}
	}
	end := p.cur().End
	if p.cur().Kind == TokRBrace {
		end = p.advance().End
	}
	return members, Span{start, end}
}

// parseType parses any Ritchie type expression:
//   Int, stock::Item, Int[], Byte[32], [String: Decimal], Int?, (Int, Int) -> Int, (Int, Bool)
func (p *fileParser) parseType() (string, Span) {
	startPos := p.pos
	startByte := p.cur().Start

	switch p.cur().Kind {
	case TokTypeIdent:
		p.advance()
	case TokIdent:
		if p.peek(1).Kind == TokColonColon && p.peek(2).Kind == TokTypeIdent {
			p.advance()
			p.advance()
			p.advance()
		} else {
			return "", Span{startByte, startByte}
		}
	case TokLBracket:
		// [K: V]
		p.advance()
		k, _ := p.parseType()
		if k == "" || p.cur().Kind != TokColon {
			p.pos = startPos
			return "", Span{startByte, startByte}
		}
		p.advance()
		v, _ := p.parseType()
		if v == "" || p.cur().Kind != TokRBracket {
			p.pos = startPos
			return "", Span{startByte, startByte}
		}
		p.advance()
	case TokLParen:
		// Tuple type (A, B) or function type (A, B) -> C
		p.advance()
		count := 0
		for p.cur().Kind != TokEOF && p.cur().Kind != TokRParen {
			t, _ := p.parseType()
			if t == "" {
				p.pos = startPos
				return "", Span{startByte, startByte}
			}
			count++
			if p.cur().Kind == TokComma {
				p.advance()
			} else {
				break
			}
		}
		if p.cur().Kind != TokRParen {
			p.pos = startPos
			return "", Span{startByte, startByte}
		}
		p.advance()
		if p.cur().Kind == TokArrow {
			p.advance()
			if p.cur().Kind == TokKeyword && p.cur().Text == "none" {
				p.advance()
			} else {
				rt, _ := p.parseType()
				if rt == "" {
					p.pos = startPos
					return "", Span{startByte, startByte}
				}
			}
		} else if count < 2 {
			// Single parenthesized type isn't a tuple or function type
			p.pos = startPos
			return "", Span{startByte, startByte}
		}
	default:
		return "", Span{startByte, startByte}
	}

	// Suffixes: [], [N], ?
	for {
		if p.cur().Kind == TokLBracket {
			if p.peek(1).Kind == TokRBracket {
				p.advance()
				p.advance()
				continue
			}
			if p.peek(1).Kind == TokInt && p.peek(2).Kind == TokRBracket {
				p.advance()
				p.advance()
				p.advance()
				continue
			}
		}
		if p.cur().Kind == TokQuestion {
			p.advance()
			continue
		}
		break
	}

	endByte := p.toks[p.pos-1].End
	return strings.TrimSpace(p.src[startByte:endByte]), Span{startByte, endByte}
}

func (p *fileParser) skipBalanced(open, close TokenKind) Span {
	start := p.cur().Start
	if p.cur().Kind != open {
		return Span{start, start}
	}
	depth := 0
	end := start
	for p.cur().Kind != TokEOF {
		t := p.advance()
		end = t.End
		if t.Kind == open {
			depth++
		} else if t.Kind == close {
			depth--
			if depth == 0 {
				break
			}
		}
	}
	return Span{start, end}
}

func (p *fileParser) skipDefaultValue() int {
	depth := 0
	end := p.cur().Start
	for p.cur().Kind != TokEOF {
		k := p.cur().Kind
		if depth == 0 && (k == TokComma || k == TokRParen) {
			break
		}
		if k == TokLParen || k == TokLBracket || k == TokLBrace {
			depth++
		} else if k == TokRParen || k == TokRBracket || k == TokRBrace {
			if depth > 0 {
				depth--
			}
		}
		end = p.advance().End
	}
	return end
}

func (p *fileParser) skipFieldDefault() int {
	depth := 0
	line := p.cur().Line
	end := p.cur().Start
	for p.cur().Kind != TokEOF {
		t := p.cur()
		if depth == 0 && (t.Kind == TokComma || t.Kind == TokSemicolon || t.Kind == TokRBrace || t.Line > line) {
			break
		}
		if t.Kind == TokLParen || t.Kind == TokLBracket || t.Kind == TokLBrace {
			depth++
		} else if t.Kind == TokRParen || t.Kind == TokRBracket || t.Kind == TokRBrace {
			if depth > 0 {
				depth--
			}
		}
		end = p.advance().End
	}
	return end
}

func (p *fileParser) skipExprToLineEnd() int {
	depth := 0
	line := p.cur().Line
	end := p.cur().Start
	for p.cur().Kind != TokEOF {
		t := p.cur()
		if depth == 0 && t.Line > line {
			break
		}
		if t.Kind == TokLParen || t.Kind == TokLBracket || t.Kind == TokLBrace {
			depth++
		} else if t.Kind == TokRParen || t.Kind == TokRBracket || t.Kind == TokRBrace {
			if depth > 0 {
				depth--
			}
		}
		end = p.advance().End
	}
	return end
}

// extractLocalsInRange scans statements inside a function/method body to record
// typed local declarations, loop variables, and handle error bindings with accurate scope spans.
func (p *fileParser) extractLocalsInRange(startIdx, endIdx int, fnBodySpan Span, out *[]LocalVar) {
	save := p.pos
	defer func() { p.pos = save }()

	// Track nested block spans via a stack.
	scopeStack := []Span{fnBodySpan}

	p.pos = startIdx + 1 // skip opening '{'
	prevLine := -1
	stmtStart := true

	for p.pos < endIdx-1 {
		t := p.cur()
		if t.Line != prevLine {
			stmtStart = true
		}

		// Handle nested blocks
		if t.Kind == TokLBrace {
			bSpan := p.peekBalancedSpan(p.pos)
			scopeStack = append(scopeStack, bSpan)
			p.advance()
			prevLine = t.Line
			stmtStart = true
			continue
		}
		if t.Kind == TokRBrace {
			if len(scopeStack) > 1 {
				scopeStack = scopeStack[:len(scopeStack)-1]
			}
			p.advance()
			prevLine = t.Line
			stmtStart = false
			continue
		}
		if t.Kind == TokSemicolon {
			p.advance()
			stmtStart = true
			continue
		}

		curScope := scopeStack[len(scopeStack)-1]

		// `for x in ...` or `for k, v in ...`
		if t.Kind == TokKeyword && t.Text == "for" {
			p.advance()
			if p.cur().Kind == TokIdent {
				v1 := p.cur()
				if p.peek(1).Kind == TokKeyword && p.peek(1).Text == "in" {
					loopScope := p.findNextBlockSpan(p.pos, endIdx, curScope)
					*out = append(*out, LocalVar{
						Name:      v1.Text,
						NameSpan:  Span{v1.Start, v1.End},
						Type:      "inferred",
						ScopeSpan: loopScope,
						IsLoopVar: true,
					})
				} else if p.peek(1).Kind == TokComma && p.peek(2).Kind == TokIdent && p.peek(3).Kind == TokKeyword && p.peek(3).Text == "in" {
					v2 := p.peek(2)
					loopScope := p.findNextBlockSpan(p.pos, endIdx, curScope)
					*out = append(*out, LocalVar{
						Name:      v1.Text,
						NameSpan:  Span{v1.Start, v1.End},
						Type:      "inferred",
						ScopeSpan: loopScope,
						IsLoopVar: true,
					}, LocalVar{
						Name:      v2.Text,
						NameSpan:  Span{v2.Start, v2.End},
						Type:      "inferred",
						ScopeSpan: loopScope,
						IsLoopVar: true,
					})
				}
			}
			prevLine = t.Line
			stmtStart = false
			continue
		}

		// `handle Low! e => ...` or inside `handle { Low! e => ... }`
		if t.Kind == TokErrorIdent && p.peek(1).Kind == TokIdent && p.peek(2).Kind == TokFatArrow {
			errType := t.Text
			bindTok := p.peek(1)
			armScope := curScope
			if p.peek(3).Kind == TokLBrace {
				armScope = p.peekBalancedSpan(p.pos + 3)
			}
			*out = append(*out, LocalVar{
				Name:      bindTok.Text,
				NameSpan:  Span{bindTok.Start, bindTok.End},
				Type:      errType,
				ScopeSpan: armScope,
				IsBinding: true,
			})
			p.pos += 3
			prevLine = t.Line
			stmtStart = false
			continue
		}

		// Local variable declaration at statement start:
		//   Decimal tea, scone, cake
		//   DateTime start = r::Clock.time()
		//   [String: Decimal] prices = ...
		//   Int n, Bool ok = pair()
		if stmtStart {
			if p.tryParseLocalDecl(curScope, out) {
				prevLine = t.Line
				stmtStart = false
				continue
			}
		}

		prevLine = t.Line
		stmtStart = false
		p.advance()
	}
}

func (p *fileParser) tryParseLocalDecl(scope Span, out *[]LocalVar) bool {
	save := p.pos
	typStr, _ := p.parseType()
	if typStr == "" || p.cur().Kind != TokIdent {
		p.pos = save
		return false
	}
	var added []LocalVar
	first := p.advance()
	added = append(added, LocalVar{
		Name:      first.Text,
		NameSpan:  Span{first.Start, first.End},
		Type:      typStr,
		ScopeSpan: scope,
	})
	for p.cur().Kind == TokComma {
		p.advance() // ','
		// Check if another typed binding follows (`Bool ok`) or another name of same type (`scone`)
		subSave := p.pos
		subType, _ := p.parseType()
		if subType != "" && p.cur().Kind == TokIdent {
			nt := p.advance()
			added = append(added, LocalVar{
				Name:      nt.Text,
				NameSpan:  Span{nt.Start, nt.End},
				Type:      subType,
				ScopeSpan: scope,
			})
			continue
		}
		p.pos = subSave
		if p.cur().Kind == TokIdent {
			nt := p.advance()
			added = append(added, LocalVar{
				Name:      nt.Text,
				NameSpan:  Span{nt.Start, nt.End},
				Type:      typStr,
				ScopeSpan: scope,
			})
			continue
		}
		break
	}
	*out = append(*out, added...)
	return true
}

func (p *fileParser) peekBalancedSpan(idx int) Span {
	start := p.toks[idx].Start
	depth := 0
	end := start
	for i := idx; i < len(p.toks); i++ {
		t := p.toks[i]
		end = t.End
		if t.Kind == TokLBrace {
			depth++
		} else if t.Kind == TokRBrace {
			depth--
			if depth == 0 {
				break
			}
		}
	}
	return Span{start, end}
}

func (p *fileParser) findNextBlockSpan(fromIdx, endIdx int, fallback Span) Span {
	for i := fromIdx; i < endIdx; i++ {
		if p.toks[i].Kind == TokLBrace {
			return p.peekBalancedSpan(i)
		}
	}
	return fallback
}

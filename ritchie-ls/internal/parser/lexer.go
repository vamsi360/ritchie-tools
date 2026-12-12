package parser

import (
	"unicode"
	"unicode/utf8"
)

type TokenKind int

const (
	TokEOF TokenKind = iota
	TokNewline
	TokComment

	// Identifiers by Ritchie naming class
	TokIdent        // lowercase / _
	TokTypeIdent    // PascalCase or single uppercase type param
	TokConstIdent   // ALL_CAPS (2+ chars)
	TokServiceIdent // @Catalog
	TokErrorIdent   // Missing!
	TokKeyword

	// Literals
	TokInt
	TokFloat
	TokDuration
	TokDate
	TokTime
	TokString
	TokRawString
	TokFStringPart // raw text slice of f-string including quotes/delimiters
	TokFExprStart  // '{' inside f-string
	TokFExprEnd    // '}' inside f-string

	// Punctuation & Operators
	TokLParen
	TokRParen
	TokLBrace
	TokRBrace
	TokLBracket
	TokRBracket
	TokComma
	TokDot
	TokColon
	TokColonColon
	TokSemicolon
	TokArrow    // ->
	TokFatArrow // =>
	TokPipe     // |
	TokQuestion // ?
	TokCoalesce // ??
	TokAssign   // =
	TokOp       // +, -, *, /, %, +=, -=, ==, !=, <, <=, >, >=
	TokAt       // lone '@' (mid-edit trigger!)
	TokBang     // lone '!'
	TokUnknown
)

var Keywords = map[string]bool{
	"and": true, "any": true, "break": true, "case": true, "contract": true,
	"continue": true, "create": true, "else": true, "embed": true,
	"exhaustive": true, "false": true, "for": true, "handle": true, "if": true,
	"in": true, "is": true, "match": true, "none": true, "not": true,
	"or": true, "resume": true, "return": true, "self": true, "then": true,
	"true": true, "unique": true, "where": true,
}

type Token struct {
	Kind  TokenKind
	Text  string
	Start int // byte offset
	End   int // byte offset
	Line  int // 0-based
	Col   int // 0-based byte col on line
}

// Lex tokenizes Ritchie source code, preserving comments and tokenizing inside
// f-string `{...}` interpolations so hover, references, and semantic tokens work inside f-strings.
func Lex(src string) []Token {
	l := &lexer{src: src}
	l.run()
	return l.tokens
}

type lexer struct {
	src    string
	pos    int
	line   int
	col    int
	tokens []Token
}

func (l *lexer) emit(kind TokenKind, start, line, col int) {
	l.tokens = append(l.tokens, Token{
		Kind:  kind,
		Text:  l.src[start:l.pos],
		Start: start,
		End:   l.pos,
		Line:  line,
		Col:   col,
	})
}

func (l *lexer) advance() byte {
	ch := l.src[l.pos]
	l.pos++
	if ch == '\n' {
		l.line++
		l.col = 0
	} else {
		l.col++
	}
	return ch
}

func (l *lexer) peek(offset int) byte {
	idx := l.pos + offset
	if idx >= len(l.src) {
		return 0
	}
	return l.src[idx]
}

func (l *lexer) run() {
	for l.pos < len(l.src) {
		l.scanOne()
	}
	l.tokens = append(l.tokens, Token{
		Kind:  TokEOF,
		Start: l.pos,
		End:   l.pos,
		Line:  l.line,
		Col:   l.col,
	})
}

func (l *lexer) scanOne() {
	ch := l.src[l.pos]
	switch ch {
	case ' ', '\t', '\r':
		l.advance()
		return
	case '\n':
		start, line, col := l.pos, l.line, l.col
		l.advance()
		l.emit(TokNewline, start, line, col)
		return
	}

	start, line, col := l.pos, l.line, l.col

	// Comments
	if ch == '/' && l.peek(1) == '/' {
		for l.pos < len(l.src) && l.src[l.pos] != '\n' {
			l.advance()
		}
		l.emit(TokComment, start, line, col)
		return
	}
	if ch == '/' && l.peek(1) == '*' {
		l.advance()
		l.advance()
		for l.pos < len(l.src) {
			if l.src[l.pos] == '*' && l.peek(1) == '/' {
				l.advance()
				l.advance()
				break
			}
			l.advance()
		}
		l.emit(TokComment, start, line, col)
		return
	}

	// F-string
	if ch == 'f' && l.peek(1) == '"' {
		l.scanFString()
		return
	}

	// Quoted string
	if ch == '"' {
		l.advance()
		for l.pos < len(l.src) {
			c := l.advance()
			if c == '\\' && l.pos < len(l.src) {
				l.advance()
				continue
			}
			if c == '"' {
				break
			}
		}
		l.emit(TokString, start, line, col)
		return
	}

	// Raw backtick string
	if ch == '`' {
		l.advance()
		for l.pos < len(l.src) {
			if l.advance() == '`' {
				break
			}
		}
		l.emit(TokRawString, start, line, col)
		return
	}

	// Service identifier: @Catalog or lone @
	if ch == '@' {
		l.advance()
		if l.pos < len(l.src) && isIdentStart(l.src[l.pos]) {
			for l.pos < len(l.src) && isIdentContinue(l.src[l.pos]) {
				l.advance()
			}
			l.emit(TokServiceIdent, start, line, col)
		} else {
			l.emit(TokAt, start, line, col)
		}
		return
	}

	// Numbers & durations
	if ch >= '0' && ch <= '9' {
		l.scanNumber(start, line, col)
		return
	}

	// Date literal: dYYYY-MM-DD
	if ch == 'd' && l.matchDate() {
		l.pos += 11
		l.col += 11
		l.emit(TokDate, start, line, col)
		return
	}

	// Time literal: tHH:MM:SS(.frac)?
	if ch == 't' && l.matchTime() {
		l.pos += 9
		l.col += 9
		if l.pos < len(l.src) && l.src[l.pos] == '.' {
			l.advance()
			for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
				l.advance()
			}
		}
		l.emit(TokTime, start, line, col)
		return
	}

	// Identifiers, Keywords, Types, Constants, Errors
	if isIdentStart(ch) {
		for l.pos < len(l.src) && isIdentContinue(l.src[l.pos]) {
			l.advance()
		}
		word := l.src[start:l.pos]
		if Keywords[word] {
			l.emit(TokKeyword, start, line, col)
			return
		}
		if word[0] >= 'A' && word[0] <= 'Z' {
			// Error identifier ends with '!' (not '!=')
			if l.pos < len(l.src) && l.src[l.pos] == '!' && l.peek(1) != '=' {
				l.advance()
				l.emit(TokErrorIdent, start, line, col)
				return
			}
			if isAllCapsConst(word) {
				l.emit(TokConstIdent, start, line, col)
				return
			}
			l.emit(TokTypeIdent, start, line, col)
			return
		}
		l.emit(TokIdent, start, line, col)
		return
	}

	// Two-char punctuation / operators
	next := l.peek(1)
	switch {
	case ch == ':' && next == ':':
		l.advance()
		l.advance()
		l.emit(TokColonColon, start, line, col)
		return
	case ch == '-' && next == '>':
		l.advance()
		l.advance()
		l.emit(TokArrow, start, line, col)
		return
	case ch == '=' && next == '>':
		l.advance()
		l.advance()
		l.emit(TokFatArrow, start, line, col)
		return
	case ch == '?' && next == '?':
		l.advance()
		l.advance()
		l.emit(TokCoalesce, start, line, col)
		return
	case (ch == '+' || ch == '-' || ch == '*' || ch == '/' || ch == '%' || ch == '=' || ch == '!' || ch == '<' || ch == '>') && next == '=':
		l.advance()
		l.advance()
		l.emit(TokOp, start, line, col)
		return
	}

	// Single-char tokens
	l.advance()
	switch ch {
	case '(':
		l.emit(TokLParen, start, line, col)
	case ')':
		l.emit(TokRParen, start, line, col)
	case '{':
		l.emit(TokLBrace, start, line, col)
	case '}':
		l.emit(TokRBrace, start, line, col)
	case '[':
		l.emit(TokLBracket, start, line, col)
	case ']':
		l.emit(TokRBracket, start, line, col)
	case ',':
		l.emit(TokComma, start, line, col)
	case '.':
		l.emit(TokDot, start, line, col)
	case ':':
		l.emit(TokColon, start, line, col)
	case ';':
		l.emit(TokSemicolon, start, line, col)
	case '|':
		l.emit(TokPipe, start, line, col)
	case '?':
		l.emit(TokQuestion, start, line, col)
	case '=':
		l.emit(TokAssign, start, line, col)
	case '+', '-', '*', '/', '%', '<', '>':
		l.emit(TokOp, start, line, col)
	case '!':
		l.emit(TokBang, start, line, col)
	default:
		// Consume remainder of multi-byte UTF-8 rune if needed
		if ch >= 0x80 {
			_, size := utf8.DecodeRuneInString(l.src[start:])
			for i := 1; i < size && l.pos < len(l.src); i++ {
				l.advance()
			}
		}
		l.emit(TokUnknown, start, line, col)
	}
}

func (l *lexer) scanFString() {
	partStart, partLine, partCol := l.pos, l.line, l.col
	l.advance() // 'f'
	l.advance() // '"'

	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '\\' && l.pos+1 < len(l.src) {
			l.advance()
			l.advance()
			continue
		}
		if ch == '"' {
			l.advance()
			l.emit(TokFStringPart, partStart, partLine, partCol)
			return
		}
		if ch == '{' && l.peek(1) == '{' {
			l.advance()
			l.advance()
			continue
		}
		if ch == '}' && l.peek(1) == '}' {
			l.advance()
			l.advance()
			continue
		}
		if ch == '{' {
			if l.pos > partStart {
				l.emit(TokFStringPart, partStart, partLine, partCol)
			}
			bStart, bLine, bCol := l.pos, l.line, l.col
			l.advance()
			l.emit(TokFExprStart, bStart, bLine, bCol)

			depth := 1
			for l.pos < len(l.src) && depth > 0 {
				c := l.src[l.pos]
				if c == '{' {
					depth++
					l.scanOne()
				} else if c == '}' {
					depth--
					if depth == 0 {
						eStart, eLine, eCol := l.pos, l.line, l.col
						l.advance()
						l.emit(TokFExprEnd, eStart, eLine, eCol)
						break
					}
					l.scanOne()
				} else if c == '"' || c == '\n' {
					// Unterminated interpolation recovery
					break
				} else {
					l.scanOne()
				}
			}
			partStart, partLine, partCol = l.pos, l.line, l.col
			continue
		}
		l.advance()
	}
	if l.pos > partStart {
		l.emit(TokFStringPart, partStart, partLine, partCol)
	}
}

func (l *lexer) scanNumber(start, line, col int) {
	if l.src[l.pos] == '0' && (l.peek(1) == 'x' || l.peek(1) == 'X') {
		l.advance()
		l.advance()
		for l.pos < len(l.src) && isHexDigit(l.src[l.pos]) {
			l.advance()
		}
		l.emit(TokInt, start, line, col)
		return
	}
	for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
		l.advance()
	}
	if l.pos < len(l.src) && l.src[l.pos] == '.' && l.peek(1) >= '0' && l.peek(1) <= '9' {
		l.advance()
		for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
			l.advance()
		}
		if l.pos < len(l.src) && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
			l.advance()
			if l.pos < len(l.src) && (l.src[l.pos] == '+' || l.src[l.pos] == '-') {
				l.advance()
			}
			for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
				l.advance()
			}
		}
		l.emit(TokFloat, start, line, col)
		return
	}
	// Check duration unit suffix: ns, us, ms, s, m, h, d
	if l.matchDurationUnit() {
		l.emit(TokDuration, start, line, col)
		return
	}
	l.emit(TokInt, start, line, col)
}

func (l *lexer) matchDurationUnit() bool {
	rem := l.src[l.pos:]
	for _, u := range []string{"ns", "us", "ms", "s", "m", "h", "d"} {
		if len(rem) >= len(u) && rem[:len(u)] == u {
			if len(rem) == len(u) || !isIdentContinue(rem[len(u)]) {
				for range u {
					l.advance()
				}
				return true
			}
		}
	}
	return false
}

func (l *lexer) matchDate() bool {
	rem := l.src[l.pos:]
	if len(rem) < 11 {
		return false
	}
	if rem[0] != 'd' || rem[5] != '-' || rem[8] != '-' {
		return false
	}
	for _, idx := range []int{1, 2, 3, 4, 6, 7, 9, 10} {
		if rem[idx] < '0' || rem[idx] > '9' {
			return false
		}
	}
	if len(rem) > 11 && isIdentContinue(rem[11]) {
		return false
	}
	return true
}

func (l *lexer) matchTime() bool {
	rem := l.src[l.pos:]
	if len(rem) < 9 {
		return false
	}
	if rem[0] != 't' || rem[3] != ':' || rem[6] != ':' {
		return false
	}
	for _, idx := range []int{1, 2, 4, 5, 7, 8} {
		if rem[idx] < '0' || rem[idx] > '9' {
			return false
		}
	}
	return true
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentContinue(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isAllCapsConst(s string) bool {
	if len(s) < 2 {
		return false
	}
	hasUpper := false
	for _, r := range s {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsUpper(r) {
			hasUpper = true
		}
	}
	return hasUpper
}

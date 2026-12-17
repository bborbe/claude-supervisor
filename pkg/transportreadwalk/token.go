// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadwalk

import (
	"context"
	"strings"

	"github.com/bborbe/errors"
)

// tokenKind classifies one Python token the walk's parser needs.
type tokenKind int

const (
	tokEOF tokenKind = iota
	tokName
	tokNumber
	tokString
	tokOp
	tokNewline
	tokIndent
	tokDedent
)

// token is one lexical unit. `text` is the identifier name, the operator, or the
// raw string literal (prefix, quotes and body together).
type token struct {
	kind tokenKind
	text string
}

// tokenizer is a minimal Python 3 tokenizer: enough of the lexical grammar to
// feed the structural parser that finds function definitions, assignments and
// calls. It reproduces the parts the walk depends on — indentation, logical
// lines, bracket continuation, string prefixes (including f-strings) and
// comments — and nothing else.
type tokenizer struct {
	src      string
	pos      int
	line     int
	indent   []int
	pending  []token
	atBOL    bool
	paren    int
	lastKind tokenKind
}

// tokenize turns Python source into the token stream the parser consumes.
func tokenize(src string) ([]token, error) {
	t := &tokenizer{src: src, line: 1, indent: []int{0}, atBOL: true}
	var out []token
	for {
		tok, err := t.next()
		if err != nil {
			return nil, err
		}
		out = append(out, tok)
		t.lastKind = tok.kind
		if tok.kind == tokEOF {
			return out, nil
		}
	}
}

// next returns the next token, skipping whitespace, comments and continuations.
func (t *tokenizer) next() (token, error) {
	if len(t.pending) > 0 {
		tok := t.pending[0]
		t.pending = t.pending[1:]
		return tok, nil
	}
	for {
		if t.atBOL && t.paren == 0 {
			tok, ok, err := t.indentation()
			if err != nil {
				return token{}, err
			}
			if ok {
				return tok, nil
			}
			if t.atBOL {
				continue
			}
		}
		if t.pos >= len(t.src) {
			return t.eof(), nil
		}
		tok, handled := t.consumeTrivia()
		if handled {
			return tok, nil
		}
		if t.pos >= len(t.src) {
			return t.eof(), nil
		}
		return t.lexToken()
	}
}

// consumeTrivia skips whitespace, comments and backslash continuations. It
// reports handled=true with a NEWLINE token when a logical line ends.
func (t *tokenizer) consumeTrivia() (token, bool) {
	for t.pos < len(t.src) {
		c := t.src[t.pos]
		if c == ' ' || c == '\t' || c == '\f' {
			t.pos++
			continue
		}
		if c == '#' {
			t.skipComment()
			continue
		}
		if c == '\\' && t.pos+1 < len(t.src) &&
			(t.src[t.pos+1] == '\n' || t.src[t.pos+1] == '\r') {
			t.pos++
			t.skipNewline()
			continue
		}
		if c == '\n' || c == '\r' {
			t.skipNewline()
			if t.paren > 0 {
				continue
			}
			t.atBOL = true
			return token{kind: tokNewline}, true
		}
		return token{}, false
	}
	return token{}, false
}

// eof flushes a pending logical line end, the remaining DEDENTs, then EOF.
// Python's tokenizer emits a synthetic NEWLINE before the DEDENTs when the file
// ends inside an indented block with no trailing newline.
func (t *tokenizer) eof() token {
	if t.lastKind != tokNewline && t.lastKind != tokIndent && t.lastKind != tokDedent &&
		t.lastKind != tokEOF {
		return token{kind: tokNewline}
	}
	if len(t.indent) > 1 {
		t.indent = t.indent[:len(t.indent)-1]
		return token{kind: tokDedent}
	}
	return token{kind: tokEOF}
}

// indentation measures the indentation of a logical line and emits INDENT or
// DEDENT when it changed. It reports ok=false when no token is due (same level,
// or a blank or comment-only line that was skipped).
func (t *tokenizer) indentation() (token, bool, error) {
	col := 0
measure:
	for t.pos < len(t.src) {
		switch t.src[t.pos] {
		case ' ':
			col++
		case '\t':
			col = (col/8 + 1) * 8
		case '\f':
			col = 0
		default:
			break measure
		}
		t.pos++
	}
	if t.pos >= len(t.src) {
		t.atBOL = false
		return token{}, false, nil
	}
	if c := t.src[t.pos]; c == '\n' || c == '\r' || c == '#' {
		t.skipComment()
		if t.pos < len(t.src) {
			t.skipNewline()
		}
		return token{}, false, nil
	}
	t.atBOL = false
	top := t.indent[len(t.indent)-1]
	if col > top {
		t.indent = append(t.indent, col)
		return token{kind: tokIndent}, true, nil
	}
	if col < top {
		return t.dedent(col)
	}
	return token{}, false, nil
}

// dedent pops indentation levels down to col and returns one DEDENT token,
// queueing the rest.
func (t *tokenizer) dedent(col int) (token, bool, error) {
	count := 0
	for len(t.indent) > 1 && t.indent[len(t.indent)-1] > col {
		t.indent = t.indent[:len(t.indent)-1]
		count++
	}
	if t.indent[len(t.indent)-1] != col {
		lineEnd := t.pos
		for lineEnd < len(t.src) && t.src[lineEnd] != '\n' && lineEnd < t.pos+60 {
			lineEnd++
		}
		return token{}, false, errors.Errorf(context.Background(), "inconsistent indentation at line %d offset %d (col %d, top %d): %q",
			t.line, t.pos, col, t.indent[len(t.indent)-1], t.src[t.pos:lineEnd])
	}
	for index := 1; index < count; index++ {
		t.pending = append(t.pending, token{kind: tokDedent})
	}
	return token{kind: tokDedent}, true, nil
}

// skipComment advances to the end of the line, leaving the newline in place.
func (t *tokenizer) skipComment() {
	for t.pos < len(t.src) && t.src[t.pos] != '\n' && t.src[t.pos] != '\r' {
		t.pos++
	}
}

// skipNewline consumes one line terminator (\n, \r or \r\n).
func (t *tokenizer) skipNewline() {
	if t.pos >= len(t.src) {
		return
	}
	if t.src[t.pos] == '\r' {
		t.pos++
		if t.pos < len(t.src) && t.src[t.pos] == '\n' {
			t.pos++
		}
		t.line++
		return
	}
	if t.src[t.pos] == '\n' {
		t.pos++
		t.line++
	}
}

// lexToken lexes one name, string, number or operator.
func (t *tokenizer) lexToken() (token, error) {
	c := t.src[t.pos]
	if isIdentStart(c) {
		return t.lexNameOrString()
	}
	if c == '\'' || c == '"' {
		return t.lexString("")
	}
	if isDigit(c) || (c == '.' && t.pos+1 < len(t.src) && isDigit(t.src[t.pos+1])) {
		return t.lexNumber(), nil
	}
	return t.lexOperator()
}

// lexNameOrString reads an identifier, or a string literal when the identifier
// is a string prefix directly followed by a quote.
func (t *tokenizer) lexNameOrString() (token, error) {
	start := t.pos
	for t.pos < len(t.src) && isIdentChar(t.src[t.pos]) {
		t.pos++
	}
	word := t.src[start:t.pos]
	if t.pos < len(t.src) && (t.src[t.pos] == '\'' || t.src[t.pos] == '"') && isStringPrefix(word) {
		t.pos = start + len(word)
		return t.lexString(word)
	}
	return token{kind: tokName, text: word}, nil
}

// lexString lexes a string literal (plain, raw, bytes or f-string). `prefix`
// holds the letters before the quote; the token text includes them.
func (t *tokenizer) lexString(prefix string) (token, error) {
	start := t.pos
	q := t.src[t.pos]
	triple := t.pos+2 < len(t.src) && t.src[t.pos+1] == q && t.src[t.pos+2] == q
	if triple {
		t.pos += 3
	} else {
		t.pos++
	}
	var err error
	if strings.ContainsAny(prefix, "fF") {
		err = t.scanFStringBody(q, triple)
	} else {
		err = t.scanPlainBody(q, triple)
	}
	if err != nil {
		return token{}, err
	}
	return token{kind: tokString, text: prefix + t.src[start:t.pos]}, nil
}

// skipEscape advances past a backslash escape in a string body, including a
// CRLF line continuation (`\` + `\r\n`).
func (t *tokenizer) skipEscape() {
	if t.pos+2 < len(t.src) && t.src[t.pos+1] == '\r' && t.src[t.pos+2] == '\n' {
		t.pos += 3
		t.line++
		return
	}
	if t.pos+1 < len(t.src) && t.src[t.pos+1] == '\n' {
		t.line++
	}
	t.pos += 2
}

// scanPlainBody advances past the body of a non-f string literal.
func (t *tokenizer) scanPlainBody(q byte, triple bool) error {
	for t.pos < len(t.src) {
		c := t.src[t.pos]
		if c == '\\' {
			t.skipEscape()
			continue
		}
		if c == q {
			if triple {
				if t.pos+2 < len(t.src) && t.src[t.pos+1] == q && t.src[t.pos+2] == q {
					t.pos += 3
					return nil
				}
				t.pos++
				continue
			}
			t.pos++
			return nil
		}
		if !triple && (c == '\n' || c == '\r') {
			return errors.Errorf(context.Background(), "unterminated string literal")
		}
		if c == '\n' {
			t.line++
		}
		t.pos++
	}
	return errors.Errorf(context.Background(), "unterminated string literal")
}

// scanFStringBody advances past the body of an f-string, skipping replacement
// fields (including nested quotes, which Python 3.12 allows) so the closing
// quote is found correctly.
func (t *tokenizer) scanFStringBody(q byte, triple bool) error {
	for t.pos < len(t.src) {
		c := t.src[t.pos]
		if c == '\\' {
			t.skipEscape()
			continue
		}
		if c == q {
			if t.scanQuoteRun(q, triple) {
				return nil
			}
			continue
		}
		if c == '{' {
			if err := t.scanReplacementField(); err != nil {
				return err
			}
			continue
		}
		if !triple && (c == '\n' || c == '\r') {
			return errors.Errorf(context.Background(), "unterminated f-string")
		}
		if c == '\n' {
			t.line++
		}
		t.pos++
	}
	return errors.Errorf(context.Background(), "unterminated f-string")
}

// scanQuoteRun advances past a quote character inside an f-string body. It
// reports true when the string's closing quote was consumed.
func (t *tokenizer) scanQuoteRun(q byte, triple bool) bool {
	if !triple {
		t.pos++
		return true
	}
	if t.pos+2 < len(t.src) && t.src[t.pos+1] == q && t.src[t.pos+2] == q {
		t.pos += 3
		return true
	}
	t.pos++
	return false
}

// scanReplacementField consumes one `{...}` field of an f-string body, starting
// at its `{` (an escaped `{{` is skipped as literal text).
func (t *tokenizer) scanReplacementField() error {
	if t.pos+1 < len(t.src) && t.src[t.pos+1] == '{' {
		t.pos += 2
		return nil
	}
	t.pos++
	return t.scanFStringExpr()
}

// scanFStringExpr scans one replacement field, starting after its opening `{`
// and stopping after its matching `}`.
func (t *tokenizer) scanFStringExpr() error {
	braces, parens := 1, 0
	inSpec := false
	for t.pos < len(t.src) {
		c := t.src[t.pos]
		if inSpec {
			braces, inSpec = t.scanSpecChar(c, braces, inSpec)
			if braces == 0 {
				return nil
			}
			continue
		}
		next, err := t.scanExprChar(c, &braces, &parens, &inSpec)
		if err != nil {
			return err
		}
		if next {
			return nil
		}
	}
	return errors.Errorf(context.Background(), "unterminated f-string expression at line %d: %q", t.line, t.snippet(t.pos))
}

// snippet returns up to n bytes of source from pos, for error messages.
func (t *tokenizer) snippet(pos int) string {
	end := pos + 60
	if end > len(t.src) {
		end = len(t.src)
	}
	if pos > len(t.src) {
		return ""
	}
	return t.src[pos:end]
}

// scanSpecChar consumes one character of an f-string format spec.
func (t *tokenizer) scanSpecChar(c byte, braces int, inSpec bool) (int, bool) {
	if c == '{' && t.pos+1 < len(t.src) && t.src[t.pos+1] == '{' {
		t.pos += 2
		return braces, inSpec
	}
	if c == '{' {
		t.pos++
		return braces + 1, inSpec
	}
	if c == '}' {
		t.pos++
		return braces - 1, inSpec
	}
	t.pos++
	return braces, inSpec
}

// scanExprChar consumes one character of an f-string expression. It reports
// done=true when the matching `}` was consumed.
func (t *tokenizer) scanExprChar(
	c byte,
	braces, parens *int,
	inSpec *bool,
) (bool, error) {
	switch c {
	case '\'', '"':
		return false, t.scanNestedString(c)
	case '(':
		*parens++
	case ')':
		if *parens > 0 {
			*parens--
		}
	case '[':
		*parens++
	case ']':
		if *parens > 0 {
			*parens--
		}
	case '{':
		*braces++
	case '}':
		*braces--
		t.pos++
		return *braces == 0, nil
	case ':':
		if *braces == 1 && *parens == 0 {
			*inSpec = true
		}
	case '#':
		t.skipComment()
		return false, nil
	default:
		if isIdentStart(c) {
			return false, t.scanExprName()
		}
	}
	t.pos++
	return false, nil
}

// scanNestedString skips a string literal nested inside an f-string field.
func (t *tokenizer) scanNestedString(q byte) error {
	return t.scanNestedLiteral("", q)
}

// scanNestedLiteral skips a nested string literal, honouring the prefix: a
// nested f-string has its own replacement fields.
func (t *tokenizer) scanNestedLiteral(prefix string, q byte) error {
	triple := t.pos+2 < len(t.src) && t.src[t.pos+1] == q && t.src[t.pos+2] == q
	if triple {
		t.pos += 3
	} else {
		t.pos++
	}
	if strings.ContainsAny(prefix, "fF") {
		return t.scanFStringBody(q, triple)
	}
	return t.scanPlainBody(q, triple)
}

// scanExprName skips an identifier inside an f-string field, and the string
// literal when the identifier is a string prefix followed by a quote.
func (t *tokenizer) scanExprName() error {
	start := t.pos
	for t.pos < len(t.src) && isIdentChar(t.src[t.pos]) {
		t.pos++
	}
	word := t.src[start:t.pos]
	if t.pos < len(t.src) && (t.src[t.pos] == '\'' || t.src[t.pos] == '"') &&
		isStringPrefix(word) {
		return t.scanNestedLiteral(word, t.src[t.pos])
	}
	return nil
}

// lexNumber reads a number literal: hex/octal/binary integers, decimal floats
// with an optional exponent, and the imaginary `j` suffix. It stops at the
// first character that cannot continue the literal, so `1if` tokenizes as `1`
// then `if` the way Python does.
func (t *tokenizer) lexNumber() token {
	start := t.pos
	if t.pos+1 < len(t.src) && t.src[t.pos] == '0' {
		if tok, ok := t.lexBasedNumber(start); ok {
			return tok
		}
	}
	t.scanDigits(isDigit)
	if t.pos < len(t.src) && t.src[t.pos] == '.' {
		t.pos++
		t.scanDigits(isDigit)
	}
	t.scanExponent()
	if t.pos < len(t.src) && (t.src[t.pos] == 'j' || t.src[t.pos] == 'J') {
		t.pos++
	}
	return token{kind: tokNumber, text: t.src[start:t.pos]}
}

// lexBasedNumber handles the 0x / 0o / 0b integer prefixes.
func (t *tokenizer) lexBasedNumber(start int) (token, bool) {
	var accept func(byte) bool
	switch t.src[t.pos+1] {
	case 'x', 'X':
		accept = isHexDigit
	case 'o', 'O':
		accept = isOctalDigit
	case 'b', 'B':
		accept = isBinaryDigit
	default:
		return token{}, false
	}
	t.pos += 2
	t.scanDigits(accept)
	return token{kind: tokNumber, text: t.src[start:t.pos]}, true
}

// scanExponent consumes an exponent (`e`/`E`, optional sign, digits) when it is
// well formed.
func (t *tokenizer) scanExponent() {
	if t.pos >= len(t.src) || (t.src[t.pos] != 'e' && t.src[t.pos] != 'E') {
		return
	}
	next := t.pos + 1
	if next < len(t.src) && (t.src[next] == '+' || t.src[next] == '-') {
		next++
	}
	if next >= len(t.src) || !isDigit(t.src[next]) {
		return
	}
	t.pos = next
	t.scanDigits(isDigit)
}

// scanDigits consumes digits accepted by accept, plus underscore separators.
func (t *tokenizer) scanDigits(accept func(byte) bool) {
	for t.pos < len(t.src) {
		c := t.src[t.pos]
		if accept(c) || c == '_' {
			t.pos++
			continue
		}
		return
	}
}

func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isOctalDigit(c byte) bool { return c >= '0' && c <= '7' }

func isBinaryDigit(c byte) bool { return c == '0' || c == '1' }

// operators, longest first so `**=` wins over `**` and `*`.
var operators = []string{
	"**=", "//=", ">>=", "<<=", "...",
	"!=", "==", "<=", ">=", "->", ":=",
	"+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "@=",
	"**", "//", "<<", ">>",
	"+", "-", "*", "/", "%", "@", "<", ">", "&", "|", "^", "~", ":", "=", ".",
	",", ";", "(", ")", "[", "]", "{", "}",
}

// lexOperator reads the longest matching operator and tracks bracket depth.
func (t *tokenizer) lexOperator() (token, error) {
	rest := t.src[t.pos:]
	for _, op := range operators {
		if strings.HasPrefix(rest, op) {
			t.pos += len(op)
			t.trackBrackets(op)
			return token{kind: tokOp, text: op}, nil
		}
	}
	return token{}, errors.Errorf(context.Background(), "unexpected character %q", t.src[t.pos])
}

// trackBrackets updates the bracket depth so newlines inside brackets are ignored.
func (t *tokenizer) trackBrackets(op string) {
	switch op {
	case "(", "[", "{":
		t.paren++
	case ")", "]", "}":
		if t.paren > 0 {
			t.paren--
		}
	}
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || isDigit(c)
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// isStringPrefix reports whether word is a valid Python string prefix.
func isStringPrefix(word string) bool {
	switch strings.ToLower(word) {
	case "r", "u", "b", "f", "br", "rb", "fr", "rf":
		return true
	}
	return false
}

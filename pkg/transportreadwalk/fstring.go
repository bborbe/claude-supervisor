// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadwalk

import (
	"context"
	"strconv"
	"strings"
	"unicode"

	"github.com/bborbe/errors"
)

// stringLiteral is one string token split into its prefix and body.
type stringLiteral struct {
	prefix  string
	body    string
	isRaw   bool
	isF     bool
	isBytes bool
}

// parseStrings parses one or more adjacent string literals into a single
// Constant (plain strings are concatenated) or JoinedStr (when any is an
// f-string).
func (p *parser) parseStrings() (*Node, error) {
	var values []*Node
	joined := false
	for p.peek().kind == tokString {
		lit, err := parseStringLiteral(p.next().text)
		if err != nil {
			return nil, err
		}
		node, err := stringNode(lit)
		if err != nil {
			return nil, err
		}
		if node.Kind == kindJoinedStr {
			joined = true
		}
		values = append(values, node)
	}
	return combineStrings(values, joined), nil
}

// stringNode builds the AST node for one string literal.
func stringNode(lit stringLiteral) (*Node, error) {
	if lit.isF {
		return buildFString(lit)
	}
	if lit.isBytes {
		return &Node{Kind: kindConstant}, nil
	}
	return &Node{Kind: kindConstant, IsStr: true, StrVal: decodeString(lit.body, lit.isRaw)}, nil
}

// combineStrings folds adjacent string literals the way Python does: plain
// strings concatenate into one Constant, and any f-string makes the result a
// JoinedStr carrying every piece in order.
func combineStrings(values []*Node, joined bool) *Node {
	if len(values) == 1 && !joined {
		return values[0]
	}
	if joined {
		var children []*Node
		for _, value := range values {
			if value.Kind == kindJoinedStr {
				children = append(children, value.Children...)
				continue
			}
			children = append(children, value)
		}
		return &Node{Kind: kindJoinedStr, Children: children}
	}
	var b strings.Builder
	for _, value := range values {
		b.WriteString(value.StrVal)
	}
	return &Node{Kind: kindConstant, IsStr: true, StrVal: b.String()}
}

// parseStringLiteral splits a raw string token into prefix, body and flags.
func parseStringLiteral(text string) (stringLiteral, error) {
	lit := stringLiteral{}
	index := 0
	for index < len(text) && text[index] != '\'' && text[index] != '"' {
		index++
	}
	if index >= len(text) {
		return lit, errors.Errorf(context.Background(), "malformed string literal")
	}
	lit.prefix = text[:index]
	lit.isRaw = strings.ContainsAny(lit.prefix, "rR")
	lit.isF = strings.ContainsAny(lit.prefix, "fF")
	lit.isBytes = strings.ContainsAny(lit.prefix, "bB")
	q := text[index]
	if strings.HasPrefix(text[index:], strings.Repeat(string(q), 3)) {
		lit.body = text[index+3 : len(text)-3]
	} else {
		lit.body = text[index+1 : len(text)-1]
	}
	return lit, nil
}

// buildFString parses an f-string body into a JoinedStr of literal Constants and
// FormattedValue nodes whose expressions are parsed as real Python expressions.
func buildFString(lit stringLiteral) (*Node, error) {
	var children []*Node
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			children = append(children,
				&Node{Kind: kindConstant, IsStr: true, StrVal: text.String()})
			text.Reset()
		}
	}
	for i := 0; i < len(lit.body); {
		c := lit.body[i]
		if c == '{' {
			if i+1 < len(lit.body) && lit.body[i+1] == '{' {
				text.WriteByte('{')
				i += 2
				continue
			}
			flush()
			field, err := parseFStringField(lit.body, i+1)
			if err != nil {
				return nil, err
			}
			children = append(children, field.node)
			i = field.next
			continue
		}
		if c == '}' && i+1 < len(lit.body) && lit.body[i+1] == '}' {
			text.WriteByte('}')
			i += 2
			continue
		}
		text.WriteByte(c)
		i++
	}
	flush()
	return &Node{Kind: kindJoinedStr, Children: children}, nil
}

// fstringField is one parsed replacement field plus the index after its `}`.
type fstringField struct {
	node *Node
	next int
}

// parseFStringField parses one `{...}` replacement field starting after its `{`.
func parseFStringField(body string, start int) (*fstringField, error) {
	exprSrc, specSrc, next, err := scanFStringField(body, start)
	if err != nil {
		return nil, err
	}
	value, err := parseFStringExpr(exprSrc)
	if err != nil {
		return nil, err
	}
	node := &Node{Kind: kindFormattedValue, Children: []*Node{value}}
	if specSrc != "" {
		spec, err := buildFString(stringLiteral{body: specSrc})
		if err != nil {
			return nil, err
		}
		node.Children = append(node.Children, spec)
	}
	return &fstringField{node: node, next: next}, nil
}

// parseFStringExpr parses the expression inside an f-string replacement field by
// wrapping it in parentheses, which makes the tokenizer ignore newlines and lets
// the normal expression parser read it.
func parseFStringExpr(src string) (*Node, error) {
	module, err := parseSource("(" + src + ")")
	if err != nil {
		return nil, err
	}
	if len(module.Children) != 1 || module.Children[0].Kind != kindExprStmt {
		return nil, errors.Errorf(context.Background(), "invalid f-string expression")
	}
	return module.Children[0].Children[0], nil
}

// scanFStringField finds the expression and format spec of one replacement
// field and the index just after its closing `}`.
func scanFStringField(body string, start int) (string, string, int, error) {
	depth, parens := 1, 0
	exprEnd, specStart := -1, -1
	for i := start; i < len(body); {
		if body[i] == '#' && specStart < 0 {
			i = skipFieldComment(body, i)
			continue
		}
		if next, handled, err := skipFieldLiteral(body, i, specStart); err != nil {
			return "", "", 0, err
		} else if handled {
			i = next
			continue
		}
		next, done := scanFieldChar(body, i, &depth, &parens, &exprEnd, &specStart)
		if done {
			expr := body[start:fieldExprEnd(exprEnd, i)]
			if specStart >= 0 {
				return expr, body[specStart:i], i + 1, nil
			}
			return expr, "", i + 1, nil
		}
		i = next
	}
	return "", "", 0, errors.Errorf(context.Background(), "unterminated f-string field")
}

// skipFieldLiteral skips a nested string literal or identifier in a
// replacement field's expression part. A format spec is literal text, so
// quotes and identifiers there are not special. handled=false means the
// character is neither.
func skipFieldLiteral(body string, i, specStart int) (int, bool, error) {
	if specStart >= 0 {
		return i, false, nil
	}
	switch {
	case body[i] == '\'' || body[i] == '"':
		end, err := skipNestedString(body, i)
		return end, true, err
	case isIdentStart(body[i]):
		end, err := skipFieldIdentifier(body, i)
		return end, true, err
	}
	return i, false, nil
}

// skipFieldComment skips a `#` comment inside a replacement field, up to the
// newline (Python 3.12 allows comments in multiline f-string expressions).
func skipFieldComment(body string, i int) int {
	for i < len(body) && body[i] != '\n' {
		i++
	}
	return i
}

// fieldExprEnd returns the expression's end index (the field end when no
// conversion or spec delimiter was seen).
func fieldExprEnd(exprEnd, fieldEnd int) int {
	if exprEnd >= 0 {
		return exprEnd
	}
	return fieldEnd
}

// scanFieldChar consumes one character of a replacement field and reports the
// next index and whether the closing `}` was reached.
func scanFieldChar(
	body string,
	i int,
	depth, parens, exprEnd, specStart *int,
) (int, bool) {
	switch body[i] {
	case '(', '[':
		*parens++
	case ')', ']':
		if *parens > 0 {
			*parens--
		}
	case '{':
		*depth++
	case '}':
		*depth--
		if *depth == 0 {
			return i, true
		}
	case ':', '!', '=':
		return scanFieldDelimiter(body, i, depth, parens, exprEnd, specStart)
	}
	return i + 1, false
}

// scanFieldDelimiter handles the characters that can end a field's expression:
// the format-spec colon, a `!` conversion, or the debug `=` suffix.
func scanFieldDelimiter(
	body string,
	i int,
	depth, parens, exprEnd, specStart *int,
) (int, bool) {
	if *depth != 1 || *parens != 0 || *specStart >= 0 {
		return i + 1, false
	}
	switch body[i] {
	case ':':
		if *exprEnd < 0 {
			*exprEnd = i
		}
		*specStart = i + 1
	case '!':
		if i+1 >= len(body) || body[i+1] != '=' {
			if *exprEnd < 0 {
				*exprEnd = i
			}
			return i + 2, false
		}
	case '=':
		if *exprEnd < 0 && isDebugAssign(body, i) {
			*exprEnd = i
		}
	}
	return i + 1, false
}

// isDebugAssign reports whether the `=` at i is an f-string debug suffix
// (`f"{expr=}"`) rather than part of an operator such as `==`, `!=`, `<=` or
// `>=`.
func isDebugAssign(body string, i int) bool {
	if i+1 < len(body) && body[i+1] == '=' {
		return false
	}
	if i == 0 {
		return true
	}
	switch body[i-1] {
	case '=', '!', '<', '>', ':':
		return false
	}
	return true
}

// skipFieldIdentifier skips an identifier in a replacement field and, when the
// identifier is a string prefix followed by a quote, the string literal.
func skipFieldIdentifier(body string, start int) (int, error) {
	end := start
	for end < len(body) && isIdentChar(body[end]) {
		end++
	}
	if end < len(body) && (body[end] == '\'' || body[end] == '"') &&
		isStringPrefix(body[start:end]) {
		return skipNestedString(body, end)
	}
	return end, nil
}

// skipNestedString skips a string literal inside an f-string field.
func skipNestedString(body string, start int) (int, error) {
	q := body[start]
	triple := start+2 < len(body) && body[start+1] == q && body[start+2] == q
	i := start + 1
	if triple {
		i = start + 3
	}
	for i < len(body) {
		c := body[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == q {
			if triple {
				if i+2 < len(body) && body[i+1] == q && body[i+2] == q {
					return i + 3, nil
				}
				i++
				continue
			}
			return i + 1, nil
		}
		i++
	}
	return 0, errors.Errorf(context.Background(), "unterminated nested string in f-string")
}

// decodeString decodes a non-raw Python string body's escape sequences.
func decodeString(body string, raw bool) string {
	if raw {
		return body
	}
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' || i+1 >= len(body) {
			b.WriteByte(body[i])
			continue
		}
		i++
		i = decodeEscape(body, i, &b)
	}
	return b.String()
}

// decodeEscape decodes one escape sequence starting at the character after the
// backslash, returning the index of its last consumed byte.
func decodeEscape(body string, i int, b *strings.Builder) int {
	switch e := body[i]; e {
	case '\n':
		return i
	case '\r':
		if i+1 < len(body) && body[i+1] == '\n' {
			return i + 1
		}
	case '\\', '\'', '"':
		b.WriteByte(e)
	case 'a':
		b.WriteByte('\a')
	case 'b':
		b.WriteByte('\b')
	case 'f':
		b.WriteByte('\f')
	case 'n':
		b.WriteByte('\n')
	case 'r':
		b.WriteByte('\r')
	case 't':
		b.WriteByte('\t')
	case 'v':
		b.WriteByte('\v')
	case 'x':
		return decodeHexEscape(body, i, 2, b)
	case 'u':
		return decodeHexEscape(body, i, 4, b)
	case 'U':
		return decodeHexEscape(body, i, 8, b)
	case '0', '1', '2', '3', '4', '5', '6', '7':
		return decodeOctalEscape(body, i, b)
	default:
		b.WriteByte('\\')
		b.WriteByte(e)
	}
	return i
}

// decodeHexEscape decodes \x, \u or \U escapes of the given digit width.
func decodeHexEscape(body string, i, width int, b *strings.Builder) int {
	if i+width >= len(body) {
		b.WriteByte('\\')
		b.WriteByte(body[i])
		return i
	}
	value, err := strconv.ParseUint(body[i+1:i+1+width], 16, 32)
	if err != nil {
		b.WriteByte('\\')
		b.WriteByte(body[i])
		return i
	}
	if width <= 2 {
		b.WriteByte(byte(value)) //nolint:gosec // a 2-digit hex escape is at most 0xFF
	} else {
		if value > unicode.MaxRune {
			b.WriteByte('\\')
			b.WriteByte(body[i])
			return i
		}
		b.WriteRune(rune(value)) //nolint:gosec // bounded by unicode.MaxRune above
	}
	return i + width
}

// decodeOctalEscape decodes a one-to-three digit octal escape.
func decodeOctalEscape(body string, i int, b *strings.Builder) int {
	end := i + 1
	for end < len(body) && end < i+3 && body[end] >= '0' && body[end] <= '7' {
		end++
	}
	value, err := strconv.ParseUint(body[i:end], 8, 32)
	if err != nil {
		b.WriteByte('\\')
		b.WriteByte(body[i])
		return i
	}
	if value > 0xFF {
		b.WriteByte('\\')
		b.WriteByte(body[i])
		return i
	}
	b.WriteByte(byte(value)) //nolint:gosec // bounded by 0xFF above
	return end - 1
}

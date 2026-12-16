// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadwalk

import (
	"context"

	"github.com/bborbe/errors"
)

// parser is a recursive-descent parser over the token stream. It produces the
// AST-lite the walk analyses; it does not validate Python's grammar beyond the
// shapes it needs.
type parser struct {
	toks []token
	pos  int
}

// parseSource parses a Python source file into a module node.
func parseSource(src string) (*Node, error) {
	toks, err := tokenize(src)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	body, err := p.parseBlock(false)
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, errors.Errorf(context.Background(), "unexpected token %q", p.peek().text)
	}
	return &Node{Kind: kindModule, Children: body}, nil
}

func (p *parser) peek() token {
	return p.peekAt(0)
}

func (p *parser) peekAt(offset int) token {
	if p.pos+offset >= len(p.toks) {
		return token{kind: tokEOF}
	}
	return p.toks[p.pos+offset]
}

func (p *parser) next() token {
	tok := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return tok
}

func (p *parser) isOp(text string) bool {
	tok := p.peek()
	return tok.kind == tokOp && tok.text == text
}

func (p *parser) isName(text string) bool {
	tok := p.peek()
	return tok.kind == tokName && tok.text == text
}

func (p *parser) acceptOp(text string) bool {
	if p.isOp(text) {
		p.next()
		return true
	}
	return false
}

func (p *parser) acceptName(text string) bool {
	if p.isName(text) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expectOp(text string) error {
	if p.acceptOp(text) {
		return nil
	}
	return errors.Errorf(context.Background(), "expected %q, got %q", text, p.peek().text)
}

func (p *parser) expectName(text string) error {
	if p.acceptName(text) {
		return nil
	}
	return errors.Errorf(context.Background(), "expected %q, got %q", text, p.peek().text)
}

// expectLineEnd consumes the logical line terminator (NEWLINE, or EOF at the
// end of a file with no trailing newline).
func (p *parser) expectLineEnd() error {
	if p.peek().kind == tokNewline {
		p.next()
		return nil
	}
	if p.peek().kind == tokEOF {
		return nil
	}
	return errors.Errorf(context.Background(), "expected end of line, got %q", p.peek().text)
}

// parseBlock parses statements until EOF or (when untilDedent) a DEDENT.
func (p *parser) parseBlock(untilDedent bool) ([]*Node, error) {
	var out []*Node
	for {
		tok := p.peek()
		if tok.kind == tokEOF {
			return out, nil
		}
		if tok.kind == tokDedent {
			if !untilDedent {
				return nil, errors.Errorf(context.Background(), "unexpected dedent")
			}
			p.next()
			return out, nil
		}
		if tok.kind == tokNewline {
			p.next()
			continue
		}
		nodes, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		out = append(out, nodes...)
	}
}

// parseStatement parses one statement (compound, decorated, or a simple line).
func (p *parser) parseStatement() ([]*Node, error) {
	if p.isOp("@") {
		return p.parseDecorated()
	}
	if tok := p.peek(); tok.kind == tokName {
		if node, ok, err := p.parseCompound(tok.text); ok || err != nil {
			if err != nil {
				return nil, err
			}
			return []*Node{node}, nil
		}
	}
	node, err := p.parseSimpleLine()
	if err != nil {
		return nil, err
	}
	return node, nil
}

// parseCompound parses a compound statement header. ok=false means the token is
// not a compound keyword and the caller falls back to a simple line.
func (p *parser) parseCompound(word string) (*Node, bool, error) {
	switch word {
	case "def":
		node, err := p.parseDef(nil)
		return node, true, err
	case "class":
		node, err := p.parseClass(nil)
		return node, true, err
	case "if":
		node, err := p.parseIf()
		return node, true, err
	case "for":
		node, err := p.parseFor()
		return node, true, err
	case "while":
		node, err := p.parseWhile()
		return node, true, err
	case "try":
		node, err := p.parseTry()
		return node, true, err
	case "with":
		node, err := p.parseWith()
		return node, true, err
	case "async":
		node, err := p.parseAsync(nil)
		return node, true, err
	case "match":
		if p.looksLikeMatch() {
			node, err := p.parseMatch()
			return node, true, err
		}
	}
	return nil, false, nil
}

// parseAsync parses `async def`, `async for` or `async with`.
func (p *parser) parseAsync(decorators []*Node) (*Node, error) {
	p.next()
	if p.isName("def") {
		return p.parseDef(decorators)
	}
	if p.isName("for") {
		return p.parseFor()
	}
	if p.isName("with") {
		return p.parseWith()
	}
	return nil, errors.Errorf(context.Background(), "unexpected token after async: %q", p.peek().text)
}

// parseDecorated parses decorators followed by a def or class.
func (p *parser) parseDecorated() ([]*Node, error) {
	var decorators []*Node
	for p.acceptOp("@") {
		expr, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		decorators = append(decorators, expr)
		if err := p.expectLineEnd(); err != nil {
			return nil, err
		}
	}
	var node *Node
	var err error
	switch {
	case p.isName("def"):
		node, err = p.parseDef(decorators)
	case p.isName("class"):
		node, err = p.parseClass(decorators)
	case p.isName("async"):
		node, err = p.parseAsync(decorators)
	default:
		return nil, errors.Errorf(context.Background(), "expected def or class after decorator")
	}
	if err != nil {
		return nil, err
	}
	return []*Node{node}, nil
}

// parseDef parses a function definition, including its parameters, return
// annotation and body. The caller has already consumed `def` (and `async`, when
// the definition is an async one).
func (p *parser) parseDef(decorators []*Node) (*Node, error) {
	if err := p.expectName("def"); err != nil {
		return nil, err
	}
	name := p.next()
	if name.kind != tokName {
		return nil, errors.Errorf(context.Background(), "expected function name, got %q", name.text)
	}
	if err := p.skipTypeParams(); err != nil {
		return nil, err
	}
	args, err := p.parseParameters(true)
	if err != nil {
		return nil, err
	}
	var returns *Node
	if p.acceptOp("->") {
		returns, err = p.parseTest()
		if err != nil {
			return nil, err
		}
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	children := []*Node{args}
	children = append(children, body...)
	children = append(children, decorators...)
	if returns != nil {
		children = append(children, returns)
	}
	return &Node{Kind: kindFunctionDef, Name: name.text, Body: body, Children: children}, nil
}

// skipTypeParams skips a PEP 695 type-parameter list (`def f[T]`, `class C[T]`).
func (p *parser) skipTypeParams() error {
	if !p.isOp("[") {
		return nil
	}
	depth := 0
	for {
		tok := p.peek()
		if tok.kind == tokEOF {
			return errors.Errorf(context.Background(), "unterminated type parameters")
		}
		p.next()
		if tok.kind != tokOp {
			continue
		}
		switch tok.text {
		case "[", "(", "{":
			depth++
		case "]", ")", "}":
			depth--
			if depth == 0 {
				return nil
			}
		}
	}
}

// parseClass parses a class definition.
func (p *parser) parseClass(decorators []*Node) (*Node, error) {
	p.next() // class
	name := p.next()
	if name.kind != tokName {
		return nil, errors.Errorf(context.Background(), "expected class name, got %q", name.text)
	}
	if err := p.skipTypeParams(); err != nil {
		return nil, err
	}
	children, err := p.parseClassBases()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	children = append(children, body...)
	children = append(children, decorators...)
	return &Node{Kind: kindClassDef, Name: name.text, Body: body, Children: children}, nil
}

// parseClassBases parses the optional `(bases, keywords)` after a class name.
func (p *parser) parseClassBases() ([]*Node, error) {
	var children []*Node
	if !p.acceptOp("(") {
		return children, nil
	}
	for !p.isOp(")") {
		if p.peek().kind == tokEOF {
			return nil, errors.Errorf(context.Background(), "unterminated class bases")
		}
		node, err := p.parseClassBase()
		if err != nil {
			return nil, err
		}
		children = append(children, node)
		if !p.acceptOp(",") {
			break
		}
	}
	if err := p.expectOp(")"); err != nil {
		return nil, err
	}
	return children, nil
}

// parseClassBase parses one base expression or keyword argument.
func (p *parser) parseClassBase() (*Node, error) {
	if p.acceptOp("**") {
		return p.parseTest()
	}
	if p.acceptOp("*") {
		operand, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindStarred, Children: []*Node{operand}}, nil
	}
	expr, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	if p.acceptOp("=") {
		return p.parseTest()
	}
	return expr, nil
}

// parseSuite parses a `:`-suite: either an indented block or simple statements
// on the same line.
func (p *parser) parseSuite() ([]*Node, error) {
	if p.peek().kind == tokNewline {
		p.next()
		if p.peek().kind != tokIndent {
			return nil, errors.Errorf(context.Background(), "expected indented block")
		}
		p.next()
		return p.parseBlock(true)
	}
	return p.parseSimpleLine()
}

// parseIf parses `if ...:`, including elif and else chains.
func (p *parser) parseIf() (*Node, error) {
	p.next() // if
	return p.parseIfTail()
}

// parseIfTail parses the condition and body after `if` or `elif`.
func (p *parser) parseIfTail() (*Node, error) {
	test, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	orelse, err := p.parseIfOrelse()
	if err != nil {
		return nil, err
	}
	children := make([]*Node, 0, 1+len(body)+len(orelse))
	children = append(children, test)
	children = append(children, body...)
	children = append(children, orelse...)
	return &Node{Kind: kindIf, Children: children}, nil
}

// parseIfOrelse parses an optional elif or else clause.
func (p *parser) parseIfOrelse() ([]*Node, error) {
	if p.acceptName("elif") {
		child, err := p.parseIfTail()
		if err != nil {
			return nil, err
		}
		return []*Node{child}, nil
	}
	if p.acceptName("else") {
		if err := p.expectOp(":"); err != nil {
			return nil, err
		}
		return p.parseSuite()
	}
	return nil, nil
}

// parseFor parses a for statement, including its optional else clause.
func (p *parser) parseFor() (*Node, error) {
	p.next() // for
	target, err := p.parseTargetList()
	if err != nil {
		return nil, err
	}
	if err := p.expectName("in"); err != nil {
		return nil, err
	}
	iter, err := p.parseTestListStar()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	orelse, err := p.parseLoopOrelse()
	if err != nil {
		return nil, err
	}
	children := make([]*Node, 0, 2+len(body)+len(orelse))
	children = append(children, target, iter)
	children = append(children, body...)
	children = append(children, orelse...)
	return &Node{Kind: kindFor, Children: children}, nil
}

// parseWhile parses a while statement, including its optional else clause.
func (p *parser) parseWhile() (*Node, error) {
	p.next() // while
	test, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	orelse, err := p.parseLoopOrelse()
	if err != nil {
		return nil, err
	}
	children := make([]*Node, 0, 1+len(body)+len(orelse))
	children = append(children, test)
	children = append(children, body...)
	children = append(children, orelse...)
	return &Node{Kind: kindWhile, Children: children}, nil
}

// parseLoopOrelse parses an optional else clause on a loop.
func (p *parser) parseLoopOrelse() ([]*Node, error) {
	if !p.acceptName("else") {
		return nil, nil
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	return p.parseSuite()
}

// parseWith parses a with statement.
func (p *parser) parseWith() (*Node, error) {
	p.next() // with
	items, err := p.parseWithClause()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	children := append([]*Node{}, items...)
	children = append(children, body...)
	return &Node{Kind: kindWith, Children: children}, nil
}

// parseWithClause parses the with items, including Python 3.10's parenthesized
// form `with (a as x, b as y):`.
func (p *parser) parseWithClause() ([]*Node, error) {
	if p.isOp("(") {
		saved := p.pos
		if items, ok := p.tryParenWithItems(); ok {
			return items, nil
		}
		p.pos = saved
	}
	return p.parseWithItems(":")
}

// tryParenWithItems attempts the parenthesized with-item form; ok=false leaves
// the caller to parse the parentheses as an ordinary expression.
func (p *parser) tryParenWithItems() ([]*Node, bool) {
	p.next() // (
	items, err := p.parseWithItems(")")
	if err != nil {
		return nil, false
	}
	if !p.acceptOp(")") || !p.isOp(":") {
		return nil, false
	}
	return items, true
}

// parseWithItems parses comma-separated with items up to the closing token.
func (p *parser) parseWithItems(closing string) ([]*Node, error) {
	var items []*Node
	for {
		item, err := p.parseWithItem()
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		if !p.acceptOp(",") {
			break
		}
		if p.isOp(closing) {
			break
		}
	}
	return items, nil
}

// parseWithItem parses one `context_expr [as target]` item.
func (p *parser) parseWithItem() (*Node, error) {
	ctx, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	children := []*Node{ctx}
	if p.acceptName("as") {
		target, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		children = append(children, target)
	}
	return &Node{Kind: kindWithItem, Children: children}, nil
}

// parseTry parses a try statement with its handlers, else and finally clauses.
func (p *parser) parseTry() (*Node, error) {
	p.next() // try
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	children := append([]*Node{}, body...)
	for p.isName("except") {
		handler, err := p.parseExceptHandler()
		if err != nil {
			return nil, err
		}
		children = append(children, handler)
	}
	for _, keyword := range []string{"else", "finally"} {
		if !p.acceptName(keyword) {
			continue
		}
		if err := p.expectOp(":"); err != nil {
			return nil, err
		}
		suite, err := p.parseSuite()
		if err != nil {
			return nil, err
		}
		children = append(children, suite...)
	}
	return &Node{Kind: kindTry, Children: children}, nil
}

// parseExceptHandler parses one except clause.
func (p *parser) parseExceptHandler() (*Node, error) {
	p.next()        // except
	p.acceptOp("*") // Python 3.11 `except*` groups
	children, err := p.parseExceptType()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	suite, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	children = append(children, suite...)
	return &Node{Kind: kindExceptHandler, Children: children}, nil
}

// parseExceptType parses an except clause's optional exception type and `as`
// target, returning the type node when present.
func (p *parser) parseExceptType() ([]*Node, error) {
	if p.isOp(":") {
		return nil, nil
	}
	typ, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	children := []*Node{typ}
	if p.acceptName("as") {
		if p.peek().kind != tokName {
			return nil, errors.Errorf(context.Background(), "expected except target")
		}
		p.next()
	}
	return children, nil
}

// looksLikeMatch reports whether the current `match` token starts a match
// statement (a soft keyword): the logical line ends with `:`.
func (p *parser) looksLikeMatch() bool {
	if p.peekAt(1).kind == tokOp && p.peekAt(1).text == ":" {
		return false
	}
	depth := 0
	last := token{}
	for offset := 1; ; offset++ {
		tok := p.peekAt(offset)
		if tok.kind == tokEOF || tok.kind == tokNewline {
			break
		}
		if tok.kind == tokOp {
			switch tok.text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
			}
		}
		last = tok
	}
	return depth == 0 && last.kind == tokOp && last.text == ":"
}

// parseMatch parses a match statement and its case blocks.
func (p *parser) parseMatch() (*Node, error) {
	p.next() // match
	subject, err := p.parseTestListStar()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	if p.peek().kind == tokNewline {
		p.next()
	}
	if p.peek().kind != tokIndent {
		return nil, errors.Errorf(context.Background(), "expected indented match cases")
	}
	p.next()
	children := []*Node{subject}
	for p.isName("case") {
		child, err := p.parseMatchCase()
		if err != nil {
			return nil, err
		}
		children = append(children, child)
	}
	if p.peek().kind != tokDedent {
		return nil, errors.Errorf(context.Background(), "expected end of match statement")
	}
	p.next()
	return &Node{Kind: kindMatch, Children: children}, nil
}

// parseMatchCase parses one case clause: pattern, optional guard, body.
func (p *parser) parseMatchCase() (*Node, error) {
	p.next() // case
	if err := p.skipPattern(); err != nil {
		return nil, err
	}
	var children []*Node
	if p.acceptName("if") {
		guard, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		children = append(children, guard)
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseSuite()
	if err != nil {
		return nil, err
	}
	children = append(children, body...)
	return &Node{Kind: kindMatchCase, Children: children}, nil
}

// skipPattern consumes a match pattern's tokens up to the `:` or guard `if` at
// bracket depth zero. Patterns are not expressions the walk reads.
func (p *parser) skipPattern() error {
	depth := 0
	for {
		tok := p.peek()
		if tok.kind == tokEOF || tok.kind == tokNewline {
			return errors.Errorf(context.Background(), "unterminated match pattern")
		}
		if tok.kind == tokOp {
			switch tok.text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
			case ":":
				if depth == 0 {
					return nil
				}
			}
		}
		if tok.kind == tokName && tok.text == "if" && depth == 0 {
			return nil
		}
		p.next()
	}
}

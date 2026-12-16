// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadwalk

import (
	"context"

	"github.com/bborbe/errors"
)

// parseTest parses a Python `test` expression: lambda, conditional expression,
// walrus expression or the or-test chain.
func (p *parser) parseTest() (*Node, error) {
	if p.isName("lambda") {
		return p.parseLambda()
	}
	expr, err := p.parseOrTest()
	if err != nil {
		return nil, err
	}
	if p.isName("if") {
		return p.parseConditional(expr)
	}
	if p.acceptOp(":=") {
		value, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindNamedExpr, Children: []*Node{expr, value}}, nil
	}
	return expr, nil
}

// parseConditional parses `body if test else orelse`.
func (p *parser) parseConditional(body *Node) (*Node, error) {
	p.next() // if
	test, err := p.parseOrTest()
	if err != nil {
		return nil, err
	}
	if err := p.expectName("else"); err != nil {
		return nil, err
	}
	orelse, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	return &Node{Kind: kindIfExp, Children: []*Node{test, body, orelse}}, nil
}

// parseOrTest parses `and_test ('or' and_test)*`.
func (p *parser) parseOrTest() (*Node, error) {
	left, err := p.parseAndTest()
	if err != nil {
		return nil, err
	}
	values := []*Node{left}
	for p.acceptName("or") {
		right, err := p.parseAndTest()
		if err != nil {
			return nil, err
		}
		values = append(values, right)
	}
	if len(values) == 1 {
		return left, nil
	}
	return &Node{Kind: kindBoolOp, Children: values}, nil
}

// parseAndTest parses `not_test ('and' not_test)*`.
func (p *parser) parseAndTest() (*Node, error) {
	left, err := p.parseNotTest()
	if err != nil {
		return nil, err
	}
	values := []*Node{left}
	for p.acceptName("and") {
		right, err := p.parseNotTest()
		if err != nil {
			return nil, err
		}
		values = append(values, right)
	}
	if len(values) == 1 {
		return left, nil
	}
	return &Node{Kind: kindBoolOp, Children: values}, nil
}

// parseNotTest parses `not not_test | comparison`.
func (p *parser) parseNotTest() (*Node, error) {
	if p.acceptName("not") {
		operand, err := p.parseNotTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindUnaryOp, Children: []*Node{operand}}, nil
	}
	return p.parseComparison()
}

// parseComparison parses a chain of comparisons.
func (p *parser) parseComparison() (*Node, error) {
	left, err := p.parseBitOr()
	if err != nil {
		return nil, err
	}
	var comparators []*Node
	for p.acceptComparisonOp() {
		right, err := p.parseBitOr()
		if err != nil {
			return nil, err
		}
		comparators = append(comparators, right)
	}
	if len(comparators) == 0 {
		return left, nil
	}
	children := append([]*Node{left}, comparators...)
	return &Node{Kind: kindCompare, Children: children}, nil
}

// acceptComparisonOp consumes one comparison operator if present.
func (p *parser) acceptComparisonOp() bool {
	tok := p.peek()
	if tok.kind == tokOp {
		switch tok.text {
		case "<", "<=", ">", ">=", "==", "!=":
			p.next()
			return true
		}
		return false
	}
	if tok.kind != tokName {
		return false
	}
	switch tok.text {
	case "in":
		p.next()
		return true
	case "is":
		p.next()
		p.acceptName("not")
		return true
	case "not":
		if p.peekAt(1).kind == tokName && p.peekAt(1).text == "in" {
			p.next()
			p.next()
			return true
		}
	}
	return false
}

// parseBinary parses a left-associative binary operator level.
func (p *parser) parseBinary(next func() (*Node, error), ops ...string) (*Node, error) {
	left, err := next()
	if err != nil {
		return nil, err
	}
	for {
		tok := p.peek()
		if tok.kind != tokOp || !containsString(ops, tok.text) {
			return left, nil
		}
		p.next()
		right, err := next()
		if err != nil {
			return nil, err
		}
		left = &Node{Kind: kindBinOp, Children: []*Node{left, right}}
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func (p *parser) parseBitOr() (*Node, error) { return p.parseBinary(p.parseBitXor, "|") }

func (p *parser) parseBitXor() (*Node, error) { return p.parseBinary(p.parseBitAnd, "^") }

func (p *parser) parseBitAnd() (*Node, error) { return p.parseBinary(p.parseShift, "&") }

func (p *parser) parseShift() (*Node, error) { return p.parseBinary(p.parseArith, "<<", ">>") }

func (p *parser) parseArith() (*Node, error) { return p.parseBinary(p.parseTerm, "+", "-") }

func (p *parser) parseTerm() (*Node, error) {
	return p.parseBinary(p.parseFactor, "*", "@", "/", "%", "//")
}

// parseFactor parses unary operators.
func (p *parser) parseFactor() (*Node, error) {
	if tok := p.peek(); tok.kind == tokOp &&
		(tok.text == "+" || tok.text == "-" || tok.text == "~") {
		p.next()
		operand, err := p.parseFactor()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindUnaryOp, Children: []*Node{operand}}, nil
	}
	return p.parsePower()
}

// parsePower parses `await_primary ['**' factor]`.
func (p *parser) parsePower() (*Node, error) {
	left, err := p.parseAwaitPrimary()
	if err != nil {
		return nil, err
	}
	if p.acceptOp("**") {
		right, err := p.parseFactor()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindBinOp, Children: []*Node{left, right}}, nil
	}
	return left, nil
}

// parseAwaitPrimary parses an optional await expression.
func (p *parser) parseAwaitPrimary() (*Node, error) {
	if p.acceptName("await") {
		operand, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindAwait, Children: []*Node{operand}}, nil
	}
	return p.parsePrimary()
}

// parsePrimary parses an atom followed by attribute, call and subscript trailers.
func (p *parser) parsePrimary() (*Node, error) {
	node, err := p.parseAtom()
	if err != nil {
		return nil, err
	}
	for {
		switch {
		case p.acceptOp("."):
			node, err = p.parseAttribute(node)
		case p.acceptOp("("):
			node, err = p.parseCall(node)
		case p.acceptOp("["):
			node, err = p.parseSubscript(node)
		default:
			return node, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// parseAttribute parses `.name` after a value.
func (p *parser) parseAttribute(value *Node) (*Node, error) {
	name := p.next()
	if name.kind != tokName {
		return nil, errors.Errorf(context.Background(), "expected attribute name, got %q", name.text)
	}
	return &Node{Kind: kindAttribute, Name: name.text, Children: []*Node{value}}, nil
}

// parseCall parses a call's arguments after its opening `(`.
func (p *parser) parseCall(fn *Node) (*Node, error) {
	call := &Node{Kind: kindCall, Func: fn}
	children := []*Node{fn}
	for !p.isOp(")") {
		if p.peek().kind == tokEOF {
			return nil, errors.Errorf(context.Background(), "unterminated call")
		}
		arg, err := p.parseCallArg()
		if err != nil {
			return nil, err
		}
		if arg.Kind == kindKeyword {
			call.Keywords = append(call.Keywords, arg)
		} else {
			call.Args = append(call.Args, arg)
		}
		children = append(children, arg)
		if !p.acceptOp(",") {
			break
		}
	}
	if err := p.expectOp(")"); err != nil {
		return nil, err
	}
	call.Children = children
	return call, nil
}

// parseCallArg parses one positional, starred, keyword or `**` argument.
func (p *parser) parseCallArg() (*Node, error) {
	if p.acceptOp("**") {
		value, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindKeyword, Children: []*Node{value}}, nil
	}
	if p.acceptOp("*") {
		operand, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindStarred, Children: []*Node{operand}}, nil
	}
	if p.peek().kind == tokName && p.peekAt(1).kind == tokOp && p.peekAt(1).text == "=" {
		p.next()
		p.next()
		value, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindKeyword, Children: []*Node{value}}, nil
	}
	value, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	if p.isForStart() {
		gens, err := p.parseComprehensions()
		if err != nil {
			return nil, err
		}
		children := append([]*Node{value}, gens...)
		return &Node{Kind: kindGeneratorExp, Children: children}, nil
	}
	return value, nil
}

// parseSubscript parses a subscript's contents after its opening `[`.
func (p *parser) parseSubscript(value *Node) (*Node, error) {
	var items []*Node
	for {
		item, err := p.parseSubscriptItem()
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		if !p.acceptOp(",") {
			break
		}
		if p.isOp("]") {
			break
		}
	}
	if err := p.expectOp("]"); err != nil {
		return nil, err
	}
	var slice *Node
	if len(items) == 1 {
		slice = items[0]
	} else {
		slice = &Node{Kind: kindTuple, Elts: items, Children: items}
	}
	return &Node{Kind: kindSubscript, Children: []*Node{value, slice}}, nil
}

// parseSubscriptItem parses one subscript item: an index or a slice.
func (p *parser) parseSubscriptItem() (*Node, error) {
	if p.acceptOp("*") {
		operand, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindStarred, Children: []*Node{operand}}, nil
	}
	var lower *Node
	if !p.isOp(":") {
		expr, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		lower = expr
	}
	if !p.acceptOp(":") {
		return lower, nil
	}
	return p.parseSliceTail(lower)
}

// parseSliceTail parses the upper bound and step of a slice after its first `:`.
func (p *parser) parseSliceTail(lower *Node) (*Node, error) {
	children := []*Node{}
	if lower != nil {
		children = append(children, lower)
	}
	if !p.isOp(":") && !p.isOp("]") && !p.isOp(",") {
		upper, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		children = append(children, upper)
	}
	if p.acceptOp(":") && !p.isOp("]") && !p.isOp(",") {
		step, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		children = append(children, step)
	}
	return &Node{Kind: kindSlice, Children: children}, nil
}

// parseAtom parses one atomic expression.
func (p *parser) parseAtom() (*Node, error) {
	tok := p.peek()
	switch tok.kind {
	case tokName:
		return p.parseNameAtom()
	case tokNumber:
		p.next()
		return &Node{Kind: kindConstant}, nil
	case tokString:
		return p.parseStrings()
	case tokOp:
		switch tok.text {
		case "(":
			p.next()
			return p.parseParen()
		case "[":
			p.next()
			return p.parseList()
		case "{":
			p.next()
			return p.parseBrace()
		case "...":
			p.next()
			return &Node{Kind: kindConstant}, nil
		}
	}
	return nil, errors.Errorf(context.Background(), "unexpected token %q", tok.text)
}

// parseNameAtom parses a name, literal keyword or yield expression.
func (p *parser) parseNameAtom() (*Node, error) {
	tok := p.next()
	switch tok.text {
	case "True", "False", "None":
		return &Node{Kind: kindConstant}, nil
	case "yield":
		return p.parseYield()
	}
	return &Node{Kind: kindName, Name: tok.text}, nil
}

// parseYield parses `yield [from expr | expr-list]`.
func (p *parser) parseYield() (*Node, error) {
	if p.acceptName("from") {
		value, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindYieldFrom, Children: []*Node{value}}, nil
	}
	if p.atSimpleStmtEnd() || p.isOp(":") || p.isOp("=") {
		return &Node{Kind: kindYield}, nil
	}
	value, err := p.parseTestListStar()
	if err != nil {
		return nil, err
	}
	return &Node{Kind: kindYield, Children: []*Node{value}}, nil
}

// parseParen parses a parenthesized expression, tuple or generator expression.
func (p *parser) parseParen() (*Node, error) {
	if p.acceptOp(")") {
		return &Node{Kind: kindTuple}, nil
	}
	if p.isName("yield") {
		p.next() // yield — parseYield expects the keyword already consumed
		node, err := p.parseYield()
		if err != nil {
			return nil, err
		}
		if err := p.expectOp(")"); err != nil {
			return nil, err
		}
		return node, nil
	}
	first, err := p.parseStarOrTest()
	if err != nil {
		return nil, err
	}
	if p.isForStart() {
		return p.parseGeneratorTail(first)
	}
	if p.acceptOp(",") {
		elts := []*Node{first}
		for !p.isOp(")") {
			item, err := p.parseStarOrTest()
			if err != nil {
				return nil, err
			}
			elts = append(elts, item)
			if !p.acceptOp(",") {
				break
			}
		}
		if err := p.expectOp(")"); err != nil {
			return nil, err
		}
		return &Node{Kind: kindTuple, Elts: elts, Children: elts}, nil
	}
	if err := p.expectOp(")"); err != nil {
		return nil, err
	}
	return first, nil
}

// parseGeneratorTail parses a generator expression's clauses and closing `)`.
func (p *parser) parseGeneratorTail(first *Node) (*Node, error) {
	gens, err := p.parseComprehensions()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(")"); err != nil {
		return nil, err
	}
	children := append([]*Node{first}, gens...)
	return &Node{Kind: kindGeneratorExp, Children: children}, nil
}

// parseList parses a list display or list comprehension.
func (p *parser) parseList() (*Node, error) {
	if p.acceptOp("]") {
		return &Node{Kind: kindList}, nil
	}
	first, err := p.parseStarOrTest()
	if err != nil {
		return nil, err
	}
	if p.isForStart() {
		gens, err := p.parseComprehensions()
		if err != nil {
			return nil, err
		}
		if err := p.expectOp("]"); err != nil {
			return nil, err
		}
		children := append([]*Node{first}, gens...)
		return &Node{Kind: kindListComp, Children: children}, nil
	}
	elts := []*Node{first}
	for p.acceptOp(",") {
		if p.isOp("]") {
			break
		}
		item, err := p.parseStarOrTest()
		if err != nil {
			return nil, err
		}
		elts = append(elts, item)
	}
	if err := p.expectOp("]"); err != nil {
		return nil, err
	}
	return &Node{Kind: kindList, Elts: elts, Children: elts}, nil
}

// parseBrace parses a dict or set display, or a comprehension.
func (p *parser) parseBrace() (*Node, error) {
	if p.acceptOp("}") {
		return &Node{Kind: kindDict}, nil
	}
	if p.acceptOp("**") {
		value, err := p.parseOrTest()
		if err != nil {
			return nil, err
		}
		return p.parseDictBody([]*Node{value})
	}
	first, err := p.parseStarOrTest()
	if err != nil {
		return nil, err
	}
	if p.acceptOp(":") {
		return p.parseDictFirstEntry(first)
	}
	if p.isForStart() {
		return p.parseSetCompTail(first)
	}
	return p.parseSetBody(first)
}

// parseDictFirstEntry parses the value of a dict display's first `key: value`
// entry, branching into a dict comprehension or the remaining entries.
func (p *parser) parseDictFirstEntry(key *Node) (*Node, error) {
	value, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	if p.isForStart() {
		return p.parseDictCompTail(key, value)
	}
	return p.parseDictBody([]*Node{key, value})
}

// parseSetCompTail parses the clauses and closing `}` of a set comprehension.
func (p *parser) parseSetCompTail(first *Node) (*Node, error) {
	gens, err := p.parseComprehensions()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp("}"); err != nil {
		return nil, err
	}
	children := append([]*Node{first}, gens...)
	return &Node{Kind: kindSetComp, Children: children}, nil
}

// parseSetBody parses the remaining elements of a set display.
func (p *parser) parseSetBody(first *Node) (*Node, error) {
	elts := []*Node{first}
	for p.acceptOp(",") {
		if p.isOp("}") {
			break
		}
		item, err := p.parseStarOrTest()
		if err != nil {
			return nil, err
		}
		elts = append(elts, item)
	}
	if err := p.expectOp("}"); err != nil {
		return nil, err
	}
	return &Node{Kind: kindSet, Elts: elts, Children: elts}, nil
}

// parseDictCompTail parses the rest of a dict comprehension.
func (p *parser) parseDictCompTail(key, value *Node) (*Node, error) {
	gens, err := p.parseComprehensions()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp("}"); err != nil {
		return nil, err
	}
	children := append([]*Node{key, value}, gens...)
	return &Node{Kind: kindDictComp, Children: children}, nil
}

// parseDictBody parses the remaining dict entries and the closing `}`.
func (p *parser) parseDictBody(children []*Node) (*Node, error) {
	for p.acceptOp(",") {
		if p.isOp("}") {
			break
		}
		entry, err := p.parseDictEntry()
		if err != nil {
			return nil, err
		}
		children = append(children, entry...)
	}
	if err := p.expectOp("}"); err != nil {
		return nil, err
	}
	return &Node{Kind: kindDict, Children: children}, nil
}

// parseDictEntry parses one `key: value` or `**mapping` dict entry.
func (p *parser) parseDictEntry() ([]*Node, error) {
	if p.acceptOp("**") {
		value, err := p.parseOrTest()
		if err != nil {
			return nil, err
		}
		return []*Node{value}, nil
	}
	key, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	value, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	return []*Node{key, value}, nil
}

// isForStart reports whether a comprehension `for` (possibly `async for`) starts.
func (p *parser) isForStart() bool {
	if p.isName("for") {
		return true
	}
	return p.isName("async") && p.peekAt(1).kind == tokName && p.peekAt(1).text == "for"
}

// parseComprehensions parses one or more `for ... in ... [if ...]` clauses.
func (p *parser) parseComprehensions() ([]*Node, error) {
	var gens []*Node
	for p.isForStart() {
		if p.isName("async") {
			p.next()
		}
		p.next() // for
		target, err := p.parseTargetList()
		if err != nil {
			return nil, err
		}
		if err := p.expectName("in"); err != nil {
			return nil, err
		}
		iter, err := p.parseOrTest()
		if err != nil {
			return nil, err
		}
		children := []*Node{target, iter}
		for p.acceptName("if") {
			cond, err := p.parseOrTest()
			if err != nil {
				return nil, err
			}
			children = append(children, cond)
		}
		gens = append(gens, &Node{Kind: kindComprehension, Children: children})
	}
	return gens, nil
}

// parseTargetList parses an assignment/for target list: comma-separated
// primaries (with attribute/subscript trailers) and starred targets. Unlike an
// expression list it stops at `in`, so `for x in y` does not read `x in y` as a
// comparison.
func (p *parser) parseTargetList() (*Node, error) {
	first, err := p.parseTarget()
	if err != nil {
		return nil, err
	}
	elts := []*Node{first}
	trailing := false
	for p.acceptOp(",") {
		if p.atTestListEnd() {
			trailing = true
			break
		}
		item, err := p.parseTarget()
		if err != nil {
			return nil, err
		}
		elts = append(elts, item)
	}
	if len(elts) == 1 && !trailing {
		return first, nil
	}
	return &Node{Kind: kindTuple, Elts: elts, Children: elts}, nil
}

// parseTarget parses one target: an optional starred primary.
func (p *parser) parseTarget() (*Node, error) {
	if p.acceptOp("*") {
		operand, err := p.parseTarget()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindStarred, Children: []*Node{operand}}, nil
	}
	return p.parsePrimary()
}

// parseStarOrTest parses an optional starred expression or a test.
func (p *parser) parseStarOrTest() (*Node, error) {
	if p.acceptOp("*") {
		operand, err := p.parseOrTest()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindStarred, Children: []*Node{operand}}, nil
	}
	return p.parseTest()
}

// parseTestListStar parses a comma-separated list of starred expressions or
// tests, producing a Tuple when there is more than one item or a trailing comma.
func (p *parser) parseTestListStar() (*Node, error) {
	first, err := p.parseStarOrTest()
	if err != nil {
		return nil, err
	}
	elts := []*Node{first}
	trailing := false
	for p.acceptOp(",") {
		if p.atTestListEnd() {
			trailing = true
			break
		}
		item, err := p.parseStarOrTest()
		if err != nil {
			return nil, err
		}
		elts = append(elts, item)
	}
	if len(elts) == 1 && !trailing {
		return first, nil
	}
	return &Node{Kind: kindTuple, Elts: elts, Children: elts}, nil
}

// atTestListEnd reports whether the current token closes a comma-separated
// expression list.
func (p *parser) atTestListEnd() bool {
	tok := p.peek()
	if tok.kind == tokNewline || tok.kind == tokEOF {
		return true
	}
	if tok.kind == tokOp {
		switch tok.text {
		case ")", "]", "}", ";", "=", ":", "->":
			return true
		}
	}
	if tok.kind == tokName {
		switch tok.text {
		case "in", "as", "for":
			return true
		}
	}
	return false
}

// parseLambda parses `lambda params: body`.
func (p *parser) parseLambda() (*Node, error) {
	p.next() // lambda
	args, err := p.parseLambdaParams()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	body, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	return &Node{Kind: kindLambda, Children: []*Node{args, body}}, nil
}

// parseLambdaParams parses lambda parameters up to the `:`.
func (p *parser) parseLambdaParams() (*Node, error) {
	args := &Node{Kind: kindArguments}
	for !p.isOp(":") {
		if p.peek().kind == tokEOF {
			return nil, errors.Errorf(context.Background(), "unterminated lambda parameters")
		}
		if err := p.parseOneParam(args, false); err != nil {
			return nil, err
		}
		if !p.acceptOp(",") {
			break
		}
	}
	return args, nil
}

// parseParameters parses a `def` parameter list, with annotations when requested.
func (p *parser) parseParameters(annotations bool) (*Node, error) {
	if !p.isOp("(") {
		return p.parseLambdaParams()
	}
	p.next()
	args := &Node{Kind: kindArguments}
	for !p.isOp(")") {
		if p.peek().kind == tokEOF {
			return nil, errors.Errorf(context.Background(), "unterminated parameter list")
		}
		if err := p.parseOneParam(args, annotations); err != nil {
			return nil, err
		}
		if !p.acceptOp(",") {
			break
		}
	}
	if err := p.expectOp(")"); err != nil {
		return nil, err
	}
	return args, nil
}

// parseOneParam parses one parameter, `*args`, `**kwargs`, `/` or a bare `*`.
func (p *parser) parseOneParam(args *Node, annotations bool) error {
	if p.acceptOp("/") {
		return nil
	}
	if p.acceptOp("*") {
		if p.peek().kind == tokName {
			return p.parseParamName(args, annotations)
		}
		return nil
	}
	if p.acceptOp("**") {
		return p.parseParamName(args, annotations)
	}
	return p.parseParamName(args, annotations)
}

// parseParamName parses a parameter name with its optional annotation and default.
func (p *parser) parseParamName(args *Node, annotations bool) error {
	if p.peek().kind != tokName {
		return errors.Errorf(context.Background(), "expected parameter name, got %q", p.peek().text)
	}
	p.next()
	if annotations && p.acceptOp(":") {
		ann, err := p.parseTest()
		if err != nil {
			return err
		}
		args.Children = append(args.Children, ann)
	}
	if p.acceptOp("=") {
		def, err := p.parseTest()
		if err != nil {
			return err
		}
		args.Children = append(args.Children, def)
	}
	return nil
}

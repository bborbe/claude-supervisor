// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadwalk

// parseSimpleLine parses one logical line of simple statements, separated by
// `;`.
func (p *parser) parseSimpleLine() ([]*Node, error) {
	var out []*Node
	for {
		node, err := p.parseSimpleStmt()
		if err != nil {
			return nil, err
		}
		if node != nil {
			out = append(out, node)
		}
		if p.acceptOp(";") {
			if p.peek().kind == tokNewline || p.peek().kind == tokEOF {
				break
			}
			continue
		}
		break
	}
	if err := p.expectLineEnd(); err != nil {
		return nil, err
	}
	return out, nil
}

// parseSimpleStmt parses one simple statement.
func (p *parser) parseSimpleStmt() (*Node, error) {
	if tok := p.peek(); tok.kind == tokName {
		node, ok, err := p.parseKeywordStmt(tok.text)
		if ok || err != nil {
			return node, err
		}
	}
	return p.parseExprStmt()
}

// parseKeywordStmt parses the keyword-led simple statements. ok=false means the
// token starts an expression statement.
func (p *parser) parseKeywordStmt(word string) (*Node, bool, error) {
	switch word {
	case "pass":
		p.next()
		return &Node{Kind: kindPass}, true, nil
	case "break":
		p.next()
		return &Node{Kind: kindBreak}, true, nil
	case "continue":
		p.next()
		return &Node{Kind: kindContinue}, true, nil
	case "return":
		return p.parseReturn()
	case "raise":
		return p.parseRaise()
	case "assert":
		return p.parseAssert()
	case "del":
		return p.parseDelete()
	case "import":
		p.skipToLineEnd()
		return &Node{Kind: kindImport}, true, nil
	case "from":
		p.skipToLineEnd()
		return &Node{Kind: kindImport}, true, nil
	case "global", "nonlocal":
		p.skipToLineEnd()
		return &Node{Kind: kindGlobal}, true, nil
	case "type":
		return p.parseTypeAlias()
	}
	return nil, false, nil
}

// parseTypeAlias parses Python 3.12's soft-keyword `type Alias = value`
// statement. ok=false means `type` is an ordinary identifier here.
func (p *parser) parseTypeAlias() (*Node, bool, error) {
	if !p.looksLikeTypeAlias() {
		return nil, false, nil
	}
	p.next() // type
	p.next() // alias name
	if err := p.skipTypeParams(); err != nil {
		return nil, true, err
	}
	if err := p.expectOp("="); err != nil {
		return nil, true, err
	}
	value, err := p.parseTest()
	if err != nil {
		return nil, true, err
	}
	return &Node{Kind: kindExprStmt, Children: []*Node{value}}, true, nil
}

// looksLikeTypeAlias reports whether `type` starts a type-alias statement
// (`type Name = ...` or `type Name[T] = ...`) rather than naming a variable or
// a call.
func (p *parser) looksLikeTypeAlias() bool {
	if p.peekAt(1).kind != tokName {
		return false
	}
	offset := 2
	if p.isOpAt(2, "[") {
		offset = p.afterBracket(2)
		if offset < 0 {
			return false
		}
	}
	return p.isOpAt(offset, "=")
}

// isOpAt reports whether the token at offset is the given operator.
func (p *parser) isOpAt(offset int, text string) bool {
	tok := p.peekAt(offset)
	return tok.kind == tokOp && tok.text == text
}

// afterBracket returns the offset just past the bracket group starting at
// offset, or -1 when it is unterminated.
func (p *parser) afterBracket(offset int) int {
	depth := 0
	for {
		tok := p.peekAt(offset)
		if tok.kind == tokEOF {
			return -1
		}
		if tok.kind == tokOp {
			switch tok.text {
			case "[", "(", "{":
				depth++
			case "]", ")", "}":
				depth--
				if depth == 0 {
					return offset + 1
				}
			}
		}
		offset++
	}
}

// skipToLineEnd consumes tokens up to the end of the simple statement (NEWLINE,
// EOF or `;`).
func (p *parser) skipToLineEnd() {
	for {
		tok := p.peek()
		if tok.kind == tokEOF || tok.kind == tokNewline {
			return
		}
		if tok.kind == tokOp && tok.text == ";" {
			return
		}
		p.next()
	}
}

// parseReturn parses `return [expr]`.
func (p *parser) parseReturn() (*Node, bool, error) {
	p.next() // return
	children, err := p.parseOptionalTestList()
	if err != nil {
		return nil, true, err
	}
	return &Node{Kind: kindReturn, Children: children}, true, nil
}

// parseRaise parses `raise [expr [from expr]]`.
func (p *parser) parseRaise() (*Node, bool, error) {
	p.next() // raise
	children, err := p.parseRaiseChildren()
	if err != nil {
		return nil, true, err
	}
	return &Node{Kind: kindRaise, Children: children}, true, nil
}

// parseRaiseChildren parses an optional raised expression and its `from` cause.
func (p *parser) parseRaiseChildren() ([]*Node, error) {
	if p.atSimpleStmtEnd() {
		return nil, nil
	}
	exc, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	children := []*Node{exc}
	if p.acceptName("from") {
		cause, err := p.parseTest()
		if err != nil {
			return nil, err
		}
		children = append(children, cause)
	}
	return children, nil
}

// parseAssert parses `assert expr [, expr]`.
func (p *parser) parseAssert() (*Node, bool, error) {
	p.next() // assert
	test, err := p.parseTest()
	if err != nil {
		return nil, true, err
	}
	children := []*Node{test}
	if p.acceptOp(",") {
		msg, err := p.parseTest()
		if err != nil {
			return nil, true, err
		}
		children = append(children, msg)
	}
	return &Node{Kind: kindAssert, Children: children}, true, nil
}

// parseDelete parses `del target[, target]`.
func (p *parser) parseDelete() (*Node, bool, error) {
	p.next() // del
	var targets []*Node
	for {
		target, err := p.parseStarOrTest()
		if err != nil {
			return nil, true, err
		}
		targets = append(targets, target)
		if !p.acceptOp(",") {
			break
		}
		if p.atSimpleStmtEnd() {
			break
		}
	}
	return &Node{Kind: kindDelete, Children: targets}, true, nil
}

// atSimpleStmtEnd reports whether the current token ends a simple statement.
func (p *parser) atSimpleStmtEnd() bool {
	tok := p.peek()
	if tok.kind == tokNewline || tok.kind == tokEOF {
		return true
	}
	return tok.kind == tokOp && (tok.text == ";" || tok.text == ")" || tok.text == "]" ||
		tok.text == "}" || tok.text == ",")
}

// parseOptionalTestList parses an optional expression list; nil when the line
// or bracket ends immediately.
func (p *parser) parseOptionalTestList() ([]*Node, error) {
	if p.atSimpleStmtEnd() {
		return nil, nil
	}
	node, err := p.parseTestListStar()
	if err != nil {
		return nil, err
	}
	return []*Node{node}, nil
}

// parseExprStmt parses an expression statement, an assignment (including
// chained and tuple targets), an annotated assignment or an augmented one.
func (p *parser) parseExprStmt() (*Node, error) {
	lhs, err := p.parseTestListStar()
	if err != nil {
		return nil, err
	}
	if p.isOp(":") && p.isAnnotatedAssign() {
		return p.parseAnnAssign(lhs)
	}
	if p.acceptOp("=") {
		return p.parseAssign(lhs)
	}
	if isAugAssignOp(p.peek()) {
		p.next()
		value, err := p.parseTestListStar()
		if err != nil {
			return nil, err
		}
		return &Node{Kind: kindAugAssign, Children: []*Node{lhs, value}}, nil
	}
	return &Node{Kind: kindExprStmt, Children: []*Node{lhs}}, nil
}

// isAnnotatedAssign reports whether the `:` after an expression starts an
// annotation (it is followed by an expression, not the end of a line).
func (p *parser) isAnnotatedAssign() bool {
	next := p.peekAt(1)
	return next.kind != tokNewline && next.kind != tokEOF
}

// parseAnnAssign parses `target: annotation [= value]`.
func (p *parser) parseAnnAssign(target *Node) (*Node, error) {
	p.next() // :
	annotation, err := p.parseTest()
	if err != nil {
		return nil, err
	}
	children := []*Node{target, annotation}
	if p.acceptOp("=") {
		value, err := p.parseTestListStar()
		if err != nil {
			return nil, err
		}
		children = append(children, value)
	}
	return &Node{Kind: kindAnnAssign, Children: children}, nil
}

// parseAssign parses a chained assignment whose first `=` was just consumed.
func (p *parser) parseAssign(first *Node) (*Node, error) {
	targets := []*Node{first}
	for {
		value, err := p.parseTestListStar()
		if err != nil {
			return nil, err
		}
		if !p.acceptOp("=") {
			children := append([]*Node{}, targets...)
			children = append(children, value)
			return &Node{Kind: kindAssign, Targets: targets, Value: value, Children: children}, nil
		}
		targets = append(targets, value)
	}
}

// isAugAssignOp reports whether tok is an augmented assignment operator.
func isAugAssignOp(tok token) bool {
	if tok.kind != tokOp {
		return false
	}
	switch tok.text {
	case "+=", "-=", "*=", "/=", "//=", "%=", "**=", "@=", "&=", "|=", "^=", ">>=", "<<=":
		return true
	}
	return false
}

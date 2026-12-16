// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadwalk

// kind is the AST-lite node kind. It is a subset of Python's `ast` module: only
// the shapes the walk reads (function definitions, assignments, calls, string
// constants) plus the statement and expression containers that hold them.
type kind int

const (
	kindModule kind = iota
	kindFunctionDef
	kindClassDef
	kindAssign
	kindAnnAssign
	kindAugAssign
	kindExprStmt
	kindReturn
	kindRaise
	kindAssert
	kindDelete
	kindIf
	kindFor
	kindWhile
	kindWith
	kindWithItem
	kindTry
	kindExceptHandler
	kindMatch
	kindMatchCase
	kindPass
	kindBreak
	kindContinue
	kindImport
	kindGlobal
	kindCall
	kindAttribute
	kindName
	kindConstant
	kindList
	kindTuple
	kindSet
	kindDict
	kindListComp
	kindSetComp
	kindDictComp
	kindGeneratorExp
	kindComprehension
	kindLambda
	kindArguments
	kindKeyword
	kindIfExp
	kindBoolOp
	kindBinOp
	kindUnaryOp
	kindCompare
	kindSubscript
	kindSlice
	kindStarred
	kindNamedExpr
	kindJoinedStr
	kindFormattedValue
	kindAwait
	kindYield
	kindYieldFrom
)

// Node is one AST-lite node. Children holds every child node in the order
// Python's `ast.iter_child_nodes` visits them, so a breadth-first walk over
// Children finds nodes in the same order as `ast.walk`.
type Node struct {
	Kind     kind
	Children []*Node

	// Name is the function or class name, the Name identifier, or the Attribute attr.
	Name string

	// Constant
	IsStr  bool
	StrVal string

	// Call
	Func     *Node
	Args     []*Node
	Keywords []*Node

	// Assign / AnnAssign / AugAssign / Delete
	Targets []*Node
	Value   *Node

	// List / Tuple / Set
	Elts []*Node

	// FunctionDef / ClassDef
	Body []*Node
}

// walkBreadthFirst visits node and its descendants in Python `ast.walk` order
// (breadth-first, children in AST field order).
func walkBreadthFirst(root *Node, visit func(*Node)) {
	queue := []*Node{root}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		visit(node)
		queue = append(queue, node.Children...)
	}
}

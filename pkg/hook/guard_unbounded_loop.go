// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// unboundedLoopReason is the denial text. It names the incident that produced the
// rule, the shapes the rule deliberately leaves alone, and the replacement.
const unboundedLoopReason = "Blocked: an unbounded shell loop (`while`, `until`, or a C-style " +
	"`for ((;;))`) is not allowed in a Bash call.\n\n" +
	"A loop like this outlives the turn that started it. When the session process exits, " +
	"the shell is reparented to init and keeps running. On 2026-12-12 eleven such loops, " +
	"each polling `gh` every 20-30 seconds, were found alive for up to 2 days 4 hours and " +
	"drove the daemon to 546% CPU. The daemon was the victim, not the cause.\n\n" +
	"Use the bounded wait instead:\n" +
	"  ~/.claude/scripts/wait-bounded.sh <seconds> <condition-command>\n" +
	"It polls the condition, prints a terminal line, exits 0 when the condition holds, " +
	"and exits non-zero at the bound.\n\n" +
	"A word-list `for f in a b; do ...; done` is still allowed, and so is any command that " +
	"merely mentions the words (`echo 'while true'`, `grep -n 'while true' file`)."

// UnboundedLoopGuard closes a hole the compound guard left open on purpose.
//
// The compound tree refused a `while` clause as *unmodelled*, which falls through to
// the permission prompt rather than a denial — so the operator could approve it, and
// an approved loop then ran forever. A safety rule cannot be answerable: a deny is
// unconditional and wins over every allow in the chain, which is what makes it the
// right tool here.
type UnboundedLoopGuard struct{}

// NewUnboundedLoopGuard returns the unbounded-loop guard.
func NewUnboundedLoopGuard() *UnboundedLoopGuard { return &UnboundedLoopGuard{} }

// Name returns the script this guard replaces. It replaces none: the rule is new.
func (g *UnboundedLoopGuard) Name() string { return "deny-unbounded-shell-loops" }

// Applies reports whether this input is a Bash call.
func (g *UnboundedLoopGuard) Applies(input Input) bool { return input.IsBash() }

// Evaluate denies a command carrying a loop with no bound on its iteration count.
//
// It decides on the parsed tree, never on a substring of the text: a command that
// only quotes the words is allowed, and a bounded word-list `for` is allowed. A
// parse error returns no decision — a command the shell cannot parse never runs, so
// it cannot loop, and the compound guard's own conservative pass still applies.
func (g *UnboundedLoopGuard) Evaluate(input Input) Decision {
	command, _ := input.BashCommand()
	if strings.TrimSpace(command) == "" {
		return Decision{}
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).
		Parse(strings.NewReader(command), "")
	if err != nil {
		return Decision{}
	}
	if hasUnboundedLoop(file) {
		return DenyDecision(unboundedLoopReason)
	}
	return Decision{}
}

// hasUnboundedLoop reports whether any statement in the file carries a loop whose
// iteration count is not fixed by its own syntax.
func hasUnboundedLoop(file *syntax.File) bool {
	return stmtsHaveUnboundedLoop(file.Stmts)
}

func stmtsHaveUnboundedLoop(stmts []*syntax.Stmt) bool {
	for _, stmt := range stmts {
		if stmtHasUnboundedLoop(stmt) {
			return true
		}
	}
	return false
}

func stmtHasUnboundedLoop(stmt *syntax.Stmt) bool {
	if stmt == nil {
		return false
	}
	return cmdHasUnboundedLoop(stmt.Cmd)
}

// cmdHasUnboundedLoop walks every node a loop can hide in. The compound tree models
// none of `case`, a function body or a nested clause, so a loop inside one reaches
// the permission prompt there; this walk descends into them so the deny still fires.
//
// ⚠️ Every case nil-checks its node. A `syntax.Command` field the parser leaves
// unset is a TYPED nil, not a nil interface, so the type switch matches and the
// field dereference panics — measured on `if [ -f x ]; then ls; fi`, where
// `IfClause.Else` is a typed-nil and the guard crashed the binary. That matters more
// than a normal crash: the hook is registered as `hook || exit 2`, so a panic refuses
// every tool call in every session on the machine.
func cmdHasUnboundedLoop(cmd syntax.Command) bool {
	switch node := cmd.(type) {
	case *syntax.WhileClause:
		// `while` and `until` share this node (Until flips the test). Neither has a
		// bound the shell can prove, so both are refused.
		return node != nil
	case *syntax.ForClause:
		if node == nil {
			return false
		}
		// A word-list loop is bounded by its own list; a C-style `for ((;;))` is not.
		if _, ok := node.Loop.(*syntax.WordIter); !ok {
			return true
		}
		return stmtsHaveUnboundedLoop(node.Do)
	case *syntax.IfClause:
		if node == nil {
			return false
		}
		return stmtsHaveUnboundedLoop(node.Cond) ||
			stmtsHaveUnboundedLoop(node.Then) ||
			cmdHasUnboundedLoop(node.Else)
	case *syntax.CaseClause:
		if node == nil {
			return false
		}
		for _, item := range node.Items {
			if stmtsHaveUnboundedLoop(item.Stmts) {
				return true
			}
		}
		return false
	case *syntax.FuncDecl:
		if node == nil {
			return false
		}
		return stmtHasUnboundedLoop(node.Body)
	case *syntax.Block:
		if node == nil {
			return false
		}
		return stmtsHaveUnboundedLoop(node.Stmts)
	case *syntax.Subshell:
		if node == nil {
			return false
		}
		return stmtsHaveUnboundedLoop(node.Stmts)
	case *syntax.BinaryCmd:
		if node == nil {
			return false
		}
		return stmtHasUnboundedLoop(node.X) || stmtHasUnboundedLoop(node.Y)
	}
	return false
}

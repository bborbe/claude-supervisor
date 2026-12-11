// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package permissiontier classifies a parked tool call into one of three permission tiers.
// A port of `scripts/permission-tier.py`.
//
//	allowlist — a server/manager-allowlist.json entry, answered without judgment.
//	manager   — everything else a worker does: writes, git reads, cluster reads.
//	operator  — the operator-only class; always reaches the operator, never a manager.
//
// ⚠️ GIT READS ARE NOT READS. `git status` runs `core.fsmonitor`; `core.pager`,
// `diff.external`, textconv drivers and hooks do the same, and the shipped policy lets a
// worker write `.git/config`. So no git subcommand is ever `allowlist` here — it is
// `manager` at best.
//
// ⚠️ EVERY SEGMENT IS CHECKED, AND WHAT CANNOT BE SPLIT IS `operator`. A shape the lexer
// cannot fully take apart — an unterminated quote or heredoc (a truncated payload ends in
// one), an expansion as the command word, `eval`, `source` — is `operator`, never `manager`.
// An over-eager manager tier is worse than a park: it hides a real gate.
//
// Pure: no filesystem, environment or clock — the caller passes the entries and the context.
package permissiontier

import (
	stderrors "errors"
	"fmt"
)

// Tiers are the three permission tiers, most permissive first.
var Tiers = []string{"allowlist", "manager", "operator"}

// PayloadCap is the store's card cap. A payload of this length was cut, so whatever it
// described is not fully visible and cannot be verified.
const PayloadCap = 2000

// ErrUnverifiable reports a command that cannot be fully taken apart, so it cannot be shown
// to be outside the operator class. Every occurrence maps to the `operator` tier.
var ErrUnverifiable = stderrors.New("command cannot be fully taken apart")

// UnverifiableError is the typed reason behind ErrUnverifiable. It carries the shape that
// could not be taken apart, and reports ErrUnverifiable through errors.Is.
type UnverifiableError struct{ Reason string }

// Error renders the reason behind the sentinel.
func (e *UnverifiableError) Error() string {
	return "command cannot be fully taken apart: " + e.Reason
}

// Is reports the sentinel, so a caller can match with errors.Is(err, ErrUnverifiable).
func (e *UnverifiableError) Is(target error) bool { return target == ErrUnverifiable }

// unverifiable builds one refusal.
func unverifiable(format string, args ...any) error {
	return &UnverifiableError{Reason: fmt.Sprintf(format, args...)}
}

// readBalanced returns the inner text and the index just after the closing character, for a
// group whose opener sits just before s[i].
func readBalanced(s string, i int, openCh, closeCh byte) (string, int, error) {
	depth := 1
	j := i
	for j < len(s) {
		switch c := s[j]; c {
		case '\\':
			j += 2
			continue
		case '\'':
			k := indexByteFrom(s, '\'', j+1)
			if k < 0 {
				return "", 0, unverifiable("unterminated single quote inside substitution")
			}
			j = k + 1
			continue
		case '"':
			next, err := skipDouble(s, j+1)
			if err != nil {
				return "", 0, err
			}
			j = next
			continue
		case openCh:
			depth++
		case closeCh:
			depth--
			if depth == 0 {
				return s[i:j], j + 1, nil
			}
		}
		j++
	}
	return "", 0, unverifiable("unterminated %c%c group", openCh, closeCh)
}

// skipDouble returns the index just after the double quote closing the one that opened
// before s[j]. A `$(…)` or a backtick inside the quotes is skipped whole, so a quote inside
// it does not end the outer string.
func skipDouble(s string, j int) (int, error) {
	for j < len(s) {
		switch c := s[j]; {
		case c == '\\':
			j += 2
			continue
		case c == '"':
			return j + 1, nil
		case hasPrefixAt(s, j, "$("):
			_, next, err := readBalanced(s, j+2, '(', ')')
			if err != nil {
				return 0, err
			}
			j = next
			continue
		case c == '`':
			k, err := findBacktick(s, j+1)
			if err != nil {
				return 0, err
			}
			j = k + 1
			continue
		}
		j++
	}
	return 0, unverifiable("unterminated double quote")
}

// findBacktick returns the index of the backtick closing the one before s[j].
func findBacktick(s string, j int) (int, error) {
	for j < len(s) {
		switch s[j] {
		case '\\':
			j += 2
			continue
		case '`':
			return j, nil
		}
		j++
	}
	return 0, unverifiable("unterminated backtick")
}

// nestedInDouble collects the `$(…)` and backtick bodies inside the double-quoted span
// s[start:end], in the order they appear.
func nestedInDouble(s string, start, end int) ([]string, error) {
	if end > len(s) {
		end = len(s)
	}
	nested := make([]string, 0, 2)
	j := start
	for j < end {
		switch {
		case s[j] == '\\':
			j += 2
			continue
		case hasPrefixAt(s, j, "$(("):
			inner, next, err := readBalanced(s, j+3, '(', ')')
			if err != nil {
				return nil, err
			}
			// Arithmetic can embed a substitution.
			more, err := nestedInDouble(inner, 0, len(inner))
			if err != nil {
				return nil, err
			}
			nested = append(nested, more...)
			j = next
			continue
		case hasPrefixAt(s, j, "$("):
			inner, next, err := readBalanced(s, j+2, '(', ')')
			if err != nil {
				return nil, err
			}
			nested = append(nested, inner)
			j = next
			continue
		case s[j] == '`':
			k, err := findBacktick(s, j+1)
			if err != nil {
				return nil, err
			}
			nested = append(nested, s[j+1:k])
			j = k + 1
			continue
		}
		j++
	}
	return nested, nil
}

// indexByteFrom returns the index of ch at or after from, or -1.
func indexByteFrom(s string, ch byte, from int) int {
	for i := from; i < len(s); i++ {
		if s[i] == ch {
			return i
		}
	}
	return -1
}

// hasPrefixAt reports whether s[j:] starts with prefix.
func hasPrefixAt(s string, j int, prefix string) bool {
	if j+len(prefix) > len(s) {
		return false
	}
	return s[j:j+len(prefix)] == prefix
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"strings"
)

// ClosureNameUnsafe are the four characters that still do harm inside a
// double-quoted shell word: `$` and a backtick start an expansion or a command
// substitution, `"` closes the quoting and `\` escapes the next character.
//
// This is a faithful port of `scripts/closure-name-safe.py`. The closure step
// interpolates a page name into `vault-cli … complete "<name>"` and runs
// unattended every tick, so the rule is a gate with an exit code, not prose.
const ClosureNameUnsafe = "$`\"\\"

// ClosureNameOffenders returns the unsafe characters in name, in order of first
// appearance and de-duplicated — exactly the Python `offenders()` answer.
func ClosureNameOffenders(name string) []rune {
	var seen []rune
	for _, char := range name {
		if !strings.ContainsRune(ClosureNameUnsafe, char) {
			continue
		}
		if containsRune(seen, char) {
			continue
		}
		seen = append(seen, char)
	}
	return seen
}

// containsRune reports whether haystack holds needle.
func containsRune(haystack []rune, needle rune) bool {
	for _, char := range haystack {
		if char == needle {
			return true
		}
	}
	return false
}

// PyRepr renders a string the way Python's `repr()` does for the values this
// helper sees: single quotes unless the string holds a `'` and no `"`, with
// backslash, newline, carriage return, tab and the C0/DEL range escaped.
//
// The output is what the callers show the operator, so it is pinned by the parity
// fixture. Non-ASCII printable characters are kept as they are, as Python keeps
// them.
func PyRepr(text string) string {
	quote := '\''
	if strings.ContainsRune(text, '\'') && !strings.ContainsRune(text, '"') {
		quote = '"'
	}
	var body strings.Builder
	for _, char := range text {
		switch {
		case char == '\\':
			body.WriteString(`\\`)
		case char == quote:
			body.WriteByte('\\')
			body.WriteRune(quote)
		case char == '\n':
			body.WriteString(`\n`)
		case char == '\r':
			body.WriteString(`\r`)
		case char == '\t':
			body.WriteString(`\t`)
		case char < 0x20 || char == 0x7f:
			fmt.Fprintf(&body, `\x%02x`, char)
		default:
			body.WriteRune(char)
		}
	}
	return string(quote) + body.String() + string(quote)
}

// PyReprRune is `PyRepr` for one character, the form the offender list prints.
func PyReprRune(char rune) string {
	return PyRepr(string(char))
}

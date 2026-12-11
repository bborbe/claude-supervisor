// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveledger

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf16"
)

// This file renders the ledger exactly as Python's
// `json.dump(data, handle, indent=2, sort_keys=True)` does, which is what the
// retired `scripts/drive-ledger.py` wrote and printed.
//
// Three details are load-bearing for byte parity and none is Go's default:
//   - keys are sorted (Go's map iteration is random, Python's sort_keys is not);
//   - HTML characters are NOT escaped (`SetEscapeHTML(false)` semantics);
//   - every non-ASCII rune is written as a `\uXXXX` escape (Python's
//     `ensure_ascii=True`).
//
// The escaping mirrors `pkg/criteriagate`'s escapeNonASCII and
// `pkg/managerliveness`'s pyJSONString; it is duplicated rather than shared
// because both are unexported and the repo's ports already duplicate this pair.
//
// ⚠️ Numbers arrive as json.Number and are written verbatim. That is exact for
// an integer, which is every number this ledger holds. A float written as `5.0`
// would keep its `.0` here where Python's `json.load` would have made it a
// `float` and printed `5.0` too — the one shape that diverges is an exponent
// form, which no caller produces.

// encodeLedger renders one ledger value as Python's `json.dump(…, indent=2,
// sort_keys=True)` plus the trailing newline the Python wrote by hand.
func encodeLedger(value any) []byte {
	var out strings.Builder
	writeIndented(&out, value, 0)
	out.WriteByte('\n')
	return []byte(out.String())
}

// writeIndented renders value at the given depth, two spaces per level.
func writeIndented(out *strings.Builder, value any, depth int) {
	switch typed := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		if typed {
			out.WriteString("true")
			return
		}
		out.WriteString("false")
	case string:
		out.WriteString(pyJSONString(typed))
	case json.Number:
		out.WriteString(typed.String())
	case int:
		fmt.Fprintf(out, "%d", typed)
	case []any:
		writeArray(out, typed, depth)
	case []map[string]any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, item)
		}
		writeArray(out, items, depth)
	case map[string]any:
		writeObject(out, typed, depth)
	default:
		out.WriteString(pyJSONString(fmt.Sprint(typed)))
	}
}

// writeArray renders a JSON array with one element per line, two spaces per level.
func writeArray(out *strings.Builder, items []any, depth int) {
	if len(items) == 0 {
		out.WriteString("[]")
		return
	}
	out.WriteString("[\n")
	for index, item := range items {
		writeIndent(out, depth+1)
		writeIndented(out, item, depth+1)
		if index < len(items)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	writeIndent(out, depth)
	out.WriteByte(']')
}

// writeObject renders a JSON object with keys SORTED — Python's `sort_keys=True`,
// which Go's map iteration order does not give.
func writeObject(out *strings.Builder, object map[string]any, depth int) {
	if len(object) == 0 {
		out.WriteString("{}")
		return
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out.WriteString("{\n")
	for index, key := range keys {
		writeIndent(out, depth+1)
		out.WriteString(pyJSONString(key))
		out.WriteString(": ")
		writeIndented(out, object[key], depth+1)
		if index < len(keys)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	writeIndent(out, depth)
	out.WriteByte('}')
}

// writeIndent writes depth levels of two spaces.
func writeIndent(out *strings.Builder, depth int) {
	for range depth {
		out.WriteString("  ")
	}
}

// pyJSONString renders a string as `json.dumps` does with `ensure_ascii=True`.
func pyJSONString(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, char := range text {
		switch {
		case char == '"':
			out.WriteString(`\"`)
		case char == '\\':
			out.WriteString(`\\`)
		case char == '\n':
			out.WriteString(`\n`)
		case char == '\r':
			out.WriteString(`\r`)
		case char == '\t':
			out.WriteString(`\t`)
		case char == '\b':
			out.WriteString(`\b`)
		case char == '\f':
			out.WriteString(`\f`)
		case char < 0x20:
			fmt.Fprintf(&out, `\u%04x`, char)
		case char <= 0x7f:
			out.WriteRune(char)
		case char <= 0xffff:
			fmt.Fprintf(&out, `\u%04x`, char)
		default:
			high, low := utf16.EncodeRune(char)
			fmt.Fprintf(&out, `\u%04x\u%04x`, high, low)
		}
	}
	out.WriteByte('"')
	return out.String()
}

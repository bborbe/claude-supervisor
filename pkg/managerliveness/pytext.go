// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"bytes"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file holds the few text shapes the Python reference prints through its
// own runtime — `repr()`, a float's `repr`, `json.dumps` — so a state file or a
// stderr line the port writes is byte-identical, not merely equivalent.

// pyFloat renders a float the way Python's `repr(float)` does: the shortest
// round-trip digits, a `.0` on an integral value, and an exponent only outside
// 1e-4 <= |x| < 1e16.
func pyFloat(value float64) string {
	if math.IsNaN(value) {
		return "NaN"
	}
	if math.IsInf(value, 1) {
		return "Infinity"
	}
	if math.IsInf(value, -1) {
		return "-Infinity"
	}
	abs := math.Abs(value)
	if abs != 0 && (abs < 1e-4 || abs >= 1e16) {
		text := strconv.FormatFloat(value, 'e', -1, 64)
		mantissa, exponent, _ := strings.Cut(text, "e")
		sign := exponent[0]
		digits := strings.TrimLeft(exponent[1:], "0")
		if len(digits) < 2 {
			digits = strings.Repeat("0", 2-len(digits)) + digits
		}
		return mantissa + "e" + string(sign) + digits
	}
	text := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}

// pyRepr renders a string the way Python's `repr(str)` does.
func pyRepr(text string) string {
	quote := byte('\'')
	if strings.Contains(text, "'") && !strings.Contains(text, `"`) {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, char := range text {
		switch {
		case char == rune(quote), char == '\\':
			out.WriteByte('\\')
			out.WriteRune(char)
		case char == '\n':
			out.WriteString(`\n`)
		case char == '\r':
			out.WriteString(`\r`)
		case char == '\t':
			out.WriteString(`\t`)
		case char < 0x20 || char == 0x7f:
			fmt.Fprintf(&out, `\x%02x`, char)
		case char < 0x7f:
			out.WriteRune(char)
		case unicode.IsPrint(char):
			out.WriteRune(char)
		case char <= 0xff:
			fmt.Fprintf(&out, `\x%02x`, char)
		case char <= 0xffff:
			fmt.Fprintf(&out, `\u%04x`, char)
		default:
			fmt.Fprintf(&out, `\U%08x`, char)
		}
	}
	out.WriteByte(quote)
	return out.String()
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
			high, low := utf16Surrogates(char)
			fmt.Fprintf(&out, `\u%04x\u%04x`, high, low)
		}
	}
	out.WriteByte('"')
	return out.String()
}

func utf16Surrogates(char rune) (rune, rune) {
	char -= 0x10000
	return 0xd800 + (char >> 10), 0xdc00 + (char & 0x3ff)
}

// pyJSONValue renders a decoded JSON value as `json.dumps` would. Numbers must
// arrive as json.Number so an integer stays an integer.
func pyJSONValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case string:
		return pyJSONString(typed)
	case int:
		return strconv.Itoa(typed)
	case float64:
		return pyFloat(typed)
	case json.Number:
		return typed.String()
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			parts = append(parts, pyJSONValue(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		// Insertion order is lost on decode; sorting is the stable stand-in.
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, pyJSONString(key)+": "+pyJSONValue(typed[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return pyJSONString(fmt.Sprint(typed))
	}
}

// errTrailingJSON reports data after the first JSON value.
var errTrailingJSON = stderrors.New("trailing data after JSON value")

// decodeJSON decodes with numbers preserved, so an integer is written back as
// an integer.
func decodeJSON(raw []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(into); err != nil {
		return err //nolint:wrapcheck // the caller reads a failed decode as "absent"
	}
	if _, err := decoder.Token(); err == nil {
		return errTrailingJSON
	}
	return nil
}

// truncateRunes keeps the first limit code points, like a Python slice.
func truncateRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}

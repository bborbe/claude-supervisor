// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/bborbe/errors"
)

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

// pyFloat renders a float the way Python's `repr(float)` does.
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

// pyOSError renders an OSError the way Python's `str(exc)` does for the cases a
// state file can hit.
func pyOSError(err error, path string) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return fmt.Sprintf("[Errno 13] Permission denied: %s", pyRepr(path))
	case errors.Is(err, os.ErrNotExist):
		return fmt.Sprintf("[Errno 2] No such file or directory: %s", pyRepr(path))
	case strings.Contains(err.Error(), "is a directory"):
		return fmt.Sprintf("[Errno 21] Is a directory: %s", pyRepr(path))
	case strings.Contains(err.Error(), "not a directory"):
		return fmt.Sprintf("[Errno 20] Not a directory: %s", pyRepr(path))
	default:
		return err.Error()
	}
}

// asMap returns value as a JSON object, or nil.
func asMap(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

// asSlice returns value as a JSON array, or nil.
func asSlice(value any) []any {
	array, _ := value.([]any)
	return array
}

// asString returns value as a string, or "".
func asString(value any) string {
	text, _ := value.(string)
	return text
}

// isNumber reports whether value is a JSON number (not a bool).
func isNumber(value any) bool {
	switch value.(type) {
	case json.Number:
		return true
	case float64:
		return true
	case int:
		return true
	case int64:
		return true
	default:
		return false
	}
}

// asFloat returns value as a float when it is a number, or false.
func asFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return 0, false
	}
}

// truthy reports Python truthiness for a decoded JSON value.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		parsed, err := typed.Float64()
		return err == nil && parsed != 0
	case float64:
		return typed != 0
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// pyStr renders a JSON value the way Python's `str(x)` does for the values the
// state files carry.
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case json.Number:
		return typed.String()
	case float64:
		return pyFloat(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return fmt.Sprintf("%v", typed)
	}
}

// formatNumber renders a JSON number the way Python's `f"{value}"` does: an int
// without a decimal point, a float with one.
func formatNumber(value any) string {
	switch typed := value.(type) {
	case json.Number:
		text := typed.String()
		if strings.ContainsAny(text, ".eE") {
			parsed, err := typed.Float64()
			if err == nil {
				return pyFloat(parsed)
			}
		}
		return text
	case float64:
		return pyFloat(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return pyStr(value)
	}
}

// splitLines mirrors Python's `str.splitlines()`.
func splitLines(text string) []string {
	if text == "" {
		return []string{}
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// stripSpace mirrors Python's `str.strip()` for the whitespace this script sees.
func stripSpace(text string) string {
	return strings.TrimFunc(text, unicode.IsSpace)
}

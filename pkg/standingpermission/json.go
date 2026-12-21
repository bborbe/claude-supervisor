// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package standingpermission

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// decodeJSONMap decodes one JSON object keeping number literals verbatim, so a
// `show` re-render matches Python's `json.dumps` for ints and floats alike. Trailing
// non-whitespace is refused, as Python's `json.loads` refuses it.
func decodeJSONMap(raw string, target *map[string]any) bool {
	decoder := json.NewDecoder(bytes.NewReader([]byte(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return false
	}
	var extra any
	return decoder.Decode(&extra) == io.EOF
}

// pyRepr renders a string the way Python's `!r` does: single quotes, with backslash
// and control characters escaped.
func pyRepr(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// pyReprAny renders a decoded JSON value the way Python's `repr` does for the
// values a grant carries (strings, None, bools, numbers).
func pyReprAny(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return pyRepr(v)
	case bool:
		if v {
			return "True"
		}
		return "False"
	case json.Number:
		return v.String()
	default:
		return fmt.Sprint(v)
	}
}

// pyStr renders a decoded JSON value the way Python's f-string `{value}` does.
func pyStr(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return v
	case bool:
		if v {
			return "True"
		}
		return "False"
	case json.Number:
		return v.String()
	default:
		return fmt.Sprint(v)
	}
}

// pyTruthy mirrors Python truthiness for a decoded JSON value.
func pyTruthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case bool:
		return v
	case json.Number:
		number, err := strconv.ParseFloat(v.String(), 64)
		return err != nil || number != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	default:
		return true
	}
}

// pyJSONSorted renders a decoded JSON value the way Python's
// `json.dumps(value, sort_keys=True)` does: sorted keys, `", "` and `": "`
// separators, ensure_ascii escapes.
func pyJSONSorted(value any) string {
	return pyEncode(value)
}

// pyEncode is the recursive half of pyJSONSorted.
func pyEncode(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		if v {
			return "true"
		}
		return "false"
	case string:
		return pyJSONString(v)
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = pyEncode(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(v))
		for _, key := range keys {
			parts = append(parts, pyJSONString(key)+": "+pyEncode(v[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return "null"
		}
		return string(encoded)
	}
}

// pyJSONString renders a string the way Python's `json.dumps` does with
// ensure_ascii=True.
func pyJSONString(value string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, ch := range value {
		switch ch {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		default:
			switch {
			case ch < 0x20 || ch > 0x7e:
				if ch > 0xffff {
					high := 0xd800 + ((ch - 0x10000) >> 10)
					low := 0xdc00 + ((ch - 0x10000) & 0x3ff)
					fmt.Fprintf(&builder, `\u%04x\u%04x`, high, low)
				} else {
					fmt.Fprintf(&builder, `\u%04x`, ch)
				}
			default:
				builder.WriteRune(ch)
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

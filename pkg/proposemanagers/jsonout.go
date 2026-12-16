// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// pyPair is one ordered object member.
type pyPair struct {
	Key string
	Val any
}

// pyObj is an ordered JSON object, preserving Python dict insertion order.
type pyObj []pyPair

// pyArr is a JSON array.
type pyArr []any

// encodePy renders a value the way Python's `json.dumps(..., indent=2,
// ensure_ascii=True)` does: two-space indent, `", "`/`": "` separators, non-ASCII
// escaped as `\uXXXX`, and HTML characters left alone.
func encodePy(value any, level int) string {
	switch typed := value.(type) {
	case pyObj:
		if len(typed) == 0 {
			return "{}"
		}
		parts := make([]string, 0, len(typed))
		indent := strings.Repeat("  ", level+1)
		for _, pair := range typed {
			parts = append(parts, indent+pyJSONString(pair.Key)+": "+encodePy(pair.Val, level+1))
		}
		return "{\n" + strings.Join(parts, ",\n") + "\n" + strings.Repeat("  ", level) + "}"
	case pyArr:
		if len(typed) == 0 {
			return "[]"
		}
		parts := make([]string, 0, len(typed))
		indent := strings.Repeat("  ", level+1)
		for _, entry := range typed {
			parts = append(parts, indent+encodePy(entry, level+1))
		}
		return "[\n" + strings.Join(parts, ",\n") + "\n" + strings.Repeat("  ", level) + "]"
	case string:
		return pyJSONString(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case nil:
		return "null"
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		if typed == math.Trunc(typed) && math.Abs(typed) < 1e15 {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case jsonNumber:
		return string(typed)
	default:
		return pyJSONString(fmt.Sprintf("%v", typed))
	}
}

// jsonNumber carries a raw JSON number decoded with UseNumber.
type jsonNumber string

// pyJSONString encodes one string exactly as Python's json.dumps does with
// ensure_ascii=True.
func pyJSONString(value string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			switch {
			case r < 0x20:
				fmt.Fprintf(&builder, `\u%04x`, r)
			case r < 0x7f:
				builder.WriteRune(r)
			case r <= 0xffff:
				fmt.Fprintf(&builder, `\u%04x`, r)
			default:
				offset := r - 0x10000
				high := 0xd800 + (offset >> 10)
				low := 0xdc00 + (offset & 0x3ff)
				fmt.Fprintf(&builder, `\u%04x\u%04x`, high, low)
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

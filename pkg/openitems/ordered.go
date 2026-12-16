// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// ordered is a JSON object that keeps its insertion order.
//
// ⚠️ **Order is load-bearing for parity.** Python's `json.dump` writes a dict in insertion
// order and `dict(item)` keeps it, so the ledger file and the `--format json` render are
// byte-for-byte ordered. A Go `map[string]any` marshals with sorted keys, which would
// reorder every item and make the output differ from the Python's.
type ordered struct {
	keys []string
	vals map[string]any
}

func newOrdered() *ordered {
	return &ordered{vals: map[string]any{}}
}

// Get returns the value for key, or nil.
func (o *ordered) Get(key string) any {
	if o == nil {
		return nil
	}
	return o.vals[key]
}

// Has reports whether the key is present.
func (o *ordered) Has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.vals[key]
	return ok
}

// Set writes a value, keeping the key's position when it already exists and appending
// it otherwise — Python dict assignment semantics.
func (o *ordered) Set(key string, value any) {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = value
}

// SetDefault writes value only when the key is absent.
func (o *ordered) SetDefault(key string, value any) {
	if _, ok := o.vals[key]; !ok {
		o.Set(key, value)
	}
}

// Len is the number of keys.
func (o *ordered) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Keys returns the key order.
func (o *ordered) Keys() []string {
	if o == nil {
		return nil
	}
	return append([]string{}, o.keys...)
}

// Map converts to a plain map for the pure predicates.
func (o *ordered) Map() map[string]any {
	out := map[string]any{}
	if o == nil {
		return out
	}
	for key, value := range o.vals {
		out[key] = value
	}
	return out
}

// parseOrderedJSON parses one JSON object, preserving key order at every level.
func parseOrderedJSON(raw []byte) (*ordered, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	value, err := parseJSONValue(decoder)
	if err != nil {
		return nil, err
	}
	object, ok := value.(*ordered)
	if !ok {
		return nil, fmt.Errorf("expected a JSON object")
	}
	return object, nil
}

// parseJSONValue reads one value from the decoder, returning *ordered for objects.
func parseJSONValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	switch delim {
	case '{':
		object := newOrdered()
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, fmt.Errorf("object key is not a string")
			}
			value, err := parseJSONValue(decoder)
			if err != nil {
				return nil, err
			}
			object.Set(key, value)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
		return object, nil
	case '[':
		items := []any{}
		for decoder.More() {
			value, err := parseJSONValue(decoder)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
		return items, nil
	}
	return nil, fmt.Errorf("unexpected delimiter %v", delim)
}

// marshalPy renders value the way Python's `json.dumps(value, indent=2)` does:
// insertion-ordered keys, two-space indent, `", "` / `": "` separators, and
// ensure_ascii=True.
func marshalPy(value any, level int) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case *ordered:
		return marshalPyObject(typed, level)
	case []*ordered:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = item
		}
		return marshalPyArray(items, level)
	case []any:
		return marshalPyArray(typed, level)
	case []string:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = item
		}
		return marshalPyArray(items, level)
	case map[string]any:
		object := newOrdered()
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			object.Set(key, typed[key])
		}
		return marshalPyObject(object, level)
	case string:
		return pyQuote(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return "null"
		}
		if typed == math.Trunc(typed) && math.Abs(typed) < 1e15 {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case json.Number:
		return typed.String()
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return "null"
		}
		return string(encoded)
	}
}

func marshalPyObject(object *ordered, level int) string {
	if object == nil || len(object.keys) == 0 {
		return "{}"
	}
	var builder strings.Builder
	builder.WriteString("{\n")
	for index, key := range object.keys {
		builder.WriteString(strings.Repeat("  ", level+1))
		builder.WriteString(pyQuote(key))
		builder.WriteString(": ")
		builder.WriteString(marshalPy(object.vals[key], level+1))
		if index < len(object.keys)-1 {
			builder.WriteString(",")
		}
		builder.WriteString("\n")
	}
	builder.WriteString(strings.Repeat("  ", level))
	builder.WriteString("}")
	return builder.String()
}

func marshalPyArray(items []any, level int) string {
	if len(items) == 0 {
		return "[]"
	}
	var builder strings.Builder
	builder.WriteString("[\n")
	for index, item := range items {
		builder.WriteString(strings.Repeat("  ", level+1))
		builder.WriteString(marshalPy(item, level+1))
		if index < len(items)-1 {
			builder.WriteString(",")
		}
		builder.WriteString("\n")
	}
	builder.WriteString(strings.Repeat("  ", level))
	builder.WriteString("]")
	return builder.String()
}

// pyQuote renders a string as `json.dumps(s)` does with ensure_ascii=True.
func pyQuote(value string) string {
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
			case r > 0x7e:
				if r > 0xffff {
					r -= 0x10000
					high := 0xd800 + (r >> 10)
					low := 0xdc00 + (r & 0x3ff)
					fmt.Fprintf(&builder, `\u%04x\u%04x`, high, low)
				} else {
					fmt.Fprintf(&builder, `\u%04x`, r)
				}
			default:
				builder.WriteRune(r)
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

// pythonStr renders a value the way Python's `%s` does for the shapes in this ledger.
func pythonStr(value any) string {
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
	case float64:
		if typed == math.Trunc(typed) && math.Abs(typed) < 1e15 {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case int:
		return strconv.Itoa(typed)
	default:
		return fmt.Sprint(typed)
	}
}

// pythonTruthy is Python's bool() for the JSON value shapes.
func pythonTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	case int:
		return typed != 0
	case []any:
		return len(typed) > 0
	case []string:
		return len(typed) > 0
	case []*ordered:
		return len(typed) > 0
	case *ordered:
		return typed != nil && typed.Len() > 0
	default:
		return true
	}
}

// pythonRepr renders a string the way Python's `repr` does.
func pythonRepr(value string) string {
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		quote = '"'
	}
	var builder strings.Builder
	builder.WriteByte(quote)
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if r == rune(quote) {
				builder.WriteByte('\\')
				builder.WriteRune(r)
			} else if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&builder, `\x%02x`, r)
			} else {
				builder.WriteRune(r)
			}
		}
	}
	builder.WriteByte(quote)
	return builder.String()
}

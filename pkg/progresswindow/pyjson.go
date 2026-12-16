// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// JSONObject is a JSON object that remembers its key order, so re-encoding can mirror
// Python's dict insertion order.
type JSONObject struct {
	Keys   []string
	Values map[string]any
}

func (o *JSONObject) value(key string) any {
	if o == nil {
		return nil
	}
	return o.Values[key]
}

// DecodeJSON parses a JSON text into values where objects are *JSONObject and numbers are
// json.Number, matching Python's json.loads shape.
func DecodeJSON(text string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	value, err := decodeJSONValue(decoder)
	if err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, false
	}
	return value, true
}

func decodeJSONValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	if delim == '{' {
		return decodeJSONObject(decoder)
	}
	if delim == '[' {
		return decodeJSONArray(decoder)
	}
	return nil, fmt.Errorf("unexpected delimiter %v", delim)
}

func decodeJSONObject(decoder *json.Decoder) (any, error) {
	object := &JSONObject{Values: map[string]any{}}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := keyToken.(string)
		value, err := decodeJSONValue(decoder)
		if err != nil {
			return nil, err
		}
		if _, exists := object.Values[key]; !exists {
			object.Keys = append(object.Keys, key)
		}
		object.Values[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return object, nil
}

func decodeJSONArray(decoder *json.Decoder) (any, error) {
	list := []any{}
	for decoder.More() {
		value, err := decodeJSONValue(decoder)
		if err != nil {
			return nil, err
		}
		list = append(list, value)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return list, nil
}

// PyJSON renders a value the way Python's `json.dumps` does: default separators, insertion
// order unless sortKeys is set, and ASCII-escaped strings when ensureASCII is set.
func PyJSON(value any, sortKeys, ensureASCII bool) string {
	return pyEncode(value, false, 0, sortKeys, ensureASCII)
}

// PyJSONIndent renders a value the way Python's `json.dumps(indent=2, sort_keys=...)` does.
func PyJSONIndent(value any, sortKeys, ensureASCII bool) string {
	return pyEncode(value, true, 0, sortKeys, ensureASCII)
}

func pyEncode(value any, indent bool, level int, sortKeys, ensureASCII bool) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		if v {
			return "true"
		}
		return "false"
	case string:
		return pyString(v, ensureASCII)
	case *string:
		if v == nil {
			return "null"
		}
		return pyString(*v, ensureASCII)
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case *JSONObject:
		keys := append([]string{}, v.Keys...)
		if sortKeys {
			sort.Strings(keys)
		}
		return encodeObject(keys, func(key string) any { return v.Values[key] }, indent, level, sortKeys, ensureASCII)
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		return encodeObject(keys, func(key string) any { return v[key] }, indent, level, sortKeys, ensureASCII)
	case []any:
		return encodeArray(v, indent, level, sortKeys, ensureASCII)
	case []string:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = item
		}
		return encodeArray(items, indent, level, sortKeys, ensureASCII)
	default:
		return pyString(fmt.Sprint(v), ensureASCII)
	}
}

func encodeObject(keys []string, lookup func(string) any, indent bool, level int, sortKeys, ensureASCII bool) string {
	if len(keys) == 0 {
		return "{}"
	}
	var b strings.Builder
	if indent {
		b.WriteString("{\n")
		for i, key := range keys {
			b.WriteString(strings.Repeat("  ", level+1))
			b.WriteString(pyString(key, ensureASCII))
			b.WriteString(": ")
			b.WriteString(pyEncode(lookup(key), true, level+1, sortKeys, ensureASCII))
			if i < len(keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(strings.Repeat("  ", level))
		b.WriteByte('}')
		return b.String()
	}
	b.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(pyString(key, ensureASCII))
		b.WriteString(": ")
		b.WriteString(pyEncode(lookup(key), false, level+1, sortKeys, ensureASCII))
	}
	b.WriteByte('}')
	return b.String()
}

func encodeArray(items []any, indent bool, level int, sortKeys, ensureASCII bool) string {
	if len(items) == 0 {
		return "[]"
	}
	var b strings.Builder
	if indent {
		b.WriteString("[\n")
		for i, item := range items {
			b.WriteString(strings.Repeat("  ", level+1))
			b.WriteString(pyEncode(item, true, level+1, sortKeys, ensureASCII))
			if i < len(items)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(strings.Repeat("  ", level))
		b.WriteByte(']')
		return b.String()
	}
	b.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(pyEncode(item, false, level+1, sortKeys, ensureASCII))
	}
	b.WriteByte(']')
	return b.String()
}

func pyString(s string, ensureASCII bool) string {
	if ensureASCII {
		quoted := strconv.QuoteToASCII(s)
		quoted = strings.ReplaceAll(quoted, `\a`, `\u0007`)
		quoted = strings.ReplaceAll(quoted, `\v`, `\u000b`)
		return quoted
	}
	// ensure_ascii=False: Go's QuoteToASCII would escape non-ASCII, so build directly.
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/bborbe/errors"
)

// jsonObject is an ordered JSON object, preserving the insertion order the Python
// dict kept so validation walks and re-keying errors name the same key first.
type jsonObject struct {
	keys []string
	vals map[string]any
}

func newJSONObject() *jsonObject {
	return &jsonObject{vals: map[string]any{}}
}

func (o *jsonObject) set(key string, value any) {
	if _, exists := o.vals[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = value
}

func (o *jsonObject) get(key string) (any, bool) {
	value, ok := o.vals[key]
	return value, ok
}

func (o *jsonObject) has(key string) bool {
	_, ok := o.vals[key]
	return ok
}

func (o *jsonObject) len() int { return len(o.keys) }

// parseJSONValue decodes one JSON document preserving object key order and numbers.
func parseJSONValue(ctx context.Context, data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := decodeJSONValue(ctx, decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return nil, errors.Errorf(ctx, "Extra data")
		}
		return nil, errors.Wrapf(ctx, err, "decode JSON")
	}
	return value, nil
}

// decodeJSONValue reads one value from the token stream.
func decodeJSONValue(ctx context.Context, decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "decode JSON")
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return token, nil
	}
	switch delim {
	case '{':
		object := newJSONObject()
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, errors.Wrapf(ctx, err, "decode JSON object key")
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, errors.Errorf(ctx, "JSON object key is not a string")
			}
			value, err := decodeJSONValue(ctx, decoder)
			if err != nil {
				return nil, err
			}
			object.set(key, value)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, errors.Wrapf(ctx, err, "close JSON object")
		}
		return object, nil
	case '[':
		items := []any{}
		for decoder.More() {
			value, err := decodeJSONValue(ctx, decoder)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, errors.Wrapf(ctx, err, "close JSON array")
		}
		return items, nil
	}
	return nil, errors.Errorf(ctx, "unexpected JSON delimiter %q", string(delim))
}

// encodeSortedJSON renders a value as Python's json.dumps(..., indent=2,
// sort_keys=True) does: two-space indent, sorted object keys, ensure_ascii escapes.
func encodeSortedJSON(value any) string {
	var out strings.Builder
	writeSortedValue(&out, value, 0)
	return out.String()
}

func writeSortedValue(out *strings.Builder, value any, depth int) {
	switch typed := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		if typed {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case string:
		out.WriteString(pyJSONString(typed))
	case json.Number:
		out.WriteString(typed.String())
	case []any:
		writeSortedArray(out, typed, depth)
	case *jsonObject:
		writeSortedObject(out, typed, depth)
	default:
		out.WriteString(pyJSONString(fmt.Sprint(typed)))
	}
}

func writeSortedArray(out *strings.Builder, items []any, depth int) {
	if len(items) == 0 {
		out.WriteString("[]")
		return
	}
	out.WriteString("[\n")
	indent := strings.Repeat("  ", depth+1)
	for index, item := range items {
		out.WriteString(indent)
		writeSortedValue(out, item, depth+1)
		if index < len(items)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString(strings.Repeat("  ", depth))
	out.WriteByte(']')
}

func writeSortedObject(out *strings.Builder, object *jsonObject, depth int) {
	if object.len() == 0 {
		out.WriteString("{}")
		return
	}
	keys := append([]string(nil), object.keys...)
	sort.Strings(keys)
	out.WriteString("{\n")
	indent := strings.Repeat("  ", depth+1)
	for index, key := range keys {
		out.WriteString(indent)
		out.WriteString(pyJSONString(key))
		out.WriteString(": ")
		writeSortedValue(out, object.vals[key], depth+1)
		if index < len(keys)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString(strings.Repeat("  ", depth))
	out.WriteByte('}')
}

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

// pyRepr renders a string the way Python's repr() does for the simple cases in
// these messages: single quotes unless the value holds one and no double quote.
func pyRepr(value string) string {
	quote := '\''
	if strings.ContainsRune(value, '\'') && !strings.ContainsRune(value, '"') {
		quote = '"'
	}
	var out strings.Builder
	out.WriteRune(quote)
	for _, r := range value {
		switch r {
		case '\\':
			out.WriteString(`\\`)
		case quote:
			out.WriteByte('\\')
			out.WriteRune(quote)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&out, `\x%02x`, r)
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteRune(quote)
	return out.String()
}

// pyString renders a JSON scalar the way Python's str() does for f-string output.
func pyString(value any) string {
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
	default:
		return fmt.Sprint(value)
	}
}

// pyTruthy mirrors Python truthiness for decoded JSON values.
func pyTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		number, err := strconv.ParseFloat(typed.String(), 64)
		return err == nil && number != 0
	case []any:
		return len(typed) > 0
	case *jsonObject:
		return typed.len() > 0
	default:
		return true
	}
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"math"
	"math/big"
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

// MarshalJSON renders the ordered object through the Python encoder.
func (o *JSONObject) MarshalJSON() ([]byte, error) {
	return []byte(PyJSON(o, false, false)), nil
}

// errUnexpectedDelimiter reports a malformed JSON token; DecodeJSON turns it into !ok.
var errUnexpectedDelimiter = stderrors.New("unexpected JSON delimiter")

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
	return nil, errUnexpectedDelimiter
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
		return pyNumber(v)
	case float64:
		return pyFloat(v)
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

// pyNumber normalizes a JSON number the way Python's json.loads + json.dumps pair does:
// integers keep their exact digits (with -0 normalized to 0), floats take Python's repr.
func pyNumber(value json.Number) string {
	raw := value.String()
	if strings.ContainsAny(raw, ".eE") {
		parsed, err := strconv.ParseFloat(raw, 64)
		// ErrRange still yields Python's float: overflow is ±Inf, underflow is 0.
		if err == nil || stderrors.Is(err, strconv.ErrRange) {
			return pyFloat(parsed)
		}
		return raw
	}
	if integer, ok := new(big.Int).SetString(raw, 10); ok {
		return integer.String()
	}
	return raw
}

// pyFloat renders a float64 the way CPython's repr does: shortest round-trip digits, fixed
// notation for exponents in [-4, 16), scientific notation with a signed two-digit exponent
// otherwise, and a trailing ".0" on integral values.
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
	sign := ""
	if math.Signbit(value) {
		sign = "-"
		value = -value
	}
	if value == 0 {
		return sign + "0.0"
	}
	mantissa, exponentText := splitScientific(strconv.FormatFloat(value, 'e', -1, 64))
	exponent, _ := strconv.Atoi(exponentText)
	digits := strings.Replace(mantissa, ".", "", 1)
	if exponent >= -4 && exponent < 16 {
		return sign + pyFloatFixed(digits, exponent)
	}
	return sign + pyFloatScientific(digits, exponent)
}

func splitScientific(text string) (string, string) {
	if index := strings.IndexByte(text, 'e'); index >= 0 {
		return text[:index], text[index+1:]
	}
	return text, "0"
}

func pyFloatFixed(digits string, exponent int) string {
	if exponent >= 0 {
		if len(digits) <= exponent+1 {
			return digits + strings.Repeat("0", exponent+1-len(digits)) + ".0"
		}
		return digits[:exponent+1] + "." + digits[exponent+1:]
	}
	return "0." + strings.Repeat("0", -exponent-1) + digits
}

func pyFloatScientific(digits string, exponent int) string {
	mantissa := digits[:1]
	if len(digits) > 1 {
		mantissa += "." + digits[1:]
	}
	sign := "+"
	if exponent < 0 {
		sign = "-"
		exponent = -exponent
	}
	return mantissa + "e" + sign + fmt.Sprintf("%02d", exponent)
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

// pyString escapes a string exactly as Python's json.dumps does. With ensureASCII it
// escapes every rune >= 0x7f as \uXXXX (surrogate pairs above 0xFFFF); without it, only
// control characters below 0x20 are escaped.
func pyString(s string, ensureASCII bool) string {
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
			if r < 0x20 || (ensureASCII && r >= 0x7f) {
				pyEscapeRune(&b, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func pyEscapeRune(b *strings.Builder, r rune) {
	if r <= 0xffff {
		fmt.Fprintf(b, `\u%04x`, r)
		return
	}
	adjusted := r - 0x10000
	high := 0xd800 + (adjusted >> 10)
	low := 0xdc00 + (adjusted & 0x3ff)
	fmt.Fprintf(b, `\u%04x\u%04x`, high, low)
}

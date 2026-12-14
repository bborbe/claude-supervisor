// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package cardcensus classifies the attention store's cards.
package cardcensus

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
)

// ParseTS reads a store RFC3339 stamp, or nil when unparseable.
//
// ⚠️ **A stamp with no zone is assumed UTC, never local.** The store writes UTC; reading a
// zone-less value as local time would shift every age by the operator's offset and make a
// fresh card look hours old (or hours younger) depending on where the machine sits.
func ParseTS(value string) *time.Time {
	if value == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, strings.Replace(value, "Z", "+00:00", 1))
	if err != nil {
		parsed, err = time.Parse("2006-01-02T15:04:05", value)
		if err != nil {
			return nil
		}
		parsed = parsed.UTC()
	}
	return &parsed
}

// PayloadText is the card's payload as text, for matching only. Never written to disk.
func PayloadText(item map[string]any) string {
	payload, ok := item["payload"]
	if !ok || payload == nil {
		return ""
	}
	if text, ok := payload.(string); ok {
		return text
	}
	// ⚠️ Python's `json.dumps` default separators are `", "` and `": "`. Go's
	// `json.Marshal` emits neither space, so `{"a":1}` would not match a payload the
	// Python rendered as `{"a": 1}` — and this text exists to be MATCHED against.
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return ""
	}
	return pythonSeparators(strings.TrimSuffix(buffer.String(), "\n"))
}

// ClassifyText is payload + option labels/descriptions, for matching only.
func ClassifyText(item map[string]any) string {
	parts := []string{PayloadText(item)}
	options, _ := item["options"].([]any)
	for _, raw := range options {
		option, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		parts = append(parts, textOf(option["label"]), textOf(option["description"]))
	}
	return strings.Join(parts, " ")
}

// textOf renders a value the way Python's `str()` would for a label.
func textOf(value any) string {
	if value == nil {
		return "None"
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// Percentile is the NEAREST-RANK percentile over a non-empty list.
//
// ⚠️ **Nearest-rank, not interpolated.** `p90` of 1..10 is **9**, not 9.1 — an interpolated
// percentile would report a latency no request had, and a p90 that names a real card is what
// makes the number checkable against the store.
func Percentile(values []float64, fraction float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	ordered := append([]float64{}, values...)
	sort.Float64s(ordered)
	index := int(math.Round(fraction * float64(len(ordered)-1)))
	if index < 0 {
		index = 0
	}
	if index > len(ordered)-1 {
		index = len(ordered) - 1
	}
	result := ordered[index]
	return &result
}

// pythonSeparators inserts the space Python's `json.dumps` puts after `:` and `,` OUTSIDE
// string literals.
//
// ⚠️ **Not a cosmetic difference.** This text is matched against payloads the Python
// rendered, so `{"a":1}` and `{"a": 1}` are different strings and one of them fails to
// match. A blanked-out `strings.ReplaceAll` would corrupt any name containing a colon.
func pythonSeparators(encoded string) string {
	var out strings.Builder
	inString := false
	escaped := false
	for _, char := range encoded {
		if escaped {
			out.WriteRune(char)
			escaped = false
			continue
		}
		if char == '\\' && inString {
			out.WriteRune(char)
			escaped = true
			continue
		}
		if char == '"' {
			inString = !inString
			out.WriteRune(char)
			continue
		}
		if !inString && (char == ':' || char == ',') {
			out.WriteRune(char)
			out.WriteRune(' ')
			continue
		}
		out.WriteRune(char)
	}
	return out.String()
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package voiceaskpairing

import (
	"encoding/json"
	"math"
	"testing"
)

// TestPyFloatRepr pins the hand-written float formatter against CPython's `repr`.
// The values and their expected strings were read from `repr()` itself; the
// thresholds are the two that differ from Go's own encoder (exponent below 1e-4,
// fixed notation up to 1e16) plus the integral values that keep a trailing `.0`.
func TestPyFloatRepr(t *testing.T) {
	for _, test := range []struct {
		value float64
		want  string
	}{
		{0, "0.0"},
		{math.Copysign(0, -1), "-0.0"},
		{1, "1.0"},
		{3, "3.0"},
		{0.5, "0.5"},
		{0.1, "0.1"},
		{-2.5, "-2.5"},
		{1790935320, "1790935320.0"},
		{1e15, "1000000000000000.0"},
		{1234567890123456, "1234567890123456.0"},
		{1e16, "1e+16"},
		{1e-4, "0.0001"},
		{1e-5, "1e-05"},
		{1.7976931348623157e308, "1.7976931348623157e+308"},
		{2.2250738585072014e-308, "2.2250738585072014e-308"},
	} {
		if got := pyFloatRepr(test.value); got != test.want {
			t.Errorf("pyFloatRepr(%v) = %q, want %q", test.value, got, test.want)
		}
	}
}

// TestPyJSONString pins the two properties `json.dump(ensure_ascii=True)` gives a
// string: the encoding is pure printable ASCII (a non-ASCII glyph becomes a
// `\uXXXX` escape, an astral one a surrogate pair), and it decodes back to exactly
// the input. Both are asserted rather than compared against a literal so the test
// states the contract instead of a transcription of it.
func TestPyJSONString(t *testing.T) {
	values := []string{
		`a"b\c`,
		"tab" + string(rune(9)) + "here",
		"line" + string(rune(10)) + "break",
		"dash — end",
		"<tag> & more",
		"rocket 🚀",
	}
	for _, value := range values {
		encoded := pyJSONString(value)
		for _, char := range encoded {
			if char < 0x20 || char > 0x7e {
				t.Fatalf("pyJSONString(%q) = %q carries non-ASCII rune %q", value, encoded, char)
			}
		}
		var decoded string
		if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
			t.Fatalf("pyJSONString(%q) = %q is not valid JSON: %v", value, encoded, err)
		}
		if decoded != value {
			t.Fatalf("round trip of %q gave %q", value, decoded)
		}
	}
}

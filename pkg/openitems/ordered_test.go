// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems

import (
	"testing"
)

func TestOrderedNumberParity(t *testing.T) {
	raw := []byte(`{"a": 1, "b": 1.0, "c": 1e15, "d": 1e16, "e": 9007199254740993, "f": 1e-5, "g": -0.0}`)
	doc, err := parseOrderedJSON(t.Context(), raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := "{\n  \"a\": 1,\n  \"b\": 1.0,\n  \"c\": 1000000000000000.0,\n  \"d\": 1e+16,\n  \"e\": 9007199254740993,\n  \"f\": 1e-05,\n  \"g\": -0.0\n}"
	if got := marshalPy(doc, 0); got != want {
		t.Fatalf("marshal mismatch:\ngot  %s\nwant %s", got, want)
	}
	for key, expected := range map[string]string{
		"a": "1", "b": "1.0", "c": "1000000000000000.0",
		"e": "9007199254740993", "f": "1e-05", "g": "-0.0",
	} {
		if got := pythonStr(doc.Get(key)); got != expected {
			t.Fatalf("pythonStr(%s) = %q, want %q", key, got, expected)
		}
	}
}

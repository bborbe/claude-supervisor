// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package topiccandidates

import (
	"testing"
)

// TestHeadOf pins the ladder-head truncation, which the injected-ladder tests bypass.
func TestHeadOf(t *testing.T) {
	for _, test := range []struct {
		name string
		out  string
		want string
	}{
		{"empty", "", ""},
		{"one line", "only", "only"},
		{"two lines", "one\ntwo", "one\ntwo"},
		{"two lines and a trailing newline", "one\ntwo\n", "one\ntwo\n"},
		{"three lines keep a trailing newline", "one\ntwo\nthree", "one\ntwo\n"},
		{"four lines keep a trailing newline", "one\ntwo\nthree\nfour", "one\ntwo\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := headOf(test.out); got != test.want {
				t.Fatalf("headOf(%q) = %q, want %q", test.out, got, test.want)
			}
		})
	}
}

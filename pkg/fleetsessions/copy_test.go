// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions

import (
	"testing"
	"unsafe"
)

// TestParsePageStateCopiesCaptures guards the heap fix: a regexp submatch is a
// slice into the page buffer, so any retained string that still points inside
// buf would pin the whole page's text in the heap.
func TestParsePageStateCopiesCaptures(t *testing.T) {
	buf := []byte("status: in_progress\nphase: execution\ndefer_date: \"2026-12-11\"\n- [ ] one\n")
	state := parsePageState(buf)
	if state.Status != "in_progress" || state.Phase != "execution" ||
		state.DeferDate != "2026-12-11" || state.OpenBoxes != 1 {
		t.Fatalf("unexpected parsed state: %+v", state)
	}
	start := uintptr(unsafe.Pointer(&buf[0]))
	end := start + uintptr(len(buf))
	for name, value := range map[string]string{
		"Status":    state.Status,
		"Phase":     state.Phase,
		"DeferDate": state.DeferDate,
	} {
		if value == "" {
			continue
		}
		ptr := uintptr(unsafe.Pointer(unsafe.StringData(value)))
		if ptr >= start && ptr < end {
			t.Errorf("%s aliases the page buffer (pins the full page text)", name)
		}
	}
}

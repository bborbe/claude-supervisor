// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import "testing"

// These three tests carry the page_session_id assertions of
// scripts/tests/test_owner.py.

func TestOwnerPageSessionIDStripsQuotes(t *testing.T) {
	if got := pageSessionID("'sid-1'"); got != "sid-1" {
		t.Fatalf("got %q, want sid-1", got)
	}
	if got := pageSessionID(""); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestOwnerPageSessionIDFoldsEmptySpellings(t *testing.T) {
	for _, value := range []string{"", "null", "NULL", "~", "[]", `"null"`, "''"} {
		if got := pageSessionID(value); got != "" {
			t.Fatalf("value %q: got %q, want empty", value, got)
		}
	}
}

func TestOwnerPageSessionIDKeepsRealID(t *testing.T) {
	for _, sid := range []string{
		"3716bdff-a825-433a-bd73-c96d64970d29", "fa2dc5f3-8dd", "nullify",
	} {
		if got := pageSessionID(sid); got != sid {
			t.Fatalf("got %q, want %q", got, sid)
		}
	}
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import "testing"

func TestSweepgateSubjectKindAndNameStripsOneMdSuffix(t *testing.T) {
	cases := []struct {
		relPath string
		kind    string
		id      string
		ok      bool
	}{
		{"23 Topics/Topic One.md", "topic", "Topic One", true},
		{"24 Goals/Goal One.md", "goal", "Goal One", true},
		{"23 Topics/Ends with md.md.md", "topic", "Ends with md.md", true},
		{"23 Topics/", "", "", false},
		{"25 Tasks/Task.md", "", "", false},
	}
	for _, tc := range cases {
		kind, id, ok := sweepgateSubjectKindAndName(tc.relPath)
		if kind != tc.kind || id != tc.id || ok != tc.ok {
			t.Errorf("sweepgateSubjectKindAndName(%q) = (%q, %q, %t), want (%q, %q, %t)",
				tc.relPath, kind, id, ok, tc.kind, tc.id, tc.ok)
		}
	}
}

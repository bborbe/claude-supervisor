// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import "testing"

// TestVaultNameOf covers the activation gate's one input: a daemon configured
// with `-vault <path>` alone carries no Name, and reading only the name made
// servedVaultNames empty, so the close-on-terminal resolver silently stayed off.
func TestVaultNameOf(t *testing.T) {
	cases := []struct {
		name     string
		daemonNm string
		path     string
		want     string
	}{
		{"name wins over path", "private-personal", "/x/other-vault", "private-personal"},
		{"path derives the name", "", "/Users/b/Documents/Obsidian/private-personal", "private-personal"},
		{"trailing slash still derives", "", "/Users/b/Documents/Obsidian/seibert-personal/", "seibert-personal"},
		{"both empty is empty", "", "", ""},
		{"whitespace is empty", "  ", "  ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := vaultNameOf(tc.daemonNm, tc.path); got != tc.want {
				t.Errorf("vaultNameOf(%q, %q) = %q, want %q", tc.daemonNm, tc.path, got, tc.want)
			}
		})
	}
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"slices"
	"testing"
)

func TestWhoNeedsMeSubcommandRegistered(t *testing.T) {
	if !slices.Contains(subcommandNames(), "who-needs-me") {
		t.Fatalf("who-needs-me is not registered; subcommands: %v", subcommandNames())
	}
}

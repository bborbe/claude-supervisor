// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"fmt"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/cabundle"
)

// `claude-wrapper ca-bundle` — the CA bundle path the Python attention-store clients pass
// to `ssl.create_default_context(cafile=…)`, the Go home of the deleted
// `scripts/store-tls.py` resolver. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("ca-bundle", runCaBundle)
}

// runCaBundle prints the resolved bundle path, or nothing when no candidate parses.
// Exit 0 in both cases: an empty answer means "keep the interpreter's default context".
func runCaBundle(_ []string) int {
	if path := cabundle.Resolve(os.Getenv); path != "" {
		fmt.Println(path)
	}
	return 0
}

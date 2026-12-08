// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command check runs one of the repository's Go lint checks by name. It is the
// standalone entry point the Makefile builds and calls; the same dispatch is
// reachable as `claude-wrapper check <name>`.
package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/check"
)

func main() {
	os.Exit(check.Run(os.Args[1:], os.Stdout, os.Stderr))
}

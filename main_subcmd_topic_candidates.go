// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/topiccandidates"
)

// `claude-wrapper topic-candidates` — select the topic pages the keep-alive leg
// must look at. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("topic-candidates", func(argv []string) int {
		return topiccandidates.Run(argv, os.Stdout, os.Stderr,
			topiccandidates.DefaultWiring(pkg.PythonBin, pkg.SupervisorScriptsDir))
	})
}

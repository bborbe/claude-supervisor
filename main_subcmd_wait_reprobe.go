// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/waitreprobe"
)

// `claude-wrapper wait-reprobe` — the round's re-probe of declared waits whose
// observable is a PR (`scripts/wait-reprobe.py`). Registered through the shared
// dispatcher in `main_subcommands.go`.

func init() {
	registerSubcommand("wait-reprobe", func(argv []string) int {
		return waitreprobe.Run(argv, os.Stdout, os.Stderr, waitreprobe.Deps{})
	})
}

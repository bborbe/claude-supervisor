// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/nextfocus"
)

// `claude-wrapper next-focus` — rank the next focus from the operator's own periodic
// plans. The port of the deleted Python ranking script; the gate reaches the four helpers it
// used to import through this verb's `--gate-*` modes.

func init() {
	registerSubcommand("next-focus", func(argv []string) int {
		return nextfocus.RankMain(argv, nextFocusRankDeps())
	})
}

func nextFocusRankDeps() nextfocus.MainDeps {
	return nextfocus.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		IsDir: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
		VaultAPI: pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
	}
}

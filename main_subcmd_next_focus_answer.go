// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/nextfocus"
)

// `claude-wrapper next-focus-answer` — consume the operator's answer to a next-focus
// proposal card.

func init() {
	registerSubcommand("next-focus-answer", func(argv []string) int {
		return nextfocus.Main(argv, nextFocusAnswerDeps())
	})
}

func nextFocusAnswerDeps() nextfocus.MainDeps {
	return nextfocus.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		IsDir: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
		FetchHistory: nextfocus.FetchHistory,
		VaultAPI:     pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
	}
}

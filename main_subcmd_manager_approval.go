// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"fmt"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/askedrows"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/managerapproval"
)

func init() {
	registerSubcommand("manager-approval", func(argv []string) int {
		dirs, err := askedrows.DefaultDirs(subcommandContext())
		if err != nil {
			fmt.Fprintf(os.Stderr, "manager-approval: %v\n", err)
			return 2
		}
		store := attentionaskpoll.ConfigFromEnv()
		return managerapproval.Run(
			subcommandContext(), argv, pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL()),
			askedrows.Answers{Dirs: dirs, Poll: store},
			managerapproval.StoreCards{Config: store},
			os.Stdin, os.Stdout, os.Stderr)
	})
}

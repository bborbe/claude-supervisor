// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerrecommend"
)

func init() {
	registerSubcommand("manager-recommend", func(argv []string) int {
		return managerrecommend.Run(
			subcommandContext(), argv, pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL()),
			os.Stdout, os.Stderr)
	})
}

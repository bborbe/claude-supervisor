// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/bborbe/claude-supervisor/pkg/attentionanswer"
)

// `claude-wrapper attention-answer <verb> …` — answer an item on the attention stack and
// name the session it routes back to. Registered through the shared dispatcher in
// `main_subcommands.go`.
//
// Every verb is ported: `next`, `answer` (mirror, message, permission and `--answer-text`),
// `attempt` and `dismiss`. The allowlist the permission branch classifies against is the same
// file `claude-wrapper permission-tier` reads.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("attention-answer", func(argv []string) int {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		cfg := attentionanswer.NewConfig()
		cfg.Allowlist = loadPermissionTierAllowlist()
		return attentionanswer.Run(ctx, cfg, argv, os.Stdout, os.Stderr)
	})
}

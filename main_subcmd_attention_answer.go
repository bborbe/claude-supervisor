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
// Slice (a) carries `next` and `dismiss`. `answer` and `attempt` stay on
// `scripts/attention-answer.py` until their own slices land, so a caller that names this
// binary for those two verbs gets the usage line rather than a half-implemented port.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("attention-answer", func(argv []string) int {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		return attentionanswer.Run(ctx, attentionanswer.NewConfig(), argv, os.Stdout, os.Stderr)
	})
}

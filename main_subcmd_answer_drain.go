// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/answerdrain"
)

// init registers the `claude-wrapper answer-drain` subcommand — the
// `SessionStart` hook that drains the answers the attention controller still
// holds for this session (by session id, claim-answer then consume-answer) and
// writes them to stdout, which Claude Code adds to the session context.
// Kill switch: SUPERVISOR_ANSWER_DRAIN=off.
func init() {
	registerSubcommand("answer-drain", func(_ []string) int {
		if strings.EqualFold(strings.TrimSpace(os.Getenv("SUPERVISOR_ANSWER_DRAIN")), "off") {
			return 0
		}
		timeout := 5 * time.Second
		if value := os.Getenv("ATTENTION_STORE_TIMEOUT"); value != "" {
			if seconds, err := strconv.ParseFloat(value, 64); err == nil {
				timeout = time.Duration(seconds * float64(time.Second))
			}
		}
		drainer := answerdrain.HTTPDrainer{
			StoreURL: os.Getenv("ATTENTION_STORE_URL"),
			Timeout:  timeout,
		}
		return answerdrain.Run(context.Background(), os.Stdin, os.Stdout, drainer)
	})
}

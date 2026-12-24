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

	"github.com/bborbe/claude-supervisor/pkg/answerpointer"
)

// init registers the `claude-wrapper answer-pointer` subcommand — the `Stop`
// hook that points at the board answers still held for this session: the card
// id, a shortened single-line question and the click time, never the answer
// itself. The session reads the answer with `attention-ask poll <item id>`.
// Kill switch: SUPERVISOR_ANSWER_POINTER=off.
func init() {
	registerSubcommand("answer-pointer", func(_ []string) int {
		if strings.EqualFold(strings.TrimSpace(os.Getenv("SUPERVISOR_ANSWER_POINTER")), "off") {
			return 0
		}
		timeout := 10 * time.Second
		if value := os.Getenv("ATTENTION_STORE_TIMEOUT"); value != "" {
			if seconds, err := strconv.ParseFloat(value, 64); err == nil {
				timeout = time.Duration(seconds * float64(time.Second))
			}
		}
		pointerer := answerpointer.HTTPPointerer{
			StoreURL: os.Getenv("ATTENTION_STORE_URL"),
			Timeout:  timeout,
		}
		return answerpointer.Run(context.Background(), os.Stdin, pointerer, os.Stderr)
	})
}

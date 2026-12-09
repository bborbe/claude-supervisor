// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"strconv"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/pendingwakedrain"
)

// init registers the `claude-wrapper pending-wake-drain` subcommand — the `Stop`
// hook that delivers a wake the controller queued while the composer was busy,
// ported from `scripts/pending-wake-drain.py`. It reads the Stop payload on stdin.
func init() {
	registerSubcommand("pending-wake-drain", func(_ []string) int {
		timeout := 5 * time.Second
		if value := os.Getenv("ATTENTION_STORE_TIMEOUT"); value != "" {
			if seconds, err := strconv.ParseFloat(value, 64); err == nil {
				timeout = time.Duration(seconds * float64(time.Second))
			}
		}
		drainer := pendingwakedrain.HTTPDrainer{
			StoreURL: os.Getenv("ATTENTION_STORE_URL"),
			Timeout:  timeout,
		}
		return pendingwakedrain.Run(context.Background(), os.Stdin, drainer, os.Stderr)
	})
}

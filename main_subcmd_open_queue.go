// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/openqueue"
)

// `claude-wrapper open-queue` — gate on the flag, rank the admitted queue, and
// select the rows a fleet round may open. It is the Go home of
// `scripts/open-queue.py`.
func init() {
	registerSubcommand("open-queue", func(argv []string) int {
		return openqueue.Main(argv, openQueueDeps())
	})
}

// openQueueDeps wires the entry point to the real machine.
func openQueueDeps() openqueue.MainDeps {
	return openqueue.MainDeps{
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Context: context.Background(),
		Inputs: openqueue.Inputs{
			Approved:     openQueueApproved,
			Capacity:     openQueueCapacity,
			Stopped:      openQueueStopped,
			DeclaredWait: openQueueDeclaredWait,
		},
	}
}

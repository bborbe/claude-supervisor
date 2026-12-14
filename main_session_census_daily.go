// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"io"
	"os"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/sessioncensus"
)

// maybeRunSessionCensusDailyOnce renders and writes one entry and exits when
// the one-shot flag is set. It runs before the supervisor is built, so it
// never binds the listener and can be invoked beside the live daemon.
func maybeRunSessionCensusDailyOnce(
	ctx context.Context, flags sessionCensusDailyFlags,
) {
	if !*flags.once {
		return
	}
	os.Exit(runSessionCensusDailyOnce(
		ctx, newSessionCensusDailyTick(flags, libtime.NewCurrentDateTime()), os.Stdout,
	))
}

// runSessionCensusDailyOnce is the testable half: it prints the verdict and
// returns the process exit code. A skip is exit 0 — a hand run on a date that
// already carries an entry is not a failure.
func runSessionCensusDailyOnce(
	ctx context.Context, tick *sessioncensus.DailyTick, out io.Writer,
) int {
	verdict, err := tick.Once(ctx)
	if err != nil {
		fmt.Fprintf(out, "session-census-daily: FAIL %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "session-census-daily: %s\n", verdict)
	return 0
}

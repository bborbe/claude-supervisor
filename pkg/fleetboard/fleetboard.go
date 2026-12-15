// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetboard renders the fleet status board.
//
// It is the Go home of `scripts/fleet-board.py`. The Python file classifies every
// live session into one of four buckets, groups the rows under their managers, and
// emits a box-rendered table plus a JSON document. This package carries the same
// contract, ported section by section.
package fleetboard

import (
	"context"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/errors"
)

// Mode is the output the command produces. It mirrors the Python flags: `--json`,
// `--mismatches` and `--manager-count`, with the plain board as the default.
type Mode int

const (
	// ModeBoard renders the box table. It is the default.
	ModeBoard Mode = iota
	// ModeJSON emits the full document instead of the three drawn keys.
	ModeJSON
	// ModeMismatches reports sessions whose registry name no longer names the
	// task their id resolves to.
	ModeMismatches
	// ModeManagerCount prints only the live manager count, fleet manager excluded.
	ModeManagerCount
)

// Options are the command's inputs.
type Options struct {
	// Mode selects the output.
	Mode Mode
	// StuckMin is the threshold, in minutes, past which a running session counts
	// as stuck. The Python default is 20.
	StuckMin int
}

// clock is the package's clock seam: the injected getter, never a direct time.Now()
// (go-time/no-time-now-direct).
var clock = func() time.Time { return libtime.NewCurrentDateTime().Now().Time() }

// ErrNotPorted marks a mode whose behaviour has not been ported yet. It is an
// explicit refusal, never a silent empty answer.
var ErrNotPorted = errors.New(context.Background(), "fleet-board: mode not yet ported")

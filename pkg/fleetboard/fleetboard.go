// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetboard renders the fleet status board.
//
// It is the Go home of `scripts/fleet-board.py`. The Python file classifies every
// live session into one of four buckets, groups the rows under their managers, and
// emits a box-rendered table plus a JSON document. This package carries the same
// contract, ported section by section.
//
// Every mode that is not yet ported returns ErrNotPorted rather than a plausible
// empty answer: a board that renders nothing is indistinguishable from a quiet
// fleet, which is the exact failure this board exists to prevent.
package fleetboard

import (
	"context"
	"io"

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

// Doc is the JSON document the board emits. Only the three keys the default
// (non-JSON) path prints are modelled here; the full document gains its remaining
// fields as the sections are ported.
type Doc struct {
	Header []string   `json:"header"`
	Rows   [][]string `json:"rows"`
	Widths []int      `json:"widths"`
}

// ErrNotPorted marks a mode whose behaviour has not been ported yet. It is an
// explicit refusal, never a silent empty answer.
var ErrNotPorted = errors.New(context.Background(), "fleet-board: mode not yet ported")

// Run dispatches to the requested mode and writes its output to stdout.
//
// A non-nil error is a refusal: the caller must exit non-zero, because a board
// that failed to render is not evidence that the fleet is quiet.
func Run(ctx context.Context, opts Options, stdout, stderr io.Writer) error {
	switch opts.Mode {
	case ModeManagerCount:
		return errors.Wrapf(ctx, ErrNotPorted, "manager-count")
	case ModeMismatches:
		return errors.Wrapf(ctx, ErrNotPorted, "mismatches")
	case ModeJSON:
		return errors.Wrapf(ctx, ErrNotPorted, "json")
	case ModeBoard:
		return errors.Wrapf(ctx, ErrNotPorted, "board")
	default:
		return errors.Errorf(ctx, "fleet-board: unknown mode %d", int(opts.Mode))
	}
}

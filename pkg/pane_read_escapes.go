// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strconv"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// ReadPaneWithEscapes reads a pane's visible screen **with** its SGR escapes, or nil
// when the read could not run.
//
// ⚠️ `escapes` is the whole reason this exists beside `NewPaneTextReader`, which reads
// without it. `VisibleIsDim` parses SGR positionally, so an escape-free read cannot tell
// a dim suggestion from a human's typed text — and the guard this feeds exists to refuse
// typing into a composer that holds a human's words. Measured 2026-11-08: 27 of 39 live
// panes read as a non-empty composer, and every sampled one was a dim suggestion.
//
// Nil, never an empty string: an empty pane and an unreadable one are different verdicts,
// and only the second is `error:unreadable`.
//
// The read goes through the claude-wrapper pane text route. Ported from
// `pane-wake-guard.py`'s `read_pane()`.
func ReadPaneWithEscapes(ctx context.Context, _ string, paneID string) *string {
	id, err := strconv.Atoi(paneID)
	if err != nil {
		return nil
	}
	out, err := paneclient.FromEnv().ReadText(ctx, id, true)
	if err != nil {
		return nil
	}
	return &out
}

// NewPaneEscapesReader is `ReadPaneWithEscapes` as an injectable function, the same shape
// `NewPaneTextReader` returns. The guard's pane read is a dependency of the wake decision,
// so a test replaces it rather than spawning WezTerm.
func NewPaneEscapesReader(_ string) func(context.Context, string) *string {
	return func(ctx context.Context, paneID string) *string {
		return ReadPaneWithEscapes(ctx, "", paneID)
	}
}

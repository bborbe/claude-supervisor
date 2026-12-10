// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
)

// SessionHoldsProcedure is the tick's own reading of the hold store.
//
// ⚠️ **It acts on nothing, and that is the point.** A hold gates the other
// procedures rather than being an act of its own, so before this procedure the
// store was only ever read inside a candidate's decision — and on a quiet tick
// that never happened, which left the port with no log line that could prove it
// was wired. This procedure reads the store once per tick and reports:
//
//   - `result=none` — the store was read and parsed;
//   - `result=error` — it could not be, which the job logs as `result=error`
//     with the reason. A store that silently dropped every hold is exactly the
//     state a quiet `none` would hide, so the probe is STRICTER than the reader:
//     a corrupt file is an error here and an empty store is not.
//
// The same probe is the `session-holds probe` producer, so the line is observable
// from outside the daemon rather than only through a tick that never logged it.
type SessionHoldsProcedure struct {
	// Probe reports whether the hold store is readable and parseable.
	Probe func(ctx context.Context) error
}

// Name is the `action=` value this procedure writes.
func (p *SessionHoldsProcedure) Name() string { return "session-holds" }

// Run reads the store once and reports the tick's closed effect.
func (p *SessionHoldsProcedure) Run(ctx context.Context) (KeepaliveEffect, error) {
	if p.Probe == nil {
		return KeepaliveEffect{}, errors.New(ctx, "session-holds has no probe")
	}
	if err := p.Probe(ctx); err != nil {
		return KeepaliveEffect{}, errors.Wrap(ctx, err, "read session holds failed")
	}
	return KeepaliveEffect{Result: KeepaliveResultNone}, nil
}

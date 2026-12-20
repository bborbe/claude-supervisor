// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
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
	// AutoRelease runs the auto-release sweep over the hold store. nil skips the
	// sweep, leaving the probe-only behaviour intact.
	AutoRelease func(ctx context.Context) ([]sessionholds.Released, error)
	// Logf receives one line per released session. nil means log.Printf.
	Logf func(format string, args ...any)
}

// Name is the `action=` value this procedure writes.
func (p *SessionHoldsProcedure) Name() string { return "session-holds" }

// Run reads the store once, optionally auto-releases stale holds, and reports
// the tick's closed effect.
func (p *SessionHoldsProcedure) Run(ctx context.Context) (KeepaliveEffect, error) {
	if p.Probe == nil {
		return KeepaliveEffect{}, errors.New(ctx, "session-holds has no probe")
	}
	if err := p.Probe(ctx); err != nil {
		return KeepaliveEffect{}, errors.Wrap(ctx, err, "read session holds failed")
	}
	if p.AutoRelease == nil {
		return KeepaliveEffect{Result: KeepaliveResultNone}, nil
	}
	released, err := p.AutoRelease(ctx)
	if err != nil {
		return KeepaliveEffect{}, errors.Wrap(ctx, err, "auto-release session holds failed")
	}
	if len(released) == 0 {
		return KeepaliveEffect{Result: KeepaliveResultNone}, nil
	}
	for _, item := range released {
		p.logf("session-holds: auto-released id=%s reason=%s", item.SessionID, item.Reason)
	}
	return KeepaliveEffect{
		Result:    KeepaliveResultReleased,
		SessionID: released[0].SessionID,
		Reason:    released[0].Reason,
		Count:     len(released),
	}, nil
}

// logf writes one line. Nil Logf means log.Printf, like every other procedure.
func (p *SessionHoldsProcedure) logf(format string, args ...any) {
	if p.Logf != nil {
		p.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

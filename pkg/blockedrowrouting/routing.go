// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package blockedrowrouting carries the routing record for a 🔴 BLOCKED row that
// names no owner.
//
// Ported from `scripts/blocked-row-routing.py`. It composes two other Go
// packages and re-derives neither:
//
//   - `closergatelint.OwnerNamed` decides whether the closer already names an
//     owner — a card id, a manager/supervisor role, an `⏰ Ends:` observable or
//     an operator verb.
//   - `escalationmanager.Resolve` decides which manager owns the subject.
//
// ⚠️ `waiting on someone` is NOT an owner. It names a wait, not a recipient —
// the same reading the closer lint takes when it refuses a `🔴 BLOCKED` line
// over one — so this package routes it.
//
// ⚠️ A hex run in the closer reads as an owner (the lint's first `OWNER_RE` arm
// is `\b[0-9a-f]{8,32}\b`), so `waiting on commit 64b708ab`, `waiting on
// 20261112 nightly` and `waiting on abc12345` all come back NO-ROUTE. That is a
// documented false negative inherited from the lint's predicate, not fixed here:
// the predicate belongs to `closergatelint`, and a private copy is the drift
// this module forbids.
//
// ⚠️ An unresolvable manager is NOT "no routing": `Routing` returns the error
// so the CLI can print a reason and exit 2. Silence would read as "an owner was
// found", which is the failure this package exists to end.
package blockedrowrouting

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/closergatelint"
	"github.com/bborbe/claude-supervisor/pkg/escalationmanager"
)

// Record is one routing record: the manager that owns the subject and how the
// resolution answered.
type Record struct {
	// Manager is the manager session's registry name, or `fleet`.
	Manager string
	// Source is `chain` or `fleet`.
	Source string
}

// Resolver resolves which manager owns one subject. It is injected so tests
// exercise every branch without reading the fleet board.
type Resolver func(ctx context.Context, taskTitle string) (escalationmanager.Result, error)

// ownerNamed and defaultResolver are seams so an internal test can prove this
// package OBEYS the lint's predicate and the escalation-manager, instead of
// holding a private copy that happens to agree on a fixture.
var (
	ownerNamed      = closergatelint.OwnerNamed
	defaultResolver = func(ctx context.Context, taskTitle string) (escalationmanager.Result, error) {
		return escalationmanager.Resolve(ctx, escalationmanager.DefaultInputs(ctx), taskTitle)
	}
)

// Routing returns the routing record when the row must be routed, or nil when
// the closer already names an owner.
func Routing(
	ctx context.Context,
	closerBody, rowText, taskTitle string,
	resolver Resolver,
) (*Record, error) {
	if ownerNamed(closerBody, rowText) {
		return nil, nil
	}
	if resolver == nil {
		resolver = defaultResolver
	}
	result, err := resolver(ctx, taskTitle)
	if err != nil {
		return nil, err
	}
	return &Record{Manager: result.Manager, Source: string(result.Source)}, nil
}

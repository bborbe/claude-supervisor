// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg/decisionresolve"
)

// Resolver statuses — the Python's module constants, re-exported from
// decisionresolve because the attention-ask guard chain reads them off
// ResolverResult.
const (
	StatusPending      = decisionresolve.StatusPending
	StatusAccepted     = decisionresolve.StatusAccepted
	StatusNone         = decisionresolve.StatusNone
	StatusUnresolvable = decisionresolve.StatusUnresolvable
	StatusNoTask       = decisionresolve.StatusNoTask
	StatusScanFailed   = decisionresolve.StatusScanFailed
)

// ResolverResult is the Python's resolve dict: {status, task, record, reason}.
type ResolverResult struct {
	Status string
	Task   string
	Record string
	Reason string
}

// VaultAPIClient is the vault-api surface the decision resolver reads through.
//
// It is decisionresolve's seam: the attention-ask guard and the task close path
// resolve the same Python rule (`scripts/task-decision-resolver.py`), so both
// read the task rows, task bodies and decision records through vault-api rather
// than carrying a second frontmatter parser here.
type VaultAPIClient = decisionresolve.VaultAPIClient

// Resolve resolves the decision state for one task file through vault-api.
func Resolve(
	ctx context.Context,
	client VaultAPIClient,
	taskPath, root string,
) ResolverResult {
	return resultOf(decisionresolve.Resolve(ctx, client, taskPath, root))
}

// ResolveForSession resolves the decision state for the task owned by sessionID —
// the post path's entry point.
//
// ⚠️ `no-task` (the scan ran and matched nothing) and `scan-failed` (the scan could
// not run) are distinct on purpose: collapsing them either silences the gate for
// every card or refuses every card in the fleet.
func ResolveForSession(
	ctx context.Context,
	client VaultAPIClient,
	sessionID, root string,
) ResolverResult {
	return resultOf(decisionresolve.ResolveForSession(ctx, client, sessionID, root))
}

// resultOf maps decisionresolve's pointer-carrying Result onto the string-carrying
// ResolverResult the attention-ask guards read.
func resultOf(result decisionresolve.Result) ResolverResult {
	out := ResolverResult{Status: result.Status, Reason: result.Reason}
	if result.Task != nil {
		out.Task = *result.Task
	}
	if result.Record != nil {
		out.Record = *result.Record
	}
	return out
}

// itoa renders a non-negative int as decimal text — the transport's carrier
// temp-file name needs a pid suffix without importing strconv.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

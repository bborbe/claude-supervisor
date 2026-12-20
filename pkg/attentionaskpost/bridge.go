// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionrole"
	"github.com/bborbe/claude-supervisor/pkg/sessionscope"
)

// BridgeTimeout is the Python `_run_script` default `timeout=20`: a sibling that
// does not answer inside it counts as a failure (None → []).
const BridgeTimeout = 20 * time.Second

// The slice-6 sibling bridge. The Python loaded siblings dynamically (`_load`),
// located them beside itself (`_scripts_dir`) and ran them as subprocesses
// (`_run_script`). Go compiles every sibling port in (`pkg/sessionrole`,
// `pkg/sessionscope`, `pkg/ownership`, `pkg/permissiontier`, `pkg/delivermessage`,
// `pkg/answeredattribution`), so there is no loader, no scripts dir and no
// subprocess; `SessionRole` and `SelfGoals` keep their Python contracts on top
// of the in-process packages.

var (
	sessionRoleOnce   sync.Once
	sessionRoleReader *sessionrole.Reader
)

// SessionRole is the Python `session_role()`: the declared-role resolver loaded
// ONCE and reused, so its cache survives across posts (the Python memoizes the
// module in `_SESSION_ROLE`).
//
// ⚠️ The Python's load-failure branch (warn and leave `producer_kind` as
// declared) has no Go counterpart: the resolver is compiled in, so it is always
// present.
func SessionRole() *sessionrole.Reader {
	sessionRoleOnce.Do(func() {
		sessionRoleReader = sessionrole.NewReader(sessionrole.Options{
			Headers:   Headers(nil),
			TLSConfig: TLSConfigFor(os.Getenv("SSL_CERT_FILE"), ""),
		})
	})
	return sessionRoleReader
}

// SelfGoals is the Python's `_self_goals`: the goals a session declares,
// resolved in-process through `pkg/sessionscope` (the session-scope
// `--self <id> --json` port). A failure of any kind (unresolved scope, timeout,
// unreadable vault) returns an empty slice, never an error.
func SelfGoals(ctx context.Context, producerID string) []string {
	return SelfGoalsWith(ctx, producerID, sessionscope.Options{})
}

// SelfGoalsWith is SelfGoals with injectable session-scope options (the parity
// fixture's ownership override and vault-api seam).
func SelfGoalsWith(ctx context.Context, producerID string, opts sessionscope.Options) []string {
	timeoutCtx, cancel := context.WithTimeout(ctx, BridgeTimeout)
	defer cancel()
	scope := sessionscope.Load(timeoutCtx, producerID, nil, sessionscope.LoadOptions{
		Probes: opts.Probes, Ownership: opts.Ownership, VaultsRoot: opts.VaultsRoot,
		VaultAPI: opts.VaultAPI, Vaults: opts.VaultLister,
	})
	return filterSelfGoals(scope.SelfGoals)
}

// ParseSelfGoals mirrors the parsing half of Python's `_self_goals`: the JSON
// the session-scope `--self <id> --json` command printed, filtered to the
// non-empty strings in its `self_goals` list. Empty, non-JSON, non-object or
// non-list output yields an empty slice — never nil, like the Python's `[]`.
func ParseSelfGoals(out string) []string {
	if out == "" {
		return []string{}
	}
	var data any
	if err := json.Unmarshal([]byte(out), &data); err != nil {
		return []string{}
	}
	obj, ok := data.(map[string]any)
	if !ok {
		return []string{}
	}
	raw, ok := obj["self_goals"].([]any)
	if !ok {
		return []string{}
	}
	goals := make([]string, 0, len(raw))
	for _, item := range raw {
		if value, ok := item.(string); ok {
			goals = append(goals, value)
		}
	}
	return filterSelfGoals(goals)
}

// filterSelfGoals keeps the non-empty strings, in order — the Python's
// `[g for g in goals if isinstance(g, str) and g]` after the type check.
func filterSelfGoals(goals []string) []string {
	out := make([]string, 0, len(goals))
	for _, goal := range goals {
		if goal != "" {
			out = append(out, goal)
		}
	}
	return out
}

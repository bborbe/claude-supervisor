// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package escalationmanager resolves which manager owns a task, for a blocked
// ESCALATION row.
//
// Ported from `scripts/escalation-manager.py`. The rule it answers is
// `docs/fleet-surface.md` § *Which manager owns a subject*: a worker is parented to
// a manager whose subject is one of its declared subjects (`managed_by`, then each
// goal), then to the goal's declaring topic manager, then to the task's own topic.
//
// ⚠️ **It reuses fleetboard's grouping; it does not re-derive the tiers.** Tier 3 —
// "the goal itself before the topic whose `## Goals` lists it" — is
// `fleetboard.ManagerOnChain`'s job, and a second implementation here is the drift
// `agents/fleet-drive.md` forbids elsewhere.
//
// ⚠️ **A failed read exits non-zero. It never renders `fleet`.** That fallback is
// tier 4's answer for a subject with no live ancestor, and it is the WRONG answer
// for a board that could not be read: `fleet` on an unreadable board silently
// claims the Fleet Manager owns a row it may not own. `cannot-tell` and `nobody`
// must never render the same.
package escalationmanager

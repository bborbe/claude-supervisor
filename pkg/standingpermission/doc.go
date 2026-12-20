// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package standingpermission is the Go home of `scripts/standing-permission.py`: the
// asking half of the standing-grant pair.
//
// A session that hits the same gate repeatedly costs one operator answer per hit.
// `request` posts ONE attention card for a permission key and, after
// `ANSWERED: yes, standing`, writes the grant to
// `$XDG_STATE_HOME/claude-supervisor/standing-permissions/<key>.json`. `check` is the
// consuming half — the rule that would refuse, or the caller that would park, reads it
// and proceeds without a second card.
//
//	request --key <key> --tool <tool> --input <value> [--action <label>] [--wait N]
//	check   --key <key> --tool <tool> --input <value>
//	revoke  --key <key>
//	show    [--key <key>]
//
// **The guard is the existing classifier, never a second one.** The target action is
// classified through `pkg/permissiontier`, the same verdict `claude-wrapper
// permission-tier` prints. A request whose action classifies `operator` is REFUSED and
// nothing is written; `check` re-runs the classifier on the LIVE call, so a
// hand-written store file cannot release one either. Anything the classifier cannot
// take apart is `operator` too, and is refused the same way.
//
// **The store is outside the vault, deliberately.** A grant under the service state
// root is a session-surviving local fact and carries no redaction risk.
//
// **A `no`, an unanswered card, a decline, a hidden card or an unattributable answer
// all leave today's gate exactly as it was** — nothing is written. Only `ANSWERED:`
// with the standing option releases anything.
//
// Exit codes: 0 granted, 1 not granted, 2 refused (bad argument or an operator-only
// request), 3 pending (the card is still unanswered — never a release).
package standingpermission

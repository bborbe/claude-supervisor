// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership

import (
	"os"
	"strings"
)

// The three verdicts. Only OWNER licenses acting on a subject; CANNOT_TELL withholds.
const (
	VerdictOwner      = "owner"
	VerdictNotOwner   = "not-owner"
	VerdictCannotTell = "cannot-tell"
	// None is the "no subject / no branch" sentinel the Python uses.
	None = "NONE"
)

// Ownership is one ownership answer.
type Ownership struct {
	Verdict string
	Reason  string
	Subject string
	Branch  string
	Session string
	Page    string
}

// OfCaller reports whether THIS session owns THIS subject — the caller-anchored answer.
//
// The page's claude_session_id is the anchor: a session owns a subject iff the page records that
// session. This is deliberately the only identity comparison in the package. The session-anchored
// answer asks "is the caller live and is the subject's loop armed", which a live foreign worker
// passes — so it cannot gate a stand-down.
//
// Three outcomes, and the middle one is load-bearing: an unreadable page or a page recording no
// session is cannot-tell, never not-owner, because not-owner licenses a second writer. A caller
// gating a stand-down refuses on both.
func OfCaller(sid string, vault string, subject string, branch string, directory string) Ownership {
	page, reason := Locate(vault, subject, branch, directory)
	if reason != "" {
		return Ownership{Verdict: VerdictCannotTell, Reason: reason, Subject: None, Branch: None, Session: sid, Page: reason}
	}
	if page == "" {
		return Ownership{Verdict: VerdictNotOwner, Reason: "no page", Subject: None, Branch: None, Session: sid}
	}
	raw, err := os.ReadFile(page)
	if err != nil {
		return Ownership{
			Verdict: VerdictCannotTell,
			Reason:  page + " is unreadable (" + err.Error() + ")",
			Subject: None, Branch: None, Session: sid, Page: page,
		}
	}
	anchor := PageSessionID(Frontmatter(string(raw)))
	if anchor == "" {
		return Ownership{Verdict: VerdictCannotTell, Reason: "page records no session", Subject: None, Branch: None, Session: sid, Page: page}
	}
	// A caller may pass a prefix (sid8, a roster [ref]), exactly as the liveness probe accepts
	// one. A unique 6+ char prefix resolves; anything shorter is not an identity claim.
	if anchor == sid || (len(sid) >= 6 && strings.HasPrefix(anchor, sid)) {
		return Ownership{Verdict: VerdictOwner, Reason: "caller-anchored", Subject: None, Branch: None, Session: anchor, Page: page}
	}
	return Ownership{Verdict: VerdictNotOwner, Reason: "page records another session", Subject: None, Branch: None, Session: anchor, Page: page}
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closergatelint

import "regexp"

// pySpace is Python's `\s` — Unicode whitespace, including the line/paragraph
// separators (`\p{Z}`) and the control whitespace that Go's ASCII-only `\s`
// misses.
const pySpace = `\t\n\v\f\r \p{Z}\x1c-\x1f\x85`

// pyWord is Python's Unicode-aware `\w`, approximated as a Unicode letter,
// number or underscore — the same spelling `sessionbound.go` uses. Go's `\b`
// is ASCII-only, so a Python `\b` is spelled as an explicit non-word class on
// each side; consuming the boundary character is safe because `OwnerNamed`
// only asks whether a match exists anywhere.
const pyNonWord = `[^\p{L}\p{N}_]`

// ownerRe is `OWNER_RE` from `scripts/closer-gate-lint.py` (IGNORECASE |
// MULTILINE): a card id / session-id prefix, a manager or supervisor role, an
// inline `⏰ Ends:` marker, an operator verb at line start, or a
// `later (on …)` trigger at line start.
var ownerRe = regexp.MustCompile(`(?im)` +
	`(?:^|` + pyNonWord + `)[0-9a-f]{8,32}(?:$|` + pyNonWord + `)` +
	`|(?:^|` + pyNonWord + `)(?:manager|supervisor)(?:$|` + pyNonWord + `)` +
	`|⏰[` + pySpace + `]*Ends:` +
	`|^[` + pySpace + `]*(?:approve|review|you run|pick)(?:$|` + pyNonWord + `)` +
	`|^[` + pySpace + `]*later[` + pySpace + `]*\(on(?:$|` + pyNonWord + `)`)

// endsOwnerRe is `ENDS_OWNER_RE` from `scripts/closer-gate-lint.py` (MULTILINE,
// case-sensitive): a `⏰ Ends:` line carrying an observable.
var endsOwnerRe = regexp.MustCompile(
	`(?m)^[` + pySpace + `>*#-]*⏰[` + pySpace + `]*Ends:[` + pySpace + `]*[^` + pySpace + `]`)

// OwnerNamed reports whether a BLOCKED closer names an owner the fleet can
// route to — a port of `owner_named(body, text="")` in
// `scripts/closer-gate-lint.py`.
//
// Two haystacks on purpose: the `👤 You:` body carries the card id / role /
// operator verb, while a `⏰ Ends:` observable is conventionally its own line
// below it, carried in `text`.
//
// Pinned to the Python's own answer over
// `scripts/tests/testdata/closer-gate-lint-owner-named/golden.jsonl`.
func OwnerNamed(body string, text string) bool {
	if ownerRe.MatchString(body) {
		return true
	}
	return text != "" && endsOwnerRe.MatchString(text)
}

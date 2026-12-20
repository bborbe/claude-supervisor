// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package operatorwords is the ONE operator-word table, shared by every
// instrument that decides a card asks for something only the operator may
// decide.
//
// A card whose payload or option labels carry one of these words asks for a
// decision the standing rules reserve to the operator: a merge, a deploy /
// apply, a release, a secret or credential, prod, a live trade, a TDR ack, or an
// `approve:` verb. Two instruments read the same set:
//
//   - the attention census — keeps such a card out of `manager-answerable`,
//     because a card asking to merge or deploy is not a manager's routine call;
//   - the Personal vault's placement probe — places a worker `pick` carrying one
//     of these words at the operator instead of the manager.
//
// One table, many readers. Neither instrument may re-type this list: a second
// copy drifts silently and the two then disagree about the same card.
//
// Ported from the former Python operator-word helper; this package is now the
// only copy. The out-of-repo Personal-vault consumer
// (`.claude/scripts/attention-placement.py`) already inlines its own copy of the
// pattern and no longer loads the Python module.
package operatorwords

import "regexp"

// Pattern is the operator-word alternation. It is exported so an instrument can
// embed it rather than retyping it.
//
// ⚠️ `\b` word bounds and a case-insensitive match, exactly as the Python
// compiled it. `make apply` and `make buca` are multi-word alternatives, so a
// card carrying "make apply" matches even though neither word alone is in the
// set.
const Pattern = `\b(prod|production|deploy|make apply|make buca|merge|release|delete|force|secret|credential|token|live trade|TDR|approve:)\b`

// Words is Pattern compiled case-insensitively.
var Words = regexp.MustCompile(`(?i)` + Pattern)

// Matches reports whether text carries one of the operator words.
func Matches(text string) bool {
	return Words.MatchString(text)
}

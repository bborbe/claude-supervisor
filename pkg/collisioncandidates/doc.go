// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package collisioncandidates enumerates collision candidates: session pairs
// whose resolved task bodies name the same concrete artifact.
//
// A collision candidate is a pair of sessions whose task files name the SAME
// concrete artifact:
//
//   - the same `repo:` / `owner/repo` AND the same PR number on that repo, or
//   - the same Deployment / StatefulSet / topic / queue being mutated.
//
// A shared subject that is NOT the same artifact is not a collision candidate:
// the same repo with different PRs, overlapping distinctive name tokens in the
// task titles, or the same parent goal in `goals:`. Candidates only — the
// caller confirms the pair is the same artifact. The comparison is deliberately
// narrow: a false collision costs the manager a turn and interrupts a peer's
// live work, so a shared subject alone is excluded.
package collisioncandidates

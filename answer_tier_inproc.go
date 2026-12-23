// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"fmt"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/answertier"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

// answerTierResolver adapts the in-process answertier port to pkg.AnswerTierResolver,
// replacing the answer-tier.py exec the port deletes. It lives in package main
// because pkg/answertier imports pkg and so pkg cannot import it.
type answerTierResolver struct {
	// cache memoises the task index while the vault pages are unchanged; nil
	// builds the index on every call.
	cache *fleetsessions.TaskIndexCache
	// vaultIndexes memoises each vault's board index for the answer-tier lookup
	// for a short TTL; nil builds it on every call.
	vaultIndexes *fleetboard.VaultIndexCache
	// deps overrides answerTierDeps in tests; nil uses the live wiring.
	deps func() answertier.MainDeps
}

// Resolve implements pkg.AnswerTierResolver.
func (r answerTierResolver) Resolve(
	ctx context.Context,
	worker string,
	answerer string,
) (pkg.AnswerTier, string) {
	var deps answertier.MainDeps
	if r.deps != nil {
		deps = r.deps()
	} else {
		deps = answerTierDeps(r.cache, r.vaultIndexes)
	}
	registry, ok := deps.Registry()
	if !ok {
		return pkg.AnswerTier{}, "the session registry could not be read"
	}
	v, _ := answertier.VerdictOf(ctx, worker, answerer, registry, deps.Inputs)
	// A probe cut short by its deadline is a READ FAILURE, never a verdict: a
	// resolver interrupted mid-read can still resolve a tier from the partial
	// state, and a Mismatch() on that tier would refuse the legitimate answerer.
	// The exec path returned the same failure when RunScript killed the script.
	if ctx.Err() != nil {
		return pkg.AnswerTier{}, fmt.Sprintf("the answer-tier probe could not run: %v", ctx.Err())
	}
	return pkg.AnswerTier{
		Allowed:  v.Allowed,
		Expected: v.Expected,
		Tier:     v.Tier,
		Answerer: v.Answerer,
		Reason:   v.Reason,
	}, ""
}

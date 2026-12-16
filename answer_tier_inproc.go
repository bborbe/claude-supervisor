// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/answertier"
)

// answerTierResolver adapts the in-process answertier port to pkg.AnswerTierResolver,
// replacing the answer-tier.py exec the port deletes. It lives in package main
// because pkg/answertier imports pkg and so pkg cannot import it.
type answerTierResolver struct {
	// deps overrides answerTierDeps in tests; nil uses the live wiring.
	deps func() answertier.MainDeps
}

// Resolve implements pkg.AnswerTierResolver.
func (r answerTierResolver) Resolve(
	ctx context.Context,
	worker string,
	answerer string,
) (pkg.AnswerTier, string) {
	depsFn := answerTierDeps
	if r.deps != nil {
		depsFn = r.deps
	}
	deps := depsFn()
	registry, ok := deps.Registry()
	if !ok {
		return pkg.AnswerTier{}, "the session registry could not be read"
	}
	v, _ := answertier.VerdictOf(ctx, worker, answerer, registry, deps.Inputs)
	return pkg.AnswerTier{
		Allowed:  v.Allowed,
		Expected: v.Expected,
		Tier:     v.Tier,
		Answerer: v.Answerer,
		Reason:   v.Reason,
	}, ""
}

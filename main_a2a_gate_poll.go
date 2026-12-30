// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"log"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/a2a"
)

// startA2AGatePoll answers parked A2A worker permission gates until ctx is
// cancelled.
//
// It lives here rather than inline in startFleetFaces so that function stays
// inside its funlen budget and main.go inside its file-length limit. The guard
// is permissionTierGuard() — the ONE construction of the probe — so this arm
// shares the answer-safety classification rather than re-deriving it.
func startA2AGatePoll(ctx context.Context, manager *a2a.Manager, attentionURL string) {
	var store pkg.GateCardStore
	if attentionURL != "" {
		store = pkg.NewGateCardStore(attentionURL, nil)
	}
	poll := pkg.NewGateAnswerPoll(manager, permissionTierGuard(), store)
	if err := poll.Run(ctx); err != nil && ctx.Err() == nil {
		log.Printf("A2A gate poll stopped: %v", err)
	}
}

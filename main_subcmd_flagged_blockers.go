// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/flaggedblockers"
	"github.com/bborbe/claude-supervisor/pkg/managerfor"
)

// `claude-wrapper flagged-blockers` — the fleet round's blocker card.

func init() {
	registerSubcommand("flagged-blockers", func(argv []string) int {
		return flaggedblockers.Main(argv, flaggedBlockersDeps())
	})
}

// flaggedBlockersDeps wires the real manager-for resolver into the seam.
func flaggedBlockersDeps() flaggedblockers.MainDeps {
	deps := flaggedblockers.DefaultMainDeps()
	deps.ManagerFor = flaggedBlockersManagerFor
	return deps
}

// flaggedBlockersManagerFor resolves the live manager in process, bounded by 30s.
func flaggedBlockersManagerFor(goal, vault string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	deps := managerfor.DefaultDeps()
	deps.Stdout = &stdout
	deps.Stderr = &stderr
	deps.Context = ctx
	code := managerfor.Main([]string{"--goal", goal, "--vault", vault, "--json"}, deps)
	if ctx.Err() == context.DeadlineExceeded {
		return "", errors.Errorf(ctx, "manager-for did not answer in 30s for %q", goal)
	}
	if code != 0 {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = strings.TrimSpace(stdout.String())
		}
		return "", errors.Errorf(ctx, "manager-for exited %d for %q: %s", code, goal, message)
	}
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		return "", errors.Errorf(ctx, "manager-for printed unparseable JSON: %v", err)
	}
	manager := ""
	if value, ok := payload["manager"].(string); ok {
		manager = value
	}
	return manager, nil
}

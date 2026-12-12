// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command close-worker is the Go close path — `close-worker.py`'s replacement.
//
// Same argv, same first-stdout-line refusal token, same exit codes: 0 closed,
// 1 refused, 2 usage. The guards and the close both live in pkg/managerfleet, so
// this binary and the daemon's in-process closer run one implementation.
package main

import (
	"context"
	"os"
	"strings"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/closeworker"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

func main() {
	// The same deps the daemon's park and stop build: registry, hold store,
	// vault anchor, live-worker join, and the pane surface used to deliver a tab
	// close. VAULT_API_URL overrides the local index's root.
	vaultAPIURL := strings.TrimSpace(os.Getenv("VAULT_API_URL"))
	if vaultAPIURL == "" {
		vaultAPIURL = pkg.DefaultVaultAPIURL
	}
	deps := managerfleet.NewEnvCloseDeps(
		vaultAPIURL,
		pkg.NewWeztermPaneJoiner(""),
		pkg.NewTabClient(""),
		libtime.NewCurrentDateTime(),
	)
	os.Exit(closeworker.Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, deps))
}

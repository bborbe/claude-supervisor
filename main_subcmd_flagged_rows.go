// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper flagged-rows` — the eligible flagged rows as one JSON object, so the
// callers that ran `scripts/flagged-rows.py --json --vault <v>` reach the Go
// `VaultAPIFlaggedRowsSource` instead. Each row carries `owner_kind`, `owner_name` and
// `owner_live` — the facts the open command reads for the `held-owner-live` hold.
func init() {
	registerSubcommand("flagged-rows", func(argv []string) int {
		return runFlaggedRows(argv, os.Stdout, os.Stderr)
	})
}

// flaggedRowsNoChildren is the empty child table a one-shot CLI reads: the supervisor's
// in-memory children belong to the daemon process, so the CLI's liveness index comes from
// the session registry and the heartbeat store.
type flaggedRowsNoChildren struct{}

// List answers no children.
func (flaggedRowsNoChildren) List(context.Context) ([]pkg.Session, error) {
	return nil, nil
}

// flaggedRowsPayload is the JSON shape a caller parses.
type flaggedRowsPayload struct {
	Rows []pkg.FlaggedRow `json:"rows"`
}

// runFlaggedRows is `flagged-rows [--json] [--vault <name>] [--no-pane]`.
func runFlaggedRows(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("flagged-rows", flag.ContinueOnError)
	fs.SetOutput(errOut)
	vaultFilter := fs.String("vault", "", "restrict rows to this vault")
	_ = fs.Bool("json", false, "emit JSON (the only output mode; accepted for parity)")
	_ = fs.Bool("no-pane", false, "accepted and ignored: the Go read never resolves panes")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	attentionURL := os.Getenv("ATTENTION_STORE_URL")
	if attentionURL == "" {
		attentionURL = "http://localhost:18080"
	}
	source := pkg.VaultAPIFlaggedRowsSource{
		Client:     pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		Supervisor: flaggedRowsNoChildren{},
		Heartbeats: pkg.NewHeartbeatClient(attentionURL, nil),
		Registry:   pkg.NewSessionRegistry(""),
		Now:        libtime.NewCurrentDateTime(),
	}
	rows, err := source.Rows(context.Background())
	if err != nil {
		fmt.Fprintf(errOut, "flagged-rows: %v\n", err)
		return 1
	}
	if *vaultFilter != "" {
		filtered := make([]pkg.FlaggedRow, 0, len(rows))
		for _, row := range rows {
			if row.Vault == *vaultFilter {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	if rows == nil {
		rows = []pkg.FlaggedRow{}
	}
	if err := json.NewEncoder(out).Encode(flaggedRowsPayload{Rows: rows}); err != nil {
		fmt.Fprintf(errOut, "flagged-rows: %v\n", err)
		return 1
	}
	return 0
}

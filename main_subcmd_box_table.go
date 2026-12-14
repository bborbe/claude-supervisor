// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/boxtable"
)

// `claude-wrapper box-table` — renders a box table from JSON on stdin, ported from
// `scripts/box-table.py`.
//
// ⚠️ The `.py` stays until the SC2/SC3 evidence is quoted.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("box-table", func(argv []string) int {
		return boxtable.Main(os.Stdin, os.Stdout, os.Getenv, boxTableDeps())
	})
}

// boxTableDeps wires the two link hops to the live system.
func boxTableDeps() boxtable.JumpDeps {
	return boxtable.JumpDeps{
		PaneFor: boxTablePaneFor,
		Run: func(paneID string) (string, int, error) {
			script := pluginScriptsDir() + "/jump-link.py"
			cmd := exec.Command("python3", script, paneID)
			var stdout strings.Builder
			cmd.Stdout = &stdout
			err := cmd.Run()
			code := 0
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
				err = nil
			}
			return stdout.String(), code, err
		},
		Cache: map[string]string{},
	}
}

// boxTablePaneFor reads the service's own session→pane answer.
func boxTablePaneFor(sid8 string) string {
	base := strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL"))
	if base == "" {
		base = "http://localhost:18080"
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(strings.TrimRight(base, "/") + "/api/1.0/who-needs-me")
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return ""
	}
	var payload struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Pane      any    `json:"pane"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	rows := make([]boxtable.SessionPane, 0, len(payload.Sessions))
	for _, row := range payload.Sessions {
		pane := ""
		switch v := row.Pane.(type) {
		case string:
			pane = v
		case float64:
			pane = strconv.Itoa(int(v))
		}
		rows = append(rows, boxtable.SessionPane{SessionID: row.SessionID, Pane: pane})
	}
	return boxtable.PaneFor(rows, sid8)
}

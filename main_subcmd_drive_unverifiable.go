// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/driveunverifiable"
	"github.com/bborbe/claude-supervisor/pkg/jumplink"
)

// `claude-wrapper drive-unverifiable handle --entries <payload>` — advances every session's
// consecutive-unverifiable streak and acts at the threshold, ported from
// The Python member it replaced has been ported; see the .py's deletion gate.
//
// ⚠️ The `.py` stays until the SC2/SC3 evidence is quoted.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("drive-unverifiable", func(argv []string) int {
		return driveUnverifiableMain(argv)
	})
}

// driveUnverifiableMain runs the `handle` subcommand, the only one the Python exposes.
func driveUnverifiableMain(argv []string) int {
	if len(argv) > 0 && argv[0] == "handle" {
		argv = argv[1:]
	}
	return driveunverifiable.Main(argv, driveUnverifiableDeps())
}

// driveUnverifiableDeps wires the round to the live system.
func driveUnverifiableDeps() driveunverifiable.Deps {
	return driveunverifiable.Deps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Runner: execRunner,
		ResolvePane: func(sid string) string {
			return driveUnverifiableResolvePane(sid)
		},
		PaneText: func(pane string) *string {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return driveunverifiable.PaneText(ctx, pane)
		},
		RenderLink: func(pane string) string {
			return jumplink.Render(jumplink.DefaultDeps(), pane, false)
		},
		ReadFile:  driveunverifiable.ReadFileDefault,
		WriteFile: driveunverifiable.WriteFileDefault,
	}
}

// execRunner runs one command and returns its streams and exit code.
func execRunner(name string, args []string) (string, string, int, error) {
	var stdout, stderr strings.Builder
	cmd := exec.Command(name, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if exitErr, ok := err.(*exec.ExitError); ok {
		code = exitErr.ExitCode()
		err = nil
	}
	return stdout.String(), stderr.String(), code, err
}

// driveUnverifiableStoreURL is the attention store the session→pane answer comes from.
func driveUnverifiableStoreURL() string {
	if url := strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL")); url != "" {
		return strings.TrimRight(url, "/")
	}
	return "http://localhost:18080"
}

// driveUnverifiableResolvePane reads the service's own session→pane answer.
func driveUnverifiableResolvePane(sid string) string {
	return driveunverifiable.ResolvePane(func() ([]driveunverifiable.SessionPane, error) {
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Get(driveUnverifiableStoreURL() + "/api/1.0/who-needs-me")
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, err
		}
		var payload struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
				Pane      string `json:"pane"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, err
		}
		rows := make([]driveunverifiable.SessionPane, 0, len(payload.Sessions))
		for _, row := range payload.Sessions {
			rows = append(rows, driveunverifiable.SessionPane{
				SessionID: row.SessionID, Pane: row.Pane,
			})
		}
		return rows, nil
	}, sid)
}

// pluginScriptsDir is where the sibling scripts live.
func pluginScriptsDir() string {
	if root := strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT")); root != "" {
		return filepath.Join(root, "scripts")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "scripts"
	}
	return filepath.Join(home, ".claude", "plugins", "marketplaces", "claude-supervisor", "scripts")
}

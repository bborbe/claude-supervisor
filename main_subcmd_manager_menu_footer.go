// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/managerrule"
	"github.com/bborbe/claude-supervisor/pkg/menufooter"
	"github.com/golang/glog"
)

// `claude-wrapper manager-menu-footer` — detect a Claude Code menu footer on manager panes.

func init() {
	registerSubcommand("manager-menu-footer", func(argv []string) int {
		return menufooter.Main(argv, managerMenuFooterDeps())
	})
}

func managerMenuFooterDeps() menufooter.MainDeps {
	return menufooter.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		PaneList: func() (map[string]string, string) {
			panes, failure := fleetboard.WeztermPanes(context.Background())
			return panes, string(failure)
		},
		ReadPane: func(paneID string) ([]string, bool) {
			start := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "wezterm", "cli", "get-text", "--pane-id", paneID).Output()
			glog.V(2).Infof("exec wezterm cli get-text pane_id=%s bytes=%d elapsed_ms=%d err=%v",
				paneID, len(out), time.Since(start).Milliseconds(), err)
			if err != nil {
				return nil, false
			}
			return managerMenuFooterLines(string(out)), true
		},
		Index: func() *fleetboard.VaultIndex {
			return fleetboard.VaultIndexFromDisk(nil)
		},
		SessionsDir: managerrule.SessionsDir,
		ManagerArm:  managerrule.ManagerArm,
	}
}

func managerMenuFooterLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

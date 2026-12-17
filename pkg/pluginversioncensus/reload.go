// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pluginversioncensus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
)

const (
	reloadReadyTimeout  = 15 * time.Second
	reloadSettleTimeout = 30 * time.Second
	commandTimeout      = 20 * time.Second
)

// Lever is the `--reload` outcome: how many panes were reached and one result
// per stale session.
type Lever struct {
	Reached int
	Results []LeverResult
}

// LeverResult is one stale session's reload verdict.
type LeverResult struct {
	SessionID string
	Pane      *string
	OK        bool
	Why       string
}

// MarshalJSON keeps the Python dict shape and the stale-row result order.
func (l Lever) MarshalJSON() ([]byte, error) {
	var out strings.Builder
	out.WriteString(`{"reached":`)
	out.WriteString(strconv.Itoa(l.Reached))
	out.WriteString(`,"results":{`)
	for index, result := range l.Results {
		if index > 0 {
			out.WriteString(",")
		}
		key, err := json.Marshal(result.SessionID)
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteString(":")
		value, err := json.Marshal(struct {
			Pane *string `json:"pane"`
			OK   bool    `json:"ok"`
			Why  string  `json:"why"`
		}{Pane: result.Pane, OK: result.OK, Why: result.Why})
		if err != nil {
			return nil, err
		}
		out.Write(value)
	}
	out.WriteString("}}")
	return []byte(out.String()), nil
}

// ReloadPane types `/reload-plugins` into an idle pane and confirms the reload
// landed by the newest marker for the pid changing.
//
// Nothing is activated: `send-text --pane-id` reaches a pane in an inactive
// tab. Success is the newest marker for the pid moving — never the pre-reload
// version directory's mtime, which a reload never touches.
func ReloadPane(
	ctx context.Context,
	paneID string,
	pid *int,
	cacheDir, marketplace, plugin string,
) LeverResult {
	pane := paneID
	result := LeverResult{Pane: &pane}
	if pid == nil {
		result.Why = "no marker before the send — unverified"
		return result
	}
	before := NewestMarker(cacheDir, marketplace, plugin, *pid)
	if before == nil {
		result.Why = "no marker before the send — unverified"
		return result
	}
	if why := waitComposerReady(ctx, paneID); why != "" {
		result.Why = why
		return result
	}
	if why := sendReload(ctx, paneID); why != "" {
		result.Why = why
		return result
	}
	return waitMarkerMoved(ctx, paneID, pid, before, cacheDir, marketplace, plugin)
}

// waitComposerReady polls until the pane's composer is empty or the readiness
// deadline passes; it returns "" on ready, else the refusal reason.
func waitComposerReady(ctx context.Context, paneID string) string {
	now := libtime.NewCurrentDateTime()
	deadline := now.Now().Time().Add(reloadReadyTimeout)
	for now.Now().Time().Before(deadline) {
		stdout, stderr, code, err := runWezterm(
			ctx, "cli", "get-text", "--pane-id", paneID, "--escapes",
		)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				continue
			}
			return "get-text failed: " + err.Error()
		}
		if code != 0 {
			return fmt.Sprintf("get-text exited %d: %s", code, strings.TrimSpace(stderr))
		}
		if pkg.PaneIsReady(stdout) {
			return ""
		}
		sleepContext(ctx, time.Second)
	}
	return "composer not empty — pane not idle at a prompt"
}

// sendReload types `/reload-plugins` into the pane; it returns "" on success,
// else the refusal reason.
func sendReload(ctx context.Context, paneID string) string {
	_, stderr, code, err := runWezterm(
		ctx, "cli", "send-text", "--pane-id", paneID, "--no-paste", "/reload-plugins\r",
	)
	if err != nil {
		return "send-text failed: " + err.Error()
	}
	if code != 0 {
		return fmt.Sprintf("send-text exited %d: %s", code, strings.TrimSpace(stderr))
	}
	return ""
}

// waitMarkerMoved polls until the newest marker for the pid changes.
func waitMarkerMoved(
	ctx context.Context,
	paneID string,
	pid *int,
	before *Marker,
	cacheDir, marketplace, plugin string,
) LeverResult {
	pane := paneID
	result := LeverResult{Pane: &pane}
	now := libtime.NewCurrentDateTime()
	deadline := now.Now().Time().Add(reloadSettleTimeout)
	for now.Now().Time().Before(deadline) {
		after := NewestMarker(cacheDir, marketplace, plugin, *pid)
		if after != nil && (after.Version != before.Version || after.Mtime > before.Mtime) {
			result.OK = true
			result.Why = fmt.Sprintf("marker moved %s → %s", before.Version, after.Version)
			return result
		}
		sleepContext(ctx, time.Second)
	}
	result.Why = "marker did not move — reload unconfirmed"
	return result
}

// runWezterm runs one wezterm command with the command timeout and returns
// stdout, stderr, the exit code and any non-exit error.
func runWezterm(ctx context.Context, args ...string) (string, string, int, error) {
	commandCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	// #nosec G204 -- the binary is the fixed `wezterm` command and the argument
	// list is fixed or a numeric pane id read from the pane join.
	cmd := exec.CommandContext(commandCtx, "wezterm", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout.String(), stderr.String(), exitErr.ExitCode(), nil
		}
		return stdout.String(), stderr.String(), -1, err
	}
	return stdout.String(), stderr.String(), 0, nil
}

// sleepContext waits for the duration or until the context is done.
func sleepContext(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

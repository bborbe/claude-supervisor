// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pluginversioncensus

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/paneclient"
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

// MarshalJSON keeps the Python dict shape and the stale-row result order. A
// result with no pane omits the `pane` key, as the Python's "no resolvable
// pane" entry does.
func (l Lever) MarshalJSON() ([]byte, error) {
	var out strings.Builder
	out.WriteString(`{"reached":`)
	out.WriteString(strconv.Itoa(l.Reached))
	out.WriteString(`,"results":{`)
	for index, result := range l.Results {
		if index > 0 {
			out.WriteString(",")
		}
		key, err := marshalNoEscape(result.SessionID)
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteString(":")
		value, err := marshalNoEscape(struct {
			Pane *string `json:"pane,omitempty"`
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

// paneTextClient is the wrapper pane-route surface the reload lever uses:
// GET/POST /api/1.0/panes/{id}/text through the claude-wrapper daemon. The
// daemon owns the WezTerm CLI, so the lever never shells out to wezterm.
type paneTextClient interface {
	ReadText(ctx context.Context, paneID int, escapes bool) (string, error)
	TypeText(ctx context.Context, paneID int, text string) error
}

// ReloadPane types `/reload-plugins` into an idle pane through the wrapper
// pane routes and confirms the reload landed by the newest marker for the pid
// changing.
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
	return reloadPaneWith(
		ctx,
		paneclient.FromEnv(),
		paneID,
		pid,
		cacheDir,
		marketplace,
		plugin,
		nowTime,
	)
}

// nowTime is the clock the reload loops read; injectable so tests can drive
// the deadlines without sleeping.
func nowTime() time.Time {
	return libtime.NewCurrentDateTime().Now().Time()
}

// reloadPaneWith is ReloadPane over an injected pane client and clock.
func reloadPaneWith(
	ctx context.Context,
	client paneTextClient,
	paneID string,
	pid *int,
	cacheDir, marketplace, plugin string,
	now func() time.Time,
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
	if why := waitComposerReady(ctx, client, paneID, now); why != "" {
		result.Why = why
		return result
	}
	if why := sendReload(ctx, client, paneID); why != "" {
		result.Why = why
		return result
	}
	return waitMarkerMoved(ctx, paneID, pid, before, cacheDir, marketplace, plugin, now)
}

// waitComposerReady polls the pane text until the composer is empty or the
// readiness deadline passes; it returns "" on ready, else the refusal reason.
func waitComposerReady(
	ctx context.Context,
	client paneTextClient,
	paneID string,
	now func() time.Time,
) string {
	id, err := strconv.Atoi(paneID)
	if err != nil {
		return "get-text failed: invalid pane id " + paneID
	}
	deadline := now().Add(reloadReadyTimeout)
	for now().Before(deadline) {
		if ctx.Err() != nil {
			return "get-text failed: " + ctx.Err().Error()
		}
		requestCtx, cancel := context.WithTimeout(ctx, commandTimeout)
		text, readErr := client.ReadText(requestCtx, id, true)
		cancel()
		if readErr != nil {
			if isRetryablePaneRead(readErr, ctx) {
				if ctx.Err() != nil {
					return "get-text failed: " + ctx.Err().Error()
				}
				sleepContext(ctx, time.Second)
				continue
			}
			if strings.Contains(readErr.Error(), "parse pane text failed") {
				return "get-text returned unparseable JSON"
			}
			return "get-text failed: " + readErr.Error()
		}
		if pkg.PaneIsReady(text) {
			return ""
		}
		sleepContext(ctx, time.Second)
	}
	return "composer not empty — pane not idle at a prompt"
}

// isRetryablePaneRead reports a read the wrapper timed out or cut off at its
// subprocess deadline — a slow pane, retried inside the readiness deadline.
func isRetryablePaneRead(err error, ctx context.Context) bool {
	if errors.Is(err, paneclient.ErrPaneReadTimeout) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// sendReload types `/reload-plugins` into the pane; it returns "" on success,
// else the refusal reason.
func sendReload(ctx context.Context, client paneTextClient, paneID string) string {
	id, err := strconv.Atoi(paneID)
	if err != nil {
		return "send-text failed: invalid pane id " + paneID
	}
	requestCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	if err := client.TypeText(requestCtx, id, "/reload-plugins\r"); err != nil {
		return "send-text failed: " + err.Error()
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
	now func() time.Time,
) LeverResult {
	pane := paneID
	result := LeverResult{Pane: &pane}
	deadline := now().Add(reloadSettleTimeout)
	for now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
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

// sleepContext waits for the duration or until the context is done.
func sleepContext(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

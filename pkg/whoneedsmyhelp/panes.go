// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// PaneFailure names why a pane-list read failed; "" means it succeeded.
type PaneFailure string

const (
	paneFailTimeout    PaneFailure = "timeout"
	paneFailUnreadable PaneFailure = "unreadable"
)

// Pane is one wezterm pane record the sweep reads.
type Pane struct {
	ID    string
	Title string
}

// PaneMap is the pane map, preserving the listing order for first-match joins.
type PaneMap struct {
	order []string
	byID  map[string]Pane
}

// Get returns the pane for an id.
func (m PaneMap) Get(id string) (Pane, bool) {
	pane, ok := m.byID[id]
	return pane, ok
}

// Len returns the number of panes.
func (m PaneMap) Len() int {
	return len(m.byID)
}

// weztermPanes reads the live pane list from the claude-wrapper pane route,
// retrying a timeout once.
func weztermPanes(ctx context.Context) (PaneMap, PaneFailure) {
	client := paneclient.FromEnv()
	failure := paneFailUnreadable
	for _, budget := range []time.Duration{120 * time.Second, 30 * time.Second} {
		cctx, cancel := context.WithTimeout(ctx, budget)
		list, err := client.List(cctx)
		timedOut := stderrors.Is(cctx.Err(), context.DeadlineExceeded)
		cancel()
		if err != nil {
			if timedOut || stderrors.Is(err, paneclient.ErrPaneReadTimeout) {
				failure = paneFailTimeout
				continue
			}
			failure = paneFailUnreadable
			break
		}
		panes := PaneMap{byID: make(map[string]Pane, len(list))}
		for _, pane := range list {
			id := strconv.Itoa(pane.PaneID)
			if _, exists := panes.byID[id]; !exists {
				panes.order = append(panes.order, id)
			}
			panes.byID[id] = Pane{ID: id, Title: pane.Title}
		}
		return panes, ""
	}
	return PaneMap{}, failure
}

// parsePaneList reads pane id -> pane record, preserving listing order.
func parsePaneList(out []byte) (PaneMap, bool) {
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(out, &items); err != nil {
		return PaneMap{}, false
	}
	panes := PaneMap{byID: make(map[string]Pane, len(items))}
	for _, item := range items {
		if item == nil {
			return PaneMap{}, false
		}
		rawID, ok := item["pane_id"]
		if !ok {
			return PaneMap{}, false
		}
		id := pyStrValue(rawID)
		title := ""
		if rawTitle, ok := item["title"]; ok && string(rawTitle) != "null" {
			var text string
			if err := json.Unmarshal(rawTitle, &text); err == nil {
				title = text
			} else {
				title = pyStrValue(rawTitle)
			}
		}
		if _, exists := panes.byID[id]; !exists {
			panes.order = append(panes.order, id)
		}
		panes.byID[id] = Pane{ID: id, Title: title}
	}
	return panes, true
}

// pyStrValue renders one raw JSON value the way Python's str() does.
func pyStrValue(raw json.RawMessage) string {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return ""
	}
	return pyStr(value)
}

// paneShape reads the pane's visible screen for a permission or question modal
// through the claude-wrapper pane text route.
func paneShape(ctx context.Context, pane string) *string {
	paneID, err := strconv.Atoi(pane)
	if err != nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := paneclient.FromEnv().ReadText(cctx, paneID, false)
	if err != nil {
		return nil
	}
	for _, line := range pySplitLines(out) {
		if strings.HasPrefix(line, markPermission) {
			value := "permission"
			return &value
		}
		if strings.HasPrefix(line, markQuestion) {
			value := "question"
			return &value
		}
	}
	return nil
}

// jumpLink returns the clickable jump target for a pane.
func jumpLink(ctx context.Context, pane string) string {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "claude-wrapper", "jump-link", pane).Output()
	if err == nil {
		text := strings.TrimSpace(string(out))
		if text != "" {
			lines := pySplitLines(text)
			if len(lines) > 0 {
				return lines[0]
			}
		}
	}
	return "/supervisor:jump " + pane
}

// paneReadRefusal is the refusal text for a failed pane read.
func paneReadRefusal(failure PaneFailure) string {
	const subject = "session can be proven live"
	const consequence = "print a sweep that would read as an empty fleet"
	switch failure {
	case paneFailTimeout:
		return fmt.Sprintf(
			"WezTerm pane list slow — neither attempt answered within %d s then %d s, so no %s. "+
				"The socket is not proven dead; it is too slow to certify. Refusing to %s.",
			120, 30, subject, consequence)
	case paneFailUnreadable, "":
		return fmt.Sprintf(
			"WezTerm pane list unreadable — the mux socket is not answering, so no %s. "+
				"Refusing to %s.", subject, consequence)
	default:
		return fmt.Sprintf(
			"WezTerm pane list unreadable (%s) — the read failed for a reason this message does not model, "+
				"so no %s. Refusing to %s.", failure, subject, consequence)
	}
}

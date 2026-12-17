// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"math"
	"strings"
)

// currentSessionName returns the session's name as it stands now, or "".
func currentSessionName(rec Record, registry map[string]string) string {
	if len(registry) > 0 {
		if name := registry[rec.SessionID]; name != "" {
			return name
		}
	}
	return rec.SessionName
}

// paneOwner returns the registry session whose name the pane title matches.
func paneOwner(rec Record, pmap PaneMap, registry map[string]string) string {
	if len(registry) == 0 {
		return ""
	}
	pane, ok := pmap.Get(rec.paneKey())
	if !ok {
		return ""
	}
	title := stripStatusGlyph(pane.Title)
	if title == "" {
		return ""
	}
	for sid, name := range registry {
		if sid != rec.SessionID && stripStatusGlyph(name) == title {
			return sid
		}
	}
	return ""
}

// nameOf returns the session's name, preferring the name it actually holds.
func (e *engine) nameOf(rec Record, pmap PaneMap, registry map[string]string) string {
	if name := currentSessionName(rec, registry); name != "" {
		return name
	}
	if paneOwner(rec, pmap, registry) != "" {
		return shortID(rec.SessionID)
	}
	if pane, ok := pmap.Get(rec.paneKey()); ok {
		if title := stripStatusGlyph(pane.Title); title != "" {
			return title
		}
		return pyBasename(rec.Cwd)
	}
	return pyBasename(rec.Cwd) + " (pane gone)"
}

// isManager reports whether this session is a manager.
func (e *engine) isManager(rec Record, registry map[string]string) bool {
	if strings.ToLower(rec.Role) == "manager" {
		return true
	}
	name := currentSessionName(rec, registry)
	if name == "" {
		return false
	}
	fields := strings.Fields(name)
	if len(fields) == 0 {
		return false
	}
	return fields[len(fields)-1] == "Manager"
}

// resolveMissingPanes fills a pane for rows the event log could not locate.
func (e *engine) resolveMissingPanes(
	records []Record,
	pmap PaneMap,
	registry map[string]string,
) {
	if pmap.Len() == 0 || len(registry) == 0 {
		return
	}
	for index := range records {
		if records[index].Pane != "" {
			continue
		}
		sid := records[index].SessionID
		if sid == "" {
			continue
		}
		name := registry[sid]
		if name == "" {
			continue
		}
		wanted := stripStatusGlyph(name)
		for _, paneID := range pmap.order {
			pane := pmap.byID[paneID]
			if stripStatusGlyph(pane.Title) == wanted {
				records[index].Pane = paneID
				records[index].PanePresent = true
				break
			}
		}
	}
}

// isLive reports whether a row is rendered: not quiet and its pane exists.
func isLive(rec Record, panes PaneMap, quiet map[string]struct{}) bool {
	if _, ok := panes.Get(rec.paneKey()); !ok {
		if rec.paneTruthy() || !rec.StoreVouched {
			return false
		}
	}
	if len(quiet) > 0 {
		if _, ok := quiet[rec.SessionID]; ok {
			return false
		}
	}
	return true
}

// quietSessionIDs returns the session ids that are provably finished.
func (e *engine) quietSessionIDs(
	records []Record,
	liveIDs map[string]struct{},
	registryOK bool,
) map[string]struct{} {
	quiet := make(map[string]struct{})
	if !registryOK {
		return quiet
	}
	vouched := make(map[string]struct{})
	for _, rec := range records {
		if rec.SessionID != "" && rec.StoreVouched {
			vouched[rec.SessionID] = struct{}{}
		}
	}
	for _, rec := range records {
		sid := rec.SessionID
		if sid == "" {
			continue
		}
		if _, ok := liveIDs[sid]; ok {
			continue
		}
		if _, ok := vouched[sid]; ok {
			continue
		}
		age, failed := e.ageReader.Age(sid)
		if failed {
			age = math.Inf(1)
		}
		if age > float64(liveWindowSeconds) {
			quiet[sid] = struct{}{}
		}
	}
	return quiet
}

// parked is the two-channel parked predicate.
func (e *engine) parked(
	rec Record,
	regRec registryEntry,
	resumedIDs map[string]struct{},
) bool {
	status := stringsTrimLower(regRec.Status)
	if status == "waiting" {
		return true
	}
	if status != "idle" && status != "shell" && status != "busy" {
		return false
	}
	if status == "shell" || status == "busy" {
		return e.parkedHeldStatus(rec, status, resumedIDs)
	}
	text := NormalizeCloser(e.currentCloser(rec))
	if strings.HasPrefix(text, "nothing") {
		return e.machineWait(rec)
	}
	return text != ""
}

// parkedHeldStatus is the shell/busy limb of parked.
func (e *engine) parkedHeldStatus(
	rec Record,
	status string,
	resumedIDs map[string]struct{},
) bool {
	if status == "shell" {
		if _, ok := resumedIDs[rec.SessionID]; ok {
			return false
		}
	}
	text := NormalizeCloser(e.closerFromTranscript(rec))
	if text == "" {
		return false
	}
	var asks bool
	if strings.HasPrefix(text, "nothing") {
		asks = e.machineWait(rec)
	} else {
		asks = e.isOperatorAsk(rec) || IsParkedVerb(text)
	}
	if status == "shell" {
		return asks
	}
	state := e.closerTurnState(rec)
	return asks && state != nil && !*state
}

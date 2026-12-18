// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"context"
	"sort"
	"sync"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/transcriptage"
)

// Row is one rendered sweep row.
type Row struct {
	SessionID   string
	Name        string
	Pane        string
	Manager     bool
	RegStatus   string
	State       string
	StateReason string
	Cause       string
	CauseLabel  string
	Gate        string
	Flags       []string
	TaskStatus  *string
	Wait        string
	Watcher     string
	ETA         string
	Jump        string
	Options     []string
	Answer      string
	Prod        bool
	OpenBoxes   int
	TaskPath    string
	NextItem    string
	Shape       *string
}

// Sweep is the classified fleet one render consumes.
type Sweep struct {
	LiveCount  int
	Parked     []Row
	NotParked  []Row
	Managers   []Row
	Causes     CausesState
	SourceNote string
}

// engine holds one run's config, caches and load state.
type engine struct {
	cfg             Config
	blocksCache     map[string][]string
	pathCache       map[string]string
	pathSeen        map[string]bool
	enrichmentCache map[string]map[string]any
	ageReader       *transcriptage.Reader
	storeOK         bool
	sourceNote      string
	storeCarded     map[string]struct{}
	taskRowsOnce    sync.Once
	taskRows        []pkg.VaultAPIRow
}

// newEngine builds one run's engine.
func newEngine(cfg Config) *engine {
	now := cfg.Now
	if now == nil {
		now = cfg.now
	}
	return &engine{
		cfg:             cfg,
		blocksCache:     map[string][]string{},
		pathCache:       map[string]string{},
		pathSeen:        map[string]bool{},
		enrichmentCache: map[string]map[string]any{},
		ageReader: transcriptage.New(transcriptage.Config{
			ProjectsDir: cfg.ProjectsDir,
			Now:         now,
		}),
	}
}

// build classifies every live session.
func (e *engine) build(
	ctx context.Context,
	pmap PaneMap,
	registry map[string]string,
	regRecords map[string]registryEntry,
	records []Record,
	causes CausesState,
) Sweep {
	fresh := make([]Record, len(records))
	for index, rec := range records {
		fresh[index] = e.withLiveCloser(rec)
	}
	carded := e.storeSessionIDs(records)
	taskStatus := func(rec Record) *string { return e.taskStatusFromCloser(ctx, rec) }
	openPanes := make(map[string]struct{})
	for _, rec := range fresh {
		if e.isOpenGate(rec, nil, taskStatus, false) {
			openPanes[rec.paneKey()] = struct{}{}
		}
	}
	byPanes, groups, groupOrder := groupRecords(fresh)
	resumedIDs := map[string]struct{}{}
	if anyShell(groupOrder, regRecords) {
		resumedIDs = e.resumedSessionIDs(fresh)
	}
	parkedRows := make([]Row, 0)
	notParked := make([]Row, 0)
	for _, sid := range groupOrder {
		rec := e.representative(groups[sid])
		name := e.nameOf(rec, pmap, registry)
		regRec := regRecords[sid]
		regStatus := stringsTrimLower(regRec.Status)
		if !e.parked(rec, regRec, resumedIDs) {
			notParked = append(notParked, e.buildNotParkedRow(
				ctx, rec, sid, name, regStatus, regRec.Alive, pmap, registry))
			continue
		}
		peers := byPanes[rec.paneKey()]
		if len(peers) == 0 {
			peers = fresh
		}
		parkedRows = append(parkedRows, e.buildParkedRow(
			ctx, rec, sid, name, regStatus, regRec.Alive, peers, openPanes, carded, pmap, registry))
	}
	managers := make([]Row, 0)
	for _, row := range append(append([]Row{}, parkedRows...), notParked...) {
		if row.Manager {
			managers = append(managers, row)
		}
	}
	return Sweep{
		LiveCount:  len(groups),
		Parked:     parkedRows,
		NotParked:  notParked,
		Managers:   managers,
		Causes:     causes,
		SourceNote: e.sourceNote,
	}
}

// groupRecords groups records by pane and session, preserving order.
func groupRecords(fresh []Record) (map[string][]Record, map[string][]Record, []string) {
	byPanes := make(map[string][]Record)
	groups := make(map[string][]Record)
	order := make([]string, 0)
	for _, rec := range fresh {
		key := rec.paneKey()
		byPanes[key] = append(byPanes[key], rec)
		if _, ok := groups[rec.SessionID]; !ok {
			order = append(order, rec.SessionID)
		}
		groups[rec.SessionID] = append(groups[rec.SessionID], rec)
	}
	return byPanes, groups, order
}

// anyShell reports whether any grouped session has a shell registry record.
func anyShell(order []string, regRecords map[string]registryEntry) bool {
	for _, sid := range order {
		if stringsTrimLower(regRecords[sid].Status) == "shell" {
			return true
		}
	}
	return false
}

// buildNotParkedRow builds one not-parked row.
func (e *engine) buildNotParkedRow(
	ctx context.Context,
	rec Record,
	sid, name, regStatus string,
	alive *bool,
	pmap PaneMap,
	registry map[string]string,
) Row {
	pane := rec.Pane
	manager := e.isManager(rec, registry)
	taskStatus := e.taskStatusFromCloser(ctx, rec)
	state, reason := e.stateOf(
		regStatus, "", "", "", "", taskStatus, nil,
		e.lastAssistantText(rec) != "", false, "", alive, e.declaredState(rec))
	jump := ""
	if pane != "" {
		jump = jumpLink(ctx, pane)
	}
	return Row{
		SessionID:   sid,
		Name:        name,
		Pane:        pane,
		Manager:     manager,
		RegStatus:   regStatus,
		State:       state,
		StateReason: reason,
		NextItem:    nextItem(readTask(e.anchorPage(rec, manager))),
		Jump:        jump,
	}
}

// buildParkedRow builds one parked row.
func (e *engine) buildParkedRow(
	ctx context.Context,
	rec Record,
	sid, name, regStatus string,
	alive *bool,
	peers []Record,
	openPanes, carded map[string]struct{},
	pmap PaneMap,
	registry map[string]string,
) Row {
	taskStatusFn := func(rec Record) *string { return e.taskStatusFromCloser(ctx, rec) }
	cause := e.causeClass(rec, openPanes, taskStatusFn)
	flags := e.boardFlags(rec, cause, carded, e.storeOK)
	pane := rec.Pane
	var shape *string
	if pane != "" {
		shape = paneShape(ctx, pane)
	}
	taskPath := e.taskPathOf(rec)
	taskText := readTask(taskPath)
	manager := e.isManager(rec, registry)
	nextText := taskText
	if manager {
		nextText = readTask(e.anchorPage(rec, manager))
	}
	options, recommended := optionsOf(e.currentCloser(rec))
	gate := ""
	if e.isOperatorAsk(rec) || hasKey(carded, sid) {
		gate = e.gateClass(rec, cause, shape, taskText)
	}
	watcher := e.watcherOf(rec)
	eta := e.etaOf(rec)
	taskStatus := taskStatusFn(rec)
	state, reason := e.stateOf(
		regStatus, cause, gate, watcher, e.triggerOf(rec), taskStatus, shape,
		e.lastAssistantText(rec) != "", true, e.currentCloser(rec), alive, e.declaredState(rec))
	jump := ""
	if pane != "" {
		jump = jumpLink(ctx, pane)
	}
	return Row{
		SessionID:   sid,
		Name:        name,
		Pane:        pane,
		Manager:     manager,
		RegStatus:   regStatus,
		State:       state,
		StateReason: reason,
		Cause:       cause,
		CauseLabel:  e.causeLabel(rec, cause, peers, pmap, registry),
		Gate:        gate,
		Flags:       flags,
		TaskStatus:  taskStatus,
		Wait:        e.waitReason(rec),
		Watcher:     watcher,
		ETA:         eta,
		Jump:        jump,
		Options:     options,
		Answer:      recommended,
		Prod:        e.isProd(taskPath, taskText),
		OpenBoxes:   openBoxes(taskText),
		TaskPath:    taskPath,
		NextItem:    nextItem(nextText),
		Shape:       shape,
	}
}

// hasKey reports membership in a string set.
func hasKey(set map[string]struct{}, key string) bool {
	_, ok := set[key]
	return ok
}

// sortedKeys returns a map's string keys sorted.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

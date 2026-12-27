// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

const (
	// RunningSessionsTTL is how long one reading serves every viewer, so many open
	// pages cost one `ps` and one pane list per interval.
	RunningSessionsTTL = 2 * time.Second
	// runningSessionPagesTTL is how long the session-to-page index is reused. It
	// reads every configured vault, and a page changes its session rarely.
	runningSessionPagesTTL = 15 * time.Second
)

// RunningSessions lists every Claude Code session running on this machine, the
// daemon's own children and all others alike.
type RunningSessions interface {
	List(ctx context.Context) (*RunningSessionList, error)
}

// NewRunningSessions creates a RunningSessions.
//
// It reads the same registry, pane list and process table SessionTabs decides on,
// through the same functions, so a button is offered exactly when its route would
// accept it.
func NewRunningSessions(
	registry SessionRegistry,
	panes SessionTabPanes,
	readSnapshot func(ctx context.Context) (DtachSnapshot, error),
	vaults VaultLister,
	rows RowStateRowsSource,
	now libtime.CurrentDateTimeGetter,
) RunningSessions {
	return &runningSessions{
		registry:     registry,
		panes:        panes,
		readSnapshot: readSnapshot,
		vaults:       vaults,
		rows:         rows,
		now:          now,
	}
}

type runningSessions struct {
	registry     SessionRegistry
	panes        SessionTabPanes
	readSnapshot func(ctx context.Context) (DtachSnapshot, error)
	vaults       VaultLister
	rows         RowStateRowsSource
	now          libtime.CurrentDateTimeGetter

	// mu is held across a read, so viewers that arrive together share it.
	mu       sync.Mutex
	list     *RunningSessionList
	listAt   time.Time
	pages    map[string]RunningSessionPage
	pageWarn []string
	pagesAt  time.Time
}

func (r *runningSessions) List(ctx context.Context) (*RunningSessionList, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.list != nil && r.now.Now().Time().Sub(r.listAt) < RunningSessionsTTL {
		return r.list, nil
	}
	// The reading is shared, so one viewer that leaves must not fail the others.
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionTabReadTimeout)
	defer cancel()
	list, err := r.read(readCtx)
	if err != nil {
		return nil, err
	}
	r.list, r.listAt = list, r.now.Now().Time()
	return list, nil
}

func (r *runningSessions) read(ctx context.Context) (*RunningSessionList, error) {
	entries, err := freshEntries(ctx, r.registry)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read session registry")
	}
	list := &RunningSessionList{Sessions: []RunningSession{}, Warnings: []string{}}
	// The process table last, for the reason sessionTabs.view gives.
	panes, panesErr := r.panes.List(ctx)
	if panesErr != nil {
		list.Warnings = append(list.Warnings, "WezTerm tabs could not be read")
	}
	snapshot, err := r.readSnapshot(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read process table")
	}
	pages, pageWarnings := r.readPages(ctx)
	list.Warnings = append(list.Warnings, pageWarnings...)

	running := snapshot.byPID()
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.SessionID == "" || seen[entry.SessionID] {
			continue
		}
		seen[entry.SessionID] = true
		located := locateSession(entries, running, entry.SessionID)
		if located == nil {
			continue
		}
		session := RunningSession{
			ID:     entry.SessionID,
			Name:   located.entry.Name,
			Type:   runningSessionType(located.entry),
			Status: located.entry.Status,
			Cwd:    located.entry.Cwd,
			Tab:    RunningSessionTabUnknown,
		}
		if panesErr == nil {
			session.showTab(located.view(snapshot, panes))
		}
		if page, ok := pages[entry.SessionID]; ok {
			session.Page = &page
		}
		list.Sessions = append(list.Sessions, session)
	}
	sort.SliceStable(list.Sessions, func(i, j int) bool {
		a, b := list.Sessions[i], list.Sessions[j]
		if x, y := strings.ToLower(a.Name), strings.ToLower(b.Name); x != y {
			return x < y
		}
		return a.ID < b.ID
	})
	return list, nil
}

// showTab fills in where the session shows and which buttons work. The three
// conditions mirror what Attach and Detach accept.
func (s *RunningSession) showTab(view *sessionTabView) {
	switch {
	case len(view.panes) > 0:
		s.Tab = RunningSessionTabOpen
	case view.otherTTY != "":
		s.Tab = RunningSessionTabElsewhere
	default:
		s.Tab = RunningSessionTabNone
	}
	s.CanShow = s.Tab == RunningSessionTabOpen
	s.CanAttach = s.Tab == RunningSessionTabNone && view.socket != ""
	s.CanDetach = s.Tab == RunningSessionTabOpen && view.socket != ""
}

func runningSessionType(entry RegistryEntry) RunningSessionType {
	switch {
	case entry.Kind == "bg":
		return RunningSessionBackground
	case entry.Entrypoint == "sdk-cli":
		return RunningSessionHeadless
	default:
		return RunningSessionInteractive
	}
}

// runningSessionPageKinds is the order a session named by several pages is
// resolved in.
var runningSessionPageKinds = []string{OpenKindTask, OpenKindGoal, OpenKindTopic}

// readPages indexes every vault page by the session it names. A vault that cannot
// be read costs its own pages and a warning, never the list.
func (r *runningSessions) readPages(
	ctx context.Context,
) (map[string]RunningSessionPage, []string) {
	if r.pages != nil && r.now.Now().Time().Sub(r.pagesAt) < runningSessionPagesTTL {
		return r.pages, r.pageWarn
	}
	pages, warnings := map[string]RunningSessionPage{}, []string{}
	vaults, err := r.vaults.List(ctx)
	if err != nil {
		return pages, []string{"vault pages could not be read"}
	}
	type result struct {
		rows [][]VaultAPIRow
		err  error
	}
	results := make([]result, len(vaults))
	var wg sync.WaitGroup
	for i, vault := range vaults {
		wg.Go(func() {
			for _, kind := range runningSessionPageKinds {
				rows, err := r.rows.ListRows(ctx, kind, vault.Name)
				if err != nil {
					results[i].err = err
					rows = nil
				}
				results[i].rows = append(results[i].rows, rows)
			}
		})
	}
	wg.Wait()
	open := map[string]bool{}
	for i, vault := range vaults {
		if results[i].err != nil {
			warnings = append(warnings, "some pages of vault "+vault.Name+" could not be read")
		}
		for k, rows := range results[i].rows {
			for _, row := range rows {
				if row.SessionID == "" {
					continue
				}
				// An open page wins over a finished one: a session works on what is
				// open, and a finished page keeps the id it once had.
				isOpen := row.Status != "completed" && row.Status != "aborted"
				if _, found := pages[row.SessionID]; found && (open[row.SessionID] || !isOpen) {
					continue
				}
				open[row.SessionID] = isOpen
				pages[row.SessionID] = RunningSessionPage{
					Vault: vault.Name, Kind: runningSessionPageKinds[k], Title: row.Title,
				}
			}
		}
	}
	r.pages, r.pageWarn, r.pagesAt = pages, warnings, r.now.Now().Time()
	return pages, warnings
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package transportreadcheck is the Go port of `scripts/transport-read-check.py`:
// the three-state consistency check for every enumerated transport read.
//
// The Python drove Python accessors by importing their module and replacing
// `subprocess`. This port is Go-native — no Python exec: it drives the Go
// accessors through their transport seam into the three states a transport read
// can be in — broken (the query failed), healthy-empty (the transport answered
// "nothing"), healthy-with-content — and asserts each accessor tells them apart.
// A site that collapses broken into empty fails here.
//
// The check takes no tree argument: it drives the Go accessors compiled into the
// binary, so there is no tree to read. The sites are every exported Go
// transport-read accessor that has a transport seam:
//
//   - wnmsurface.WeztermPanes, notifygate.ReadPanes, fleetboard.WeztermPanes —
//     the claude-wrapper pane route (`SUPERVISOR_WRAPPER_URL`);
//   - sweepgate.WeztermPanes — a `wezterm` stub on `PATH` (it reads WezTerm
//     directly);
//   - pkg.PsReader.Table — a `ps` stub on `PATH`;
//   - pkg.PaneJoiner.PanesForPIDs — the pane route plus a `ps` stub;
//   - wnmsurface.IsLive — the nil-vs-empty pane map contract;
//   - fleetroster.LiveProcesses — the roster's `ps` read through `Config.PS`;
//   - sessionidentity.Registry.Read — a readable vs unreadable registry directory;
//   - stop-probe.gateProcesses — registered by `main_subcmd_stop_probe.go` and
//     driven through the `stopProbeExec` seam.
//
// The Python check's remaining sites are Python accessors with no Go accessor
// yet (`who-needs-me.py` live_pane_ids, `jump.py`, `reap-idle-headless.py`
// watchers / process_start, `who-needs-me.py` pane_for). They join this table as
// their ports land. `restart-worker.py`'s `panes` and `parent_pid` retired with the
// script: its guard half is `pkg/restartworker` / `claude-wrapper restart-worker`,
// and the pane readers above plus `pkg/closeidletab`'s owning-pid rule own those
// reads now.
//
// The rule the check enforces: docs/pane-reads.md.
package transportreadcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetroster"
	"github.com/bborbe/claude-supervisor/pkg/notifygate"
	"github.com/bborbe/claude-supervisor/pkg/paneclient"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// State is one of the three states a transport read can be in.
type State int

const (
	// Broken is a transport that cannot be reached — the query failed.
	Broken State = iota
	// HealthyEmpty is a transport that answered with nothing.
	HealthyEmpty
	// HealthyContent is a transport that answered with content.
	HealthyContent
)

// paneRouteBody is the claude-wrapper pane-route answer each healthy state serves.
// The populated payload is the Python's POPULATED entry for the pane reads.
var paneRouteBody = map[State]string{
	HealthyEmpty:   `{"panes":[]}`,
	HealthyContent: `{"panes":[{"pane_id":204,"window_id":11,"title":"✳ t"}]}`,
}

// paneRouteTTYBody adds `tty_name` so the PaneJoiner's pid → tty → pane join
// finds a pane.
var paneRouteTTYBody = map[State]string{
	HealthyEmpty:   `{"panes":[]}`,
	HealthyContent: `{"panes":[{"pane_id":204,"window_id":11,"title":"✳ t","tty_name":"ttys001"}]}`,
}

// weztermListing is the `wezterm cli list --format json` answer each healthy
// state serves to the accessor that reads WezTerm directly.
var weztermListing = map[State]string{
	HealthyEmpty:   `[]`,
	HealthyContent: `[{"pane_id":204,"title":"✳ t"}]`,
}

// psBody is the `ps -A -o pid=,command=` answer each healthy state serves to the
// process-table reader.
var psBody = map[State]string{
	HealthyEmpty:   "",
	HealthyContent: "101 claude --resume x\n",
}

// psTTYBody is the `ps -axww -o pid=,ppid=,tty=,args=` snapshot the PaneJoiner's
// join reads its pid → tty half from.
var psTTYBody = map[State]string{
	HealthyEmpty:   "",
	HealthyContent: "1 0 ttys001 claude\n",
}

// Site is one enumerated Go transport-read accessor.
type Site struct {
	// Name is the accessor's Go identifier, e.g. "wnmsurface.WeztermPanes".
	Name string
	// Probe drives the accessor in the given state through its transport seam
	// and returns (value, failed). failed is true when the accessor reported the
	// read as failed — the third state.
	Probe func(ctx context.Context, state State) (value any, failed bool)
}

// registeredSites holds accessors that live in package main and cannot be
// imported from here (stop-probe's gate_processes read). main_subcmd_stop_probe.go
// registers its site at init so the check drives it alongside the package-resident
// accessors.
var registeredSites []Site

// RegisterSite adds one accessor to the check's table.
func RegisterSite(site Site) {
	registeredSites = append(registeredSites, site)
}

// Sites returns the enumerated Go transport-read accessors.
func Sites() []Site {
	sites := []Site{
		{Name: "wnmsurface.WeztermPanes", Probe: func(ctx context.Context, state State) (any, bool) {
			return withPaneRoute(ctx, state, paneRouteBody, probeWnmsurfacePanes)
		}},
		{Name: "notifygate.ReadPanes", Probe: func(ctx context.Context, state State) (any, bool) {
			return withPaneRoute(ctx, state, paneRouteBody, probeNotifygatePanes)
		}},
		{Name: "fleetboard.WeztermPanes", Probe: func(ctx context.Context, state State) (any, bool) {
			return withPaneRoute(ctx, state, paneRouteBody, probeFleetboardPanes)
		}},
		{Name: "sweepgate.WeztermPanes", Probe: func(ctx context.Context, state State) (any, bool) {
			return withBinaryStub("wezterm", state, weztermListing, func() (any, bool) {
				return probeSweepgatePanes(ctx)
			})
		}},
		{Name: "pkg.PsReader.Table", Probe: func(ctx context.Context, state State) (any, bool) {
			return withBinaryStub("ps", state, psBody, func() (any, bool) {
				return probePsReader(ctx)
			})
		}},
		{Name: "pkg.PaneJoiner.PanesForPIDs", Probe: func(ctx context.Context, state State) (any, bool) {
			return withBinaryStub("ps", state, psTTYBody, func() (any, bool) {
				return withPaneRoute(ctx, state, paneRouteTTYBody, probePaneJoiner)
			})
		}},
		{Name: "fleetroster.LiveProcesses", Probe: func(ctx context.Context, state State) (any, bool) {
			return probeFleetrosterLiveProcesses(ctx, state)
		}},
		{Name: "sessionidentity.Registry.Read", Probe: func(ctx context.Context, state State) (any, bool) {
			return probeSessionidentityRead(ctx, state)
		}},
	}
	return append(sites, registeredSites...)
}

// probeFleetrosterLiveProcesses drives the roster's `ps` read through Config.PS.
// A failed read is a nil count (never a zero); healthy-empty answers an empty
// resumed map; healthy-with-content answers a resumed session id.
func probeFleetrosterLiveProcesses(ctx context.Context, state State) (any, bool) {
	cfg := fleetroster.Config{}
	switch state {
	case Broken:
		cfg.PS = func(psCtx context.Context) (string, error) {
			return "", errors.New(psCtx, "ps failed")
		}
	case HealthyEmpty:
		cfg.PS = func(context.Context) (string, error) {
			return "", nil
		}
	default:
		cfg.PS = func(context.Context) (string, error) {
			return "101 claude --settings {} --model m --resume 11111111-2222-3333-4444-555555555555\n", nil
		}
	}
	count, resumed := fleetroster.LiveProcesses(ctx, cfg)
	if count == nil {
		return nil, true
	}
	return resumed, false
}

// probeSessionidentityRead drives the session-registry read into the three states
// with real directories: a path that is a file is unreadable (ok=false), an empty
// directory is a readable empty registry, and one record file is content.
func probeSessionidentityRead(ctx context.Context, state State) (any, bool) {
	base, err := os.MkdirTemp("", "transport-read-check-registry-")
	if err != nil {
		return nil, true
	}
	defer os.RemoveAll(base)
	dir := base
	if state == Broken {
		dir = filepath.Join(base, "not-a-dir")
		if writeErr := os.WriteFile(dir, []byte("x"), 0o600); writeErr != nil {
			return nil, true
		}
	}
	if state == HealthyContent {
		record := `{"sessionId":"11111111-2222-3333-4444-555555555555","status":"idle","name":"probe"}`
		if writeErr := os.WriteFile(filepath.Join(dir, "1.json"), []byte(record), 0o600); writeErr != nil {
			return nil, true
		}
	}
	registry, ok := sessionidentity.NewRegistry(dir).ReadContext(ctx)
	if !ok {
		return nil, true
	}
	return registry, false
}

func probeWnmsurfacePanes(ctx context.Context) (any, bool) {
	panes, err := wnmsurface.WeztermPanes(ctx)
	if err != nil {
		return nil, true
	}
	out := make(map[string]string, len(panes))
	for id, pane := range panes {
		select {
		case <-ctx.Done():
			return nil, true
		default:
		}
		out[id] = pane.Title
	}
	return out, false
}

func probeNotifygatePanes(ctx context.Context) (any, bool) {
	panes, ok := notifygate.ReadPanes(ctx)
	if !ok {
		return nil, true
	}
	out := make([]string, 0, len(panes))
	for _, pane := range panes {
		select {
		case <-ctx.Done():
			return nil, true
		default:
		}
		out = append(out, fmt.Sprint(pane.PaneID))
	}
	return out, false
}

func probeFleetboardPanes(ctx context.Context) (any, bool) {
	panes, failure := fleetboard.WeztermPanes(ctx)
	if failure != "" {
		return nil, true
	}
	return panes, false
}

func probeSweepgatePanes(ctx context.Context) (any, bool) {
	panes, failure := sweepgate.WeztermPanes(ctx)
	if failure != sweepgate.PaneReadOK {
		return nil, true
	}
	out := make(map[string]string, len(panes))
	for id, pane := range panes {
		select {
		case <-ctx.Done():
			return nil, true
		default:
		}
		out[id] = pane.Title
	}
	return out, false
}

func probePsReader(ctx context.Context) (any, bool) {
	table, err := pkg.NewPsReader(time.Second).Table(ctx)
	if err != nil {
		return nil, true
	}
	out := make([][]string, 0, len(table))
	for _, row := range table {
		select {
		case <-ctx.Done():
			return nil, true
		default:
		}
		out = append(out, []string{row[0], row[1]})
	}
	return out, false
}

func probePaneJoiner(ctx context.Context) (any, bool) {
	joined, err := pkg.NewWeztermPaneJoiner("").PanesForPIDs(ctx, []int{1})
	if err != nil {
		return nil, true
	}
	return joined, false
}

// Failure is one failed assertion.
type Failure struct {
	Label  string
	Detail string
}

// Check drives every site into the three states and the consumer half the Python
// check asserted, and returns the number of assertions run and the failed ones.
// A cancelled context is a failure, never a green run.
func Check(ctx context.Context) (checked int, failures []Failure) {
	expect := func(label string, ok bool, detail string) {
		checked++
		if !ok {
			failures = append(failures, Failure{Label: label, Detail: detail})
		}
	}

	for _, site := range Sites() {
		select {
		case <-ctx.Done():
			failures = append(failures, Failure{Label: "context", Detail: ctx.Err().Error()})
			return checked, failures
		default:
		}
		broken, failed := site.Probe(ctx, Broken)
		expect(
			site.Name+" broken",
			failed,
			fmt.Sprintf(
				"returned %s, not the failure state — a failed read is representable as empty",
				format(broken),
			),
		)

		empty, failed := site.Probe(ctx, HealthyEmpty)
		expect(
			site.Name+" healthy-empty",
			!failed && isEmpty(empty),
			fmt.Sprintf(
				"returned %s for a reachable transport holding nothing — an empty fleet now reads as a failure",
				format(empty),
			),
		)

		content, failed := site.Probe(ctx, HealthyContent)
		expect(
			site.Name+" healthy-with-content",
			!failed && !isEmpty(content),
			fmt.Sprintf(
				"returned %s for a transport that answered with content — the read is broken on the working path",
				format(content),
			),
		)
	}

	if err := ctx.Err(); err != nil {
		failures = append(failures, Failure{Label: "context", Detail: err.Error()})
		return checked, failures
	}

	// The consumer half: a nil pane map is an UNREADABLE pane list and keeps the
	// row; an empty (non-nil) map is a real "no panes exist" answer and drops it.
	rec := wnmsurface.Record{SessionID: "s", Pane: "204"}
	expect(
		"wnmsurface.IsLive(nil pmap)",
		wnmsurface.IsLive(rec, nil, nil),
		"dropped a row on an unreadable pane map — a broken read became a false zero",
	)
	expect(
		"wnmsurface.IsLive({} pmap)",
		!wnmsurface.IsLive(rec, map[string]wnmsurface.Pane{}, nil),
		"kept a row on a readable empty map — the real empty answer stopped filtering",
	)

	return checked, failures
}

// CaptureRow is one site's raw three-state values.
type CaptureRow struct {
	Name    string
	Broken  string
	Empty   string
	Content string
}

// Capture returns each site's raw three-state values, for --capture.
func Capture(ctx context.Context) []CaptureRow {
	rows := make([]CaptureRow, 0, len(Sites()))
	for _, site := range Sites() {
		select {
		case <-ctx.Done():
			return rows
		default:
		}
		broken, _ := site.Probe(ctx, Broken)
		empty, _ := site.Probe(ctx, HealthyEmpty)
		content, _ := site.Probe(ctx, HealthyContent)
		rows = append(rows, CaptureRow{
			Name:    site.Name,
			Broken:  format(broken),
			Empty:   format(empty),
			Content: format(content),
		})
	}
	return rows
}

// withPaneRoute drives the probe with the claude-wrapper pane route answering the
// given state.
func withPaneRoute(
	ctx context.Context,
	state State,
	bodies map[State]string,
	probe func(ctx context.Context) (any, bool),
) (any, bool) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if state == Broken {
			http.Error(w, "mux wedged", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(bodies[state]))
	}))
	defer server.Close()
	previous, had := os.LookupEnv(paneclient.EnvBaseURL)
	_ = os.Setenv(paneclient.EnvBaseURL, server.URL)
	defer restoreEnv(paneclient.EnvBaseURL, previous, had)
	return probe(ctx)
}

// withBinaryStub drives the probe with an executable <name> on PATH answering the
// given state.
func withBinaryStub(
	name string,
	state State,
	bodies map[State]string,
	probe func() (any, bool),
) (any, bool) {
	dir, err := os.MkdirTemp("", "transport-read-check-"+name+"-")
	if err != nil {
		return nil, true
	}
	defer os.RemoveAll(dir)
	body := "exit 1\n"
	if state != Broken {
		body = fmt.Sprintf("printf '%%s' '%s'\n", bodies[state])
	}
	script := "#!/bin/sh\n" + body
	path := filepath.Join(dir, name)
	//nolint:gosec // the stub must be executable for exec.LookPath to pick it up.
	if writeErr := os.WriteFile(path, []byte(script), 0o700); writeErr != nil {
		return nil, true
	}
	previous, had := os.LookupEnv("PATH")
	_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+previous)
	defer restoreEnv("PATH", previous, had)
	return probe()
}

func restoreEnv(name, previous string, had bool) {
	if had {
		_ = os.Setenv(name, previous)
		return
	}
	_ = os.Unsetenv(name)
}

// isEmpty reports whether value is nil or an empty map/slice.
func isEmpty(value any) bool {
	if value == nil {
		return true
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Map, reflect.Slice, reflect.Array:
		return rv.Len() == 0
	default:
		return false
	}
}

// format renders a value the way the Python check's --capture did: nil is `None`,
// a container is its JSON form.
func format(value any) string {
	if value == nil {
		return "None"
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(encoded)
}

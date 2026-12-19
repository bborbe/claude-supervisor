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
// The pane-route accessors are driven through the claude-wrapper pane route
// (`SUPERVISOR_WRAPPER_URL`); `sweepgate.WeztermPanes` reads WezTerm directly, so
// it is driven through a `wezterm` stub on `PATH`.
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

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/notifygate"
	"github.com/bborbe/claude-supervisor/pkg/paneclient"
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

// weztermListing is the `wezterm cli list --format json` answer each healthy state
// serves to the accessors that read WezTerm directly.
var weztermListing = map[State]string{
	HealthyEmpty:   `[]`,
	HealthyContent: `[{"pane_id":204,"title":"✳ t"}]`,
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

// Sites returns the enumerated Go transport-read accessors.
func Sites() []Site {
	return []Site{
		{Name: "wnmsurface.WeztermPanes", Probe: viaPaneRoute(probeWnmsurfacePanes)},
		{Name: "notifygate.ReadPanes", Probe: viaPaneRoute(probeNotifygatePanes)},
		{Name: "fleetboard.WeztermPanes", Probe: viaPaneRoute(probeFleetboardPanes)},
		{Name: "sweepgate.WeztermPanes", Probe: viaWeztermStub(probeSweepgatePanes)},
	}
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

// Failure is one failed assertion.
type Failure struct {
	Label  string
	Detail string
}

// Check drives every site into the three states and the consumer half the Python
// check asserted, and returns the number of assertions run and the failed ones.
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

// viaPaneRoute drives the probe with the claude-wrapper pane route answering the
// given state.
func viaPaneRoute(probe func(ctx context.Context) (any, bool)) func(context.Context, State) (any, bool) {
	return func(ctx context.Context, state State) (any, bool) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if state == Broken {
				http.Error(w, "mux wedged", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(paneRouteBody[state]))
		}))
		defer server.Close()
		previous, had := os.LookupEnv(paneclient.EnvBaseURL)
		_ = os.Setenv(paneclient.EnvBaseURL, server.URL)
		defer func() {
			if had {
				_ = os.Setenv(paneclient.EnvBaseURL, previous)
				return
			}
			_ = os.Unsetenv(paneclient.EnvBaseURL)
		}()
		return probe(ctx)
	}
}

// viaWeztermStub drives the probe with a `wezterm` executable on PATH answering
// the given state.
func viaWeztermStub(probe func(ctx context.Context) (any, bool)) func(context.Context, State) (any, bool) {
	return func(ctx context.Context, state State) (any, bool) {
		dir, err := os.MkdirTemp("", "transport-read-check-wezterm-")
		if err != nil {
			return nil, true
		}
		defer os.RemoveAll(dir)
		body := "exit 1\n"
		if state != Broken {
			body = fmt.Sprintf("printf '%%s' '%s'\n", weztermListing[state])
		}
		script := "#!/bin/sh\n" + body
		if writeErr := os.WriteFile(filepath.Join(dir, "wezterm"), []byte(script), 0o700); writeErr != nil { //nolint:gosec // the stub must be executable for exec.LookPath to pick it up
			return nil, true
		}
		previous, had := os.LookupEnv("PATH")
		_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+previous)
		defer func() {
			if had {
				_ = os.Setenv("PATH", previous)
				return
			}
			_ = os.Unsetenv("PATH")
		}()
		return probe(ctx)
	}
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

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// jsonView is the machine-readable answer `--json` prints. It is the single
// subcommand output a Python caller needs to delegate to the Go port instead of
// re-implementing `is_subject_stopped`, `classify`, `observed_period`,
// `parse_arm_lines`, `manager_sessions` or the slug/path helpers.
//
// Every field mirrors a value the former Python module exposed to its importers:
// `state`/`detail` are `classify`'s answer, `period` is `observed_period`'s,
// `arms` is `parse_arm_lines`'s ring, `sessions` is `manager_sessions`'s map, and
// `stopped`/`marker` are `is_subject_stopped`/`stopped_marker`'s.
type jsonView struct {
	Subject  string            `json:"subject"`
	Branch   string            `json:"branch"`
	Slug     string            `json:"slug"`
	State    string            `json:"state"`
	Detail   string            `json:"detail"`
	Period   float64           `json:"period"`
	PeriodOK bool              `json:"period_ok"`
	Stopped  bool              `json:"stopped"`
	Marker   string            `json:"marker"`
	StateDir string            `json:"state_dir"`
	Slack    int               `json:"slack"`
	Branches []string          `json:"branches"`
	Arms     [][]interface{}   `json:"arms"`
	Sessions map[string]string `json:"sessions,omitempty"`
}

// jsonState is `--json`: one machine-readable object per invocation.
//
//	--json --subject S --branch B [--vault V]   one subject's state, arms, marker
//	--json --slug SLUG                          classify a raw slug (the ring name)
//	--json --sessions                           {session id -> slug} for every arm
//
// `--slug` exists because the ring lives under `<slug>.cadence` and a reader that
// enumerates the directory holds a slug, not a subject+branch pair.
func (r *Runner) jsonState(ctx context.Context, opts *options, now float64) int {
	view := jsonView{
		StateDir: r.Config.StateDir,
		Slack:    Slack,
		Branches: Branches,
		Arms:     [][]interface{}{},
	}
	if opts.sessions {
		view.Sessions = r.managerSessions()
		return r.printJSON(view)
	}
	slugValue := opts.slug
	if slugValue == "" {
		subject := opts.subject
		if subject == "" {
			subject = opts.topicAlias
		}
		if subject == "" {
			return r.usageFail("--json requires --subject, --slug or --sessions")
		}
		branch := opts.branch
		if branch == "" {
			branch = r.detectBranch(subject, opts.vault)
		}
		slugValue = slug(subject, branch)
		view.Subject = subject
		view.Branch = branch
		deferEpoch, _ := subjectDeferDate(subject, opts.vault, branch)
		view.Stopped = branch != "fleet" && subjectPageRunningFalse(subject, opts.vault, branch)
		st, detail := r.classifySubject(ctx, slugValue, subject, opts.vault, branch, now, deferEpoch)
		view.State, view.Detail = st, detail
	} else {
		st, detail := r.classify(ctx, slugValue, now, nil, false)
		view.State, view.Detail = st, detail
	}
	view.Slug = slugValue
	if period, ok := r.observedPeriod(ctx, slugValue); ok {
		view.Period = period
		view.PeriodOK = true
	}
	for _, line := range r.readArmPairs(slugValue) {
		var interval interface{}
		if line.interval != nil {
			interval = *line.interval
		}
		view.Arms = append(view.Arms, []interface{}{line.epoch, interval, line.tail})
	}
	return r.printJSON(view)
}

// printJSON writes the view as one line of JSON and returns 0.
func (r *Runner) printJSON(view jsonView) int {
	data, err := json.Marshal(view)
	if err != nil {
		fmt.Fprintf(r.Err, "manager-liveness: --json: %v\n", err)
		return 1
	}
	fmt.Fprintf(r.Out, "%s\n", data)
	return 0
}

// managerSessions is `manager_sessions`: {session id -> slug} for every subject
// that has armed at least once. An unreadable directory is an empty map, never an
// error — the caller treats a miss as "tier-unknown".
func (r *Runner) managerSessions() map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(r.Config.StateDir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".session") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(r.Config.StateDir, name))
		if err != nil {
			continue
		}
		if sid := strings.TrimSpace(string(raw)); sid != "" {
			out[sid] = strings.TrimSuffix(name, ".session")
		}
	}
	return out
}

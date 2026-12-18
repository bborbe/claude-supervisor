// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/stuckidle"
)

// PrecheckOptions is everything RunPrecheck reads. The zero value is not usable:
// a caller must supply the session id and the two roots, because a guessed root
// grades the wrong transcript.
type PrecheckOptions struct {
	SessionID    string
	SessionsDir  string
	ProjectsRoot string
	Now          time.Time
	Get          StoreGetter
}

// RunPrecheck is `main()`: the read-only pre-kill probe, report and refusal
// tokens included.
//
// Exit codes are the script's own: 0 classified, 1 refusal, 2 usage error. The
// refusal token is the FIRST line of output — `commands/restart.md` Step 1
// branches on it and Steps 1 and 4 both read the `classification:` line, so the
// report is built first and emitted last.
func RunPrecheck(ctx context.Context, w io.Writer, opts PrecheckOptions) int {
	if opts.SessionID == "" {
		fmt.Fprintln(w, "❌ usage: restart-precheck <session-id>")
		return 2
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	registry := sessionidentity.NewRegistry(opts.SessionsDir)
	entries, ok := registry.Read()
	if !ok {
		return Refuse(w, "unknown-session-id", "the registry at "+opts.SessionsDir+" could not be read")
	}
	records, ok := registry.ReadEntries()
	if !ok {
		return Refuse(w, "unknown-session-id", "the registry at "+opts.SessionsDir+" could not be read")
	}

	var matched []sessionidentity.Record
	for _, rec := range records {
		if sid, _ := rec.Data["sessionId"].(string); sid == opts.SessionID {
			matched = append(matched, rec)
		}
	}
	if len(matched) > 1 {
		return Refuse(
			w,
			"ambiguous-pid",
			fmt.Sprintf("%d registry entries claim session %s", len(matched), opts.SessionID),
		)
	}
	if len(matched) == 0 {
		// A live session with NO registry entry is unaddressable, not unknown.
		// Report what can be proven; fall through to the refusal when it cannot be.
		age, ageKnown := TranscriptAge(now, opts.SessionID, opts.ProjectsRoot)
		pid, pidKnown := PidForSession(opts.SessionID)
		cwd := CwdFromTranscript(opts.ProjectsRoot, opts.SessionID)
		if report, live := UnregisteredReport(
			opts.SessionID, age, ageKnown, LiveWindow, pid, pidKnown, cwd,
		); live {
			fmt.Fprintln(w, report)
			return 0
		}
		return Refuse(
			w,
			"unknown-session-id",
			"no registry entry carries session id "+opts.SessionID,
		)
	}

	rec := matched[0].Data
	cwd, _ := rec["cwd"].(string)
	verdict, tracked, untracked := WorktreeProbe(ctx, cwd)
	others := OtherOccupants(entries, cwd, opts.SessionID)
	age, ageKnown := TranscriptAge(now, opts.SessionID, opts.ProjectsRoot)
	entrypoint, _ := rec["entrypoint"].(string)
	branch, closer := Classify(
		stuckidle.ResolveTranscript(opts.SessionID, opts.ProjectsRoot),
		entrypoint,
		opts.SessionID,
		opts.Get,
	)

	pid, _ := asInt(rec["pid"])
	name, _ := rec["name"].(string)
	status, _ := rec["status"].(string)
	kind, _ := rec["kind"].(string)

	report, refusalToken := RenderReport(ReportInput{
		SessionID:  opts.SessionID,
		PID:        pid,
		Name:       name,
		Status:     status,
		Kind:       kind,
		CWD:        cwd,
		Verdict:    verdict,
		Tracked:    tracked,
		Untracked:  untracked,
		Occupants:  others,
		Age:        age,
		AgeKnown:   ageKnown,
		LiveWindow: LiveWindow,
		Closer:     closer,
		Branch:     branch,
	})
	if refusalToken != "" {
		code := Refuse(w, refusalToken, DirtyWorktreeDetail(opts.SessionID, cwd, len(tracked)))
		fmt.Fprintln(w, report)
		return code
	}
	fmt.Fprintln(w, report)
	if verdict == WorktreeDirty {
		fmt.Fprintf(
			w,
			"   ⚠️ dirt noted, not refused — %d other live session(s) share this worktree, "+
				"so it is not this target's to own\n",
			others,
		)
	}
	return 0
}

// asInt reads a JSON number as an int.
func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	}
	return 0, false
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/bborbe/errors"
)

// ParkEventDue is `park-event.py due --json`'s top level.
//
// ⚠️ **An object, not a bare list, and the script says why:** *"a list cannot say
// whether the store was read, so an unreadable store and an empty one would
// render identically."* `Store` is the field that carries that distinction, and
// collapsing it is how a missing store reports as a quiet fleet.
type ParkEventDue struct {
	// Store is `readable`, `absent`, or `unreadable`.
	Store string `json:"store"`
	// Reason names why the read resolved nothing, when it did.
	Reason string `json:"reason"`
	// Due is one record per watch whose re-check time has passed.
	Due []ParkEventWatch `json:"due"`
}

// ParkEventWatch is one due watch.
type ParkEventWatch struct {
	// Slug is the watch's own name.
	Slug string `json:"slug"`
	// Tasks maps session id → task name. `due` names the TASK because
	// `/supervisor:open --task "<name>"` is what resumes it; a bare session id
	// leaves the round with nothing to open.
	Tasks map[string]string `json:"tasks"`
	// Sessions are the parked members.
	Sessions []string `json:"sessions"`
	// Live is the liveness word per member session: `yes`, `no` or `unknown`.
	// `due --json` prints it beside every member (`live=yes|no|unknown`), and
	// `unknown` is never folded into `no`: only `no` authorises a resume.
	Live map[string]string `json:"live"`
}

// Liveness words `park-event due --json` prints per member session.
const (
	// ParkLiveYes — the member session is alive; its task must not be resumed.
	ParkLiveYes = "yes"
	// ParkLiveNo — the member session is proven gone; the only word that
	// authorises a resume.
	ParkLiveNo = "no"
	// ParkLiveUnknown — the probe could not decide, or the payload carried no
	// word for the member. Never authorises a resume.
	ParkLiveUnknown = "unknown"
)

// DueParkTask is one due task and the liveness word of the parked member
// sessions that carry it.
type DueParkTask struct {
	// Task is the task name the tick opens on resume.
	Task string
	// Live is the strongest liveness word across the watch members naming the
	// task: `yes` > `unknown` > `no`. `unknown` when no word was recorded.
	Live string
	// Watches are the due watches that carry this task, sorted by slug, one
	// entry per watch. A watch whose several member sessions name the task
	// appears once, with its lowest-sorted member session.
	Watches []DueParkWatchRef
}

// DueParkWatchRef names one due watch that carries a task and one of the
// watch's member sessions that named it.
//
// ⚠️ **A task can be carried by several watches** — several sessions parked on
// the same task — and a re-park is per watch record, so the tick needs each
// watch's own slug. The slug cannot be re-derived from the task name: it is a
// digest of the event description.
type DueParkWatchRef struct {
	// Slug is the watch's own name (`due --json`'s `slug`).
	Slug string
	// Session is a member session of that watch that names the task; the
	// re-park passes it as `--session`, so the watch's membership is unchanged.
	Session string
}

// DueTasks returns the distinct task names across every due watch, sorted.
//
// ⚠️ **Several sessions on one watch are still ONE act.** The script groups them
// into one record for that reason; iterating sessions instead would open the same
// task once per member.
//
// ⚠️ **Sorted, because `Tasks` is a map.** Go randomises map iteration, so an
// unsorted result would pick a different first task on every tick — the same
// watch would resume a different task each time, and the log would not be
// reproducible. The sort is what makes "the first due task" a stable answer.
func (d ParkEventDue) DueTasks() []string {
	rows := d.DueTaskRows()
	tasks := make([]string, 0, len(rows))
	for _, row := range rows {
		tasks = append(tasks, row.Task)
	}
	return tasks
}

// DueTaskRows returns every due task with the liveness word of its parked
// member sessions and the watches that carry it, sorted by task name.
//
// ⚠️ **A task carried by several watches takes the STRONGEST liveness word** —
// `yes` outranks `unknown` outranks `no` — so one live member withholds the
// resume even when another watch's member for the same task is dead. Folding
// any other way would let a dead duplicate authorise a resume of a task whose
// session is already live.
//
// ⚠️ **An absent or unrecognised word reads `unknown`, never `no`.** Only a
// positive `no` authorises a resume; folding a missing word into `no` is the
// liveness-contract violation that records a live session as abandoned.
//
// ⚠️ **Each watch's own slug rides along** (`Watches`), one entry per watch
// that carries the task: the tick re-parks every such watch on its own slug
// after the resume, and a slug cannot be re-derived from the task name.
func (d ParkEventDue) DueTaskRows() []DueParkTask {
	live := map[string]string{}
	watches := map[string][]DueParkWatchRef{}
	seen := map[string]struct{}{}
	for _, watch := range d.Due {
		members := map[string][]string{}
		for session, task := range watch.Tasks {
			if task == "" {
				continue
			}
			members[task] = append(members[task], session)
		}
		tasks := make([]string, 0, len(members))
		for task := range members {
			tasks = append(tasks, task)
		}
		sort.Strings(tasks)
		for _, task := range tasks {
			seen[task] = struct{}{}
			sessions := members[task]
			sort.Strings(sessions)
			watches[task] = append(watches[task], DueParkWatchRef{Slug: watch.Slug, Session: sessions[0]})
			for _, session := range sessions {
				live[task] = foldLiveness(live[task], watch.Live[session])
			}
		}
	}
	names := make([]string, 0, len(seen))
	for task := range seen {
		names = append(names, task)
	}
	sort.Strings(names)
	rows := make([]DueParkTask, 0, len(names))
	for _, task := range names {
		refs := watches[task]
		sort.Slice(refs, func(i, j int) bool { return refs[i].Slug < refs[j].Slug })
		rows = append(rows, DueParkTask{Task: task, Live: live[task], Watches: refs})
	}
	return rows
}

// foldLiveness merges one member's liveness word into a task's word with the
// precedence yes > unknown > no. An empty or unrecognised word is `unknown`.
func foldLiveness(acc, word string) string {
	if word != ParkLiveYes && word != ParkLiveNo && word != ParkLiveUnknown {
		word = ParkLiveUnknown
	}
	if acc == ParkLiveYes || word == ParkLiveYes {
		return ParkLiveYes
	}
	if acc == ParkLiveUnknown || word == ParkLiveUnknown {
		return ParkLiveUnknown
	}
	if acc == "" {
		return word
	}
	return acc
}

// NewParkEventDue builds the park-watch read over `park-event.py due --json`.
//
// ⚠️ **`store=absent` and `store=readable` with nothing due are different facts.**
// Absent means the directory does not exist; readable means the store was read
// and the negative is real. Both yield `due=false` here, because neither licenses
// an act — but an UNREADABLE store is an error, never a quiet tick.
func NewParkEventDue(run KeepaliveScriptRunner) func(ctx context.Context) ([]DueParkTask, error) {
	return func(ctx context.Context) ([]DueParkTask, error) {
		if run == nil {
			return nil, errors.New(ctx, "park-event read has no script runner")
		}
		output, code, err := run(ctx, "due", "--json")
		if err != nil {
			return nil, errors.Wrap(ctx, err, "park-event due failed")
		}
		if code != 0 {
			return nil, errors.Errorf(ctx, "park-event due exited %d", code)
		}
		var parsed ParkEventDue
		if unmarshalErr := json.Unmarshal([]byte(output), &parsed); unmarshalErr != nil {
			return nil, errors.Wrap(ctx, unmarshalErr, "park-event due printed unparseable JSON")
		}
		if parsed.Store == "unreadable" {
			// A store that could not be read is not a fleet with nothing parked.
			return nil, errors.Errorf(ctx, "park-event store unreadable: %s", parsed.Reason)
		}
		tasks := parsed.DueTaskRows()
		if len(tasks) == 0 {
			return nil, nil
		}
		// ⚠️ **Every due task, not just the first.** The caller skips a gated task
		// and acts on the next; returning only `tasks[0]` let a blocked head-of-line
		// task stall the whole leg for as long as its blocker stayed open.
		return tasks, nil
	}
}

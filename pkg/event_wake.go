// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"log"
	"maps"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

const (
	// EventWakeJobName is the `job=` value of the event wake's log lines.
	EventWakeJobName = "event-wake"
	// EventWakeInterval is how often the job looks at the watch store. Only a
	// probe cycle leaves the machine; the ticks in between retry a resume.
	EventWakeInterval = 15 * time.Second
	// eventWakeProbeInterval is the shortest time between two probe cycles, and so
	// between two probes of one watch.
	eventWakeProbeInterval = 2 * time.Minute
	// eventWakeCycleTimeout bounds one probe cycle.
	eventWakeCycleTimeout = 45 * time.Second
	// eventWakeFireTimeout bounds acting on one event.
	eventWakeFireTimeout = 30 * time.Second
	// eventWakeResumeWindow is how long after its event a watch is resumed by this
	// job. Later the keep-alive's own due scan still has it, on its slower tick.
	eventWakeResumeWindow = 10 * time.Minute
	// eventWakeMaxResumes is how many tasks one run opens, so a release that ends
	// many waits at once does not start all their sessions together.
	eventWakeMaxResumes = 3
	// eventWakeMaxRetryDelay caps the backoff between two resume attempts.
	eventWakeMaxRetryDelay = time.Minute
)

// EventWakeJob wakes a task whose park names a machine-checkable event as soon as
// that event happens, with its re-check instant still in the future.
//
// ⚠️ It is its own job because the keep-alive ticks every 15 minutes: a probe
// ahead of that tick's due scan could not wake a task within 5 minutes.
//
// It probes and it fires — moves the watch and the page to now — and then runs
// the ordinary due-park procedure over the fired watches, so an event wake passes
// the same terminal, blocker and live-session checks as a clock wake.
type EventWakeJob struct {
	// Deps is the watch store, its clock, vault-cli and the liveness probe.
	Deps *parkevent.Deps
	// Runner runs `gh`.
	Runner CommandRunner
	// VaultName resolves the vault the resume opens a task in.
	VaultName func(ctx context.Context, task string) (string, error)
	// Hold answers whether the operator holds a session. nil holds every watch.
	Hold KeepaliveHold
	// ClearChurn lifts the resume-churn hold of the woken rows.
	ClearChurn func(ctx context.Context, keys []string)
	// RefreshRows drops cached page rows, so the open reads the `defer_date` a
	// fire has just written instead of refusing the row as still parked.
	RefreshRows func()
	// ReleaseRows drops the row cache when a tick ends, so a wake tick's
	// full-vault row lists are not held until the next tick (the same ~40 MB
	// retention the keepalive's post-step releases). Optional.
	ReleaseRows func()
	// Due is the due-park procedure; its DueTasks is replaced by this job's own.
	Due *DueParkWatchProcedure
	// Logf writes the job's lines. nil means log.Printf.
	Logf func(line string)

	lastCycle   time.Time
	lastProbed  map[string]time.Time
	lastDefects string
	nextResume  time.Time
	retryDelay  time.Duration
}

// Run ticks until ctx is done.
func (j *EventWakeJob) Run(ctx context.Context) error {
	return RunTick(ctx, EventWakeInterval, j.Tick)
}

// Tick runs a probe cycle when one is due, then resumes what has fired.
func (j *EventWakeJob) Tick(ctx context.Context) {
	if j.ReleaseRows != nil {
		defer j.ReleaseRows()
	}
	watches := j.watches()
	now := j.Deps.Now()
	if now.Sub(j.lastCycle) >= eventWakeProbeInterval {
		j.lastCycle = now
		j.probeCycle(ctx, now, watches)
	}
	j.resumeFired(ctx)
}

// watches reads the store. A file or store that cannot be read is reported once
// per change and wakes nothing.
func (j *EventWakeJob) watches() []*parkevent.Watch {
	records, corrupt := j.Deps.Store.All()
	defects := strings.Join(corrupt, ",")
	if state, reason := j.Deps.Store.State(); state == parkevent.StoreUnreadable {
		defects = reason
	}
	if defects != j.lastDefects {
		j.lastDefects = defects
		if defects != "" {
			j.log("probe", "result", "hold", "reason", "unreadable watch: "+defects)
		}
	}
	return records
}

// probeCycle probes every armed watch once, the longest unprobed first, so a
// cycle that runs into its read cap or its timeout starts with the rest next time.
func (j *EventWakeJob) probeCycle(ctx context.Context, now time.Time, watches []*parkevent.Watch) {
	armed := j.armed(now, watches)
	if len(armed) == 0 {
		return
	}
	cycleCtx, cancel := context.WithTimeout(ctx, eventWakeCycleTimeout)
	defer cancel()
	reader := newEventWakeReader(j.Runner, j.Deps.VaultCLI)
	probed, fired, held := 0, 0, 0
	for _, watch := range armed {
		if cycleCtx.Err() != nil {
			break
		}
		occurrence, err := reader.Observe(cycleCtx, *watch.WakeOn)
		if stderrors.Is(err, errEventWakeReadCap) {
			// Not probed. A later watch may still be answered from this cycle's reads.
			continue
		}
		j.lastProbed[watch.Slug] = now
		probed++
		if err == nil && (occurrence == "" || occurrence == watch.FiredEvent) {
			continue
		}
		if err == nil {
			err = j.fire(ctx, watch, occurrence)
		}
		if err != nil {
			held++
			j.log("probe", "watch", watch.Slug, "wake_on", watch.WakeOn.Spec(),
				"result", "hold", "reason", oneLine(err.Error()))
			continue
		}
		fired++
		j.log("probe", "watch", watch.Slug, "wake_on", watch.WakeOn.Spec(),
			"result", "fired", "event", occurrence, "recheck_was", watch.RecheckAt)
	}
	j.log("cycle",
		"armed", strconv.Itoa(len(armed)),
		"probed", strconv.Itoa(probed),
		"github_calls", strconv.Itoa(reader.githubReads),
		"fired", strconv.Itoa(fired),
		"held", strconv.Itoa(held),
	)
}

// armed returns the watches to probe: a structured event, not fired yet, and a
// re-check still ahead. A watch without one never gets here.
func (j *EventWakeJob) armed(now time.Time, watches []*parkevent.Watch) []*parkevent.Watch {
	armed := make([]*parkevent.Watch, 0, len(watches))
	probed := make(map[string]time.Time, len(watches))
	for _, watch := range watches {
		if watch.WakeOn == nil || watch.FiredAt != "" || !parkevent.IsFuture(watch.RecheckAt, now) {
			continue
		}
		armed = append(armed, watch)
		probed[watch.Slug] = j.lastProbed[watch.Slug]
	}
	j.lastProbed = probed
	sort.SliceStable(armed, func(a, b int) bool {
		return probed[armed[a].Slug].Before(probed[armed[b].Slug])
	})
	return armed
}

// fire makes one watch due and lifts its rows' resume-churn hold.
func (j *EventWakeJob) fire(ctx context.Context, watch *parkevent.Watch, occurrence string) error {
	fireCtx, cancel := context.WithTimeout(ctx, eventWakeFireTimeout)
	defer cancel()
	pages, err := parkevent.Fire(fireCtx, j.Deps, parkevent.FireRequest{
		Watch:     watch,
		Event:     occurrence,
		VaultName: j.VaultName,
		Held:      j.sessionHeld,
	})
	if err != nil {
		return err
	}
	j.nextResume, j.retryDelay = time.Time{}, 0
	if j.ClearChurn != nil {
		keys := append([]string{}, watch.Sessions...)
		for _, page := range pages {
			row := FlaggedRow{Kind: "task", Vault: page.Vault, Name: page.Name}
			keys = append(keys, row.Key())
			if page.SessionID != "" {
				keys = append(keys, page.SessionID)
			}
		}
		j.ClearChurn(ctx, keys)
	}
	return nil
}

// sessionHeld refuses a session the operator holds, or whose hold is unreadable.
func (j *EventWakeJob) sessionHeld(ctx context.Context, sessionID string) error {
	if j.Hold == nil {
		return errors.New(ctx, "hold check is not configured")
	}
	state, err := j.Hold(ctx, sessionID)
	if err != nil {
		return errors.Wrap(ctx, err, "hold unknown")
	}
	switch state {
	case HoldNotHeld:
		return nil
	case HoldHeld:
		return errors.New(ctx, "held by the operator")
	default:
		return errors.New(ctx, "hold unknown")
	}
}

// resumeFired runs the due-park procedure over the fired watches. A refused open
// is retried with a growing delay until eventWakeResumeWindow has passed.
func (j *EventWakeJob) resumeFired(ctx context.Context) {
	now := j.Deps.Now()
	if j.Due == nil || now.Before(j.nextResume) || len(j.fired(now)) == 0 {
		return
	}
	j.retryDelay = min(max(2*j.retryDelay, EventWakeInterval), eventWakeMaxRetryDelay)
	j.nextResume = now.Add(j.retryDelay)
	procedure := *j.Due
	procedure.DueTasks = j.dueTasks
	procedure.MaxResumes = eventWakeMaxResumes
	effect, err := procedure.Run(ctx)
	if err == nil && effect.Result == KeepaliveResultNone {
		return
	}
	if err == nil && effect.Result == KeepaliveResultResumed {
		// More fired tasks than one run opens are waiting for the next tick.
		j.nextResume, j.retryDelay = time.Time{}, 0
	}
	j.logLine(effectLine(EventWakeJobName, procedure.Name(), effect, err))
}

// fired reads the watches whose event happened and whose task was not resumed yet.
func (j *EventWakeJob) fired(now time.Time) []*parkevent.Watch {
	records, _ := j.Deps.Store.All()
	fired := make([]*parkevent.Watch, 0, len(records))
	for _, watch := range records {
		at, awaiting := watch.AwaitingResume()
		if awaiting && now.Sub(at) < eventWakeResumeWindow {
			fired = append(fired, watch)
		}
	}
	return fired
}

// dueTasks is the due-park procedure's population: the tasks of the fired watches
// whose parked sessions are gone and not held. Only when there is one does it drop
// the cached rows, which every reader in the daemon shares. A session that is still live is
// left to the keep-alive's due scan, which re-parks it or resumes it later.
func (j *EventWakeJob) dueTasks(ctx context.Context) ([]DueParkTask, error) {
	due := ParkEventDue{Store: parkevent.StoreReadable}
	for _, watch := range j.fired(j.Deps.Now()) {
		entry := ParkEventWatch{
			Slug: watch.Slug, Tasks: maps.Clone(watch.Tasks), Sessions: watch.Sessions, Live: map[string]string{},
		}
		for _, session := range watch.Sessions {
			task := watch.Tasks[session]
			if err := j.sessionHeld(ctx, session); err != nil {
				j.log("resume", "id", task, "result", "hold", "reason", oneLine(err.Error()))
				maps.DeleteFunc(entry.Tasks, func(_, name string) bool { return name == task })
				continue
			}
			entry.Live[session] = j.Deps.Liveness(ctx, session)
		}
		due.Due = append(due.Due, entry)
	}
	rows := due.DueTaskRows()
	gone := make([]DueParkTask, 0, len(rows))
	for _, row := range rows {
		if row.Live != ParkLiveNo {
			j.log("resume", "id", row.Task, "result", "skipped", "reason", "live="+row.Live)
			continue
		}
		gone = append(gone, row)
	}
	if len(gone) > 0 && j.RefreshRows != nil {
		j.RefreshRows()
	}
	return gone, nil
}

func (j *EventWakeJob) log(action string, kv ...string) {
	j.logLine(JobLine(EventWakeJobName, action, kv...))
}

func (j *EventWakeJob) logLine(line string) {
	if j.Logf != nil {
		j.Logf(line)
		return
	}
	log.Printf("%s", line)
}

// oneLine keeps an error on the one log line its reader greps for.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

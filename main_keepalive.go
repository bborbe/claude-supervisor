// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/parkevent"
	"github.com/bborbe/claude-supervisor/pkg/parknudge"
	"github.com/bborbe/claude-supervisor/pkg/resolvefolders"
	"github.com/bborbe/claude-supervisor/pkg/sessionactivity"
	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
	"github.com/bborbe/claude-supervisor/pkg/stalledtabs"
)

// startTickJobs starts the launchd-replacement lifecycle jobs and the gated
// keepalive tick.
func startTickJobs(
	ctx context.Context,
	supervisor pkg.Supervisor,
	keepalive bool,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatReader,
	vaults pkg.VaultLister,
	tabs pkg.TabClient,
	surface *pkg.OpenSurface,
	stateDir string,
	now libtime.CurrentDateTimeGetter,
	attentionURL string,
	vaultProbeInterval time.Duration,
	clearChurn func(ctx context.Context, keys []string),
	finished *managerfleet.FinishedCloser,
) {
	// The topic tier's liveness probes answer from the in-process oracle, not
	// `liveness-oracle.py`. The sources are the daemon's own — the same registry,
	// heartbeat store, process table and transcript tree the `/liveness/oracle`
	// route reads — so one definition of liveness serves both.
	keepaliveOracleSources = pkg.OracleProbeSources{
		Registry:   pkg.NewSessionIdentityRegistry(""),
		Heartbeats: heartbeats,
		Records:    pkg.NewSessionRecordReader(attentionURL, nil),
		PS:         pkg.NewPsReader(pkg.OraclePsTimeout),
		Cluster:    pkg.NewClusterSource(pkg.ClusterHeartbeatDir(), pkg.ClusterReachabilityTTL, now),
		Transcript: pkg.NewTranscriptSource(pkg.DefaultProjectsDir(), now),
	}
	startLifecycleJobs(
		ctx, supervisor, now, registry, heartbeats, vaults, attentionURL, vaultProbeInterval, finished,
	)
	startKeepaliveIfEnabled(
		ctx, keepalive, registry, vaults, tabs, surface, stateDir, now, attentionURL, clearChurn,
	)
}

// keepaliveAssemblyRetry bounds the retry after a failed keepalive assembly.
//
// Assembly reads the configured vaults from vault-api. That read can be
// transiently slow right after a daemon start — measured 2026-12-08: failing from
// the 05:55:13 start until 08:25, then healthy again at 08:25/08:40 — so giving up
// on the first failure disables the whole keepalive leg (and the dead-worker
// resumer) for the daemon's entire lifetime, long after the read recovers.
const (
	keepaliveAssemblyRetryInitial = 15 * time.Second
	keepaliveAssemblyRetryMax     = 2 * time.Minute
)

// startKeepaliveIfEnabled assembles and starts the keepalive tick and the event
// wake when the -keepalive flag is set. Only the :18090 daemon sets it.
func startKeepaliveIfEnabled(
	ctx context.Context,
	enabled bool,
	registry pkg.SessionRegistry,
	vaults pkg.VaultLister,
	tabs pkg.TabClient,
	surface *pkg.OpenSurface,
	stateDir string,
	now libtime.CurrentDateTimeGetter,
	attentionURL string,
	clearChurn func(ctx context.Context, keys []string),
) {
	if !enabled {
		return
	}
	go func() {
		var wake *pkg.EventWakeJob
		job := keepaliveAssemblyAttempts(
			ctx,
			func() (*pkg.KeepaliveJob, error) {
				job, eventWake, err := newKeepaliveJob(
					ctx, registry, vaults, tabs, surface, stateDir, now, attentionURL, clearChurn,
				)
				wake = eventWake
				return job, err
			},
			waitOrDone,
		)
		if job != nil {
			startKeepaliveJob(ctx, job)
			startEventWakeJob(ctx, wake)
		}
	}()
}

// keepaliveAssemblyAttempts assembles the job, retrying with capped backoff
// until it succeeds or ctx ends. It returns nil when ctx ended first.
//
// The retry is the fix for the permanent-disable defect: one transient failure
// at startup must not cost the daemon its keepalive leg for good.
func keepaliveAssemblyAttempts(
	ctx context.Context,
	assemble func() (*pkg.KeepaliveJob, error),
	wait func(context.Context, time.Duration) bool,
) *pkg.KeepaliveJob {
	backoff := keepaliveAssemblyRetryInitial
	for {
		job, err := assemble()
		if err == nil {
			return job
		}
		log.Printf("WARNING: keepalive job assembly failed: %v — retrying in %s", err, backoff)
		if !wait(ctx, backoff) {
			return nil
		}
		backoff *= 2
		if backoff > keepaliveAssemblyRetryMax {
			backoff = keepaliveAssemblyRetryMax
		}
	}
}

// waitOrDone sleeps for d, returning false if ctx ended first.
func waitOrDone(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// startKeepaliveJob runs the keepalive tick as a background job, gated on the
// -keepalive flag by the caller. A nil job (empty state base) is a refusal, not a
// quiet tick.
func startKeepaliveJob(
	ctx context.Context,
	job *pkg.KeepaliveJob,
) {
	if job == nil {
		log.Printf("WARNING: keepalive job not started (empty state base)")
		return
	}
	go func() {
		if err := job.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("WARNING: keepalive job stopped: %v", err)
		}
	}()
}

// startEventWakeJob runs the event wake beside the keepalive tick.
func startEventWakeJob(ctx context.Context, job *pkg.EventWakeJob) {
	go func() {
		if err := job.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("WARNING: event wake job stopped: %v", err)
		}
	}()
}

// keepaliveFilteredVaults returns the configured vaults with `seibert-brogrammers`
// removed by NAME — the ONE list every per-vault leg shares.
func keepaliveFilteredVaults(ctx context.Context, vaults pkg.VaultLister) ([]pkg.Vault, error) {
	all, err := vaults.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]pkg.Vault, 0, len(all))
	for _, vault := range all {
		if vault.Name == "seibert-brogrammers" {
			continue
		}
		out = append(out, vault)
	}
	return out, nil
}

// keepaliveOpener builds the resume seam over the mounted open surface.
func keepaliveOpener(surface *pkg.OpenSurface) pkg.KeepaliveOpener {
	return func(ctx context.Context, row pkg.OpenRow) error {
		body, err := json.Marshal(pkg.OpenRequestBody{Rows: []pkg.OpenRow{row}})
		if err != nil {
			return errors.Wrap(ctx, err, "marshal open row failed")
		}
		// ⚠️ TICK mode, never `Serve`. The daemon has no caller session, and the
		// request path refuses an empty caller with `no-caller-session` — so every
		// keep-alive open was refused while the procedure still reported `resumed`.
		encoded, serveErr := surface.ServeTick(ctx, body)
		if serveErr != nil {
			return serveErr
		}
		var response pkg.OpenResponseBody
		if unmarshalErr := json.Unmarshal(encoded, &response); unmarshalErr != nil {
			return errors.Wrap(ctx, unmarshalErr, "decode open verdicts failed")
		}
		// Exactly one row was submitted, so exactly one verdict must come back. A
		// check written as "no refusal, so success" would also accept an EMPTY list.
		if len(response.Verdicts) != 1 {
			return errors.Errorf(ctx, "open of %s/%s returned %d verdicts, want 1", row.Vault, row.Name, len(response.Verdicts))
		}
		verdict := response.Verdicts[0]
		// A refusal is answered in the body, not as an error. Surface it so the
		// procedure logs `skipped reason=open-refused:<reason>` and never `resumed`.
		if verdict.Reason != "" {
			return &pkg.OpenRefusedError{Reason: verdict.Reason, Message: verdict.Message}
		}
		// ⚠️ "Not refused" is NOT "opened". `yours`, `live`, and a tick-mode `jump`
		// all return with an EMPTY reason and start no session, so a check on the
		// reason alone would log `resumed` for a row that never got one. Only
		// `resume` and `create` produce a session, and they must name it.
		switch verdict.Branch {
		case pkg.OpenBranchResume, pkg.OpenBranchCreate:
		default:
			return &pkg.OpenRefusedError{
				Reason:  "not-opened-" + verdict.Branch,
				Message: "the open decided " + verdict.Branch + ", which starts no session",
			}
		}
		if verdict.SessionID == "" {
			return &pkg.OpenRefusedError{
				Reason:  "not-opened-no-session",
				Message: "the open produced no session id",
			}
		}
		return nil
	}
}

// parkEventRunner is the in-process park-event port — no Python, no subprocess.
//
// A package VAR so a fixture can substitute a runner and assert the exact
// arguments a decide step hands it.
var parkEventRunner = func() pkg.KeepaliveScriptRunner {
	deps, err := parkevent.DefaultDeps(context.Background())
	if err != nil {
		return func(context.Context, ...string) (string, int, error) {
			return "", parkevent.ExitUsage, err
		}
	}
	// The daemon answers the due-watch liveness check in-process (the same
	// liveness-oracle CLI the binary runs) instead of spawning claude-wrapper
	// once per due watch; the test overrides keep the exec path.
	if strings.TrimSpace(os.Getenv("PARK_EVENT_LIVENESS")) == "" &&
		strings.TrimSpace(os.Getenv("CLAUDE_WRAPPER_BIN")) == "" {
		deps.Liveness = inProcessParkEventLiveness
	}
	return parkevent.ScriptRunner(deps)
}

// managerLivenessRunner is the in-process manager-liveness port. A package var
// so a fixture can substitute it.
var managerLivenessRunner = pkg.NewManagerLivenessScriptRunner

// resolveFoldersRunner is the in-process resolve-folders port — no Python, no
// subprocess. A package VAR so a fixture can substitute a runner and assert the
// folder a decide step receives.
var resolveFoldersRunner = func() pkg.KeepaliveScriptRunner {
	return resolvefolders.NewRunner(resolvefolders.DefaultDeps())
}

// keepaliveLister builds a lister over the filtered vaults for one kind.
func keepaliveLister(
	filtered []pkg.Vault,
	require, kind, cursorPath string,
	logf func(string),
) *pkg.KeepaliveLister {
	// `require` and folderFor are no longer consulted: the page source lists
	// through vault-api by KIND, which is the same vocabulary the endpoint uses,
	// so there is no folder to resolve. The parameter stays because the caller
	// still selects the folder and its absence is a real per-vault answer.
	_ = require
	return &pkg.KeepaliveLister{
		Source: pkg.NewKeepalivePageSource(
			filtered, kind, pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL), logf,
		),
		Cursor: pkg.NewKeepaliveCursorFile(cursorPath),
		Kind:   kind,
		Cap:    20,
	}
}

// newKeepaliveJob assembles the seven procedures and the two pre-steps, plus the
// event wake, which shares the resume path but runs on its own faster tick.
func newKeepaliveJob(
	ctx context.Context,
	registry pkg.SessionRegistry,
	vaults pkg.VaultLister,
	tabs pkg.TabClient,
	surface *pkg.OpenSurface,
	stateDir string,
	now libtime.CurrentDateTimeGetter,
	attentionURL string,
	clearChurn func(ctx context.Context, keys []string),
) (*pkg.KeepaliveJob, *pkg.EventWakeJob, error) {
	sessionsDir, _, err := pkg.StateDirs(stateDir)
	if err != nil {
		return nil, nil, errors.Wrap(ctx, err, "resolve state dirs failed")
	}
	base := filepath.Dir(sessionsDir)
	if strings.TrimSpace(base) == "" || base == "." {
		return nil, nil, errors.New(ctx, "keepalive state base is empty — refusing a cwd-relative state path")
	}
	filtered, err := keepaliveFilteredVaults(ctx, vaults)
	if err != nil {
		return nil, nil, errors.Wrap(ctx, err, "list vaults failed")
	}
	logf := func(line string) { log.Printf("%s", line) }

	store := pkg.NewPendingRecordDir(filepath.Join(base, "pending-records"))
	topicLister := keepaliveLister(filtered, "topics_dir", pkg.KeepaliveKindTopic,
		filepath.Join(base, "keepalive-cursor-topics.json"), logf)
	taskLister := keepaliveLister(filtered, "tasks_dir", pkg.KeepaliveKindTask,
		filepath.Join(base, "keepalive-cursor-tasks.json"), logf)
	paneResolver := newPaneResolver(registry)
	act := pkg.NewKeepaliveAct(
		keepaliveOpener(surface),
		pkg.NewKeepalivePaneSender(tabs, paneResolver, now),
		nil, // the no-kill tripwire is never called in production
		func(sessionID string) string { return "/supervisor:restart " + sessionID },
	)
	hold := pkg.NewKeepaliveHold(sessionholds.DefaultDeps())
	claim := pkg.NewTopicKeepaliveClaim()
	// One vault-api row cache per tick, reset by the first pre-step: the seven
	// procedures all read the same vault's task rows, and without sharing one
	// listing each was a fresh whole-vault download and JSON decode.
	keepaliveVaultAPI := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	rowCache := newKeepaliveRowCache(keepaliveVaultAPI)

	parkDeps, err := parkevent.DefaultDeps(ctx)
	if err != nil {
		return nil, nil, errors.Wrap(ctx, err, "resolve park-event store failed")
	}
	// Held by both users of the due-park procedure, so one watch is never resumed
	// by the two goroutines at once.
	duePark := &sync.Mutex{}
	wake := newEventWakeJob(eventWakeParams{
		deps: parkDeps, filtered: filtered, registry: registry, act: act, hold: hold, now: now,
		vaultAPI: keepaliveVaultAPI, guard: duePark, clearChurn: clearChurn, logf: logf,
	})

	procedures := newKeepaliveProcedures(
		filtered, registry, base, topicLister, taskLister, act, hold, claim, store,
		tabs, paneResolver, now, logf, keepaliveVaultAPI, rowCache, attentionURL,
		duePark,
	)

	return &pkg.KeepaliveJob{
		PreSteps: []func(context.Context) error{
			func(ctx context.Context) error {
				rowCache.Reset()
				// One oracle snapshot per tick: every procedure's candidate
				// selection reads it instead of re-reading the registry, process
				// table, transcript tree and heartbeat store per session. An act
				// re-checks its one session fresh before acting.
				keepaliveOracleSnapshot.Set(pkg.SnapshotOracleProbes(ctx, keepaliveOracleSources))
				return nil
			},
			newPendingDrain(registry, store, now),
			newRestartDeferralDrain(act, store, now, logf),
		},
		Procedures: procedures,
		// Drop the tick's row lists when the tick ends instead of holding them
		// until the next tick's pre-step (v0.599.0 inuse heap: 81.63 MB under
		// keepaliveRowCache.ListVault).
		PostSteps: []func(context.Context) error{
			func(context.Context) error {
				rowCache.Reset()
				return nil
			},
		},
		Logf: logf,
	}, wake, nil
}

// eventWakeParams is what newEventWakeJob wires together.
type eventWakeParams struct {
	deps       *parkevent.Deps
	filtered   []pkg.Vault
	registry   pkg.SessionRegistry
	act        func(context.Context, string, pkg.LapsedManagerDecision) error
	hold       pkg.KeepaliveHold
	now        libtime.CurrentDateTimeGetter
	vaultAPI   pkg.HTTPVaultAPIClient
	guard      sync.Locker
	clearChurn func(ctx context.Context, keys []string)
	logf       func(string)
}

// newEventWakeJob wires the event wake over the same store, vault index and open
// path the keepalive's due-park procedure uses.
//
// ⚠️ It has its own row cache: the keepalive's is reset by the keepalive tick, and
// this job must re-read the rows right after it has moved a `defer_date`.
func newEventWakeJob(params eventWakeParams) *pkg.EventWakeJob {
	rowCache := newKeepaliveRowCache(params.vaultAPI)
	return &pkg.EventWakeJob{
		Deps:   params.deps,
		Runner: pkg.ExecCommandRunner{},
		// Not through rowCache: it is dropped only before a resume, so a lookup
		// here could answer from rows older than the park.
		VaultName:  dueParkVaultName(params.vaultAPI, params.filtered),
		Hold:       params.hold,
		ClearChurn: params.clearChurn,
		RefreshRows: func() {
			pkg.RefreshVaultReads()
			rowCache.Reset()
		},
		ReleaseRows: rowCache.Reset,
		Due: newDueParkWatchProcedure(
			params.filtered, params.registry, params.act, params.now, params.vaultAPI, rowCache, params.guard,
		),
		Logf: params.logf,
	}
}

// newDueParkWatchProcedure wires the due-park procedure for one of its callers.
func newDueParkWatchProcedure(
	filtered []pkg.Vault,
	registry pkg.SessionRegistry,
	act func(context.Context, string, pkg.LapsedManagerDecision) error,
	now libtime.CurrentDateTimeGetter,
	keepaliveVaultAPI pkg.HTTPVaultAPIClient,
	rowCache *keepaliveRowCache,
	guard sync.Locker,
) *pkg.DueParkWatchProcedure {
	return &pkg.DueParkWatchProcedure{
		Guard:    guard,
		DueTasks: pkg.NewParkEventDue(parkEventRunner()),
		// The same index the flagged tick reads: a `blocked_by` row must be
		// skipped on the same rule in both legs, or the keep-alive re-spawns a
		// row the tick has already refused as `blocked`.
		//
		// ⚠️ ONE load per run answers every due row. The per-row readers listed
		// the whole vault 3× per due row (status: tasks; blockers: tasks +
		// goals), so a run with ~20 due watches allocated 2 579 MB — the
		// daemon's largest single allocator (2026-12-12).
		Index: func(ctx context.Context) (pkg.DueParkIndex, error) {
			return pkg.LoadDueParkIndex(ctx, keepaliveVaultAPI)
		},
		Logf: func(format string, args ...any) { log.Printf(format, args...) },
		// A due watch whose task is already terminal must be released, not
		// retried: the open endpoint refuses it, and a refused resume aborts the
		// whole scan (head-of-line).
		Release: pkg.NewParkEventRelease(parkEventRunner()),
		// A resumed watch is re-armed on its own slug so it leaves the due
		// set until its new re-check instant. Without this the resume
		// consumes nothing and the same watch fires every tick.
		Repark: pkg.NewParkEventRepark(
			parkEventRunner(),
			dueParkRecheck(now),
			dueParkVaultName(rowCache, filtered),
		),
		Resume: newDueParkResume(rowCache, filtered, act),
		// A detached dtach-held session is alive with no pane to resume
		// into: the watch is re-parked once with reason=detached instead of
		// skipping every tick with reason=live forever.
		Detached: newDetachedSessionChecker(registry),
	}
}

// newRestartDeferralDrain is the pre-step that re-attempts a restart whose pane
// composer was busy when the act first ran. It is a PreStep, not a procedure,
// because the deferral is work owed from a PRIOR tick — the same shape as the
// pending-resume drain beside it. A successful re-attempt logs
// `action=drain-pending result=restarted id=<uuid>`.
func newRestartDeferralDrain(
	act func(context.Context, string, pkg.LapsedManagerDecision) error,
	store pkg.PendingRecordStore,
	now libtime.CurrentDateTimeGetter,
	logf func(string),
) func(context.Context) error {
	return func(ctx context.Context) error {
		restart := func(ctx context.Context, pending pkg.PendingRecord) error {
			if err := refuseFinishedRestart(ctx, pending); err != nil {
				return err
			}
			return act(ctx, "restart", pkg.LapsedManagerDecision{
				Verdict:   "restart",
				SessionID: pending.SessionID,
				VaultPath: pending.Vault,
				Name:      pending.Task,
				Branch:    pending.Branch,
			})
		}
		_, err := pkg.DrainRestartDeferrals(ctx, store, restart, pkg.DefaultPendingRecordMaxAge, now, logf)
		return err
	}
}

// refuseFinishedRestart refuses a deferred restart whose page finished while the
// restart waited. The deferral was decided on an earlier tick, so the decider's own
// status check does not cover it.
//
// A page that cannot be read is an error, which keeps the record for the next tick;
// a page that no longer resolves is not finished and is left to the act.
func refuseFinishedRestart(ctx context.Context, pending pkg.PendingRecord) error {
	if pending.Task == "" || (pending.Branch != "goal" && pending.Branch != "topic") {
		return nil
	}
	row, found, _, err := newTopicKeepaliveDecide(
		pending.Vault, pending.Task, pending.Branch, "",
	).Row(ctx)
	if err != nil {
		return errors.Wrapf(ctx, err, "read page of deferred restart %s failed", pending.SessionID)
	}
	if !found || !pkg.IsFinishedPageStatus(row.Status) {
		return nil
	}
	return &pkg.OpenRefusedError{
		Reason:  pkg.OpenReasonPageFinished,
		Message: pending.Task + " is " + row.Status,
	}
}

// newKeepaliveProcedures wires the seven keep-alive procedures.
func newKeepaliveProcedures(
	filtered []pkg.Vault,
	registry pkg.SessionRegistry,
	base string,
	topicLister, taskLister *pkg.KeepaliveLister,
	act func(context.Context, string, pkg.LapsedManagerDecision) error,
	hold pkg.KeepaliveHold,
	claim pkg.KeepaliveClaim,
	store pkg.PendingRecordStore,
	tabs pkg.TabClient,
	paneResolver func(string) (string, bool),
	now libtime.CurrentDateTimeGetter,
	logf func(string),
	keepaliveVaultAPI pkg.HTTPVaultAPIClient,
	rowCache *keepaliveRowCache,
	attentionURL string,
	duePark sync.Locker,
) []pkg.KeepaliveProcedure {
	// parkNudgeAnchor is the `sid → anchored task` join the park-nudge anchor gate
	// needs: without it the nudge text carries the `<your anchored task>`
	// placeholder and a session no task claims would still be nudged.
	// The names are deduped and normalised the same way the reaper does: two
	// families may serve the same vault, and a repeated or empty name would make
	// the resolver list the same vault twice per tick or fail outright — which
	// silently suppresses every park nudge for those sessions.
	vaultNames := make([]string, 0, len(filtered))
	seenVault := map[string]bool{}
	for _, v := range filtered {
		name := vaultNameOf(v.Name, v.Path)
		if name == "" || seenVault[name] {
			continue
		}
		seenVault[name] = true
		vaultNames = append(vaultNames, name)
	}
	// Every vault-row read below goes through rowCache, so the tick lists each
	// vault once; keepaliveVaultAPI itself remains only for the due-park index's
	// all-vaults ListAll, which is a different read.
	parkNudgeAnchor := pkg.NewVaultAPIAnchoredTaskResolver(rowCache, vaultNames)
	holdDeps := sessionholds.DefaultDeps()
	return []pkg.KeepaliveProcedure{
		// The tick's own reading of the hold store: it probes the store, then
		// auto-releases holds on sessions whose anchored task is terminal or whose
		// session is gone from the registry. On a quiet tick it reports `result=none`.
		&pkg.SessionHoldsProcedure{
			Probe: func(ctx context.Context) error {
				return sessionholds.Probe(ctx, holdDeps)
			},
			AutoRelease: newSessionHoldAutoRelease(filtered, rowCache, holdDeps, logf),
			Logf:        func(format string, args ...any) { log.Printf(format, args...) },
		},
		&pkg.LapsedManagerProcedure{
			Action:  "lapsed-topic-manager",
			Decide:  newManagerDecide(topicLister, filtered, "topic", logf),
			Claim:   claim,
			Hold:    hold,
			Act:     act,
			Fresh:   newTopicKeepaliveSessionProbe(),
			Pending: store,
			Now:     now,
		},
		// ⚠️ `topicless-goal-manager` is RETIRED and deliberately absent
		// (operator decision 2026-11-26). Its script
		// (`topicless-goal-keepalive.py`) is a refusing stub upstream since
		// 2026-11-24 — the goal-manager tier was merged into the topic tier —
		// so it exited 1 on every invocation and the tick logged
		// `result=error` 155 times. A wired procedure that can only error is
		// noise in the tick's own contract, which says every line names what
		// happened and to which session. Re-adding it requires re-adding a
		// script that can decide something, not just this block.
		&pkg.DeadWorkerProcedure{
			Decisions: newWorkerDecisions(taskLister, filtered, rowCache, logf),
			Claim:     claim,
			Hold:      hold,
			Act:       act,
			Fresh:     newTopicKeepaliveSessionProbe(),
			Pending:   store,
			Now:       now,
			Logf:      func(format string, args ...any) { log.Printf(format, args...) },
		},
		&pkg.DecisionParkedWorkerProcedure{
			Decide:  newDecisionParkDecide(filtered, base, now, rowCache),
			Act:     act,
			Fresh:   newTopicKeepaliveSessionProbe(),
			Pending: store,
			Now:     now,
		},
		newDueParkWatchProcedure(filtered, registry, act, now, keepaliveVaultAPI, rowCache, duePark),
		&pkg.ParkNudgeProcedure{
			Nudges: newParkNudges(filtered, parkNudgeAnchor, now),
			Send:   pkg.NewKeepalivePaneSender(tabs, paneResolver, now),
		},
		&pkg.StoodDownCloseProcedure{
			Marker: newStoodDownMarker(registry, rowCache, filtered),
		},
		&pkg.StalledTabsProcedure{
			Rows: newStalledTabRows(
				stalledtabs.NewRunner(newStalledTabDeps(rowCache, filtered)),
				rowCache, filtered,
			),
			Withdraw: newStalledTabWithdrawer(attentionURL, registry, rowCache, filtered, logf),
		},
	}
}

// newSessionHoldAutoRelease builds the keepalive tick's auto-release sweep.
//
// It reads the registry's live sessions and the task rows of every filtered
// vault once per run, then releases only the holds the classifier accepts. A
// vault-api failure skips the sweep and keeps every hold (fail closed) without
// erroring the tick; a registry failure keeps the unknown-session rule off and
// still releases only holds whose anchored task is known terminal.
func newSessionHoldAutoRelease(
	filtered []pkg.Vault,
	rowCache *keepaliveRowCache,
	deps sessionholds.Deps,
	logf func(string),
) func(ctx context.Context) ([]sessionholds.Released, error) {
	return func(ctx context.Context) ([]sessionholds.Released, error) {
		live, err := sessionholds.LiveSessions(ctx, deps)
		if err != nil {
			logf(fmt.Sprintf(
				"session-holds: auto-release registry read failed (keeping unknown-session holds): %v",
				err,
			))
			live = nil
		}
		statuses, err := sessionTaskStatuses(ctx, filtered, rowCache)
		if err != nil {
			logf(fmt.Sprintf(
				"session-holds: auto-release skipped (vault-api unavailable, keeping all holds): %v",
				err,
			))
			return nil, nil
		}
		return sessionholds.AutoRelease(ctx, deps, func(sessionID string) (bool, string) {
			decision := sessionholds.ClassifyHold(sessionID, live, statuses)
			return decision.Release, decision.Reason
		})
	}
}

// sessionTaskStatuses maps every task's recorded claude_session_id to its
// status, reading each filtered vault's task rows through the tick's shared row
// cache. A non-terminal row wins over a terminal one when two tasks claim the
// same session id, so the sweep fails closed and keeps the hold.
func sessionTaskStatuses(
	ctx context.Context,
	filtered []pkg.Vault,
	rowCache *keepaliveRowCache,
) (map[string]string, error) {
	if rowCache == nil {
		return nil, errors.New(ctx, "keepalive row cache is nil")
	}
	statuses := map[string]string{}
	seenVault := map[string]bool{}
	for _, v := range filtered {
		name := vaultNameOf(v.Name, v.Path)
		if name == "" || seenVault[name] {
			continue
		}
		seenVault[name] = true
		rows, err := rowCache.ListVault(ctx, "task", name)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "list task rows for vault %s failed", name)
		}
		for _, row := range rows {
			if row.SessionID == "" {
				continue
			}
			if existing, present := statuses[row.SessionID]; present &&
				!sessionholds.IsTerminalTaskStatus(existing) {
				continue
			}
			statuses[row.SessionID] = row.Status
		}
	}
	return statuses, nil
}

// newPaneResolver resolves a session id to its pane via the registry pid.
func newPaneResolver(registry pkg.SessionRegistry) func(sessionID string) (string, bool) {
	joiner := pkg.NewWeztermPaneJoiner("")
	return func(sessionID string) (string, bool) {
		ctx := context.Background()
		entries, err := registry.Live(ctx)
		if err != nil {
			return "", false
		}
		pid := 0
		for _, entry := range entries {
			if entry.SessionID == sessionID {
				pid = entry.PID
				break
			}
		}
		if pid == 0 {
			return "", false
		}
		panes, err := joiner.PanesForPIDs(ctx, []int{pid})
		if err != nil {
			return "", false
		}
		pane, ok := panes[pid]
		return pane, ok
	}
}

// newDetachedSessionChecker reports which of sessionIDs are live dtach-held
// sessions with no attach client: the registry pid is dtach-wrapped (its socket
// resolves through its parent dtach server) and no process attaches to that
// socket. The registry and the process table are read ONCE for the whole batch.
func newDetachedSessionChecker(
	registry pkg.SessionRegistry,
) func(ctx context.Context, sessionIDs []string) map[string]bool {
	return func(ctx context.Context, sessionIDs []string) map[string]bool {
		detached := map[string]bool{}
		if len(sessionIDs) == 0 {
			return detached
		}
		entries, err := registry.Live(ctx)
		if err != nil {
			return detached
		}
		snap, err := pkg.ReadDtachSnapshot(ctx)
		if err != nil {
			return detached
		}
		pidByID := make(map[string]int, len(entries))
		for _, entry := range entries {
			pidByID[entry.SessionID] = entry.PID
		}
		for _, sessionID := range sessionIDs {
			pid := pidByID[sessionID]
			if pid == 0 {
				continue
			}
			socket := snap.SocketForPID(pid)
			if socket != "" && snap.ClientTTYForSocket(socket) == "" {
				detached[sessionID] = true
			}
		}
		return detached
	}
}

// newPendingDrain records pending resumes on a later tick, dispatching on Kind.
func newPendingDrain(
	registry pkg.SessionRegistry,
	store pkg.PendingRecordStore,
	now libtime.CurrentDateTimeGetter,
) func(context.Context) error {
	live := func(ctx context.Context, sessionID string) (bool, error) {
		entries, err := registry.Live(ctx)
		if err != nil {
			return false, errors.Wrapf(ctx, err, "read live registry failed")
		}
		for _, entry := range entries {
			if entry.SessionID == sessionID {
				return true, nil
			}
		}
		return false, nil
	}
	record := func(ctx context.Context, pending pkg.PendingRecord) error {
		switch pending.Kind {
		case "manager":
			// ⚠️ A record written by v0.87.4 or earlier carries NO vault and NO
			// subject — the old adapter passed only the session id. Re-recording it
			// would fail every drain pass and, because the drain returns on the first
			// error, block every entry behind it until the 45-minute max age. Drop it
			// instead: its cap cannot arm, and one un-armed legacy resume is better
			// than a wedged drain.
			if pending.Vault == "" || pending.Task == "" {
				return nil
			}
			return pkg.NewTopicKeepaliveRecordResume(newTopicKeepaliveSessionProbe())(
				ctx, pending.Vault, pending.Task, pending.Branch, pending.SessionID,
			)
		case "worker":
			client := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
			return pkg.RecordWorkerResume(
				ctx, pending.Vault, pending.Task, pending.SessionID,
				newTopicKeepaliveSessionProbe(),
				pkg.NewWorkerKeepaliveVaultAPIPageProbe(
					client, pkg.NewVaultAPILister(client), pending.Vault, pending.Dir, pending.Task,
				),
				now.Now().Time(),
			)
		case "decision-park":
			if pending.VaultPath == "" {
				// A record written before VaultPath existed (the old adapter set only
				// Vault) cannot key the resume store — `vaultStoreName("")` would arm
				// the cap in the daemon cwd's basename. Drop it, like the legacy
				// `manager` case; the record expires at 45 min anyway.
				return nil
			}
			if recordErr := pkg.RecordDecisionPark(ctx, pending.VaultPath, pending.Task, pending.SessionID, now.Now().Time()); recordErr != nil {
				return errors.Wrapf(ctx, recordErr, "decision-park record %s failed", pending.SessionID)
			}
			return nil
		default:
			return errors.Errorf(ctx, "unknown pending-record kind %q", pending.Kind)
		}
	}
	return func(ctx context.Context) error {
		_, _, err := pkg.DrainPendingRecords(ctx, store, live, record, pkg.DefaultPendingRecordMaxAge, now)
		return err
	}
}

// keepaliveVaultPath resolves a vault NAME — what the page refs carry, because
// the open surface validates a row against the configured vault NAMES — to its
// configured PATH.
//
// ⚠️ Every keep-alive reader takes the vault DIRECTORY: the still-Python
// `topic-keepalive.py` does `os.path.abspath(os.path.expanduser(--vault))`, and
// the native worker decider joins it with `25 Tasks`. So a bare name resolves
// against the daemon's own cwd, the directory does not exist, and every decision
// comes back `cannot-tell` — measured 2026-11-24: 364 `lapsed-topic-manager` and
// 363 `dead-worker` lines, every one `cannot-tell`, so the tick had never acted
// on a manager or a worker. Passing the name where a path is wanted fails
// silently, which is the whole defect class.
//
// A name that is not configured is returned unchanged rather than dropped: the
// reader then reports its own `cannot-tell`, which is visible, where an empty
// argument would be a different failure the caller could not read.
func keepaliveVaultPath(vaults []pkg.Vault, name string) string {
	for _, vault := range vaults {
		if vault.Name == name {
			return vault.Path
		}
	}
	return name
}

// keepaliveVaultByName resolves a vault NAME — what the page refs carry — to its
// configured entry, so a decide step can resolve a folder for it.
func keepaliveVaultByName(vaults []pkg.Vault, name string) (pkg.Vault, bool) {
	for _, vault := range vaults {
		if vault.Name == name {
			return vault, true
		}
	}
	return pkg.Vault{}, false
}

// topicKeepaliveFolderKey maps a decide branch to the `resolve-folders.py` key that
// names the folder its decider reads.
func topicKeepaliveFolderKey(branch string) string {
	if branch == "topic" {
		return "topics_dir"
	}
	return "goals_dir"
}

// keepaliveResolvedFolder resolves one vault's folder through `folderFor`.
//
// A vault that is not configured, or a resolve failure, returns "" — the caller
// then passes no override and the script reports its own `cannot-tell`, which is
// visible, where an empty argument would be a different failure the caller could
// not read.
func keepaliveResolvedFolder(
	ctx context.Context,
	folderFor pkg.KeepaliveFolderFor,
	vaults []pkg.Vault,
	vaultName, action string,
) string {
	vault, ok := keepaliveVaultByName(vaults, vaultName)
	if !ok {
		return ""
	}
	resolved, err := folderFor(ctx, vault)
	if err != nil {
		log.Printf("%s: resolve folder for %s failed: %v", action, vaultName, err)
		return ""
	}
	return resolved
}

// keepaliveFolderLabel is the BARE folder name of a resolved folder, so a log
// reader sees which folder was forwarded rather than a path prefix. The scripts
// receive the absolute path.
func keepaliveFolderLabel(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Base(dir)
}

// logDecideLine emits the per-page diagnostic that makes a decide step's forwarded
// folder attributable.
//
// ⚠️ It carries NO `result=` word on purpose. `job=keepalive action=<procedure>
// result=<effect>` is the tick's outcome contract — one line per procedure — and a
// per-page line wearing that shape would be counted as an outcome by anything
// measuring the tick's own log.
func logDecideLine(logf func(string), action, vaultName, task, dir string, extra ...string) {
	if logf == nil {
		return
	}
	kv := append([]string{"vault", vaultName, "task", task, "dir", keepaliveFolderLabel(dir)}, extra...)
	logf(pkg.JobLine(pkg.KeepaliveJobName, action, kv...))
}

// newManagerDecide returns the first topic page's keepalive verdict.
func newManagerDecide(lister *pkg.KeepaliveLister, vaults []pkg.Vault, branch string, logf func(string)) func(context.Context) (pkg.LapsedManagerDecision, error) {
	folderFor := pkg.NewKeepaliveFolderFor(resolveFoldersRunner(), topicKeepaliveFolderKey(branch))
	return func(ctx context.Context) (pkg.LapsedManagerDecision, error) {
		refs, err := lister.Select(ctx)
		if err != nil {
			return pkg.LapsedManagerDecision{}, err
		}
		if len(refs) == 0 {
			return pkg.LapsedManagerDecision{Verdict: "leave"}, nil
		}
		ref := refs[0]
		vaultPath := keepaliveVaultPath(vaults, ref.Vault)
		dir := keepaliveResolvedFolder(ctx, folderFor, vaults, ref.Vault, "topic-decide")
		logDecideLine(logf, "topic-decide", ref.Vault, ref.Name, dir)
		decision, decideErr := newTopicKeepaliveDecide(vaultPath, ref.Name, branch, dir).Decide(ctx)
		if decideErr != nil {
			return pkg.LapsedManagerDecision{}, decideErr
		}
		// ⚠️ ADVANCE, or this leg examines the same page for the life of the
		// daemon. `Select` rotates from a persisted cursor, but `Advance` was
		// never called from anywhere in production: the cursor file did not
		// exist on 2026-11-24, so every tick loaded an EMPTY map and
		// `RotatePages` started at index 0 again — measured 11:23, 11:38 and
		// 11:53 all evaluating the same topic, one manager decision per tick
		// for the whole fleet. Advancing on the evaluated page (whatever its
		// verdict) is what makes the rotation real; a failure here is reported
		// rather than swallowed, because a silently unadvanced cursor is the
		// defect this call exists to remove.
		if advanceErr := lister.Advance(ctx, map[string]string{ref.Vault: ref.Name}); advanceErr != nil {
			return pkg.LapsedManagerDecision{}, advanceErr
		}
		return pkg.LapsedManagerDecision{
			Verdict:   decision.Verdict,
			SessionID: decision.SessionID,
			Vault:     ref.Vault,
			VaultPath: vaultPath,
			Name:      ref.Name,
			Branch:    branch,
		}, nil
	}
}

// newTopicKeepaliveSessionProbe builds the liveness instrument the topic tier's
// decision and its later-tick record both read. A package var so a fixture can
// substitute a verdict without a live fleet.
// keepaliveOracleSources is set once in startTickJobs, which is the only place
// the daemon's registry, heartbeat store and clock are all in scope.
var keepaliveOracleSources pkg.OracleProbeSources

var newTopicKeepaliveSessionProbe = func() pkg.SessionLivenessProbe {
	return pkg.NewInProcessSessionLivenessProbe(keepaliveOracleSources)
}

// keepaliveOracleSnapshotHolder holds the current tick's oracle snapshot,
// refreshed by the tick's first pre-step. Candidate selection reads it; an act
// re-checks the one session fresh through newTopicKeepaliveSessionProbe.
type keepaliveOracleSnapshotHolder struct {
	mu   sync.RWMutex
	snap *pkg.OracleProbeSnapshot
	at   time.Time
}

// Set replaces the current tick's snapshot.
func (h *keepaliveOracleSnapshotHolder) Set(snap *pkg.OracleProbeSnapshot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.snap = snap
	h.at = time.Now()
}

// Get returns the current tick's snapshot, or nil outside a tick.
func (h *keepaliveOracleSnapshotHolder) Get() *pkg.OracleProbeSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.snap
}

// GetFresh returns the current tick's snapshot only while it is younger than
// maxAge. A tick's procedures run within seconds of the pre-step that builds
// the snapshot; a caller outside that window (the event-wake leg runs the
// due-park procedure between ticks) reads a fresh gather instead of the
// snapshot a previous tick left behind.
func (h *keepaliveOracleSnapshotHolder) GetFresh(maxAge time.Duration) *pkg.OracleProbeSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.snap == nil || time.Since(h.at) > maxAge {
		return nil
	}
	return h.snap
}

var keepaliveOracleSnapshot keepaliveOracleSnapshotHolder

// newKeepaliveDecisionProbe answers candidate liveness from the tick's oracle
// snapshot when one is set, falling back to a live read outside a tick.
var newKeepaliveDecisionProbe = func() pkg.SessionLivenessProbe {
	if snap := keepaliveOracleSnapshot.Get(); snap != nil {
		return pkg.NewInProcessSnapshotSessionLivenessProbe(snap)
	}
	return pkg.NewInProcessSessionLivenessProbe(keepaliveOracleSources)
}

// newTopicKeepaliveDecide builds the Go decider for one subject. A package var so
// a fixture can substitute the decision without a vault on disk.
//
// The resolved `dir` argument is unused: the row probe lists the whole vault for
// the branch's kind and matches the subject by title, so a page in any folder is
// found without a directory hint.
var newTopicKeepaliveDecide = func(vaultPath, subject, branch, _ string) *pkg.TopicKeepaliveDecider {
	client := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	decider := pkg.NewTopicKeepaliveDecider(
		vaultPath, subject, branch,
		newKeepaliveDecisionProbe(),
		pkg.NewLoopStateProbe(pkg.NewInProcessManagerLiveness()),
		pkg.NewInProcessLiveSessionNamesProbeDefault(),
	)
	decider.Row = pkg.NewTopicKeepaliveVaultAPIRowProbe(
		client, pkg.NewVaultAPILister(client), vaultPath, subject, branch,
	)
	return decider
}

// newWorkerDecide builds the decider for one task page. A package var so a
// fixture can substitute or inspect the decider without a vault on disk.
var newWorkerDecide = func(
	vaultPath, task, dir string,
	session pkg.SessionLivenessProbe,
	owner pkg.OwnerContext,
) *pkg.WorkerKeepaliveDecider {
	client := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	decider := pkg.NewWorkerKeepaliveDecider(vaultPath, task, session, owner)
	decider.Page = pkg.NewWorkerKeepaliveVaultAPIPageProbe(
		client, pkg.NewVaultAPILister(client), vaultPath, dir, task,
	)
	return decider
}

// newWorkerDecisions decides each task page with the native Go decider
// (`pkg.WorkerKeepaliveDecider`), replacing the former script exec.
func newWorkerDecisions(
	lister *pkg.KeepaliveLister,
	vaults []pkg.Vault,
	rows pkg.VaultTaskRows,
	logf func(string),
) func(context.Context) ([]pkg.DeadWorkerDecision, error) {
	// ⚠️ Only the TASKS folder is resolved: the decider's ownership walk reads each
	// subject's own page and loop state, never a goal page directly, so a vault
	// that keeps its goals in `23 Goals` needs no `--goals-dir` equivalent here.
	tasksFolderFor := pkg.NewKeepaliveFolderFor(resolveFoldersRunner(), "tasks_dir")
	return func(ctx context.Context) ([]pkg.DeadWorkerDecision, error) {
		refs, err := lister.Select(ctx)
		if err != nil {
			return nil, err
		}
		// One topic scan per vault per tick — not per row.
		topicOf := make(map[string]map[string]string, len(vaults))
		topicErr := make(map[string]error, len(vaults))
		probe := newKeepaliveDecisionProbe()
		// One ownership probe set per tick: every decision's owner walk shares one
		// manager-liveness transcript index and state cache instead of building a
		// fresh one per decision, and a subject's page ownership is answered once
		// per tick even when several tasks name the same goal or topic.
		ownerProbes := pkg.DefaultOwnershipProbes()
		ownerCache := map[string]pkg.Ownership{}
		ownerContextFor := func(
			vaultPath string, topicOf map[string]string, topicErr error,
		) pkg.OwnerContext {
			ownerCtx := pkg.NewWorkerOwnerContextWithProbes(
				ctx, vaultPath, topicOf, topicErr, ownerProbes,
			)
			inner := ownerCtx.SubjectOwnership
			ownerCtx.SubjectOwnership = func(kind, name string) pkg.Ownership {
				key := vaultPath + "\x00" + kind + "\x00" + name
				if own, ok := ownerCache[key]; ok {
					return own
				}
				own := inner(kind, name)
				ownerCache[key] = own
				return own
			}
			return ownerCtx
		}
		// ⚠️ Resolve each vault's tasks folder ONCE per tick, not once per page:
		// `resolve-folders.py` shells out to `vault-cli`, and the answer cannot change
		// within one tick.
		tasksDirCache := make(map[string]string, len(vaults))
		tasksDirFor := func(vaultName string) string {
			if dir, ok := tasksDirCache[vaultName]; ok {
				return dir
			}
			dir := keepaliveResolvedFolder(ctx, tasksFolderFor, vaults, vaultName, "worker-decide")
			tasksDirCache[vaultName] = dir
			return dir
		}
		// The rows come from the tick's shared cache, so the worker decider reads
		// the same vault list the other procedures read and the vault is listed
		// once per tick. A list error is surfaced through the probe: an outage must
		// read as an outage (cannot-tell with the error), not as an empty vault.
		workerRowsFor := func(vault string) ([]pkg.VaultAPIRow, error) {
			if rows == nil {
				return nil, pkg.ErrVaultAPIUnavailable
			}
			return rows.ListVault(ctx, "task", vault)
		}
		decisions := make([]pkg.DeadWorkerDecision, 0, len(refs))
		lastEvaluated := make(map[string]string, len(refs))
		for _, ref := range refs {
			vaultPath := keepaliveVaultPath(vaults, ref.Vault)
			if _, ok := topicOf[ref.Vault]; !ok {
				topicOf[ref.Vault], topicErr[ref.Vault] = pkg.WorkerTopicOf(ctx, vaultPath)
			}
			tasksDir := tasksDirFor(ref.Vault)
			logDecideLine(logf, "worker-decide", ref.Vault, ref.Name, tasksDir)
			decider := newWorkerDecide(
				vaultPath, ref.Name, tasksDir, probe,
				ownerContextFor(vaultPath, topicOf[ref.Vault], topicErr[ref.Vault]),
			)
			if decider.Page != nil {
				rows, rowsErr := workerRowsFor(ref.Vault)
				decider.Page = pkg.NewWorkerKeepaliveVaultAPIPageProbeFromRows(
					pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
					vaultPath, ref.Vault, tasksDir, ref.Name, rows, rowsErr,
				)
			}
			decision, decideErr := decider.Decide(ctx)
			if decideErr != nil {
				return nil, decideErr
			}
			sessionID := decision.SessionID
			if sessionID == "" {
				sessionID = ref.SessionID
			}
			decisions = append(decisions, pkg.DeadWorkerDecision{
				Vault:     ref.Vault,
				VaultPath: vaultPath,
				Task:      ref.Name,
				Dir:       tasksDir,
				SessionID: sessionID,
				Verdict:   decision.Verdict,
			})
			// The LAST page evaluated for this vault becomes its cursor, so the
			// next tick starts after it. Without this the selection restarts at
			// index 0 every tick and any page past the per-vault cap is never
			// examined at all.
			lastEvaluated[ref.Vault] = ref.Name
		}
		if advanceErr := lister.Advance(ctx, lastEvaluated); advanceErr != nil {
			return nil, advanceErr
		}
		return decisions, nil
	}
}

// newDecisionParkDecide runs the Go decision-park decider and returns its first
// resume row. It persists the round's four readings beside the vault's digest,
// exactly as the Python's `--persist-beside` did.
func newDecisionParkDecide(
	filtered []pkg.Vault,
	base string,
	now libtime.CurrentDateTimeGetter,
	rows pkg.VaultScopedTaskLister,
) func(context.Context) (pkg.LapsedManagerDecision, error) {
	return func(ctx context.Context) (pkg.LapsedManagerDecision, error) {
		for _, vault := range filtered {
			decider := &pkg.DecisionParkDecider{
				VaultPath: vault.Path,
				Vault:     vaultNameOf(vault.Name, vault.Path),
				Rows:      rows,
				Session:   newKeepaliveDecisionProbe(),
				Now:       func() time.Time { return now.Now().Time() },
			}
			readings := decider.Decide(ctx)
			digest := filepath.Join(base, "keepalive-park-"+vault.Name+".digest")
			if _, persistErr := pkg.PersistDecisionPark(ctx, digest, readings, decider.Now()); persistErr != nil {
				log.Printf("decision-park persist %s failed: %v", digest, persistErr)
			}
			for _, row := range readings.Rows {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return pkg.LapsedManagerDecision{}, errors.Wrap(ctx, ctxErr, "decision-park decide cancelled")
				}
				if row.Verdict == "resume" {
					return pkg.LapsedManagerDecision{
						Verdict:   "resume",
						Name:      row.Task,
						SessionID: row.SessionID,
						Vault:     vault.Name,
						VaultPath: vault.Path,
						Branch:    "task",
					}, nil
				}
			}
		}
		return pkg.LapsedManagerDecision{Verdict: "leave"}, nil
	}
}

// newDueParkResume opens a due task by name, resolving its vault by first hit.
//
// The lookup is the vault-api index's, not a per-vault `os.Stat`: the index already
// knows which folder a page lives in, so the `resolve-folders.py` seam this used is
// no longer part of the answer.
func newDueParkResume(
	pages pkg.VaultTaskRows,
	filtered []pkg.Vault,
	act func(context.Context, string, pkg.LapsedManagerDecision) error,
) func(context.Context, string) error {
	return func(ctx context.Context, task string) error {
		var lookupErr error
		for _, vault := range filtered {
			if ctx.Err() != nil {
				break
			}
			_, found, err := pkg.RowByTitle(ctx, pages, "task", vaultNameOf(vault.Name, vault.Path), task)
			if err != nil {
				// An index outage is not "the task is in no vault": remember it and
				// report it rather than silently no-oping the resume.
				if lookupErr == nil {
					lookupErr = err
				}
				continue
			}
			if found {
				return act(ctx, "resume", pkg.LapsedManagerDecision{Verdict: "resume", Vault: vaultNameOf(vault.Name, vault.Path), Name: task})
			}
		}
		if lookupErr != nil {
			return errors.Wrapf(ctx, lookupErr, "due-park task %q could not be looked up", task)
		}
		return errors.Errorf(ctx, "due-park task %q found in no vault", task)
	}
}

// dueParkRecheck is the instant a resumed watch is re-parked to: the park
// threshold from now. `register --recheck` is required and `--repark` sets the
// instant unconditionally, so the tick computes it from the one threshold home.
func dueParkRecheck(now libtime.CurrentDateTimeGetter) func() string {
	return func() string {
		return parkevent.Iso(now.Now().Time().Add(time.Duration(parkevent.ThresholdSeconds) * time.Second))
	}
}

// dueParkVaultName resolves the vault NAME holding the task by the same
// first-hit scan newDueParkResume opens it with, so a re-park's vault writes
// (the task's `defer_date` and park record) land in that vault rather than
// vault-cli's default.
func dueParkVaultName(
	pages pkg.VaultTaskRows,
	filtered []pkg.Vault,
) func(context.Context, string) (string, error) {
	return func(ctx context.Context, task string) (string, error) {
		var lookupErr error
		for _, vault := range filtered {
			if ctx.Err() != nil {
				break
			}
			_, found, err := pkg.RowByTitle(ctx, pages, "task", vaultNameOf(vault.Name, vault.Path), task)
			if err != nil {
				if lookupErr == nil {
					lookupErr = err
				}
				continue
			}
			if found {
				return vaultNameOf(vault.Name, vault.Path), nil
			}
		}
		if lookupErr != nil {
			return "", errors.Wrapf(ctx, lookupErr, "due-park task %q could not be looked up for re-park", task)
		}
		return "", errors.Errorf(ctx, "due-park task %q found in no vault for re-park", task)
	}
}

// newParkNudges runs the in-process session-activity reading then the Go
// park-nudge decision.
func newParkNudges(
	filtered []pkg.Vault,
	anchor pkg.AnchoredTaskResolver,
	now libtime.CurrentDateTimeGetter,
) func(context.Context) ([]pkg.ParkNudge, error) {
	return func(ctx context.Context) ([]pkg.ParkNudge, error) {
		if len(filtered) == 0 {
			return nil, nil
		}
		out, runErr := sessionactivity.JSON(
			ctx, sessionactivity.DefaultWindowMin, sessionactivity.DefaultConfig(),
		)
		if runErr != nil {
			return nil, runErr
		}
		opts, optErr := parkNudgeOptions(ctx, anchor, now)
		if optErr != nil {
			return nil, optErr
		}
		res, evalErr := parknudge.Run(ctx, []byte(out), opts, parknudge.DefaultLedgerPath(), false)
		if evalErr != nil {
			return nil, evalErr
		}
		nudges := make([]pkg.ParkNudge, 0, len(res.Nudges))
		for _, n := range res.Nudges {
			nudges = append(nudges, pkg.ParkNudge{SessionID: n.SID, Name: n.Name, Message: n.Message})
		}
		return nudges, nil
	}
}

// parkNudgeOptions assembles the park-nudge inputs: the 900 s threshold, the
// park-event store's future watches, the manager-tier test and the anchor join.
func parkNudgeOptions(ctx context.Context, anchor pkg.AnchoredTaskResolver, now libtime.CurrentDateTimeGetter) (parknudge.Options, error) {
	opts := parknudge.Options{
		LimitSeconds:  parkevent.ThresholdSeconds,
		ParkEventPath: "park-event",
		ExitCommand:   "claude-wrapper self-exit",
	}
	store, storeErr := parkevent.NewStore(ctx)
	if storeErr != nil {
		return opts, storeErr
	}
	current := now.Now().Time()
	parks := map[string]string{}
	watches, _ := store.All()
	for _, w := range watches {
		if w == nil || !parkevent.IsFuture(w.RecheckAt, current) {
			continue
		}
		for _, sid := range w.Sessions {
			if sid != "" {
				parks[sid] = w.RecheckAt
			}
		}
	}
	opts.Parks = parks
	opts.Tier = parkNudgeTier(ctx)
	if anchor != nil {
		opts.Anchor = func(ctx context.Context, sid string) (*string, error) {
			task, err := anchor.Resolve(ctx, sid)
			if err != nil {
				return nil, err
			}
			if task.Matches != 1 || task.Path == "" {
				return nil, nil
			}
			name := strings.TrimSuffix(filepath.Base(task.Path), ".md")
			return &name, nil
		}
	}
	return opts, nil
}

// parkNudgeTier builds the manager-tier test's input: the armed manager sessions
// from manager-liveness, the cadence slugs on disk, and the --slug state reader.
func parkNudgeTier(ctx context.Context) *parknudge.Tier {
	tier := &parknudge.Tier{Sessions: map[string]string{}, Slugs: map[string]struct{}{}}
	if out, _, err := managerLivenessRunner()(ctx, "--json", "--sessions"); err == nil {
		var view struct {
			Sessions map[string]string `json:"sessions"`
		}
		if json.Unmarshal([]byte(out), &view) == nil && view.Sessions != nil {
			tier.Sessions = view.Sessions
		}
	}
	stateDir := os.Getenv("MANAGER_LIVENESS_STATE_DIR")
	if stateDir == "" {
		home, _ := os.UserHomeDir()
		stateDir = filepath.Join(home, ".claude", "state", "sweep-gate")
	}
	if entries, err := os.ReadDir(stateDir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".cadence") {
				tier.Slugs[strings.TrimSuffix(e.Name(), ".cadence")] = struct{}{}
			}
		}
	}
	tier.StateOf = func(ctx context.Context, slug string) (string, string, bool) {
		out, _, err := managerLivenessRunner()(ctx, "--json", "--slug", slug)
		if err != nil {
			return "", "", false
		}
		var view struct {
			State  string `json:"state"`
			Detail string `json:"detail"`
		}
		if json.Unmarshal([]byte(out), &view) != nil || view.State == "" {
			return "", "", false
		}
		return view.State, view.Detail, true
	}
	return tier
}

// newStoodDownMarker reports the session a stood-down marker names, joined to its
// page's claude_session_id and confirmed live.
func newStoodDownMarker(
	registry pkg.SessionRegistry,
	pages pkg.VaultScopedTaskLister,
	filtered []pkg.Vault,
) func(context.Context) (string, bool, error) {
	candidates := func(ctx context.Context) ([]pkg.StoodDownCandidate, error) {
		out, _, runErr := managerLivenessRunner()(ctx, "--stood-down-past", "60")
		if runErr != nil {
			return nil, runErr
		}
		return pkg.ParseStoodDownCandidates(ctx, out)
	}
	sessionFor := func(ctx context.Context, base string) (string, error) {
		for _, vault := range filtered {
			for _, kind := range []string{pkg.OpenKindGoal, pkg.OpenKindTopic} {
				page := pkg.ReadOpenPage(ctx, pages, vault, kind, base)
				if page.Found && page.ReadErr == nil {
					return page.Fields["claude_session_id"], nil
				}
			}
		}
		return "", nil
	}
	live := func(ctx context.Context, sessionID string) (bool, error) {
		entries, err := registry.Live(ctx)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			if entry.SessionID == sessionID {
				return true, nil
			}
		}
		return false, nil
	}
	return pkg.NewStoodDownMarker(candidates, sessionFor, live)
}

// newStalledTabRows builds the stalled-tab row source: the fleet snapshot's rows
// with stall_count >= 2, goal/topic pages excluded by resolved page kind, each
// driven through the in-process `stalledtabs` leg.
//
// ⚠️ **The leg's unattended path is a dry run by construction**, not by a flag —
// `stalledtabs.act` always probes the executor with `--reason lapse --dry-run`
// before it does anything else, so a row that flipped to `idle` between the
// snapshot and the call cannot be restarted by a round that was only trying to
// report a refusal. There is no `--dry-run` argument to pass: the Python script
// this leg replaces never accepted one, and the tick's previous
// `--dry-run` made argparse exit 2 on every stalled row, which
// `ParseStalledTabRows` then read as `cannot-tell`. ⚠️ **`--restart-allow-busy` is
// NEVER passed from here**: the operator ruled (2026-11-12) that it stays their
// own judgement, so the leg's answered path is the only call site that carries it.
func newStalledTabRows(
	run pkg.KeepaliveScriptRunner,
	pages pkg.VaultTaskRows,
	vaults []pkg.Vault,
) func(context.Context) ([]pkg.StalledTab, error) {
	return func(ctx context.Context) ([]pkg.StalledTab, error) {
		sessions, err := readFleetSnapshot(ctx, fleetSnapshotPath())
		if err != nil {
			return nil, err
		}
		// ONE listing per tick: without it every stalled session re-listed each
		// vault and kind, which is N × 3 × vaults whole-vault downloads per tick.
		listing := newStalledPageListing(pages)
		rows := make([]pkg.StalledTab, 0, len(sessions))
		for _, sessionID := range sortedKeys(sessions) {
			rows = append(rows, stalledRowsForSession(ctx, run, listing, vaults, sessionID, sessions[sessionID])...)
		}
		return rows, nil
	}
}

// newStalledTabDeps is the in-process stalled-tabs leg's dependencies, with the
// task-status probe wired from the tick's vault-api row cache so the pre-post
// check can skip a completed or aborted task without a raw frontmatter read.
func newStalledTabDeps(rowCache *keepaliveRowCache, filtered []pkg.Vault) stalledtabs.Deps {
	deps := stalledtabs.DefaultDeps()
	statusProbe := newStalledTaskStatus(rowCache, filtered)
	deps.TaskStatus = func(ctx context.Context, task string) (string, bool) {
		status, err := statusProbe(ctx, task)
		if err != nil {
			return "", false
		}
		return status, true
	}
	return deps
}

// newStalledTabWithdrawer builds the stalled-tabs withdrawal pass the keep-alive
// tick runs on every tick: it re-reads task status, session liveness and
// transcript progress for every open `stuck-tab:*` card this producer posted and
// closes the stale ones with the reason recorded.
//
// ⚠️ It runs even when no row is stalled this tick. A card goes stale precisely
// because its task ended, its session exited or its worker moved — none of which
// leaves the row in the stalled set the per-row leg visits.
func newStalledTabWithdrawer(
	attentionURL string,
	registry pkg.SessionRegistry,
	rowCache *keepaliveRowCache,
	filtered []pkg.Vault,
	logf func(string),
) func(context.Context) error {
	if strings.TrimSpace(attentionURL) == "" {
		return nil
	}
	store := pkg.NewBoardStore(attentionURL, nil)
	closer := pkg.NewAttentionCloser(attentionURL, nil)
	deps := stalledtabs.WithdrawDeps{
		OpenCards: func(ctx context.Context) ([]stalledtabs.OpenCard, error) {
			items, err := store.Open(ctx)
			if err != nil {
				return nil, err
			}
			cards := make([]stalledtabs.OpenCard, 0, len(items))
			for _, item := range items {
				cards = append(cards, stalledtabs.OpenCard{
					ItemID:     item.ItemID,
					ProducerID: item.ProducerID,
					DedupKey:   item.DedupKey,
					Payload:    item.Payload,
					State:      item.State,
					AnsweredAt: item.AnsweredAt,
					CreatedAt:  item.CreatedAt,
				})
			}
			return cards, nil
		},
		Close: closer.Close,
		RecordReason: func(ctx context.Context, itemID, reason string) error {
			return store.RecordAttempt(
				ctx, itemID, stalledtabs.WithdrawAttemptCarrier, "held", "", reason,
			)
		},
		TaskStatus:  newStalledTaskStatus(rowCache, filtered),
		SessionLive: newStalledSessionLive(registry),
		Logf:        func(line string) { logf("job=keepalive " + line) },
	}
	return func(ctx context.Context) error {
		return stalledtabs.Withdraw(ctx, deps)
	}
}

// newStalledTaskStatus reads a task page's status by title across the filtered
// vaults. A non-terminal row wins over a terminal one when two vaults carry the
// same title, so the read fails closed. A title no readable vault carries is an
// error, never "not found = terminal".
//
// ⚠️ **An unreadable vault only fails the read when the title was NOT found in
// any readable vault.** A vault list that times out (the huge `private-agent`
// vault times out at 5s on every tick) must not mask a task another vault
// already answered: aborting on the first vault error left a completed task's
// stale card open on every tick, because the error came from a vault the task
// does not even live in. A task found in no readable vault while any vault read
// failed still returns the error, so an unreadable vault is never read as
// "not found".
func newStalledTaskStatus(
	rowCache *keepaliveRowCache,
	filtered []pkg.Vault,
) func(context.Context, string) (string, error) {
	return func(ctx context.Context, task string) (string, error) {
		title := strings.TrimSpace(task)
		if title == "" {
			return "", errors.New(ctx, "task title is empty")
		}
		found := false
		status := ""
		var readErr error
		seen := map[string]bool{}
		for _, vault := range filtered {
			name := vaultNameOf(vault.Name, vault.Path)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			rows, err := rowCache.ListVault(ctx, "task", name)
			if err != nil {
				if readErr == nil {
					readErr = errors.Wrapf(ctx, err, "list task rows for vault %s failed", name)
				}
				continue
			}
			for _, row := range rows {
				if strings.TrimSpace(row.Title) != title {
					continue
				}
				found = true
				if !sessionholds.IsTerminalTaskStatus(row.Status) {
					return row.Status, nil
				}
				status = row.Status
			}
		}
		if found {
			return status, nil
		}
		if readErr != nil {
			return "", readErr
		}
		return "", errors.Errorf(ctx, "task %q not found in any vault", title)
	}
}

// newStalledSessionLive reports whether a live registry entry's session id starts
// with sessionPrefix. A registry read error is returned as an error, never as
// "gone": the withdrawal pass leaves the card open on an unreadable liveness read.
func newStalledSessionLive(
	registry pkg.SessionRegistry,
) func(context.Context, string) (bool, error) {
	return func(ctx context.Context, sessionPrefix string) (bool, error) {
		entries, err := registry.Live(ctx)
		if err != nil {
			return false, errors.Wrapf(ctx, err, "read live session registry failed")
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.SessionID, sessionPrefix) {
				return true, nil
			}
		}
		return false, nil
	}
}

// stalledTabMinStallCount is the step's whole population test within one page kind.
const stalledTabMinStallCount = 2

// fleetSnapshotRow is one fleet-snapshot session entry.
type fleetSnapshotRow struct {
	StallCount int    `json:"stall_count"`
	TaskFile   string `json:"task_file"`
}

// fleetSnapshotPath is the snapshot the sweep writes and this leg reads.
func fleetSnapshotPath() string {
	if configured := os.Getenv("FLEET_SNAPSHOT_PATH"); configured != "" {
		return configured
	}
	return filepath.Join(os.Getenv("HOME"), ".claude", "state", "fleet-snapshot.json")
}

// readFleetSnapshot reads the snapshot's sessions map.
func readFleetSnapshot(ctx context.Context, path string) (map[string]fleetSnapshotRow, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read fleet snapshot %s failed", path)
	}
	document := struct {
		Sessions map[string]fleetSnapshotRow `json:"sessions"`
	}{}
	if unmarshalErr := json.Unmarshal(content, &document); unmarshalErr != nil {
		return nil, errors.Wrapf(ctx, unmarshalErr, "parse fleet snapshot %s failed", path)
	}
	return document.Sessions, nil
}

// sortedKeys makes the row order deterministic — a map range would make the
// reported "first row" change between ticks.
func sortedKeys(sessions map[string]fleetSnapshotRow) []string {
	keys := make([]string, 0, len(sessions))
	for key := range sessions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// stalledRowsForSession returns one row per verdict for a single snapshot entry, or
// a single `cannot-tell` row when the script or its output could not be read.
func stalledRowsForSession(
	ctx context.Context,
	run pkg.KeepaliveScriptRunner,
	pages pkg.VaultTaskRows,
	vaults []pkg.Vault,
	sessionID string,
	row fleetSnapshotRow,
) []pkg.StalledTab {
	if row.StallCount < stalledTabMinStallCount || row.TaskFile == "" {
		return nil
	}
	// ⚠️ The snapshot stores `task_file` as a BARE PAGE NAME with no directory and no
	// `.md` (measured 2026-11-20: 3199 of 3248 rows, and the row carries no path
	// field at all). `filepath.Dir` on it yields "." — which made both manager-page
	// exclusions dead code and passed `--dir .` to the script. The page must be
	// RESOLVED by name across the configured vaults first.
	page, kind, vaultName, found, lookupErr := resolveStalledPage(ctx, pages, vaults, row.TaskFile)
	if lookupErr != nil {
		// An outage is "cannot tell", never "no page": skipping the row would
		// report a stalled tab as healthy.
		return []pkg.StalledTab{{
			SessionID: sessionID,
			Task:      strings.TrimSpace(row.TaskFile),
			Verdict:   "cannot-tell",
		}}
	}
	if !found || kind != "task" {
		// A goal or topic page is never a restart candidate: restart-worker.py
		// refuses busy-target, so a card for one is noise about a session nobody
		// would restart.
		return nil
	}
	task := strings.TrimSpace(page.Title)
	undecidable := []pkg.StalledTab{{SessionID: sessionID, Task: task, Verdict: "cannot-tell"}}
	out, _, runErr := run(ctx,
		"--vault", vaultName, "--task", task, "--dir", filepath.Dir(page.Path),
		"--session-id", sessionID, "--stall-count", strconv.Itoa(row.StallCount),
	)
	if runErr != nil {
		return undecidable
	}
	parsed, parseErr := pkg.ParseStalledTabRows(ctx, out)
	if parseErr != nil || len(parsed) == 0 {
		return undecidable
	}
	for i := range parsed {
		parsed[i].Task = task
		// The script prints an 8-char id; the snapshot holds the full one.
		parsed[i].SessionID = sessionID
	}
	return parsed
}

// resolveStalledPage finds `<name>` across the configured vaults, tasks first and
// then goals and topics, and returns the row it matched with its kind and vault.
//
// The kind order mirrors the folder order this replaces (`tasks_dir`, `goals_dir`,
// `topics_dir`), so a name carried by both a task and a goal still resolves to the
// task. The KIND is returned rather than derived from the path afterwards: it is
// what tells the caller a match is a manager page, and deriving it from a folder
// name was the guess that missed a page living anywhere else.
//
// A name that resolves nowhere returns found=false and the row is skipped — acting
// on an unresolved page would pass `--dir .` again, which is the defect this
// replaces.
func resolveStalledPage(
	ctx context.Context,
	pages pkg.VaultTaskRows,
	vaults []pkg.Vault,
	name string,
) (pkg.VaultAPIRow, string, string, bool, error) {
	var lookupErr error
	for _, kind := range []string{"task", "goal", "topic"} {
		for _, vault := range vaults {
			if ctx.Err() != nil {
				return pkg.VaultAPIRow{}, "", "", false, ctx.Err()
			}
			row, found, err := pkg.RowByTitle(ctx, pages, kind, vaultNameOf(vault.Name, vault.Path), name)
			if err != nil {
				// Remember the outage: it is "cannot tell", not "no page", and the
				// caller must not read it as a healthy tab.
				if lookupErr == nil {
					lookupErr = err
				}
				continue
			}
			if found {
				// vault-api serves the path RELATIVE to the vault root. The caller
				// hands `filepath.Dir` to a script, so a relative path would resolve
				// against the daemon's cwd — join it onto the configured vault path.
				if !filepath.IsAbs(row.Path) && strings.TrimSpace(vault.Path) != "" {
					row.Path = filepath.Join(vault.Path, row.Path)
				}
				return row, kind, vaultNameOf(vault.Name, vault.Path), true, nil
			}
		}
	}
	return pkg.VaultAPIRow{}, "", "", false, lookupErr
}

// stalledPageListing memoises ListVault per (kind, vault) for ONE tick, so the
// stall-clock leg lists each vault and kind once instead of once per stalled
// session.
type stalledPageListing struct {
	inner pkg.VaultTaskRows
	rows  map[string][]pkg.VaultAPIRow
	errs  map[string]error
}

func newStalledPageListing(inner pkg.VaultTaskRows) *stalledPageListing {
	return &stalledPageListing{
		inner: inner,
		rows:  map[string][]pkg.VaultAPIRow{},
		errs:  map[string]error{},
	}
}

func (l *stalledPageListing) ListVault(
	ctx context.Context,
	kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	key := kind + "\x00" + vault
	if rows, ok := l.rows[key]; ok {
		return rows, nil
	}
	if err, ok := l.errs[key]; ok {
		return nil, err
	}
	if l.inner == nil {
		return nil, pkg.ErrVaultAPIUnavailable
	}
	rows, err := l.inner.ListVault(ctx, kind, vault)
	if err != nil {
		l.errs[key] = err
		return nil, err
	}
	l.rows[key] = rows
	return rows, nil
}

// keepaliveVaultRowLister is the part of the vault-api client the tick's row
// cache needs: the vault-scoped list and the per-record page read.
type keepaliveVaultRowLister interface {
	ListVault(ctx context.Context, kind string, vault string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// keepaliveRowCache memoises one keepalive tick's vault-api row lists.
//
// The keep-alive procedures all read the same vault's task rows: decision-park
// lists them per vault, the dead-worker decider lists them per vault, the
// due-park resume and re-park look rows up by title, the stood-down marker reads
// goal and topic pages, and the parked-nudge anchor resolves sessions against
// them. Without sharing, each of those was its own whole-vault download and JSON
// decode — measured 2026-12-19 on the live daemon, HTTPVaultAPIClient.ListVault
// was 2.58 s of a 300 s CPU profile (json.Unmarshal 3.60 s across the tick), the
// largest steady-state term after the declared-wait reader.
//
// One cache per tick turns N downloads per vault into one. The keepalive job
// resets it in a pre-step at the start of every tick, so a row list is never
// served across ticks: freshness is bounded by one tick, the interval the
// keep-alive decisions already assume.
type keepaliveRowCache struct {
	client keepaliveVaultRowLister

	mu   sync.Mutex
	rows map[string][]pkg.VaultAPIRow
	errs map[string]error
}

func newKeepaliveRowCache(client keepaliveVaultRowLister) *keepaliveRowCache {
	return &keepaliveRowCache{
		client: client,
		rows:   map[string][]pkg.VaultAPIRow{},
		errs:   map[string]error{},
	}
}

// Reset drops every cached list; called once at the start of each tick.
func (c *keepaliveRowCache) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rows = map[string][]pkg.VaultAPIRow{}
	c.errs = map[string]error{}
}

// ListVault returns the vault's rows for kind, listing the vault once per tick.
//
// A failed list is cached too: the procedures that need the same vault should
// share the outage verdict rather than each paying the failing round trip.
func (c *keepaliveRowCache) ListVault(
	ctx context.Context,
	kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	key := kind + "\x00" + vault
	c.mu.Lock()
	defer c.mu.Unlock()
	if rows, ok := c.rows[key]; ok {
		return rows, nil
	}
	if err, ok := c.errs[key]; ok {
		return nil, err
	}
	if c.client == nil {
		return nil, pkg.ErrVaultAPIUnavailable
	}
	rows, err := c.client.ListVault(ctx, kind, vault)
	if err != nil {
		c.errs[key] = err
		return nil, err
	}
	c.rows[key] = rows
	return rows, nil
}

// Page delegates the per-record body read; only the list is cached.
func (c *keepaliveRowCache) Page(
	ctx context.Context,
	kind, id, vault string,
) (pkg.VaultAPIPage, error) {
	if c.client == nil {
		return pkg.VaultAPIPage{}, pkg.ErrVaultAPIUnavailable
	}
	return c.client.Page(ctx, kind, id, vault)
}

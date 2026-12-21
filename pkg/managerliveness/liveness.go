// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerliveness is the model-free liveness layer for manager loops:
// it tells a lapsed manager apart from a stopped one.
//
// A manager loop is one-shot per re-arm, so a missed re-arm (after `/compact`,
// a crash, or a tick that ends without re-arming) stops the loop with no
// signal. Nothing a peer session can probe tells a lapsed manager from a
// healthy one between ticks, so the manager leaves evidence on disk itself.
// This package writes that evidence and checks it.
//
// Ported from `manager-liveness` with identical arguments, stdout,
// stderr wording, exit codes and on-disk state (`<slug>.cadence` mtime,
// `.arms`, `.tail`, `.session`, `.stopped`, `.reset`, `.sleeping`, `.hwm`,
// `liveness-pending.json`, `liveness-notified.json`). The long rationale for
// each rule lives with the Python reference's docstrings and is carried here
// only where the port could silently diverge from it.
//
// ⚠️ **`<slug>` carries the branch** — `goal--<base>`, `topic--<base>`,
// `fleet--<base>` or `task--<base>` — because a topic and a goal may share a
// name, and a flat slug let one subject's cadence record overwrite the other's.
//
// `--check` reads files only: no model, no network.
package managerliveness

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

const (
	// Slack is the tick's own runtime plus ordinary jitter before a re-arm lands.
	Slack = 180
	// PeriodCap bounds the p90 period estimate to this multiple of the median.
	PeriodCap = 2.5
	// ArmsKeep is the number of re-arm epochs retained per subject.
	ArmsKeep = 12
	// IdleGapSeconds: a span longer than this is an idle gap, never a round cadence.
	IdleGapSeconds = 7200
	// DeclaredK bounds the observed period to this multiple of the declared cadence.
	DeclaredK = 5
	// GoalBoundK is the goal tier's cap, a multiple of its OBSERVED period.
	GoalBoundK = 2
	// GateAlive: the gate loop is alive if ANY subject heartbeat is this fresh.
	GateAlive = 1800
	// GateSubjectFresh: a subject's own heartbeat this old is not being ticked.
	GateSubjectFresh = 7200
	// ExitStale is what --check exits with when a subject turned stale.
	ExitStale = 10
	// ExitUnresolved is --state's refusal for a subject with no record and no page.
	ExitUnresolved = 3

	notifiedFile = "liveness-notified.json"
	pendingFile  = "liveness-pending.json"
)

// Branches are the four tiers a record may live under, in probe order.
var Branches = []string{"goal", "topic", "fleet", "task"}

// Config is the state this layer reads and writes. Every path has an
// environment override, so a test or a drill never touches the host's tree.
type Config struct {
	// StateDir is the liveness layer's OWN namespace (`MANAGER_LIVENESS_STATE_DIR`,
	// default `~/.claude/state/sweep-gate`). Deliberately flat.
	StateDir string
	// GateLoopStateDir holds the detached gate's per-subject heartbeats
	// (`MANAGER_GATE_LOOP_STATE_DIR`, default
	// `~/Library/Application Support/attention-controller/sweep-gate-loop`, the
	// controller's own root because its notify job is the folder's writer).
	GateLoopStateDir string
	// ProjectsDir holds the session transcripts the WORK SIGNAL reads
	// (`MANAGER_TRANSCRIPT_PROJECTS_DIR`, default `~/.claude/projects`).
	ProjectsDir string
	// WorkerManagerDir is where the fleet tier's registration is written.
	WorkerManagerDir string
	// ScriptsDir holds the Python helpers the default side effects still exec.
	ScriptsDir string
}

// ConfigFromEnv resolves the configuration from the environment the way the
// Python module does at import time. A set-but-empty variable is honoured as
// empty, exactly like `os.environ.get(name, default)`.
// serviceStateDir is this service's own state root for name, honouring
// `XDG_STATE_HOME` through the injected lookup as the Python side does, so the daemon
// and the scripts agree and a test can point the environment at a fixture.
func serviceStateDir(lookup func(string) (string, bool), name string) string {
	if base, ok := lookup("XDG_STATE_HOME"); ok && base != "" {
		return filepath.Join(statehome.ExpandHome(base), "claude-supervisor", name)
	}
	home, err := statehome.HomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor", name)
}

func ConfigFromEnv(lookup func(string) (string, bool)) Config {
	pick := func(name, fallback string) string {
		if value, ok := lookup(name); ok {
			return expandUser(value)
		}
		return expandUser(fallback)
	}
	workerManager := expandUser("~/.claude/state/worker-manager")
	for _, name := range []string{"SUPERVISOR_WORKER_MANAGER_DIR", "WORKER_MANAGER_STATE_DIR"} {
		if value, ok := lookup(name); ok && value != "" {
			workerManager = expandUser(value)
			break
		}
	}
	return Config{
		StateDir: pick("MANAGER_LIVENESS_STATE_DIR", serviceStateDir(lookup, "sweep-gate")),
		GateLoopStateDir: pick("MANAGER_GATE_LOOP_STATE_DIR",
			"~/Library/Application Support/attention-controller/sweep-gate-loop"),
		ProjectsDir:      pick("MANAGER_TRANSCRIPT_PROJECTS_DIR", "~/.claude/projects"),
		WorkerManagerDir: workerManager,
		ScriptsDir: pick(
			"MANAGER_LIVENESS_SCRIPTS_DIR",
			"~/.claude/plugins/marketplaces/claude-supervisor/scripts",
		),
	}
}

// Runner is one manager-liveness invocation. Build it with NewRunner and
// replace the injectable parts a caller needs to control.
//
// ⚠️ One invocation per Runner, and never copied: it carries the per-invocation
// directory indexes (see scan_cache.go) behind two sync.Once values, so a second
// Run on the same Runner would serve the FIRST call's snapshot. NewRunner per
// call is the contract every existing caller already follows.
type Runner struct {
	// Out and Err are stdout and stderr.
	Out io.Writer
	Err io.Writer
	// Config names every directory read or written.
	Config Config
	// Now is the clock. Injected so a test never races the wall clock.
	Now libtime.CurrentDateTimeGetter
	// Getenv reads the caller's session identity and the wrapper URL.
	Getenv func(string) string
	// Reach emits the best-effort answer-reach beside an arm.
	Reach ReachEmitter
	// Registrar writes the fleet tier's worker-manager registration.
	Registrar FleetRegistrar
	// Workers counts a manager's live spawned workers, for --stop's guard.
	Workers LiveWorkerLister
	// Registry answers whether the identity registry still holds a session.
	Registry SessionRegistry
	// Pages clears a subject's stand-down page fields on resume and clear-standdown.
	// A nil value is a no-op, so a test Runner literal never shells `vault-cli`.
	Pages PageClearer

	// TranscriptIndex, when set, is the transcript name index shared across
	// invocations: a tick reuses its listing while the project directories are
	// unchanged. Nil means a fresh listing per invocation.
	TranscriptIndex *TranscriptIndex
	// GateIndex, when set, is the gate vault directories' shared heartbeat-name
	// index: a directory is listed only when its mtime moved. Nil lists every
	// directory on each invocation.
	GateIndex *GateIndex
	// StateCache, when set, is the state directory's shared file cache: each
	// invocation bulk-lists the state dir once and serves unchanged files'
	// contents from the cache across invocations. Nil builds a per-invocation
	// bulk listing with no cross-invocation contents.
	StateCache *StateCache
	// stateView is this invocation's state listing, taken on first use — see
	// state_cache.go.
	stateView *stateScan
	stateOnce sync.Once
	// runCtx is the context Run was called with, so the lazy scans can honour its
	// cancellation.
	runCtx context.Context
	// transcripts is this invocation's index of the session transcripts the WORK
	// SIGNAL reads. Built on first use, never per subject — see scan_cache.go.
	transcripts     *transcriptScan
	transcriptsOnce sync.Once
	// gates is this invocation's index of the detached gate's heartbeats. Built
	// on first use, never per subject — see scan_cache.go.
	gates     *gateScan
	gatesOnce sync.Once
	// memoMu guards the per-invocation file memos below: classify reads one
	// subject's session marker and cadence file more than once per tick (the
	// marker in its EXITED check and again in workAge; the cadence in classify and
	// again in declaredInterval), and one check is a snapshot, so the second read
	// is served from the first.
	memoMu         sync.Mutex
	sessionMarkers map[string]sessionMarkerMemo
	cadenceFiles   map[string]cadenceMemo
}

// NewRunner builds a Runner over the process environment, with the default side
// effects. Out and Err are the process's own streams when nil.
// RunnerOption adjusts a Runner at construction.
//
// It exists so a caller can supply the Go live-worker lister without this package
// importing the package that owns it: `pkg` imports `managerliveness`, never the
// reverse, so the concrete lister cannot be named here. The default stays the
// Python exec until every call site passes the Go one.
type RunnerOption func(*Runner)

// WithWorkers replaces the live-worker lister.
//
// A nil lister is ignored rather than installed: a nil would make every liveness
// read panic, and the caller's intent is never "remove the guard".
func WithWorkers(lister LiveWorkerLister) RunnerOption {
	return func(r *Runner) {
		if lister != nil {
			r.Workers = lister
		}
	}
}

// WithTranscriptIndex shares one transcript name index across Runners.
//
// A nil index is ignored rather than installed: the caller's intent is never
// "remove the cache", and a nil would read as "no shared index".
func WithTranscriptIndex(index *TranscriptIndex) RunnerOption {
	return func(r *Runner) {
		if index != nil {
			r.TranscriptIndex = index
		}
	}
}

// WithGateIndex shares one gate heartbeat-name index across Runners.
//
// A nil index is ignored rather than installed: the caller's intent is never
// "remove the cache", and a nil would read as "no shared index".
func WithGateIndex(index *GateIndex) RunnerOption {
	return func(r *Runner) {
		if index != nil {
			r.GateIndex = index
		}
	}
}

// WithStateCache shares one state file cache across Runners.
//
// A nil cache is ignored rather than installed: the caller's intent is never
// "remove the cache", and a nil would read as "no shared cache".
func WithStateCache(cache *StateCache) RunnerOption {
	return func(r *Runner) {
		if cache != nil {
			r.StateCache = cache
		}
	}
}

func NewRunner(out, errOut io.Writer, opts ...RunnerOption) *Runner {
	if out == nil {
		out = os.Stdout
	}
	if errOut == nil {
		errOut = os.Stderr
	}
	config := ConfigFromEnv(os.LookupEnv)
	runner := &Runner{
		Out:       out,
		Err:       errOut,
		Config:    config,
		Now:       libtime.NewCurrentDateTime(),
		Getenv:    os.Getenv,
		Reach:     NewHTTPReachEmitter(config.ScriptsDir, os.Getenv),
		Registrar: NewFileFleetRegistrar(config.WorkerManagerDir),
		Workers:   NewNotWiredLiveWorkers(),
		Registry:  NewIdentityRegistry(),
		Pages:     VaultCLIPageClearer{},
	}
	for _, opt := range opts {
		opt(runner)
	}
	return runner
}

// expandUser is `os.path.expanduser` for the `~` and `~/` forms.
func expandUser(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~"))
}

// epoch reads the injected clock as float seconds, like `time.time()`.
func (r *Runner) epoch() float64 {
	return float64(r.Now.Now().Time().UnixNano()) / 1e9
}

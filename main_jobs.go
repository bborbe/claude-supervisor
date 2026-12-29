// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync"
	"syscall"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
	"github.com/bborbe/claude-supervisor/pkg/handler"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sessioncensus"
	"github.com/bborbe/claude-supervisor/pkg/sessionterminate"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// runFleetPusherOnce runs one scoped wake tick and exits.
//
// It is the probe entry point: `--sessions A,B --send` types only into A and B, so
// the operator's live sessions are untouched, and the default without `--send` is
// a dry run that types nothing at all.
// runOneShotMode runs the sweep-gate and fleet-pusher probe modes, both of which
// must run before the supervisor is built so they never bind the listener and can
// be invoked beside the live daemon.
//
// It reports whether one ran, in which case the caller must stop: the sweep-gate
// mode exits the process itself with its own status, and the fleet-pusher probe
// is a single wake tick with no daemon behind it. Neither writes a heartbeat — a
// probe must not make the watchdog believe the production cadence is alive.
func runOneShotMode(
	ctx context.Context,
	sweepGate sweepGateFlags,
	fleetPusher fleetPusherFlags,
	attentionURL string,
) bool {
	maybeRunReloadFleetCLI(ctx, reloadFleetConfig)
	maybeRunFleetSlashCommandCLI(ctx, fleetSlashCommandConfig)
	maybeRunRestartCLI(ctx, restartConfig)
	if *vaultCoverageCheckFlag {
		os.Exit(runVaultCoverageCheck(ctx, *servedVaultFamiliesFlag))
	}
	if *sweepGate.mode != "" {
		os.Exit(runSweepGateModeProfiled(ctx, sweepGateConfigFromFlags(sweepGate), *sweepGate.mode, *sweepGate.cpuprofile))
	}
	if !*fleetPusher.once {
		return false
	}
	runFleetPusherOnce(ctx, attentionURL, *fleetPusher.sessions, *fleetPusher.send)
	return true
}

// runSweepGateModeProfiled wraps the one-shot sweep-gate mode in a CPU profile
// when profilePath is non-empty, so a perf investigation can attribute the
// mode's cost by function. os.Exit skips deferred calls, so the profile is
// stopped explicitly before the mode's exit code is returned. A profile that
// cannot be started is logged and the mode still runs, so the diagnostic never
// changes the mode's own result.
func runSweepGateModeProfiled(ctx context.Context, cfg sweepgate.Config, mode, profilePath string) int {
	if profilePath == "" {
		return runSweepGateMode(ctx, cfg, mode)
	}
	f, err := os.Create(profilePath)
	if err != nil {
		log.Printf("cpuprofile: create %q: %v", profilePath, err)
		return runSweepGateMode(ctx, cfg, mode)
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		log.Printf("cpuprofile: start: %v", err)
		_ = f.Close()
		return runSweepGateMode(ctx, cfg, mode)
	}
	code := runSweepGateMode(ctx, cfg, mode)
	pprof.StopCPUProfile()
	if err := f.Close(); err != nil {
		log.Printf("cpuprofile: close %q: %v", profilePath, err)
	}
	return code
}

func runFleetPusherOnce(
	ctx context.Context,
	attentionURL string,
	sessions string,
	send bool,
) {
	now := libtime.NewCurrentDateTime()
	store := pkg.NewBoardStore(attentionURL, nil)
	pusher := newFleetPusher(pkg.NewSessionRegistry(""), pkg.NewTabClient(""), store, now)
	pusher.Sessions = splitSessions(sessions)
	pusher.Send = send
	pusher.TickOnce(ctx)
}

// runVaultCoverageCheck reports every configured vault whose flagged rows no
// daemon serves. It returns the exit code: 0 when every such vault is served, 1
// when one is not, 2 when the check itself could not run.
//
// The served set is the operator's recorded deployment fact (--served-vault-families),
// not something this process can derive: each daemon knows only its own family.
func runVaultCoverageCheck(ctx context.Context, servedCSV string) int {
	served := make([]string, 0)
	for _, part := range strings.Split(servedCSV, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			served = append(served, trimmed)
		}
	}
	if len(served) == 0 {
		fmt.Fprintln(os.Stderr,
			"vault-coverage-check: --served-vault-families is required, e.g. 'private,seibert'")
		return 2
	}
	vaults, err := newVaultAPILister().List(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault-coverage-check: read vault config failed: %v\n", err)
		return 2
	}
	issues, err := pkg.CheckVaultCoverage(
		ctx,
		pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		vaults,
		served,
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault-coverage-check: %v\n", err)
		return 2
	}
	for _, issue := range issues {
		fmt.Fprintf(os.Stderr,
			"UNSERVED vault=%s family=%s flagged_page=%q — no daemon serves family %q\n",
			issue.Vault, issue.Family, issue.Page, issue.Family)
	}
	if len(issues) > 0 {
		fmt.Fprintf(os.Stderr,
			"vault-coverage-check: FAIL — %d configured vault(s) hold flagged rows in an "+
				"unserved family\n", len(issues))
		return 1
	}
	fmt.Fprintf(os.Stdout,
		"vault-coverage-check: OK — served families %s cover every configured vault holding "+
			"flagged rows\n", strings.Join(served, ","))
	return 0
}

// runReloadFleetCLI POSTs a fleet reload to the running daemon and prints the
// report as JSON-lines, a summary, and the population diff. It returns the exit
// code: 0 when every session reloaded or had the reload queued in its inbox, 1
// otherwise, 2 on a transport error.
func runReloadFleetCLI(ctx context.Context, daemonURL, sessionsCSV string) int {
	return reloadFleetCLI(ctx, daemonURL, sessionsCSV, os.Stdout, os.Stderr)
}

// reloadFleetCLI is runReloadFleetCLI with injectable writers, so the JSON-lines
// rendering and the exit-code mapping are testable.
func reloadFleetCLI(ctx context.Context, daemonURL, sessionsCSV string, stdout, stderr io.Writer) int {
	raw, ok := postFleetRoute(
		ctx, daemonURL, "/api/1.0/reload-fleet", "reload-fleet",
		map[string][]string{"sessions": splitSessions(sessionsCSV)}, stderr,
	)
	if !ok {
		return 2
	}
	var report pkg.ReloadReport
	if err := json.Unmarshal(raw, &report); err != nil {
		fmt.Fprintf(stderr, "reload-fleet: decode failed: %v\n", err)
		return 2
	}
	counts := map[pkg.ReloadOutcome]int{}
	for _, result := range report.Results {
		line, _ := json.Marshal(result)
		fmt.Fprintln(stdout, string(line))
		counts[result.Outcome]++
	}
	fmt.Fprintf(stderr, "reloaded=%d refused=%d busy=%d queued=%d no-pane=%d unverified=%d\n",
		counts[pkg.OutcomeReloaded], counts[pkg.OutcomeRefused], counts[pkg.OutcomeBusy],
		counts[pkg.OutcomeQueued], counts[pkg.OutcomeNoPane], counts[pkg.OutcomeUnverified])
	writeFleetPopulation(stdout, report.Missing, report.Extra)
	// A queued session is not a failure: the reload is recorded and runs at that
	// session's next turn boundary. Every other non-reloaded outcome still fails.
	settled := counts[pkg.OutcomeReloaded] + counts[pkg.OutcomeQueued]
	if len(report.Results) > 0 && settled == len(report.Results) {
		return 0
	}
	return 1
}

// runFleetSlashCommandCLI delivers one allowlisted slash command to every live
// session and prints the report. It returns the exit code: 0 when every session
// was delivered to or had the command queued in its inbox, 1 otherwise, 2 on a
// transport error.
func runFleetSlashCommandCLI(
	ctx context.Context,
	daemonURL, command, sessionsCSV string,
) int {
	return fleetSlashCommandCLI(ctx, daemonURL, command, sessionsCSV, os.Stdout, os.Stderr)
}

// fleetSlashCommandCLI is runFleetSlashCommandCLI with injectable writers, so the
// JSON-lines rendering and the exit-code mapping are testable.
func fleetSlashCommandCLI(
	ctx context.Context,
	daemonURL, command, sessionsCSV string,
	stdout, stderr io.Writer,
) int {
	raw, ok := postFleetRoute(
		ctx, daemonURL, "/api/1.0/fleet-slash-command", "fleet-slash-command",
		map[string]any{"command": command, "sessions": splitSessions(sessionsCSV)}, stderr,
	)
	if !ok {
		return 2
	}
	var report pkg.FleetCommandReport
	if err := json.Unmarshal(raw, &report); err != nil {
		fmt.Fprintf(stderr, "fleet-slash-command: decode failed: %v\n", err)
		return 2
	}
	counts := map[pkg.FleetOutcome]int{}
	for _, result := range report.Results {
		line, _ := json.Marshal(result)
		fmt.Fprintln(stdout, string(line))
		counts[result.Outcome]++
	}
	fmt.Fprintf(stderr, "delivered=%d refused=%d busy=%d queued=%d no-pane=%d failed=%d\n",
		counts[pkg.FleetDelivered], counts[pkg.FleetRefused], counts[pkg.FleetBusy],
		counts[pkg.FleetQueued], counts[pkg.FleetNoPane], counts[pkg.FleetFailed])
	writeFleetPopulation(stdout, report.Missing, report.Extra)
	settled := counts[pkg.FleetDelivered] + counts[pkg.FleetQueued]
	if len(report.Results) > 0 && settled == len(report.Results) {
		return 0
	}
	return 1
}

// runRestartCLI POSTs one restart to the running daemon and prints its reply.
func runRestartCLI(
	ctx context.Context,
	daemonURL, sessionID, mode, prompt, reason string,
	allowBusy, absent bool,
	stdout, stderr io.Writer,
) int {
	body := map[string]any{"session_id": sessionID}
	if mode != "" {
		body["mode"] = mode
	}
	if prompt != "" {
		body["prompt"] = prompt
	}
	if reason != "" {
		body["reason"] = reason
	}
	if allowBusy {
		body["allow_busy_lapse"] = true
	}
	if absent {
		body["absent"] = true
	}
	raw, ok := postFleetRoute(ctx, daemonURL, "/api/1.0/restart", "restart", body, stderr)
	if !ok {
		return 2
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

// postFleetRoute POSTs body to one fleet route on the running daemon and returns
// the response body. Transport and status failures are written to stderr under
// the given label and reported as ok=false, so both one-shot clients share the
// plumbing without sharing a report shape.
func postFleetRoute(
	ctx context.Context,
	daemonURL, path, label string,
	body any,
	stderr io.Writer,
) ([]byte, bool) {
	raw, err := json.Marshal(body)
	if err != nil {
		fmt.Fprintf(stderr, "%s: marshal failed: %v\n", label, err)
		return nil, false
	}
	url := strings.TrimRight(daemonURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		fmt.Fprintf(stderr, "%s: request failed: %v\n", label, err)
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "%s: daemon unreachable: %v\n", label, err)
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// The body carries the refusal token; printing only the status hides the
		// cause behind "daemon returned 500" (observed 2026-11-30 on a restart).
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		fmt.Fprintf(stderr, "%s: daemon returned %d: %s\n",
			label, resp.StatusCode, strings.TrimSpace(string(detail)))
		return nil, false
	}
	const maxFleetResponseBytes = 1 << 20
	response, err := io.ReadAll(io.LimitReader(resp.Body, maxFleetResponseBytes))
	if err != nil {
		fmt.Fprintf(stderr, "%s: read response failed: %v\n", label, err)
		return nil, false
	}
	return response, true
}

// writeFleetPopulation prints the registry-vs-roster diff both fleet verbs report.
func writeFleetPopulation(stdout io.Writer, missing, extra []string) {
	for _, id := range missing {
		fmt.Fprintf(stdout, "missing: %s\n", id)
	}
	for _, id := range extra {
		fmt.Fprintf(stdout, "extra: %s\n", id)
	}
}

// splitSessions parses the `--sessions` comma list, dropping empties.
func splitSessions(value string) []string {
	ids := make([]string, 0, 2)
	for _, id := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	return ids
}

// sweepGateConfigFromFlags builds the gate's config from its flag group.
//
// Every directory is resolved by WithDefaults; the interval is restored from the
// flag afterwards, because WithDefaults turns a zero interval into the package
// default and 0 is this flag's documented "disabled" value.
//
// The vault's session_project_dir is resolved here, not only in the daemon's
// per-family expansion, so the one-shot modes (`-sweep-gate-mode=check|render|
// tick|invariant`) admit exactly the managers the daemon admits. A manual check
// that answered differently from the running gate would be worse than no check.
// newWakeFunc builds the sweep gate's wake from the ported decision. The guard runs
// in-process (`runWakeGuard` in `pkg/liveness_wake_wiring.go`), the same as the wake
// decision itself — `pane-wake-guard.py` is deleted.
func newWakeFunc(flags sweepGateFlags) func(context.Context, string, string) string {
	home, _ := os.UserHomeDir()
	return pkg.NewWakeFunc(pkg.WakeWiring{
		ManagerStateDir: pkg.ResolveFleetDir(os.Getenv, pkg.ManagerStateDirEnv,
			pkg.DefaultManagerStateDir, home),
		SessionMarkerDir: pkg.ResolveFleetDir(os.Getenv, pkg.SessionMarkerDirEnv,
			pkg.DefaultSessionMarkerDir, home),
		SessionsDir: pkg.ResolveFleetDir(os.Getenv, pkg.SessionsRegistryDirEnv,
			pkg.DefaultSessionsRegistryDir, home),
		Vault:      *flags.vault,
		WeztermBin: pkg.DefaultWeztermBin,
	})
}

func sweepGateConfigFromFlags(flags sweepGateFlags) sweepgate.Config {
	interval := *flags.interval
	vaultAPI := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	cfg := sweepgate.Config{
		Vault:       *flags.vault,
		Subject:     *flags.topic,
		GateVerdict: *flags.gateVerdict,
		Version:     version,
		Subjects:    splitSessions(*flags.topics),
		Armed:       *flags.armed,
		Interval:    interval,
		Wake:        newWakeFunc(flags),
		Asleep:      pkg.WakeSubjectAsleep,
		// The task rows and the goal/topic listings come from the index, not the
		// filesystem. Wired here rather than in startSweepGate because the
		// one-shot modes (check, render, tick) are built from this same
		// constructor, and two wiring points would let a manual render keep
		// reading the vault while the daemon read the index.
		Tasks:        pkg.NewVaultAPITaskSource(vaultAPI),
		SubjectPages: pkg.NewVaultAPISubjectSource(vaultAPI),
	}
	resolved, err := cfg.WithDefaults(context.Background())
	if err != nil {
		log.Printf("sweep gate defaults failed: %v", err)
		return cfg
	}
	resolved.Interval = interval
	vaults := readConfiguredVaults(context.Background())
	resolved.SessionProjectDir = projectDirForVaultPath(vaults, resolved.Vault)
	// Populated here as well as per family: the one-shot modes and the mux handler
	// are built from this constructor, and without it the sibling-ambiguity guard
	// is inert exactly where an operator runs a manual check.
	resolved.SiblingVaults = siblingVaultsFor(
		vaults, vaultNameForPath(vaults, resolved.Vault), resolved.SessionProjectDir,
	)
	resolved.SnapshotQuarantined = snapshotQuarantinedCard(managerfleet.NewScriptCardPoster(
		pkg.ExecScriptRunner{}, expandHome(*attentionAskBinFlag),
	))
	return resolved
}

// snapshotQuarantineProducer is the producer id the quarantine card is posted
// under. The tick is a one-shot process with no session of its own, and the card
// asks nothing (`ack`), so no session has to stay alive to poll an answer back.
const snapshotQuarantineProducer = "claude-wrapper-sweep-gate"

// snapshotQuarantinedCard returns the sweep gate's quarantine report: one card on
// the operator's attention board naming the file that was moved aside.
//
// The dedup key is the quarantined file's own name, which carries the timestamp
// of the quarantine — so a retry of the same quarantine is one card, and a second
// corruption later is a new one.
func snapshotQuarantinedCard(
	cards managerfleet.CardPoster,
) func(ctx context.Context, quarantinedPath string) error {
	return func(ctx context.Context, quarantinedPath string) error {
		return cards.Post(ctx, managerfleet.ParkCard{
			DedupKey: "fleet-snapshot-corrupt:" + filepath.Base(quarantinedPath),
			Payload: "The fleet snapshot did not parse. claude-wrapper moved it to " +
				quarantinedPath + " and wrote a fresh one, so every stall counter " +
				"restarted from zero for one round. The quarantined file is the " +
				"evidence of what wrote it.",
			SessionID: snapshotQuarantineProducer,
		})
	}
}

// readConfiguredVaults returns the configured vaults from vault-api, or nil
// when the list cannot be read.
//
// A nil list widens nothing: every gate then keeps the vault-path-only cwd check,
// which is the pre-existing behaviour rather than a guess at a directory. This
// site deliberately keeps that nil (operator decision, 2026-12-13): the render
// decision is not here — the sweep tick itself skips on an outage — so returning
// the error from this helper would change gate behaviour this row does not own.
func readConfiguredVaults(ctx context.Context) []pkg.Vault {
	vaults, err := newVaultAPILister().List(ctx)
	if err != nil {
		log.Printf("sweep gate: vault list unreadable, no session_project_dir: %v", err)
		return nil
	}
	return vaults
}

// newManagerCensus builds the per-manager lifecycle census that
// GET /api/1.0/managers and the manager_census tool both serve.
//
// It reads the sweep gate's state directories through the gate's own defaults and
// holds nothing between calls, so each face takes its own value and the two still
// answer identically. Contract: docs/manager-census.md.
func newManagerCensus(registry pkg.SessionRegistry) *managerfleet.Census {
	vaultAPI := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	return managerfleet.NewCensus(
		registry,
		newVaultAPILister(),
		vaultAPI,
		sweepgate.Config{
			Tasks:        pkg.NewVaultAPITaskSource(vaultAPI),
			SubjectPages: pkg.NewVaultAPISubjectSource(vaultAPI),
		},
		libtime.NewCurrentDateTime(),
	)
}

// mountManagerDrive wires the unblock drive onto both its surfaces:
// POST /api/1.0/managers/drive and the manager_drive tool share one driver.
//
// ownVault is the same value every open and spawn is refused on, so the drive
// applies the daemon's one rule for "which vault family is mine". It returns the
// Stopper so the flagged tick's auto-close shares the Stop endpoint's close path
// and guards. Contract: docs/manager-census.md § The unblock drive.
func mountManagerDrive(
	mux *http.ServeMux,
	rosterServer *pkg.RosterToolServer,
	registry pkg.SessionRegistry,
	tabs pkg.TabClient,
	ownVault pkg.DaemonVault,
	now libtime.CurrentDateTimeGetter,
	children managerfleet.OwnChildren,
	liveWorkers func(ctx context.Context, managerID string) ([]string, error),
) *managerfleet.Stopper {
	driver := &managerfleet.Driver{
		Census:   newManagerCensus(registry),
		Registry: registry,
		Pane:     managerfleet.NewPane(pkg.NewWeztermPaneJoiner(""), tabs, now),
		OwnVault: ownVault,
		Line:     *managerDriveLineFlag,
		Now:      now,
	}
	rosterServer.Drive = driver
	mux.Handle("/api/1.0/managers/drive", handler.ManagersDrive(driver))

	// The park shares the drive's census, registry, pane, family rule and SLOT: it
	// parks only what the drive has already asked, and never while a drive runs. POST /api/1.0/managers/park and the
	// manager_park tool share one parker. Contract: docs/manager-census.md § The park.
	// The close runs IN-PROCESS: the same guard sequence and the same readers
	// `cmd/close-worker` wires, so the daemon and the binary cannot disagree.
	closeDeps := managerfleet.NewEnvCloseDeps(
		*flaggedTickVaultAPIURL, pkg.NewWeztermPaneJoiner(""), tabs, now)
	parker := &managerfleet.Parker{
		Driver: driver,
		Defer:  managerfleet.NewVaultCLIDeferrer(pkg.ExecCommandRunner{}),
		Closer: managerfleet.NewInProcessCloser(closeDeps),
		Cards: managerfleet.NewScriptCardPoster(
			pkg.ExecScriptRunner{}, expandHome(*attentionAskBinFlag),
		),
	}
	rosterServer.Park = parker
	mux.Handle("/api/1.0/managers/park", handler.ManagersPark(parker))

	// The operator's Stop click from vault-ui: the page's `running` field cleared
	// and its recorded session closed through the same closer the park runs. The
	// flag is untouched. The stop takes the drive's SLOT, as the park does: one
	// drive, park or stop runs at a time. A session this daemon spawned is closed
	// through its own child table (the closer does not know it).
	//
	// OperatorStopCloser is the permissive closer: a stop ends a live session on a
	// page that stays live, so it skips the task gate the plain closer applies.
	// Contract: docs/stop-endpoint.md.
	// The registry terminator is shared by the terminate route and the stop's
	// force path: the second press on Force Close SIGTERMs a non-child session
	// through it, with the same identity check a take-over gets.
	terminator := sessionterminate.New(sessionterminate.ProcessSignaler{})
	stopper := &managerfleet.Stopper{
		Driver:             driver,
		VaultCLI:           pkg.ExecCommandRunner{},
		Closer:             managerfleet.NewInProcessCloser(closeDeps),
		OperatorStopCloser: managerfleet.NewInProcessStopCloser(closeDeps),
		Children:           children,
		Registry:           registry,
		LiveWorkers:        liveWorkers,
		Terminator:         terminator,
	}
	mux.Handle("/api/1.0/stop", handler.Stop(stopper))

	// The board's targeted session termination: a take-over stops the session it
	// replaces here instead of scanning `ps` and signalling a pid itself. It is
	// deliberately NOT the stop route above — a stop clears a page's `running` and
	// its close refuses a mid-turn or gate-held child, while a take-over exists to
	// reach exactly those. Contract: docs/terminate-endpoint.md.
	mux.Handle("/api/1.0/terminate", handler.Terminate(terminator))

	// The one-shot restart route: the same verb the restart_session MCP tool serves,
	// so `fleet-keeper` can reach the guards and the ledger write without
	// a session header.
	mux.Handle("/api/1.0/restart", handler.Restart(rosterServer))
	// Once at start: a park the previous daemon died in the middle of left a subject
	// deferred with its manager still open. Bounded, and it only logs; off the
	// start path so a slow vault-cli cannot delay the listener.
	go parker.ReconcilePending(context.Background(), log.Printf)
	return stopper
}

// runSweepGateMode runs one named mode against the process's stdio.
func runSweepGateMode(ctx context.Context, cfg sweepgate.Config, mode string) int {
	switch mode {
	case "check":
		return sweepgate.Check(ctx, cfg, os.Stdout, os.Stderr)
	case "render":
		return sweepgate.Render(ctx, cfg, os.Stdout, os.Stderr)
	case "tick":
		// One-shot: there is no pass around this tick, so it has no shared reads
		// to reuse and pays the per-subject scan exactly as it always has.
		exit := sweepgate.Tick(ctx, cfg, nil, os.Stdout, os.Stderr, sweepgate.CardBuilder(cfg))
		if exit == sweepgate.ExitChange {
			sweepgate.Wake(ctx, cfg, log.Printf)
		}
		return exit
	case "invariant":
		return sweepgate.Invariant(ctx, cfg, os.Stdout, os.Stderr)
	case "classify":
		return sweepgate.RunClassify(ctx, cfg, os.Stdout, os.Stderr)
	default:
		fmt.Fprintf(os.Stderr,
			"unknown --sweep-gate-mode %q: want check, render, tick, invariant or classify\n", mode)
		return sweepgate.ExitUsage
	}
}

// startSweepGate runs the daemon's periodic tick over every configured subject
// and, unless --sweep-gate-armed-subjects=false, every subject a live manager
// has armed.
//
// An empty vault or a zero interval disables it, and so does an empty subject
// list when armed subjects are off — there is then nothing a pass could tick.
// The disable is announced rather than silent. A stopped runner is named unless
// the context ended, which is a clean stop.
func startSweepGate(ctx context.Context, cfg sweepgate.Config) {
	if cfg.Interval <= 0 || cfg.Vault == "" || (len(cfg.Subjects) == 0 && !cfg.Armed) {
		vaultState := "empty"
		if cfg.Vault != "" {
			vaultState = "set"
		}
		log.Printf("sweep gate disabled (interval=%s subjects=%d armed=%t vault=%s)",
			cfg.Interval, len(cfg.Subjects), cfg.Armed, vaultState)
		return
	}
	runner, err := sweepgate.NewTickRunner(cfg)
	if err != nil {
		log.Printf("sweep gate stopped: %v", err)
		return
	}
	if err := runner.Run(ctx); err != nil && ctx.Err() == nil {
		log.Printf("sweep gate stopped: %v", err)
	}
}

// startBoardDelivery runs the board arms: one process reads the store for every
// child it holds, which is what removes the per-session poller from the headless
// path.
func startBoardDelivery(
	supervisor pkg.Supervisor,
	decider *pkg.PermissionDecider,
	attentionURL string,
	sessions pkg.SessionStore,
	taskIndexCache *fleetsessions.TaskIndexCache,
	vaultIndexCache *fleetboard.VaultIndexCache,
) {
	deliveryCtx, stopDelivery := signal.NotifyContext(
		context.Background(), os.Interrupt, syscall.SIGTERM,
	)
	// A nil session store leaves SessionDir nil, which disables the exited-worker
	// close rather than guessing at ownership.
	var sessionDir func(string) string
	if sessions != nil {
		sessionDir = sessions.Dir
	}
	delivery := &pkg.BoardDelivery{
		Supervisor: supervisor,
		Store:      pkg.NewBoardStore(attentionURL, nil),
		Decider:    decider,
		SessionDir: sessionDir,
		CardCloser: pkg.NewAttentionReasonCloser(attentionURL, nil),
		// Same resolver the roster server builds per call, so both arms decide
		// ownership through one type.
		AnswerTier: answerTierResolver{cache: taskIndexCache, vaultIndexes: vaultIndexCache},
	}
	go func() {
		defer stopDelivery()
		if err := delivery.Run(deliveryCtx); err != nil {
			log.Printf("board delivery stopped: %v", err)
		}
	}()
}

// startFlaggedTick reopens flagged rows that have gone dark.
//
// The close side is deterministic — launchd's idle-reaper closes idle headless
// workers on a 900 s tick — so the reopen side has to be too. It was a model
// step in the fleet round, measured at 0 opens across 100 digests (2026-11-11),
// which is why 19 of 28 eligible flagged tasks sat with no live session.
//
// An interval of 0 disables the tick: a tick wired to a suspect predicate
// reopens rows that are already running.
func startFlaggedTick(
	ctx context.Context,
	interval time.Duration,
	tick *pkg.FlaggedTick,
	ledger pkg.LedgerReader,
	registry pkg.SessionRegistry,
	now libtime.CurrentDateTimeGetter,
) {
	if interval <= 0 {
		log.Printf("flagged tick disabled (--flagged-tick-interval=%s)", interval)
		return
	}
	// The adopt job runs on the same cadence and reads the same stores: both are
	// fleet liveness, and row 4 ran every fleet round.
	go startAdoptTick(ctx, interval, ledger, registry, now)
	if err := tick.Run(ctx); err != nil && ctx.Err() == nil {
		log.Printf("flagged tick stopped: %v", err)
	}
}

// newFlaggedTick builds the reopen tick's wiring once, so the run loop and the
// read endpoint GET /api/1.0/openable share one instance and one decision.
func newFlaggedTick(
	supervisor pkg.ChildLister,
	heartbeats pkg.HeartbeatReader,
	open pkg.OpenExecutor,
	reopener pkg.FlaggedReopener,
	caps pkg.SpawnCaps,
	registry pkg.SessionRegistry,
	ledger pkg.LedgerReader,
	snapshot pkg.LedgerReader,
	now libtime.CurrentDateTimeGetter,
	parked pkg.ParkedHold,
	ownVault pkg.DaemonVault,
	stateDir string,
	interval time.Duration,
	attentionURL string,
	stall pkg.ProgressStallClock,
	autoClose pkg.AutoCloser,
	restarter pkg.Restarter,
	taskIndex *pkg.TaskIndexHolder,
	shared *pkg.SharedIndexSnapshot,
) *pkg.FlaggedTick {
	tick := &pkg.FlaggedTick{
		// The index owns the predicate now: the tick asks vault-api which rows are
		// eligible instead of walking three vault directories, so the tick and every
		// other consumer of "which rows are eligible" cannot disagree. The liveness,
		// owner and branch enrichment stays here — vault-api answers "which rows are
		// eligible", not "may this row open now".
		Source: pkg.VaultAPIFlaggedRowsSource{
			Client:     pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
			Supervisor: supervisor,
			// The census reads its anchors and fleet rows from this tick's refresh.
			Shared: shared,
			// The same holder the roster server reads, so the tick's one task read
			// is what answers the resume guard's lookup.
			TaskIndex:  taskIndex,
			Heartbeats: heartbeats,
			Registry:   registry,
			Now:        now,
		},
		RowsSource: "vault-api",
		// Stamped once, here: a resume whose stop predates this instant is
		// restart-spanning, so it is reported in its own class rather than as
		// could-continue latency that includes the restart.
		ProcessStart: now.Now().Time(),
		Open:         open,
		Reopener:     reopener,
		Caps:         caps,
		Chain:        pkg.NewRegistryChainProbe(registry),
		// The same registry, read once per tick, answers whether a no-session
		// task row's spawn is still live — so the recently-spawned guard ends
		// when the spawn it protects is gone instead of holding the row for the
		// full 90-minute window, and a row is never reopened beside a live
		// session.
		TaskSessions: pkg.NewRegistryTaskSessionProbe(registry),
		Ledger:       ledger,
		// The read-only Openable endpoint serves from the snapshot: it is read per
		// board request and never nudges, so a five-second-old row costs it a stale
		// verdict it already documents. The guard above keeps the raw reader.
		SnapshotLedger: snapshot,
		// The spawn itself runs on a background goroutine so the tick body does
		// not wait for it; the outcome is logged on its own `flagged-tick opened=`
		// line when it finishes.
		AsyncOpen: true,
		// The same `.sleeping` marker the by-name open reads, so the tick's sleep
		// hold and the open endpoint's park rule are one decision rather than two
		// that can disagree.
		SleepMarkers: pkg.NewSweepGateSleepMarkerReader("", now),
		Running:      pkg.VaultCLIRunningSetter{},
		// The same Stopper the Stop endpoint serves, so a held or beyond-floor
		// deferred row's live session is closed through the same guards and the
		// same refusal tokens the operator's Stop uses.
		AutoClose: autoClose,
		// The close pass reads a cached list; the page file is re-read before a
		// `running: false` row is closed.
		StoppedRows: pkg.VaultCLIStoppedRowConfirmer{
			VaultCLI: pkg.ExecCommandRunner{},
			Now:      now,
		},
		// A finished row's session is closed only when no terminal shows it.
		DetachedSessions: pkg.DtachDetachedSessions{Registry: registry},
		// The admitted rows come from that cached list too, so each page is re-read
		// before its session is opened.
		WantedRows: pkg.VaultCLIStoppedRowConfirmer{
			VaultCLI: pkg.ExecCommandRunner{},
			Now:      now,
		},
		// The same restart primitive the reconcile endpoint serves, so a mode
		// switch whose nudge was dropped — or refused busy-target mid-turn —
		// lands on a later tick through the same guards.
		Restarter: restarter,
		// The same liveness sources the reconcile endpoint reads, so the tick
		// measures a live session's actual mode the same way.
		ModeLiveness: pkg.LiveVerdictLiveness{
			Registry:   registry,
			Children:   supervisor.List,
			Heartbeats: heartbeats.Rows,
		},
		// The same vault family the open executor refuses on, applied at row
		// SELECTION: a foreign row is skipped here and never enters the open batch,
		// so this daemon spends no attempt on a row only another daemon can serve.
		OwnVault: ownVault,
		Parked:   parked,
		CacheDir: stateDir,
		// The family's shared progress clock: the open executor clears the same
		// instance on a resume, so a reset cannot be undone by this tick's next
		// in-memory persist.
		Stall:    stall,
		Now:      now,
		Interval: interval,
		// A probe can switch the transient retry off for one row, so the
		// broken-count path fires on its first failure instead of passing on
		// absence. Empty in normal operation.
		OpenRetryDisabled: pkg.ParseRowKeySet(os.Getenv(pkg.OpenRetryDisabledEnv)),
		// The other half of that probe: a row whose open is failed once, with a
		// transient message, so the retry has a failure to recover from. Empty in
		// normal operation.
		OpenFailOnce: pkg.ParseRowKeySet(os.Getenv(pkg.OpenFailOnceEnv)),
	}
	if nudger, ok := reopener.(pkg.FlaggedIdleNudger); ok {
		tick.Idle = nudger
	}
	// The stall escalation needs BOTH halves: the poster to write the card and the
	// lookup that keeps one episode to one card. With no attention URL there is no
	// board to write to, so the escalation stays disabled rather than posting into
	// a relative path — the hold itself is unchanged either way.
	if strings.TrimSpace(attentionURL) != "" {
		poster := pkg.NewAttentionPoster(attentionURL, nil)
		tick.Poster = poster
		// The broken-rows card closes itself at count 0, and after a restart it finds
		// the card the previous build left open through the OPEN-only lookup.
		if closer, ok := poster.(pkg.AttentionCloser); ok {
			tick.CardCloser = closer
		}
		tick.OpenCards = pkg.NewBoardCardLookup(pkg.NewBoardStore(attentionURL, nil))
		// ⚠️ The escalation asks "have I EVER carded this episode", not "is my card still
		// open". The open-only lookup cannot answer that once the operator replies — the
		// card closes, the lookup finds nothing, and a restart re-posts a duplicate.
		tick.Cards = pkg.NewBoardCardHistory(attentionURL, nil)
	}
	return tick
}

// adoptSelf is the adopter the daemon records on a claim.
//
// It is deliberately not a session id: the daemon has no session of its own, and
// the claim's `manager` field must not name one it is not. A non-session holder
// reads as a dead holder to `gate-owner-filter.py`, which fails OPEN — the
// worker's gates route normally until a live manager takes the claim over, the
// safe direction for an adopter that cannot answer a prompt itself.
const adoptSelf = "claude-wrapper"

// startAdoptTick adopts the live workers an exited manager left behind, so their
// gates have one owner. Ported from `adopt-orphans.py` (fleet-round row 4).
//
// ⚠️ The stores are the SCRIPT's own: `ownership-claim.py`'s file and lock, and
// `manager-liveness`'s stand-down markers. A second format or a second marker
// derivation would drift from those writers silently, which is the defect the
// whole port exists to avoid.
func startAdoptTick(
	ctx context.Context,
	interval time.Duration,
	ledger pkg.LedgerReader,
	registry pkg.SessionRegistry,
	now libtime.CurrentDateTimeGetter,
) {
	if interval <= 0 {
		log.Printf("adopt tick disabled (--adopt-tick-interval=%s)", interval)
		return
	}
	tick := &pkg.AdoptTick{
		Ledger:   ledger,
		Registry: registry,
		Claims:   pkg.NewFileClaimStore("", now),
		Subjects: pkg.NewAdoptFileSubjectReader(
			expandHome("~/.claude/state/worker-manager"),
			newVaultAPILister(),
			pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		),
		Self: adoptSelf,
	}
	for {
		result, err := tick.Run(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			log.Printf("job=adopt action=tick failed: %v", err)
		case ctx.Err() != nil:
			return
		default:
			// Printed on EVERY round, including a quiet one: a suppressed line
			// and a round that adopted nothing must not read the same.
			log.Printf("job=adopt action=tick adopted=%d skipped=%d adopted_sessions=%s",
				len(result.Adopted), len(result.Skipped), strings.Join(result.Adopted, ","))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// expandHome resolves a leading `~/`, which neither exec nor the shell expands
// for a flag value that arrives pre-quoted.
func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~/"))
}

// startHeartbeatPoster runs the central heartbeat poster.
//
// It runs beside the HTTP server rather than inside a handler because it is a
// timer, not a request: a session with no supervisor of its own has nothing
// posting for it, and this is what makes liveness independent of which server
// spawned what. The ledger goes in so the poster can tell a finished session
// from a live one, and the registry answers "does this pid exist?" — true for a
// headless worker's child long after its turn ended (see pkg/heartbeat.go's
// terminalLedgerStatuses).
func startHeartbeatPoster(
	ctx context.Context,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatClient,
	ledger pkg.LedgerReader,
	heartbeatInterval time.Duration,
	supervisor pkg.Supervisor,
	tabRecords pkg.TabRecordOwner,
	attentionURL string,
) {
	// The lookup is what stops the poster stamping a constant `idle` over a
	// headless child whose real state the session record carries. It is a type
	// assertion rather than a method on the Supervisor interface, so a supervisor
	// that cannot answer leaves the poster's behaviour exactly as it was.
	opts := []pkg.HeartbeatPosterOption{}
	if lookup, ok := supervisor.(pkg.HeadlessSessionLookup); ok {
		opts = append(opts, pkg.WithHeadlessLookup(lookup))
	}
	// A tab's activity is written to the session record by the tab arm below, so
	// the poster must not also stamp it with a constant `idle`. The writer is
	// passed as the ownership predicate, so the poster skips only a tab whose
	// token bind actually succeeded — a failed bind leaves the tab stamped.
	if tabRecords != nil {
		opts = append(opts, pkg.WithTabRecords(tabRecords))
	}
	// A heartbeat-only session — a live registry entry that is neither a headless
	// child this daemon holds nor a `cli` tab the tab writer adopts — has no
	// record writer otherwise. The poster is the component that stamps it, so it
	// also writes its record, with the same spawner-credential token bind the tab
	// writer uses.
	if writer := sessionRecordWriter(attentionURL); writer != nil {
		opts = append(opts, pkg.WithHeartbeatRecords(
			writer,
			func(ctx context.Context, sessionID string) (string, error) {
				return pkg.BindTabRecordToken(ctx, attentionURL, sessionID)
			},
			pkg.NewLedgerLookup(attentionURL, nil, libtime.NewCurrentDateTime()),
		))
	}
	poster := pkg.NewHeartbeatPoster(registry, heartbeats, ledger, heartbeatInterval, opts...)
	go func() {
		if err := poster.Run(ctx); err != nil {
			log.Printf("heartbeat poster stopped: %v", err)
		}
	}()
}

// startTabRecordWriter starts the tab arm of the session-record writer.
//
// It returns the writer as the poster's ownership predicate, or nil when there is
// no attention-controller endpoint to post to — which is also the signal the
// heartbeat poster reads: with no tab writer the poster must keep stamping tabs,
// because the heartbeat row is then their only published state.
func startTabRecordWriter(
	ctx context.Context,
	registry pkg.SessionRegistry,
	supervisor pkg.Supervisor,
	store pkg.SessionStore,
	attentionURL string,
	spawnDirectory pkg.TabSpawnDirectory,
	ownerResolver pkg.OwnerResolver,
) pkg.TabRecordOwner {
	writer := sessionRecordWriter(attentionURL)
	if writer == nil {
		return nil
	}
	var headless pkg.HeadlessSessionLookup
	if lookup, ok := supervisor.(pkg.HeadlessSessionLookup); ok {
		headless = lookup
	}
	tabWriter := pkg.NewTabRecordWriter(
		registry, headless, writer,
		func(ctx context.Context, sessionID string) (string, error) {
			return pkg.BindTabRecordToken(ctx, attentionURL, sessionID)
		},
		pkg.TabHeartbeatStateDir(), pkg.TabAttentionStateDir(),
		pkg.WithTabRecordStore(store),
		// The tab's role is the spawn ledger's — the tab writer has no other
		// source, and the record carries the same role vocabulary as the
		// headless writer (`ObservedRoleFor`).
		pkg.WithTabRecordLedger(pkg.NewLedgerLookup(attentionURL, nil, libtime.NewCurrentDateTime())),
		// A tab permission prompt a live PermissionRequest hook holds has
		// channel `hook-permission`, so the board keeps its Allow/Deny control.
		pkg.WithTabRecordHookClaims(pkg.NewAttentionHookClaimLookup(attentionURL, nil)),
		// The spawn call's own record of role and owner, so the first post
		// carries both before the ledger row exists.
		pkg.WithTabSpawnDirectory(spawnDirectory),
		// Page stamps, the fleet-manager registration and the spawn chain: how a
		// running tab that became a manager after its start gets its role and
		// owner.
		pkg.WithTabRecordOwnerResolver(ownerResolver),
	)
	go func() {
		if err := tabWriter.Run(ctx); err != nil {
			log.Printf("tab record writer stopped: %v", err)
		}
	}()
	return tabWriter
}

// startDaemonJobs launches the background goroutines that have no HTTP surface.
//
// Both are periodic and long-lived, so they are started together rather than
// inline in main: main is at its funlen ceiling, and grouping them keeps the
// startup order of the serving path readable.
func startDaemonJobs(
	ctx context.Context,
	supervisor pkg.Supervisor,
	tabInbox pkg.TabInbox,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatReader,
	sweepGate sweepGateFlags,
	census sessionCensusFlags,
	censusDaily sessionCensusDailyFlags,
	families []pkg.FamilyConfig,
	shared *pkg.SharedIndexSnapshot,
) {
	// One gate per family: the tick is a subject's only wake source, and a gate
	// bound to one vault withholds every other vault's arms. Measured 2026-12-07:
	// the consolidation onto -family left a single gate on private-personal, so
	// every seibert-brogrammers arm logged `armed in vault seibert-brogrammers`
	// and its manager never ran.
	for _, cfg := range sweepGateConfigs(ctx, sweepGate, families) {
		go startSweepGate(ctx, cfg)
	}

	// The startup deadline is the only verb that can clear a child stuck in
	// `starting`: it never emits an init event, so nothing else reaches it.
	go startStartupSweeper(ctx, supervisor, pkg.StartupSweepInterval)
	// The inbox's catch-all trigger: it delivers what a turn result did not, and
	// it is the only thing that expires an item.
	go startInboxSweeper(ctx, supervisor, tabInbox, pkg.InboxSweepInterval)
	// The per-minute session census. One goroutine, every read bounded.
	go startSessionCensus(
		ctx, census, libtime.NewCurrentDateTime(), supervisor, registry, heartbeats, shared,
	)
	// The day-end idle census. One goroutine, sequential, every read bounded.
	go startSessionCensusDaily(ctx, censusDaily, libtime.NewCurrentDateTime())
}

// startSessionCensus runs the per-minute session census.
//
// It is one goroutine whose every read is bounded, so a slow vault or a slow
// classifier delays the next census and nothing else. An interval of 0
// disables it.
func startSessionCensus(
	ctx context.Context, flags sessionCensusFlags, now libtime.CurrentDateTimeGetter,
	supervisor pkg.ChildLister, registry pkg.SessionRegistry, heartbeats pkg.HeartbeatReader,
	shared *pkg.SharedIndexSnapshot,
) {
	tick := newSessionCensusTick(flags, now, supervisor, registry, heartbeats, shared)
	if tick == nil {
		log.Printf("session census disabled (--session-census-interval=%s)", *flags.interval)
		return
	}
	if err := tick.Run(ctx); err != nil && ctx.Err() == nil {
		log.Printf("session census stopped: %v", err)
	}
}

// startSessionCensusDaily runs the day-end census at its wall-clock time.
func startSessionCensusDaily(
	ctx context.Context, flags sessionCensusDailyFlags, now libtime.CurrentDateTimeGetter,
) {
	tick := newSessionCensusDailyTick(flags, now)
	// Run returns only on a parse failure or a sleep error, and a cancelled
	// context is the normal shutdown path, not a failure to report.
	if err := tick.Run(ctx); ctx.Err() == nil {
		log.Printf("session census daily stopped: %v", err)
	}
}

// sessionCensusDailyDeps carries the optional overrides the wiring test
// injects. Every field defaults to the production value.
type sessionCensusDailyDeps struct {
	Source   sessioncensus.DailySnapshotSource
	Activity sessioncensus.DailyActivitySource
	Closer   sessioncensus.DailyCloserSource
	Writer   sessioncensus.DailyEntryWriter
}

// newSessionCensusDailyTick builds the production tick.
func newSessionCensusDailyTick(
	flags sessionCensusDailyFlags, now libtime.CurrentDateTimeGetter,
) *sessioncensus.DailyTick {
	return newSessionCensusDailyTickWith(flags, now, sessionCensusDailyDeps{})
}

// newSessionCensusDailyTickWith builds the production tick with optional
// overrides.
//
// Every interface field is set to its production implementation: a zero-value
// field is a defect, not a default — a nil source or writer would panic on the
// first tick, which is exactly the run the entry cannot lose.
func newSessionCensusDailyTickWith(
	flags sessionCensusDailyFlags,
	now libtime.CurrentDateTimeGetter,
	deps sessionCensusDailyDeps,
) *sessioncensus.DailyTick {
	tick := &sessioncensus.DailyTick{
		Source: sessioncensus.Source{
			Registry: pkg.NewSessionRegistry(""),
			Index:    pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
			Now:      now,
		},
		Activity: sessioncensus.ActivityReader{},
		Closer:   sessioncensus.CloserReader{},
		Writer: sessioncensus.DailyWriter{
			Path:    expandHome(*flags.goal),
			TempDir: expandHome("~/.claude/state/idle-census"),
			Now:     now,
		},
		At:      *flags.at,
		Carrier: sessioncensus.DailyCarrier,
		PID:     os.Getpid(),
		Now:     now,
	}
	applySessionCensusDailyDeps(tick, deps)
	return tick
}

// applySessionCensusDailyDeps replaces the production fields a test overrides.
// Each override is assigned only when non-nil, so a zero-value override cannot
// blank a production collaborator.
func applySessionCensusDailyDeps(tick *sessioncensus.DailyTick, deps sessionCensusDailyDeps) {
	if deps.Source != nil {
		tick.Source = deps.Source
	}
	if deps.Activity != nil {
		tick.Activity = deps.Activity
	}
	if deps.Closer != nil {
		tick.Closer = deps.Closer
	}
	if deps.Writer != nil {
		tick.Writer = deps.Writer
	}
}

// sessionCensusDeps carries the optional overrides the wiring test injects.
// Every field defaults to the production value.
type sessionCensusDeps struct {
	Source sessioncensus.SnapshotSource
	Tokens sessioncensus.TokenReader
	Fleet  sessioncensus.FleetSource
	Kills  func() *int
	Pusher sessioncensus.Pusher
	// Buffer must be overridden by any test that drives a tick. The production
	// value is the operator's own state directory, and a tick that reaches a
	// working Pushgateway replays and DELETES every entry in it — so leaving the
	// default in place lets `make go-test` drain real buffered payloads.
	Buffer *sessioncensus.Buffer
}

// newSessionCensusTick builds the production tick from the flags, or nil when
// the interval disables it. Split out so the wiring is testable.
func newSessionCensusTick(
	flags sessionCensusFlags, now libtime.CurrentDateTimeGetter,
	supervisor pkg.ChildLister, registry pkg.SessionRegistry, heartbeats pkg.HeartbeatReader,
	shared *pkg.SharedIndexSnapshot,
) *sessioncensus.Tick {
	if *flags.interval <= 0 {
		return nil
	}
	return newSessionCensusTickWith(
		flags, now, supervisor, registry, heartbeats, shared, sessionCensusDeps{},
	)
}

// newSessionCensusTickWith builds the production tick with optional overrides.
//
// Every interface field is set to its production implementation: a zero-value
// field is a defect, not a default — a nil credential runner would panic on the
// first tick, and a nil HTTP client would surface only on the first push, which
// is exactly the minute the census must not lose.
func newSessionCensusTickWith(
	flags sessionCensusFlags,
	now libtime.CurrentDateTimeGetter,
	supervisor pkg.ChildLister,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatReader,
	shared *pkg.SharedIndexSnapshot,
	deps sessionCensusDeps,
) *sessioncensus.Tick {
	tick := &sessioncensus.Tick{
		Source: sessioncensus.Source{
			Registry: pkg.NewSessionRegistry(""),
			Index:    pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
			// The flagged tick's refresh answers the index read while fresh; the
			// direct ListFields read is the fallback.
			Shared: shared,
			Now:    now,
		},
		Tokens: &sessioncensus.TokenCounter{Now: now},
		// The fleet family is read in-process from the Go flagged-rows source —
		// no `python3 scripts/flagged-rows.py --json --no-pane` subprocess.
		Fleet: &sessioncensus.FleetReader{
			Now: now,
			Rows: censusFleetRows{
				Client:     pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
				Supervisor: supervisor,
				Heartbeats: heartbeats,
				Registry:   registry,
				Now:        now,
				Shared:     shared,
				Waits:      &censusWaitReader{now: now, ttl: defaultCensusWaitTTL},
			},
		},
		// The startup-kill counter reads the wrapper log incrementally: only the
		// bytes appended since the previous tick are parsed, not the whole log.
		KillsPath: expandHome("~/Library/Logs/claude-wrapper/stderr.log"),
		Pusher: sessioncensus.PushgatewayPusher{
			URL: *flags.pushgateway,
			Credentials: sessioncensus.TeamVaultCredentials{
				Runner: sessioncensus.ExecCommandRunner{},
			},
			Client: &http.Client{},
		},
		LogPath: expandHome("~/Library/Logs/claude-session-census.log"),
		// The buffer holds every payload a failed push could not land, so an
		// outage of the Pushgateway or of TeamVault costs no interval: the next
		// tick that lands replays them and the FLUSH line names how many.
		Buffer: &sessioncensus.Buffer{
			Dir:   expandHome("~/.claude/state/claude-wrapper/session-census-buffer"),
			Limit: sessioncensus.DefaultBufferLimit,
		},
		Now:              now,
		Interval:         *flags.interval,
		VaultReadTimeout: sessioncensus.DefaultVaultReadTimeout,
		PushTimeout:      sessioncensus.DefaultPushTimeout,
	}
	applySessionCensusDeps(tick, deps)
	return tick
}

// applySessionCensusDeps replaces the production fields a test overrides.
func applySessionCensusDeps(tick *sessioncensus.Tick, deps sessionCensusDeps) {
	if deps.Source != nil {
		tick.Source = deps.Source
	}
	if deps.Tokens != nil {
		tick.Tokens = deps.Tokens
	}
	if deps.Fleet != nil {
		tick.Fleet = deps.Fleet
	}
	if deps.Kills != nil {
		tick.Kills = deps.Kills
	}
	if deps.Pusher != nil {
		tick.Pusher = deps.Pusher
	}
	if deps.Buffer != nil {
		tick.Buffer = deps.Buffer
	}
}

// censusFleetRows reads the session census' fleet rows from the Go
// flagged-rows source, so the census no longer execs scripts/flagged-rows.py.
type censusFleetRows struct {
	Client     pkg.VaultAPIClient
	Supervisor pkg.ChildLister
	Heartbeats pkg.HeartbeatReader
	Registry   pkg.SessionRegistry
	Now        libtime.CurrentDateTimeGetter
	// Shared, when set, is the flagged tick's published snapshot. A fresh one
	// answers the whole read without listing the index or reading a page; the
	// declared-wait set is applied to its rows, so a parked row classifies
	// `parked` exactly as a direct read does.
	Shared *pkg.SharedIndexSnapshot
	// Waits reads the declared-wait session-id set; nil uses a reader built for
	// this call (the production wiring shares one across ticks).
	Waits *censusWaitReader
}

// Rows reads the eligible flagged rows with the declared-wait park signal
// wired, so a parked row classifies `parked` exactly as the Python classifier
// did with --no-pane.
//
// A row carrying RowError — its own page could not be read — is skipped: the
// source leaves its Branch empty, and the census classifier would reject the
// empty branch as outside its state map, blanking the whole fleet family. The
// Python classifier dropped unreadable pages too.
//
// A row that is unflagged or future-deferred is skipped as well: the retired
// Python classifier's eligible() emitted only flagged, due rows for every kind
// (`not flagged` / `deferred` were skipped), while the vault-api source also
// returns unflagged in_progress goals/topics and running rows. Keeping the
// filter here holds the published coverage metric to the same row population.
func (c censusFleetRows) Rows(ctx context.Context) ([]pkg.FlaggedRow, error) {
	reader := c.Waits
	if reader == nil {
		reader = &censusWaitReader{now: c.Now}
	}
	parked := reader.wait(ctx)
	if _, sharedRows, _, ok := c.Shared.Load(
		pkg.DefaultSharedIndexSnapshotMaxAge, c.now(),
	); ok {
		return keptFleetRows(sharedRows, parked), nil
	}
	rows, err := pkg.VaultAPIFlaggedRowsSource{
		Client:     c.Client,
		Supervisor: c.Supervisor,
		Heartbeats: c.Heartbeats,
		Registry:   c.Registry,
		Now:        c.Now,
		Parked:     func(sessionID string) bool { return parked[sessionID] },
	}.Rows(ctx)
	if err != nil {
		return nil, err
	}
	return keptFleetRows(rows, parked), nil
}

// keptFleetRows keeps the classifier's eligible rows — the ones the census
// family counts — and applies the declared-wait park signal to them.
//
// The shared snapshot was built by the flagged tick's source with no park gate
// wired, so a non-LIVE row with a session id carries `resume`; a declared wait
// on that session is exactly the input ResolveBranch turns into `parked`, and
// `parked` sits after every LIVE branch and before `resume`, so rewriting only
// `resume` reproduces the direct read's branch.
func keptFleetRows(rows []pkg.FlaggedRow, parked map[string]bool) []pkg.FlaggedRow {
	kept := make([]pkg.FlaggedRow, 0, len(rows))
	for _, row := range rows {
		if row.RowError != "" {
			continue
		}
		if !row.Flag || row.Deferred {
			continue
		}
		if row.Branch == "resume" && parked[row.SessionID] {
			row.Branch = "parked"
		}
		kept = append(kept, row)
	}
	return kept
}

// now reads the injected clock, defaulting to the wall clock.
func (c censusFleetRows) now() time.Time {
	if c.Now == nil {
		return time.Now()
	}
	return c.Now.Now().Time()
}

// defaultCensusWaitTTL is how long a completed declared-wait set serves the
// census before the next directory scan.
//
// DeclaredWaitIDs lists the attention state directory and re-reads every log
// whose size or mtime moved (measured 2026-12-21 on v0.577.0: 0.70 s of a 240 s
// profile over four 60 s ticks, 0.57 s of it the directory scan). A declaration
// changes only when a session writes a new `Stop` record, and the census
// publishes a coverage count every 60 s, so a set a few minutes old is a
// freshness a monitoring metric tolerates; the per-log candidate cache still
// re-reads every changed log on the next scan.
const defaultCensusWaitTTL = 5 * time.Minute

// censusWaitReader reads the declared-wait session-id set for the census with
// at most one read in flight. DeclaredWaitIDs takes no context and its cost
// grows with the append-only attention logs, so a slow store must not stack one
// abandoned reader per 60 s tick behind the fleet-rows bound: a caller arriving
// while a read runs joins it instead of starting another, and on a context
// deadline the last completed set is returned. A completed set is reused for
// ttl so the directory is scanned once per ttl instead of once per tick.
type censusWaitReader struct {
	// read returns the declared-wait session ids; nil uses
	// declaredwait.DeclaredWaitIDs.
	read func(declaredwait.Config) []string
	// now supplies the clock for the config and the TTL; nil disables the TTL.
	now libtime.CurrentDateTimeGetter
	// ttl is how long a completed set is reused; zero disables the reuse.
	ttl time.Duration

	mu       sync.Mutex
	ids      map[string]bool
	at       time.Time
	inflight chan struct{}
}

// wait returns the declared-wait set. When ctx expires before the read
// finishes it returns the last completed set (empty when none has completed)
// rather than failing the whole fleet family.
func (r *censusWaitReader) wait(ctx context.Context) map[string]bool {
	r.mu.Lock()
	if r.freshLocked() {
		ids := r.ids
		r.mu.Unlock()
		return orEmptySet(ids)
	}
	if done := r.inflight; done != nil {
		last := r.ids
		r.mu.Unlock()
		select {
		case <-done:
			return r.current()
		case <-ctx.Done():
			return orEmptySet(last)
		}
	}
	done := make(chan struct{})
	r.inflight = done
	read := r.read
	if read == nil {
		read = declaredwait.DeclaredWaitIDs
	}
	cfg := declaredwait.Config{}
	if r.now != nil {
		cfg.Now = r.now.Now().Time()
	}
	go func() {
		list := read(cfg)
		ids := make(map[string]bool, len(list))
		for _, sid := range list {
			ids[sid] = true
		}
		r.mu.Lock()
		r.ids = ids
		if r.now != nil {
			r.at = r.now.Now().Time()
		}
		r.inflight = nil
		close(done)
		r.mu.Unlock()
	}()
	r.mu.Unlock()
	select {
	case <-done:
		return r.current()
	case <-ctx.Done():
		r.mu.Lock()
		last := r.ids
		r.mu.Unlock()
		return orEmptySet(last)
	}
}

// freshLocked reports whether a completed set is still inside its TTL. The
// caller holds r.mu.
func (r *censusWaitReader) freshLocked() bool {
	if r.ids == nil || r.ttl <= 0 || r.now == nil {
		return false
	}
	return r.now.Now().Time().Sub(r.at) < r.ttl
}

// current returns the last completed set under the lock.
func (r *censusWaitReader) current() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return orEmptySet(r.ids)
}

// orEmptySet normalises a nil set to an empty map.
func orEmptySet(ids map[string]bool) map[string]bool {
	if ids == nil {
		return map[string]bool{}
	}
	return ids
}

// sweepGateConfigs returns one gate config per vault family the daemon serves.
//
// A single family yields exactly the config the global flags describe, which is
// the single-vault daemon's behaviour unchanged. A consolidated daemon yields one
// per family, each carrying that family's vault, topics and cadence — the values
// its own pre-consolidation daemon ran with.
//
// The arm-marker StateDir stays the global one in every config: the markers are
// machine-global, so each gate must read the whole store and withhold the arms
// belonging to another vault.
func sweepGateConfigs(
	ctx context.Context,
	flags sweepGateFlags,
	families []pkg.FamilyConfig,
) []sweepgate.Config {
	// One vault-cli read for the whole expansion: the constructor already resolved
	// the primary's project dir, and resolving it again per family would shell out
	// once more for an answer this pass already holds.
	return gateConfigsFromVaults(
		sweepGateConfigFromFlags(flags), families, readConfiguredVaults(ctx),
	)
}

// gateConfigsFromVaults expands the base config over the families a daemon
// serves, using the configured vaults to resolve each family's path and
// session_project_dir.
//
// Split from sweepGateConfigs so the expansion is testable without shelling out
// to vault-cli: the exec is the part a unit test must not depend on.
func gateConfigsFromVaults(
	base sweepgate.Config,
	families []pkg.FamilyConfig,
	vaults []pkg.Vault,
) []sweepgate.Config {
	base.SessionProjectDir = projectDirForVaultPath(vaults, base.Vault)
	base.SiblingVaults = siblingVaultsFor(
		vaults, vaultNameForPath(vaults, base.Vault), base.SessionProjectDir,
	)
	if len(families) <= 1 {
		return []sweepgate.Config{base}
	}
	configs := make([]sweepgate.Config, 0, len(families))
	for _, family := range families {
		name := strings.TrimSpace(family.Vault.Name)
		if name == "" {
			continue
		}
		cfg := base
		// An unconfigured vault still gets a path: the family's own, then the
		// primary's. A gate with no vault is silently disabled, so an unreadable
		// vault-cli list must not take the whole family offline.
		cfg.Vault = vaultPathForName(vaults, name, family.Vault.Path)
		if strings.TrimSpace(cfg.Vault) == "" {
			cfg.Vault = base.Vault
		}
		cfg.SessionProjectDir = projectDirFor(vaults, name)
		cfg.SiblingVaults = siblingVaultsFor(vaults, name, cfg.SessionProjectDir)
		// Per-subject files are keyed by slug alone, so two families ticking the
		// same slug would overwrite each other's digest — and a digest that flips
		// is a verdict change, which fires the manager wake every pass. Each gate
		// gets its own output root; the arm markers stay in the shared StateDir.
		cfg.OutputDir = filepath.Join(base.StateDir, "vaults", gateOutputDirName(name))
		// The settled-ask memory is slug-keyed too: shared, one family's settled
		// ask would suppress the other's identical slug.
		cfg.SettledDir = filepath.Join(cfg.OutputDir, "settled")
		if len(family.Topics) > 0 {
			cfg.Subjects = append([]string(nil), family.Topics...)
		}
		if family.Interval > 0 {
			cfg.Interval = family.Interval
		}
		configs = append(configs, cfg)
	}
	if len(configs) == 0 {
		return []sweepgate.Config{base}
	}
	return configs
}

// gateOutputDirName turns a vault name into a directory name for that gate's own
// files.
//
// The rule itself lives in sweepgate.GateOutputDirName: the reader needs the same
// mapping when `?vault=<family>` resolves a directory, and two copies would let
// the selector name a directory the gates never write to.
func gateOutputDirName(vaultName string) string {
	return sweepgate.GateOutputDirName(vaultName)
}

// vaultPathForName resolves a family's vault path from vault-cli config, falling
// back to the path the family itself carries.
func vaultPathForName(vaults []pkg.Vault, name, fallback string) string {
	for _, vault := range vaults {
		if vault.Name == name && vault.Path != "" {
			return vault.Path
		}
	}
	return fallback
}

// projectDirFor returns the named vault's configured session_project_dir, or ""
// when the vault configures none.
func projectDirFor(vaults []pkg.Vault, name string) string {
	for _, vault := range vaults {
		if vault.Name == name {
			return strings.TrimSpace(vault.SessionProjectDir)
		}
	}
	return ""
}

// siblingVaultsFor returns the roots of the other vaults whose sessions run from
// the same session_project_dir as the named vault.
//
// These are the vaults an unregistered arm cannot be told apart from: the cwd is
// identical for every one of them, so a sibling holding the same page slug makes
// the arm ambiguous. An empty project dir has no siblings — it binds to one vault.
//
// Compared by resolved path, not by the configured string: `~/x`, `/Users/…/x` and
// a symlinked spelling of the same directory all name one project dir, and a
// string compare would miss the sibling — silently reinstating the cross-tick this
// refusal exists to prevent.
func siblingVaultsFor(vaults []pkg.Vault, name, projectDir string) []string {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" {
		return nil
	}
	want := canonicalPath(projectDir)
	siblings := make([]string, 0, len(vaults))
	for _, vault := range vaults {
		if vault.Name == name || strings.TrimSpace(vault.Path) == "" {
			continue
		}
		other := strings.TrimSpace(vault.SessionProjectDir)
		if other == "" {
			continue
		}
		if canonicalPath(other) == want {
			siblings = append(siblings, vault.Path)
		}
	}
	return siblings
}

// projectDirForVaultPath returns the session_project_dir of the vault configured
// at dir, or "" when no entry matches or it configures none.
//
// Matched by resolved path rather than by name: -sweep-gate-vault carries a path,
// and a name can be spelled several ways across a config that has been renamed.
func projectDirForVaultPath(vaults []pkg.Vault, dir string) string {
	name := vaultNameForPath(vaults, dir)
	if name == "" {
		return ""
	}
	return projectDirFor(vaults, name)
}

// vaultNameForPath returns the name of the vault configured at dir, or "".
func vaultNameForPath(vaults []pkg.Vault, dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return ""
	}
	want := canonicalPath(trimmed)
	for _, vault := range vaults {
		if vault.Path == "" {
			continue
		}
		if canonicalPath(vault.Path) == want {
			return vault.Name
		}
	}
	return ""
}

// canonicalPath resolves a path's symlinks, falling back to its absolute form.
func canonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		if absolute, absErr := filepath.Abs(resolved); absErr == nil {
			return absolute
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return absolute
}

// startInboxSweeper expires overdue inbox items and delivers the ones whose
// child reached a turn boundary with nothing to announce it.
//
// A turn result triggers its own delivery; this covers what unblocks a child
// without one — an answered question, a sequence releasing the session lock, a
// write that failed and is worth another attempt. It runs on the process
// lifetime, like the startup sweeper beside it.
//
// The tab inbox shares the tick, and goes first: its sweep only starts deliveries,
// while the supervisor's waits for its writes.
func startInboxSweeper(
	ctx context.Context,
	supervisor pkg.Supervisor,
	tabInbox pkg.TabInbox,
	interval time.Duration,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if tabInbox != nil {
				tabInbox.Sweep(ctx)
			}
			supervisor.SweepInbox(ctx)
		}
	}
}

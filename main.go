// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/a2a"
	"github.com/bborbe/claude-supervisor/pkg/askedledger"
	"github.com/bborbe/claude-supervisor/pkg/check"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
	"github.com/bborbe/claude-supervisor/pkg/handler"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/senddeliverydrill"
	"github.com/bborbe/claude-supervisor/pkg/sessioncensus"
	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// shutdownGrace is how long a response already being written may finish after the
// drain. Together with the drain bound it must stay under launchd's 5 s
// ExitTimeOut: the drain defaults to 4 s, so 500 ms leaves the process room to
// log its own exit instead of being SIGKILLed mid-line.
const shutdownGrace = 500 * time.Millisecond

// launchdExitTimeout is the job's `exit timeout`, after which launchd SIGKILLs the
// process. The drain bound and the shutdown grace together must fit inside it.
const launchdExitTimeout = 5 * time.Second

// version is the released tag, stamped at build time by GoReleaser's
// `-X main.version={{ .Tag }}` ldflag. It stays "dev" for a local
// `go build` / `go run`, so `claude-wrapper --version` reports the release the
// binary came from rather than a hand-built copy's guess.
var version = "dev"

// flaggedTickFlags are the reopen tick's flags, registered together so main
// stays inside its length budget.
type flaggedTickFlags struct {
	interval *time.Duration
}

// flaggedTickVaultAPIURL points at the local vault-api, which now owns the
// flagged predicate. It is a package-level flag because the tick's wiring is
// several call frames below where the flags are parsed; a tick with no reachable
// index skips rather than falling back to reading pages.
var flaggedTickVaultAPIURL = flag.String("vault-api-url", pkg.DefaultVaultAPIURL,
	"base URL of the local vault-api the flagged tick reads its rows from")

// daemonVaultFlag names the vault(s) this daemon serves, so a spawn or open into
// another vault family is refused. A comma-separated list makes one daemon serve
// several families — the consolidated deployment, where a row has exactly one
// owner. Package-level because main is at its funlen ceiling; it defaults to the
// vault of -sweep-gate-vault when empty.
var daemonVaultFlag = flag.String("vault", "",
	"vault name(s) this daemon serves, comma-separated; a spawn or open into another "+
		"vault family is refused. Defaults to the vault of -sweep-gate-vault")

// familyFlag collects the repeated -family values that give a consolidated
// daemon one config per vault family. Empty means the global flags describe the
// single family — every deployment that predates consolidation.
type familyFlag []string

// String renders the collected values for the flag package's usage output.
func (f *familyFlag) String() string { return strings.Join(*f, " | ") }

// Set appends one -family value.
func (f *familyFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

var familyFlags familyFlag

func init() {
	flag.Var(&familyFlags, "family",
		"one vault family this daemon serves: vault=<name>,state-dir=<path>,interval=<dur>,"+
			"topics=<a;b>,fleet-pusher=<bool>; repeatable. Omitted fields inherit the global flags")
}

// managerDriveLineFlag is the line the unblock drive types into a waiting
// manager's pane. It is daemon configuration and never a request field, so a
// caller of the drive cannot choose what gets typed. Package-level for the same
// reason daemonVaultFlag is.
var managerDriveLineFlag = flag.String("manager-drive-line", managerfleet.DefaultDriveLine,
	"line POST /api/1.0/managers/drive types into a waiting manager's pane")

// attentionAskBinFlag is the attention-ask binary the manager park runs,
// resolved like the open endpoint's: a flag whose default is the installed
// attention-controller binary, tilde-expanded at wiring.
var attentionAskBinFlag = flag.String("attention-ask-bin", pkg.DefaultAttentionAskBin,
	"path to the attention-ask binary, which posts the manager park's repeated-park card")

// vaultCoverageCheckFlag runs the vault-coverage check and exits, so the check
// runs beside the live daemons without binding a listener.
var vaultCoverageCheckFlag = flag.Bool("vault-coverage-check", false,
	"report configured vaults whose flagged rows sit in a family no daemon serves, then exit")

// servedVaultFamiliesFlag is the recorded set of vault families a daemon serves.
//
// It is the "one readable place" the coverage check reads: the families a live
// daemon answers for, comma-separated (e.g. "private,seibert"). It is a flag
// rather than a derived read because a single daemon knows only its own family —
// the union is a deployment fact, not something any one process can observe.
var servedVaultFamiliesFlag = flag.String("served-vault-families", "",
	"comma-separated vault families a running daemon serves, e.g. 'private,seibert'; "+
		"required by -vault-coverage-check")

// vaultProbeIntervalFlag is the cadence of the Full Disk Access probe.
//
// The probe exists because `brew upgrade --cask claude-wrapper` replaces the
// binary under a running daemon and macOS re-evaluates the Full Disk Access
// grant against the new one: every vault read then returns EPERM and the daemon
// says so only on stderr. 0 disables the probe.
var vaultProbeIntervalFlag = flag.Duration("vault-probe-interval", pkg.DefaultVaultProbeInterval,
	"how often to check that the daemon can still read each configured vault; 0 disables the probe")

func registerFlaggedTickFlags() flaggedTickFlags {
	return flaggedTickFlags{
		interval: flag.Duration("flagged-tick-interval", pkg.DefaultFlaggedTickInterval,
			"how often to reopen flagged rows that have gone dark; 0 disables the tick"),
	}
}

// openFlags are the open endpoint's script paths, registered together so main
// stays inside its length budget.
type openFlags struct {
	managerLauncherScript *string
}

func registerOpenFlags() openFlags {
	return openFlags{
		managerLauncherScript: flag.String("manager-launcher-script",
			pkg.DefaultManagerLauncherScript,
			"path to claude-supervisor's manager-launcher.py, which resolves a goal or topic manager's launcher"),
	}
}

// openScriptPaths are the open endpoint's script paths, expanded.
type openScriptPaths struct {
	managerLauncher string
}

// openPathsFromFlags expands the flag values, since neither exec nor the shell
// expands a leading `~/` in a pre-quoted flag value.
func openPathsFromFlags(flags openFlags) openScriptPaths {
	return openScriptPaths{
		managerLauncher: expandHome(*flags.managerLauncherScript),
	}
}

// fleetPusherFlags are the wake tick's and watchdog's flags, registered together
// so main stays inside its length budget.
type fleetPusherFlags struct {
	interval      *time.Duration
	heartbeat     *string
	watchInterval *time.Duration
	watchMaxAge   *time.Duration
	once          *bool
	send          *bool
	sessions      *string
}

func registerFleetPusherFlags() fleetPusherFlags {
	return fleetPusherFlags{
		interval: flag.Duration("fleet-pusher-interval", pkg.DefaultFleetPusherInterval,
			"how often to wake idle tab sessions; 0 disables the tick"),
		heartbeat: flag.String("fleet-pusher-heartbeat",
			"~/.claude/state/fleet-pusher/heartbeat",
			"heartbeat file the wake tick stamps and the watchdog reads"),
		watchInterval: flag.Duration("fleet-pusher-watch-interval",
			pkg.DefaultFleetPusherWatchInterval,
			"how often the wake tick's heartbeat is checked; 0 disables the watchdog"),
		watchMaxAge: flag.Duration("fleet-pusher-watch-max-age",
			pkg.DefaultFleetPusherMaxAge,
			"heartbeat age past which the wake cadence is declared dead"),
		once: flag.Bool("fleet-pusher-once", false,
			"run one wake tick and exit, for a scoped probe; never binds the listener"),
		send: flag.Bool("send", false,
			"type into idle sessions in a --fleet-pusher-once probe; the daemon's own tick always sends"),
		sessions: flag.String("sessions", "",
			"comma-separated session ids to scope a --fleet-pusher-once probe to; the daemon's tick covers every live session"),
	}
}

// sweepGateFlags are the sweep gate's flags, registered together so main stays
// inside its length budget.
type sweepGateFlags struct {
	mode        *string
	topic       *string
	vault       *string
	topics      *string
	interval    *time.Duration
	armed       *bool
	gateVerdict *string
	cpuprofile  *string
}

func registerSweepGateFlags() sweepGateFlags {
	return sweepGateFlags{
		mode: flag.String("sweep-gate-mode", "",
			"one of check, render, tick or invariant; empty runs no one-shot mode"),
		topic: flag.String("sweep-gate-topic", "",
			"the single subject a one-shot mode runs against"),
		vault: flag.String("sweep-gate-vault", "",
			"vault root; empty disables every sweep gate path"),
		topics: flag.String("sweep-gate-topics", "",
			"comma-separated subjects the daemon tick covers"),
		interval: flag.Duration("sweep-gate-interval", sweepgate.DefaultInterval,
			"how often the daemon tick runs; 0 disables it"),
		armed: flag.Bool("sweep-gate-armed-subjects", true,
			"also tick every subject a live manager has armed a loop for, beyond --sweep-gate-topics; false restores the configured list alone"),
		gateVerdict: flag.String("sweep-gate-gate-verdict", "",
			"the gate's last stdout line, handed to the classify mode so a gate-level fail-open is reported once per distinct reason"),
		cpuprofile: flag.String("sweep-gate-cpuprofile", "",
			"write a CPU profile of the one-shot sweep-gate mode to this path; empty disables it"),
	}
}

// sessionCensusFlags are the session census' flags, registered together so
// main stays inside its length budget.
type sessionCensusFlags struct {
	interval    *time.Duration
	pushgateway *string
}

func registerSessionCensusFlags() sessionCensusFlags {
	return sessionCensusFlags{
		interval: flag.Duration("session-census-interval", sessioncensus.DefaultInterval,
			"how often the session census runs; 0 disables it"),
		pushgateway: flag.String("session-census-pushgateway", sessioncensus.DefaultPushgatewayURL,
			"pushgateway base URL, for a probe against another group"),
	}
}

// sessionCensusDailyFlags are the day-end census' flags, registered
// together so main stays inside its length budget.
type sessionCensusDailyFlags struct {
	at   *string
	once *bool
	goal *string
}

func registerSessionCensusDailyFlags() sessionCensusDailyFlags {
	return sessionCensusDailyFlags{
		at: flag.String("session-census-daily-at", sessioncensus.DefaultDailyAt,
			"local wall-clock time the day-end entry is written, HH:MM"),
		once: flag.Bool("session-census-daily-once", false,
			"render and write one day-end entry for the current local date and exit"),
		goal: flag.String("session-census-daily-goal",
			expandHome("~/vaults/private-personal/24 Goals/No Session Sits Idle Unnoticed and a Lapsed Manager Is Detected.md"),
			"the goal page the day-end entry is inserted into"),
	}
}

// reloadFleetFlags are the one-shot reload-fleet client's flags, registered
// together so main stays inside its funlen budget.
type reloadFleetFlags struct {
	enabled  *bool
	daemon   *string
	sessions *string
}

func registerReloadFleetFlags() reloadFleetFlags {
	return reloadFleetFlags{
		enabled: flag.Bool("reload-fleet", false,
			"POST a fleet reload to the running daemon and exit (one-shot client)"),
		daemon: flag.String("daemon-url", "http://localhost:18090",
			"base URL of the running claude-wrapper daemon, for --reload-fleet"),
		sessions: flag.String("reload-sessions", "",
			"comma-separated session ids to scope --reload-fleet to; empty means every live session"),
	}
}

// reloadFleetConfig registers the reload-fleet flags at package init, before
// flag.Parse, so main needs no local for them.
var reloadFleetConfig = registerReloadFleetFlags()

// maybeRunReloadFleetCLI runs the reload-fleet client and exits when its flag is
// set. It is a thin HTTP client: it POSTs to the running daemon and exits, so it
// needs no supervisor and binds no listener.
func maybeRunReloadFleetCLI(ctx context.Context, flags reloadFleetFlags) {
	if *flags.enabled {
		os.Exit(runReloadFleetCLI(ctx, *flags.daemon, *flags.sessions))
	}
}

// fleetSlashCommandFlags are the one-shot fleet-slash-command client's flags. The
// daemon URL is shared with --reload-fleet: one daemon, one address.
type fleetSlashCommandFlags struct {
	command  *string
	sessions *string
}

func registerFleetSlashCommandFlags() fleetSlashCommandFlags {
	return fleetSlashCommandFlags{
		command: flag.String("fleet-slash-command", "",
			"POST one allowlisted slash command to every live session and exit (one-shot client)"),
		sessions: flag.String("fleet-sessions", "",
			"comma-separated session ids to scope --fleet-slash-command to; empty means every live "+
				"session, and is refused for /effort, /model, /color and /rename"),
	}
}

// fleetSlashCommandConfig registers the flags at package init, before flag.Parse.
var fleetSlashCommandConfig = registerFleetSlashCommandFlags()

// restartFlags are the one-shot restart client's flags. The daemon URL is shared
// with --reload-fleet: one daemon, one address.
type restartFlags struct {
	session   *string
	mode      *string
	prompt    *string
	reason    *string
	allowBusy *bool
	absent    *bool
}

func registerRestartFlags() restartFlags {
	return restartFlags{
		session: flag.String("restart-session", "",
			"restart ONE session id and exit (one-shot client)"),
		mode: flag.String("restart-mode", "",
			"carried (default), headless or interactive — headless/interactive override Rule 2"),
		prompt: flag.String("restart-prompt", "",
			"the opening turn the resumed session works; required for a headless restart"),
		reason: flag.String("restart-reason", "",
			"why the restart was requested, recorded in the reply"),
		allowBusy: flag.Bool("restart-allow-busy", false,
			"lift busy-target for the one caller that resumes mid-turn by design"),
		absent: flag.Bool("restart-absent", false,
			"resume a session with NO live process (the fleet-keeper's --absent path): no pid is killed"),
	}
}

// restartConfig registers the flags at package init, before flag.Parse.
var restartConfig = registerRestartFlags()

// maybeRunRestartCLI runs the restart client and exits when its flag is set.
func maybeRunRestartCLI(ctx context.Context, flags restartFlags) {
	if *flags.session != "" {
		os.Exit(runRestartCLI(
			ctx, *reloadFleetConfig.daemon, *flags.session, *flags.mode,
			*flags.prompt, *flags.reason, *flags.allowBusy,
			*flags.absent, os.Stdout, os.Stderr,
		))
	}
}

// maybeRunFleetSlashCommandCLI runs the fleet-slash-command client and exits when
// its flag is set. Like --reload-fleet it is a thin HTTP client: it POSTs to the
// running daemon and exits, so it needs no supervisor and binds no listener.
func maybeRunFleetSlashCommandCLI(ctx context.Context, flags fleetSlashCommandFlags) {
	if *flags.command != "" {
		os.Exit(runFleetSlashCommandCLI(
			ctx, *reloadFleetConfig.daemon, *flags.command, *flags.sessions,
		))
	}
}

// preFlagCommands are the helpers main.go dispatches itself, before flag.Parse, so
// their subcommand word is not mistaken for a positional the daemon ignores.
// `claude-wrapper check <name>` is the Makefile's lint entry point, so a missing
// entry here is a broken build, not a convenience loss.
var preFlagCommands = map[string]func(argv []string) int{
	"asked-ledger": func(argv []string) int {
		return askedledger.NewStore().Run(argv)
	},
	"check": func(argv []string) int {
		return check.Run(argv, os.Stdout, os.Stderr)
	},
	"send-delivery-drill": func(argv []string) int {
		return senddeliverydrill.New().Run(argv)
	},
}

// subcommandContext returns the context a one-shot subcommand runs under for
// its lifetime.
func subcommandContext() context.Context {
	return context.Background()
}

func main() {
	// A registered subcommand name is a one-shot helper, never the daemon. It runs
	// before flag.Parse so the helper's own flags never reach the global flag set.
	if code, handled := dispatchSubcommand(os.Args); handled {
		os.Exit(code)
	}
	// These three run before flag parsing, so their subcommand word is not mistaken
	// for a positional the daemon ignores. Registered in a table rather than as
	// three inline ifs so `refuseUnknownSubcommand` asks the same question they
	// answer instead of keeping a list that can drift.
	if len(os.Args) > 1 {
		if run, found := preFlagCommands[os.Args[1]]; found {
			os.Exit(run(os.Args[2:]))
		}
	}

	f := registerMainFlags()
	flag.Parse()

	if *f.showVersion {
		fmt.Println(version)
		return
	}

	// The ported helper subcommands run before anything binds a listener, so they
	// can be invoked beside the live daemon.
	if code, handled := helperCommand(flag.Args(), os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}

	// Every one-shot handler has now had its chance, and nothing has bound a
	// listener yet. A positional word still unclaimed here is a mistyped
	// subcommand — refuse it instead of ignoring it and starting the daemon. A
	// stale build missing a helper used to fall through to daemon mode, and the
	// daemon it booted orphaned a child when the caller's timeout killed it.
	if code, refused := refuseUnknownSubcommand(flag.Args(), os.Stderr); refused {
		os.Exit(code)
	}

	if *f.mcpStdio {
		runMCPStdio(*f.mcpLog, *f.wrapperURL, *f.sessionID, *f.mcpHold)
		return
	}

	// One signal context for the whole process. It replaces the poster-only
	// NotifyContext this used to build: that one registered a handler (suppressing
	// Go's default SIGTERM) then unregistered it, so the FIRST SIGTERM did nothing
	// and the daemon only died on the second or a SIGKILL.
	ctx, stop := signalContext()
	defer stop()

	// Both one-shot modes run before the supervisor is built, so they never bind
	// the listener and can be invoked beside the live daemon.
	if runOneShotMode(ctx, f.sweepGate, f.fleetPusher, *f.attentionURL) {
		return
	}
	// The crashed-managers scan is a second one-shot: it never builds the
	// supervisor. It exits the process when its mode flag is set.
	maybeRunCrashedManagers(ctx)
	// The unclaimable-tasks render is another one-shot: it reads, prints and exits.
	maybeRunUnclaimableTasks(ctx)
	// The expired-defer count is another one-shot: it reads, prints and exits.
	maybeRunExpiredDefer(ctx)
	// The a2a-liveness resolution is another one-shot: it reads, prints and exits.
	maybeRunA2ALiveness(ctx)
	// The sweep-buckets read is another one-shot: it reads, prints and exits.
	maybeRunSweepBuckets(ctx)
	// The day-end census one-shot renders and writes one entry, then exits.
	maybeRunSessionCensusDailyOnce(ctx, f.sessionCensusDaily)

	now := libtime.NewCurrentDateTime()
	// One decider, shared: the policy path and the board path must write their
	// records through the same writer or `permissions.jsonl` interleaves two
	// half-open files.
	decider := &pkg.PermissionDecider{Log: pkg.NewPermissionLog(*f.permissionLog, now), Now: now}
	// The family list is built before the session store, because the store routes
	// each session to its own family's state root: a seibert spawn must land under
	// the seibert root, and the mapping is only knowable once the families are.
	families, familiesErr := pkg.BuildFamilyConfigs(
		ctx, familyFlags,
		*daemonVaultFlag, *f.sweepGate.vault,
		*f.stateDir, *f.flagged.interval, splitSessions(*f.sweepGate.topics),
		*f.fleetPusher.interval > 0,
	)
	if familiesErr != nil {
		log.Fatalf("family config: %v", familiesErr)
	}
	store := pkg.NewSessionStoreWithFamilies(*f.stateDir, pkg.FamilySessionRoots(families))
	parkedGate := newParkedGate(*f.stateDir, *f.attentionURL, now)
	// One lock set for every writer that can put a turn on a child: a sequence,
	// a plain message and an inbox delivery on the same child must not interleave.
	// It is built before the supervisor because the supervisor is one of those
	// writers.
	locks := pkg.NewSessionLocks()
	supervisor, ledger := newSupervisor(
		ctx, *f.claudeBin, *f.listen, *f.attentionURL, store, decider, *f.permissionTimeout, now,
		taskResolverFromFlags(
			*f.closeOnTerminalTaskDirs,
			pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
			servedVaultNames(families),
		), *f.stateDir, locks,
	)
	// Re-adoption runs before the listener opens, so a supervisor that connects the
	// instant the port is up already sees the sessions that survived the restart.
	if report, adoptErr := supervisor.Adopt(ctx); adoptErr != nil {
		log.Printf("WARNING: re-adopt failed: %v", adoptErr)
	} else {
		// Both lines on every pass, including a quiet one: a suppressed summary
		// and a pass that adopted nothing must not read the same, and the
		// skipped ids are what make a dropped record visible instead of absent.
		log.Printf("re-adopted %d live session(s) from the previous daemon", len(report.Adopted))
		log.Printf("job=adopt action=restart adopted=%d skipped=%d skipped_sessions=%s",
			len(report.Adopted), len(report.Skipped), strings.Join(report.SkippedSessions(), ","))
	}

	sequencer := pkg.NewSequencer(
		supervisor, libtime.NewCurrentDateTime(), locks, 30*time.Minute)

	registry := pkg.NewSessionRegistry("")
	heartbeats := pkg.NewHeartbeatClient(*f.attentionURL, nil)
	tabInbox := newTabInbox(ctx, *f.stateDir, registry, locks)
	mux := newMux(
		supervisor, sequencer, locks, tabInbox,
		registry, heartbeats,
		sweepGateConfigFromFlags(f.sweepGate),
		*f.listen, *f.mcpTurnTimeout,
		libtime.NewCurrentDateTime(),
		*f.attentionURL,
	)

	// One shared index snapshot: the flagged tick's refresh publishes its full
	// index read, and the per-minute session census resolves its anchors and
	// fleet rows from it instead of downloading the same three lists every tick.
	sharedIndex := pkg.NewSharedIndexSnapshot()

	startFleetFaces(
		ctx, mux, supervisor, decider, ledger, store, locks, *f.attentionURL, *f.heartbeatInterval,
		families,
		*f.fleetPusher.interval, *f.fleetPusher.watchInterval, *f.fleetPusher.watchMaxAge,
		*f.fleetPusher.heartbeat, parkedGate, *f.stateDir, *f.keepalive,
		openPathsFromFlags(f.open), *daemonVaultFlag, *f.sweepGate.vault,
		*f.listen, sharedIndex,
	)

	startDaemonJobs(
		ctx, supervisor, tabInbox, registry, heartbeats, f.sweepGate, f.sessionCensus, f.sessionCensusDaily,
		families, sharedIndex,
	)

	tabsDrained := drainTabInbox(ctx, tabInbox)
	serveUntilStopped(ctx, mux, *f.listen, supervisor, *f.drainBound, stop)
	<-tabsDrained
}

// signalContext returns a context cancelled by SIGINT or SIGTERM, plus a stop
// func that unregisters the handler.
//
// ⚠️ **The handler logs the signal by name before cancelling, and that line is
// the point.** `launchctl print` reports `last exit code = 0` for every graceful
// exit, so it cannot tell a deploy restart from a crash-free self-exit, and a
// restart whose cause is not in this log costs a unified-log excavation that —
// when the sender left no trace — does not finish. One line here makes every
// restart attributable to the signal that ended it, which is all a process can
// observe: the *sender* is not exposed to the receiver, so naming the caller
// stays out of scope rather than being guessed at.
//
// `stop` keeps the contract it replaces: drainAndStop calls it first so a second
// signal arriving mid-drain cannot re-enter, and it both unregisters the handler
// and cancels.
func signalContext() (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go cancelOnSignal(cancel, signals, os.Getpid())
	return ctx, func() {
		signal.Stop(signals)
		cancel()
	}
}

// cancelOnSignal logs the received signal and cancels the context.
//
// Split out of signalContext so a spec can drive it from a channel. Delivering a
// real signal to the test process is not an option: Ginkgo installs its own
// SIGTERM/SIGINT handler, so `syscall.Kill(os.Getpid(), …)` inside a spec is read
// as a user interrupt and aborts the suite instead of exercising this path.
func cancelOnSignal(cancel context.CancelFunc, signals <-chan os.Signal, pid int) {
	sig, ok := <-signals
	if !ok {
		return
	}
	log.Printf("claude-wrapper received signal %s (%d) pid=%d — stopping",
		signalName(sig), signalNumber(sig), pid)
	cancel()
}

// signalName renders a signal the way an operator reads it in `kill -l`, so a
// restart's log line says "SIGTERM" rather than the platform's prose
// ("terminated"), which reads like a status rather than a signal.
func signalName(sig os.Signal) string {
	number := signalNumber(sig)
	switch number {
	case int(syscall.SIGTERM):
		return "SIGTERM"
	case int(syscall.SIGINT):
		return "SIGINT"
	}
	return sig.String()
}

// signalNumber is the raw number, kept beside the name because a reader matching
// the line against `kill -l` wants the number, and -1 is an honest "not a
// syscall.Signal" rather than a plausible-looking zero.
func signalNumber(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return int(s)
	}
	return -1
}

// serveUntilStopped runs the HTTP server and drains it once the signal arrives.
//
// Extracted so main reads as a flag block plus wiring; the ordering inside is the
// shutdown contract and lives in drainAndStop.
func serveUntilStopped(
	ctx context.Context,
	mux *http.ServeMux,
	listen string,
	supervisor pkg.Supervisor,
	drainBound time.Duration,
	stop func(),
) {
	warnIfDrainOverrunsExitTimeout(drainBound)
	server := &http.Server{
		Addr:              listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		log.Printf("claude-wrapper listening on %s pid=%d version=%s", listen, os.Getpid(), version)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen failed: %v", err)
		}
	}()
	<-ctx.Done()
	drainAndStop(supervisor, server, drainBound, stop)
}

// permissionTierGuard is the ONE construction of the permission-tier classifier.
//
// The answer surfaces and the park site's standing-grant release both classify
// through it, so a change to the allowlist cannot reach only one of them — the
// two-counters defect this repo refuses everywhere else.
func permissionTierGuard() pkg.PermissionTierGuard {
	return pkg.PermissionTierGuard{
		Entries:  loadPermissionTierAllowlist(),
		Recorder: &pkg.FileRefusalRecorder{Path: pkg.TierRefusalRecordPath("")},
	}
}

// newSupervisor builds the supervisor together with the one ledger client its
// turn-end verdicts are written through.
//
// ⚠️ The client is built HERE rather than in startFleetFaces because the
// supervisor needs it FIRST. The process that holds the child is the only one
// that can see its turn end, so it is the one that files the verdict; the same
// client is handed to the fleet faces afterwards, which is what keeps the spawn
// POST and the terminal PATCH one writer rather than two.
func newSupervisor(
	ctx context.Context,
	claudeBin string,
	listen string,
	attentionURL string,
	store pkg.SessionStore,
	decider *pkg.PermissionDecider,
	permissionTimeout time.Duration,
	now libtime.CurrentDateTimeGetter,
	taskResolver pkg.AnchoredTaskResolver,
	stateDir string,
	locks *pkg.SessionLocks,
) (pkg.Supervisor, pkg.LedgerReader) {
	ledger := pkg.NewLedgerClient(attentionURL, nil, now)
	supervisor := pkg.NewSupervisorWithPolicy(
		ctx,
		claudeBin,
		now,
		pkg.SelfURL(listen),
		store,
		pkg.SupervisorPolicy{
			Decider:           decider,
			PermissionTimeout: permissionTimeout,
			Ledger:            ledger,
			TaskResolver:      taskResolver,
			OpenCards:         openCardsFromURL(attentionURL),
			// The park site's half of the standing-grant pair: a stored grant
			// releases a call the rules escalate, with no new card. The same
			// tier guard the answer surfaces use re-classifies the live call, so a
			// hand-written store file can never release an operator-tier action.
			StandingGrants: pkg.NewStandingGrantStore(os.Getenv(pkg.StandingPermissionDirEnv)),
			TierGuard:      permissionTierGuard(),
		},
		// The resume guard needs to know whether a target it does not hold is
		// nevertheless live. Same registry + heartbeat union the roster renders
		// from, built here because the supervisor is constructed before the fleet
		// faces; both are stateless readers over the same two stores.
		pkg.WithLiveness(pkg.NewRegistryLiveness(
			pkg.NewSessionRegistry(""),
			pkg.NewHeartbeatClient(attentionURL, nil),
		)),
		// The durable hand-resume mark: the cc-* launcher writes a session-holds
		// entry before exec, so a resume of a held id is refused even after the
		// interactive process has exited — the window a process scan cannot see.
		pkg.WithResumeHold(pkg.NewResumeHold(sessionholds.DefaultDeps())),
		// The spawn-ledger row a resume reads its recorded configuration from —
		// permission mode, allowed tools, launcher, model, policy and vault — so a
		// resumed child starts in what it was spawned with, not the defaults.
		pkg.WithResumeLedger(pkg.NewLedgerLookup(attentionURL, nil, now)),
		// The batched form of the same hold check: one snapshot of the hold store,
		// role map, pane list and registry names answers every id of a resume-
		// evidence request, instead of one whole-registry read per id.
		pkg.WithResumeHoldBatch(pkg.NewResumeHoldBatch(sessionholds.DefaultDeps())),
		// The liveness union cannot see a process that holds the id only in the
		// process table — a hand-resumed tab (`claude --resume <uuid>`) — so the
		// resume guard also reads the process table for a live holder.
		pkg.WithPsReader(pkg.NewPsReader(pkg.OraclePsTimeout)),
		// A spawned child has no CLAUDE_CODE_SESSION_ID to answer with, so it is
		// issued a token at spawn and the binding registered with the controller.
		// Empty disables it and the child runs unchanged.
		pkg.WithAttentionURL(attentionURL),
		// The observed session record: the child's derived state is posted to the
		// controller after every folded event, authenticated with the token
		// WithAttentionURL already mints. No attention URL means no token and no
		// writer, so the two switch on together.
		pkg.WithSessionRecord(sessionRecordWriter(attentionURL)),
		// The record's owner value (`goal:<title>`, `topic:<title>`, `fleet`):
		// resolved at spawn from the spawner's page stamp, task goal, registration
		// and spawn-ledger chain — the same facts today's routing reads.
		pkg.WithOwnerResolver(pkg.NewSessionOwnerResolver(
			pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
			pkg.NewLedgerLookup(attentionURL, nil, now),
		)),
		// The timeout denial names its cause from the record: the wake ledger's result
		// token and any operator-tier refusal recorded against the park.
		pkg.WithParkCauseReader(&pkg.FileParkCauseReader{
			WakePath:    pkg.ParkWakeRecordPath(stateDir),
			RefusalPath: pkg.TierRefusalRecordPath(stateDir),
		}),
		// An inbox delivery is written by the supervisor itself, so it needs the
		// same lock the message route and the sequencer take.
		pkg.WithSessionLocks(locks),
	)
	// Installed HERE, before any child can be spawned or adopted: the recorder is
	// copied into each child at construction, so installing it later would leave
	// every already-constructed child writing no exit record for its whole life.
	installSessionExitRecorder(supervisor, now)
	return supervisor, ledger
}

// sessionRecordWriter returns the writer that posts a child's observed record, or
// nil when no controller is configured.
//
// ⚠️ Nil is the unchanged path: no record is written and the daemon behaves
// exactly as it did before this feature existed. It is the same switch as the
// child token — a record without a token would be refused with 403 — so the two
// cannot drift apart.
func sessionRecordWriter(attentionURL string) pkg.SessionRecordWriter {
	if attentionURL == "" {
		return nil
	}
	return pkg.NewSessionRecordWriter(attentionURL, nil)
}

// installParkWaker wires the manager wake onto a supervisor that supports it.
//
// It is a top-level helper rather than inline in startFleetFaces, which is
// already at the linter's length ceiling. The wake is optional: a supervisor
// that does not implement the setter keeps its pre-existing behaviour, where a
// park waits for its own timeout.
func installParkWaker(
	supervisor pkg.Supervisor,
	roster pkg.Roster,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatReader,
	stateDir string,
	now libtime.CurrentDateTimeGetter,
	taskIndexCache *fleetsessions.TaskIndexCache,
	vaultIndexCache *fleetboard.VaultIndexCache,
) {
	waker, ok := supervisor.(interface{ SetParkWaker(pkg.ParkWaker) })
	if !ok {
		return
	}
	waker.SetParkWaker(&pkg.ParkWake{
		// The supervisor holds only the children this daemon spawned. A tab
		// manager is live in the registry with a pane but is not one of them, so
		// the wake falls through to the pane rather than recording send-failed.
		Sender: &pkg.FallbackTurnSender{
			Primary: supervisor,
			Fallback: pkg.NewPaneTurnSender(
				registry,
				pkg.NewWeztermPaneJoiner(""),
				pkg.NewTabClient(""),
				now,
			),
		},
		Roster:   roster,
		Liveness: pkg.NewRegistryLiveness(registry, heartbeats),
		Clock:    now,
		Recorder: &pkg.FileWakeRecorder{
			Path: pkg.ParkWakeRecordPath(stateDir),
		},
		// Wake the manager that MUST answer, not the spawner: the answer path
		// refuses a non-tier caller, so the spawner's wake would leave the expected
		// tier unwoken and strand the worker on the 15-minute deny.
		ExpectedTier: answerTierResolver{cache: taskIndexCache, vaultIndexes: vaultIndexCache},
	})
}

const closeOnTerminalTaskDirsUsage = "deprecated: no longer enables the feature and its dirs are never scanned. " +
	"At turn end a child whose task (claude_session_id) is completed or aborted is closed, read through vault-api " +
	"whenever the daemon serves a named vault; with no vault named the feature stays off. " +
	"Setting this with no vault named only logs the misconfiguration"

// openCardsFromURL builds the attention-store reader the headless stop path
// consults before killing a worker. An open card means the worker is waiting on
// the operator and must be kept, so stopping it would orphan that card.
//
// An empty URL returns nil, which the stop path treats as "no cards" — not as
// an unreadable store. A store that is configured but failing still fails
// closed, which is the distinction that keeps a real card safe.
func openCardsFromURL(attentionURL string) pkg.OpenCardReader {
	if strings.TrimSpace(attentionURL) == "" {
		return nil
	}
	return pkg.NewBoardOpenCards(pkg.NewBoardStore(attentionURL, nil))
}

// operatorCardChecker builds the operator-card checker over the attention
// store. An empty URL returns nil — the same empty-disables convention as the
// other attention clients — so the card authority is off rather than silently
// pointing at localhost.
func operatorCardChecker(attentionURL string) pkg.OperatorCardChecker {
	if strings.TrimSpace(attentionURL) == "" {
		return nil
	}
	return pkg.NewHTTPOperatorCardChecker(attentionURL, nil)
}

// boardStoreFromURL builds the attention-store writer a manager's answer uses to
// close the card it settled. An empty URL returns nil, which the answer path
// treats as "no store" rather than an unreadable one — the same distinction
// openCardsFromURL makes, so an empty -attention-url emits no per-answer warning.
func boardStoreFromURL(attentionURL string) pkg.BoardStore {
	if strings.TrimSpace(attentionURL) == "" {
		return nil
	}
	return pkg.NewBoardStore(attentionURL, nil)
}

// newParkedGate builds the flagged tick's park gate, or nil when the state
// directories cannot be resolved — a nil gate is an inactive gate.
func newParkedGate(
	stateDir string,
	attentionURL string,
	now libtime.CurrentDateTimeGetter,
) pkg.ParkedHold {
	sessionsDir, parkedDir, err := pkg.StateDirs(stateDir)
	if err != nil {
		log.Printf("WARNING: parked gate disabled: %v", err)
		return nil
	}
	return pkg.NewParkedGate(
		sessionsDir, parkedDir, openCardsFromURL(attentionURL), pkg.ExecCommandRunner{}, now,
	)
}

// taskResolverFromFlags builds the close-on-terminal-task resolver.
//
// vault-api is used whenever the daemon serves named vaults: the resolver then
// reads frontmatter through the API instead of this process carrying a second
// definition of a vault page. With no named vault it returns nil — there is
// nothing to scope a list to, and the directory scan is deliberately NOT a
// fallback, because that scan is the same second definition. The feature stays
// off instead, and `dirs` is read only to report the misconfiguration.
func taskResolverFromFlags(
	dirs string,
	client pkg.VaultScopedTaskLister,
	vaults []string,
) pkg.AnchoredTaskResolver {
	if client != nil && len(vaults) > 0 {
		log.Printf("close-on-terminal-task: reading %d vault(s) through vault-api", len(vaults))
		return pkg.NewVaultAPIAnchoredTaskResolver(client, vaults)
	}
	// No named vault means there is nothing to scope a vault-api list to. The
	// directory scan is deliberately NOT the fallback: it parses frontmatter in
	// the daemon, which is the second definition of a vault page this change
	// exists to remove. The feature stays off instead, and `dirs` is only
	// consulted to report the misconfiguration.
	if dirs != "" {
		log.Printf("close-on-terminal-task: disabled — %q configured but no vault named; "+
			"the directory scan is retired in favour of vault-api", dirs)
	}
	return nil
}

// servedVaultNames returns the vault names the daemon serves, in family order.
//
// A family carries its own vault plus any further vaults it serves; a session
// anchored in any of them is anchored for this daemon, so every name is listed.
func servedVaultNames(families []pkg.FamilyConfig) []string {
	names := make([]string, 0, len(families))
	seen := map[string]bool{}
	add := func(name string) {
		if name = strings.TrimSpace(name); name == "" || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	for _, family := range families {
		add(vaultNameOf(family.Vault.Name, family.Vault.Path))
		for _, also := range family.Vault.Also {
			add(vaultNameOf(also.Name, also.Path))
		}
	}
	return names
}

// vaultNameOf returns the vault's registered name, deriving it from the path
// when the name is empty.
//
// A daemon may be configured with `-vault <path>` alone, and then Vault.Name is
// empty while Vault.Path is set. Reading only the name made this list empty for
// such a daemon, so taskResolverFromFlags returned nil and the close-on-terminal
// feature silently stayed off — a functional no-op with no error to notice. The
// directory basename is the registered name for every vault here
// (`private-personal`, `seibert-personal`, …), so it is the right derivation;
// vault-api is asked for that name and answers 404 for anything else, which
// surfaces as an error rather than as silence.
func vaultNameOf(name, path string) string {
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(path); trimmed != "" {
		return filepath.Base(trimmed)
	}
	return ""
}

// startStartupSweeper terminates children that rest in `starting` past the
// configured deadline.
//
// It runs on the process lifetime: the daemon's own goroutines read ctx so a
// draining process stops them rather than leaving them to fire against a dead
// process. The interval is a sweep granularity, not the bound — the bound is
// read from the config file on every tick, so an operator's change lands on the
// next sweep with no restart.
func startStartupSweeper(
	ctx context.Context,
	supervisor pkg.Supervisor,
	interval time.Duration,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if stopped := supervisor.EnforceStartupDeadline(ctx); stopped > 0 {
				log.Printf("startup deadline: terminated %d session(s) stuck in starting", stopped)
			}
		}
	}
}

// installSessionExitRecorder gives the supervisor its exit store.
//
// It is a setter rather than a constructor parameter because the supervisor's
// constructor has call sites that do not care about the store, and a nil
// recorder is a no-op. The type assertion is how this reaches a concrete
// supervisor without widening the Supervisor interface every fake must satisfy.
//
// ⚠️ Call it BEFORE Adopt: the field is copied into each child at construction,
// so a recorder installed after adoption leaves every re-adopted child writing
// no exit record for the rest of its life.
func installSessionExitRecorder(
	supervisor pkg.Supervisor,
	now libtime.CurrentDateTimeGetter,
) {
	setter, ok := supervisor.(interface {
		SetSessionExitRecorder(pkg.SessionExitRecorder)
	})
	if !ok {
		log.Printf("WARNING: supervisor has no exit recorder setter — session exits will not be recorded")
		return
	}
	setter.SetSessionExitRecorder(&pkg.SessionExitFileRecorder{Now: now})
}

// startLifecycleJobs runs the ticks that used to be launchd jobs, now that the
// service holds the state they poll.
//
// Each is started in its own goroutine and each names its own failure: a job
// that dies must not take the others with it, and a silent one is exactly the
// failure the measured 8-25 minute lag came from.
func startLifecycleJobs(
	ctx context.Context,
	supervisor pkg.Supervisor,
	now libtime.CurrentDateTimeGetter,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatReader,
	vaults pkg.VaultLister,
	attentionURL string,
	vaultProbeInterval time.Duration,
	finished *managerfleet.FinishedCloser,
) {
	jobs := lifecycleJobs(
		ctx, supervisor, now, registry, heartbeats, vaults, attentionURL, vaultProbeInterval, finished,
	)
	for _, job := range jobs {
		go func(j interface {
			Run(context.Context) error
		}) {
			if err := j.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("WARNING: lifecycle job stopped: %v", err)
			}
		}(job)
	}
}

// lifecycleJobs is the list itself, kept out of the start loop so adding a port
// does not push the caller past its funlen ceiling.
func lifecycleJobs(
	ctx context.Context,
	supervisor pkg.Supervisor,
	now libtime.CurrentDateTimeGetter,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatReader,
	vaults pkg.VaultLister,
	attentionURL string,
	vaultProbeInterval time.Duration,
	finished *managerfleet.FinishedCloser,
) []interface{ Run(context.Context) error } {
	livenessJob := &pkg.ManagerLivenessJob{
		Check:         pkg.NewLapseCheck(pkg.NewInProcessManagerLiveness()),
		Publish:       pkg.NewLapsePublisher(pkg.NotificationPublishScript, pkg.NotificationPublishEndpoint),
		MarkDelivered: pkg.NewLapseDelivered(pkg.NewInProcessManagerLiveness()),
		Now:           now,
	}
	// One card per LAPSED subject, cleared when the manager next arms. With no
	// attention URL there is no board to write to, so carding stays disabled and
	// the escalation publish above is the only delivery.
	if strings.TrimSpace(attentionURL) != "" {
		store := pkg.NewBoardStore(attentionURL, nil)
		livenessJob.Poster = pkg.NewAttentionPoster(attentionURL, nil)
		livenessJob.Cards = pkg.NewBoardCardLookup(store)
		livenessJob.CardCloser = pkg.NewAttentionCloser(attentionURL, nil)
		livenessJob.OpenCards = store
	}
	jobs := []interface{ Run(context.Context) error }{
		&pkg.StateLedgerJob{Supervisor: supervisor, Now: now},
		livenessJob,
		&pkg.FleetKeeperJob{
			Check: pkg.NewInProcessFleetCheck(inProcessRestarter(*reloadFleetConfig.daemon)),
		},
		// The daily metric over the store the exit recorder writes. It is the
		// last launchd tick of this row: its reading ran from outside the fleet,
		// over a store this process owns.
		&pkg.SessionExitDailyJob{Now: now},
	}
	// The Full Disk Access probe. A cask upgrade replaces the binary under the
	// running daemon, macOS re-evaluates the grant against the new one, and every
	// vault read then returns EPERM — logged to stderr and read by nobody. The
	// probe turns that into an attention card, once per outage-day.
	//
	// The lister is handed over rather than a snapshot: the job re-reads it each
	// tick, so a vault added later is probed and a transient list failure is
	// retried instead of disabling the probe for the process's life.
	if vaultProbeInterval > 0 {
		probeJob := &pkg.VaultProbeJob{
			Lister:   vaults,
			Interval: vaultProbeInterval,
			Now:      func() time.Time { return now.Now().Time() },
		}
		// With no attention URL there is no board to write to, so carding stays
		// disabled and the probe logs only — the same rule the stall escalation
		// applies. Building a poster over "" would make every tick read
		// `lookup-failed` and never card, which looks like a working probe.
		if strings.TrimSpace(attentionURL) != "" {
			probeJob.Poster = pkg.NewAttentionPoster(attentionURL, nil)
			probeJob.Cards = pkg.NewBoardCardHistory(attentionURL, nil)
		}
		jobs = append(jobs, probeJob)
	}
	// The one ReaperJob replaces IdleReaperJob and the round's four reap rows.
	reaperJob, err := newReaperJob(ctx, supervisor, registry, heartbeats, vaults, now, finished)
	if err != nil {
		log.Printf("WARNING: reaper job assembly failed: %v", err)
	} else {
		jobs = append(jobs, reaperJob)
	}
	return append(jobs, finished)
}

// warnIfDrainOverrunsExitTimeout names the invariant when an operator has raised
// --drain-bound past the point where launchd would SIGKILL the process mid-drain.
//
// The bound is a flag, so nothing else keeps the drain and the shutdown grace
// inside launchd's exit timeout — and a silent overrun turns a drain into a kill
// that still looks like a restart.
func warnIfDrainOverrunsExitTimeout(drainBound time.Duration) {
	total := drainBound + shutdownGrace
	if total < launchdExitTimeout {
		return
	}
	log.Printf(
		"WARNING: --drain-bound %s + %s shutdown grace = %s, at or over launchd's %s ExitTimeOut; a SIGTERM will be SIGKILLed mid-drain",
		drainBound, shutdownGrace, total, launchdExitTimeout,
	)
}

// runMCPStdio serves the child-facing permission tool on stdio and returns.
//
// It is the whole of --mcp-stdio: a separate process mode, not a route. The
// wrapper gives its own child a permission tool by spawning this binary again
// with this flag, so nothing here may start the HTTP daemon.
func runMCPStdio(logPath, wrapperURL, sessionID string, hold time.Duration) {
	server := &pkg.MCPServer{
		In:         os.Stdin,
		Out:        os.Stdout,
		LogPath:    logPath,
		Now:        libtime.NewCurrentDateTime(),
		WrapperURL: wrapperURL,
		SessionID:  sessionID,
		Hold:       hold,
	}
	if err := server.Run(context.Background()); err != nil {
		log.Fatalf("mcp server failed: %v", err)
	}
}

// tabInboxDrain bounds the wait for tab deliveries at shutdown. A screen reading
// that is stopped still gets up to 2 s to restore a terminal's size.
const tabInboxDrain = 2500 * time.Millisecond

// drainTabInbox waits for the tab deliveries once ctx is cancelled, and closes the
// returned channel after that. It runs beside the supervisor's drain, so it adds
// nothing to the time launchd allows.
func drainTabInbox(ctx context.Context, tabInbox pkg.TabInbox) <-chan struct{} {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		if tabInbox != nil {
			tabInbox.Drain(tabInboxDrain)
		}
	}()
	return drained
}

// newTabInbox builds the inbox of the interactive tab sessions, or nil when its
// directory cannot be resolved: an item that cannot be stored must not be
// accepted, so the inbox route then answers 404 for a tab, as it did before.
//
// locks is the daemon's one set, shared with every other writer of a session.
func newTabInbox(
	ctx context.Context,
	stateDir string,
	registry pkg.SessionRegistry,
	locks *pkg.SessionLocks,
) pkg.TabInbox {
	dir, err := pkg.TabInboxDir(ctx, stateDir)
	if err != nil {
		log.Printf("WARNING: tab inbox disabled: %v", err)
		return nil
	}
	transcripts := pkg.NewTabTranscripts(pkg.DefaultProjectsDir())
	return pkg.NewTabInbox(
		ctx,
		pkg.NewTabInboxStore(dir),
		registry,
		pkg.NewTabTerminals(
			registry, pkg.NewWeztermPaneDriver(""), pkg.NewDtachTabSocket(), pkg.ReadDtachSnapshot, transcripts,
		),
		transcripts,
		locks,
		libtime.NewCurrentDateTime(),
		pkg.DefaultTabInboxTiming(),
	)
}

// newMux mounts every route the daemon serves.
func newMux(
	supervisor pkg.Supervisor,
	sequencer pkg.Sequencer,
	locks *pkg.SessionLocks,
	tabInbox pkg.TabInbox,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatReader,
	sweepCfg sweepgate.Config,
	listen string,
	mcpTurnTimeout time.Duration,
	now libtime.CurrentDateTimeGetter,
	attentionURL string,
) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/healthz", handler.Healthz())
	mux.Handle("/api/1.0/sessions", handler.Sessions(supervisor))
	// The permission-tier guard every answer surface applies. Wired once and handed
	// to both faces, so `answer_pending` and the REST `answer` route classify a park
	// exactly as `answer_permission` does and neither can settle an operator-tier
	// gate. A daemon that failed to wire it would refuse permission answers rather
	// than let an unclassified gate through.
	tierGuard := permissionTierGuard()
	// The per-session read routes the board uses instead of its own filesystem
	// reads: activity (transcript mtime + registry location), pane (pid → WezTerm
	// pane) and jump (focus that pane). Wired here so every session route is
	// served by this daemon.
	sessionExtras := handler.SessionExtras{
		Registry:    registry,
		Supervisor:  supervisor,
		Transcripts: pkg.NewTranscriptReader(now),
		Joiner:      pkg.NewWeztermPaneJoiner(""),
		Tabs:        pkg.NewTabClient(""),
		OtherTerminal: pkg.NewOtherTerminal(
			pkg.ReadDtachSnapshot,
			pkg.RunOsascript,
		),
		SessionTabs: pkg.NewSessionTabs(
			registry,
			pkg.NewWeztermPaneDriver(""),
			pkg.NewWeztermSessionTabTerminal(""),
			pkg.ReadDtachSnapshot,
		),
		// The resume evidence on the batched activity route: the process table
		// for holders and the spawn ledger for the session's origin. Both
		// degrade to unknown on a read failure rather than to absent.
		PS:     pkg.NewPsReader(pkg.OraclePsTimeout),
		Ledger: pkg.NewLedgerLookup(attentionURL, nil, now),
		// The inbox of the sessions the supervisor does not hold.
		TabInbox: tabInbox,
		// The same lock set as the inbox, for a caller that presses keys itself.
		TypingTurns: pkg.NewTypingTurns(registry, locks),
	}
	mux.Handle("/api/1.0/sessions/", handler.Session(supervisor, sequencer, locks, sessionExtras, tierGuard))
	// The batched activity read: the same definition of activity the per-session
	// route above serves, for MANY sessions in one request. The board renders tens
	// of sessions per refresh window and used to issue one request per session;
	// this route is what collapses that to one.
	//
	// ⚠️ Not a field on /api/1.0/liveness. That response is unbounded over the
	// daemon's lifetime — measured 1542 rows, one per child it ever spawned — so
	// activity computed per row would cost hundreds of registry resolutions and
	// transcript stats to answer a question the caller never asked.
	mux.Handle("/api/1.0/activity", handler.ActivityBatch(sessionExtras))
	// The pane surface: the daemon owns WezTerm, so attention-controller reaches
	// every pane read and write here instead of shelling out to `wezterm cli`.
	// GET /api/1.0/panes lists; /api/1.0/panes/{id}/{activate|kill|text} acts;
	// POST /api/1.0/tabs/{id}/activate activates a tab.
	paneDriver := pkg.NewWeztermPaneDriver("")
	mux.Handle("/api/1.0/panes", handler.Panes(paneDriver))
	mux.Handle("/api/1.0/panes/", handler.Pane(paneDriver))
	mux.Handle("/api/1.0/tabs/", handler.Tab(paneDriver))
	// The dtach socket surface: a detached dtach-wrapped session has no pane to
	// address by pane id, so its text is read and typed through its dtach socket.
	mux.Handle("/api/1.0/dtach/", handler.Dtach(paneDriver))
	// The ONE authoritative liveness verdict per session. Python scripts and the
	// LLM fleet round each derived liveness separately and disagreed; this route
	// is the single source, and it is binary — live or not-live, never unknown.
	mux.Handle("/api/1.0/liveness", handler.Liveness(registry, supervisor, heartbeats))
	// The EXTENDED oracle, a sibling route rather than a change to the one above.
	// The binary route's verdicts are live and consumed; adding unknown /
	// ambiguous / malformed there would change what every existing consumer reads
	// as "not live", which is the direction that authorises a resume. Consumers
	// move here deliberately, one at a time.
	mux.Handle("/api/1.0/liveness/oracle", handler.LivenessOracle(
		registry,
		supervisor,
		heartbeats,
		pkg.NewSessionRecordReader(attentionURL, nil),
		pkg.NewPsReader(pkg.OraclePsTimeout),
		pkg.NewClusterSource(pkg.ClusterHeartbeatDir(), pkg.ClusterReachabilityTTL, now),
		pkg.NewTranscriptSource(pkg.DefaultProjectsDir(), now),
	))
	// The gate's classified rows as data, so a consumer reads buckets instead of
	// parsing the rendered frame. Subject is a query parameter; see handler.Sweep.
	mux.Handle("/api/1.0/sweep", handler.Sweep(sweepCfg))
	// Which subjects exist, so a fleet-wide consumer can enumerate them instead of
	// guessing names or deriving the classification itself. Registered on the
	// longer path, so the per-subject route above keeps answering `/api/1.0/sweep`.
	mux.Handle("/api/1.0/sweep/subjects", handler.SweepSubjects(sweepCfg))
	// The verdict route answers the digest the tick compares to decide a
	// change-wake, so a consumer can tell "changed since I last looked" without
	// running a tick of its own.
	mux.Handle("/api/1.0/sweep/verdict", handler.SweepVerdict(sweepCfg))
	// The wake the sweep-gate-notify job calls on an actionable change: the daemon
	// runs the same Go wake its tick runs (`sweepgate.Config.Wake`) and answers the
	// wake's own line, which the caller records in its ledger's wake column.
	mux.Handle("/api/1.0/sweep/wake", handler.SweepWake(sweepCfg))
	// Every live goal and topic manager with exactly one lifecycle bucket each;
	// contract: docs/manager-census.md. Read-only.
	mux.Handle("/api/1.0/managers", handler.Managers(newManagerCensus(registry)))
	// The client-facing MCP face: Codex → wrapper, over streamable HTTP on this
	// same listener. Not to be confused with --mcp-stdio, which is child-facing
	// (the wrapper giving its own child a permission tool) and runs in a
	// separate process.
	mux.Handle("/mcp", &pkg.MCPToolServer{
		Supervisor:  supervisor,
		Sequencer:   sequencer,
		Locks:       locks,
		TurnTimeout: mcpTurnTimeout,
		TierGuard:   tierGuard,
	})
	// Loopback-gated: a heap profile carries session content and
	// /debug/pprof/cmdline publishes this process's argv, so the debug surface
	// is mounted only when the listener cannot be reached from another
	// interface.
	handler.RegisterPprofIfLoopback(mux, listen)
	return mux
}

// drainAndStop takes the process down once a signal has arrived.
//
// It is split out of main so the shutdown sequence reads on its own: the order
// below is the whole point — drain the children first, then close the listener
// inside what is left of launchd's ExitTimeOut.
func drainAndStop(
	supervisor pkg.Supervisor,
	server *http.Server,
	drainBound time.Duration,
	stop func(),
) {
	// A second signal during the drain is not a second chance to die: the children
	// outlive this process either way, so the drain is allowed to finish its bound.
	stop()
	log.Printf("claude-wrapper draining: waiting up to %s overall for turn boundaries", drainBound)
	report := supervisor.Drain(context.Background(), drainBound)
	for _, result := range report.Sessions {
		if result.Interrupted {
			log.Printf("drain: session %s interrupted — %s", result.ID, result.Reason)
			continue
		}
		log.Printf("drain: session %s at turn boundary (state %s)", result.ID, result.State)
	}

	// A graceful Shutdown cannot fit in what the drain leaves of launchd's 5 s
	// ExitTimeOut. Shutdown waits for active requests to finish, and an SSE handler
	// blocks until its own request context ends — so with any supervisor subscribed
	// (the normal state) it runs to its full timeout, launchd SIGKILLs the process
	// at 5 s, and the final line below is never written. A short grace covers a
	// response already being written; Close then drops the streams, which is safe
	// because the child outlives us and its stream resumes from Last-Event-ID.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancelShutdown()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
	}
	log.Printf("claude-wrapper stopped; %d session(s) continue under the next daemon", len(report.Sessions))
}

// newVaultAPILister reads the configured vaults from vault-api.
//
// It replaces the former lister that shelled `vault-cli config list`: the
// endpoint serves the same seven fields in Go, so the daemon starts no process
// and has no 2 s child bound to tune.
func newVaultAPILister() pkg.VaultLister {
	return pkg.NewVaultAPILister(pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL))
}

// newCachedVaults wraps the vault-api lister in a cache so a slow refresh never
// sits on the open request path (see VaultListCacheTTL).
func newCachedVaults() pkg.VaultLister {
	return pkg.NewCachingVaultLister(newVaultAPILister(), pkg.VaultListCacheTTL)
}

// startFleetFaces mounts the fleet-facing MCP face and starts the central
// heartbeat poster.
//
// Split out of main so the wiring is readable on its own and main stays a flag
// block plus a server.
func startFleetFaces(
	ctx context.Context,
	mux *http.ServeMux,
	supervisor pkg.Supervisor,
	decider *pkg.PermissionDecider,
	// ledger is the process's one ledger client. It arrives as a parameter rather
	// than being built here because the supervisor writes the turn-end verdict
	// through the same client — one writer, one timeout, one attribution line.
	ledger pkg.LedgerReader,
	// sessions is the one session store: the fleet pusher reads a session's vault
	// from it to gate wakes per family, the same store the supervisor writes.
	sessions pkg.SessionStore,
	// locks is the one per-session lock set; set_agent_permission_mode fails fast on it.
	locks *pkg.SessionLocks,
	attentionURL string,
	heartbeatInterval time.Duration,
	families []pkg.FamilyConfig,
	fleetPusherInterval time.Duration,
	fleetPusherWatchInterval time.Duration,
	fleetPusherWatchMaxAge time.Duration,
	fleetPusherHeartbeat string,
	parked pkg.ParkedHold,
	stateDir string,
	keepalive bool,
	openPaths openScriptPaths,
	daemonVault string,
	sweepVaultPath string,
	listen string,
	shared *pkg.SharedIndexSnapshot,
) {
	now, registry := libtime.NewCurrentDateTime(), pkg.NewSessionRegistry("")
	heartbeats := pkg.NewHeartbeatClient(attentionURL, nil)
	// The row-state surfaces read the heartbeat store per single-row request;
	// a short TTL collapses the board's per-row polls into one read per TTL.
	// The reconcile surface and the liveness decisions keep the raw reader.
	heartbeatRows := pkg.NewHeartbeatRowsCache(
		pkg.DefaultHeartbeatRowsCacheTTL, nil, heartbeats.Rows,
	)
	// The ledger is read by eleven call sites and several are hot — the board
	// endpoint and the roster both read it per request, so the same megabyte body
	// was decoded hundreds of times in one 150 s window. This snapshot serves the
	// callers that tolerate five seconds of staleness. The spawn-cap census and the
	// command paths that resolve one session keep the raw reader: a cached "no row"
	// there authorises a spawn or misroutes a command.
	ledgerSnapshot := pkg.NewLedgerSnapshot(ledger, pkg.DefaultLedgerSnapshotTTL, now)
	// One shared task index cache for every answer-tier caller in this daemon:
	// ParkWake, the roster server and board delivery resolve the same vault
	// pages, so they read one index instead of building one each.
	taskIndexCache := fleetsessions.NewTaskIndexCache()
	// Seed the cold rebuild from the persisted fingerprint cache so a page
	// unchanged since the last run is not opened again after a restart.
	taskIndexCache.IndexCachePath = fleetsessions.DefaultTaskIndexCachePath()
	// One shared vault-index cache for the same answer-tier callers: the index
	// answers "which goal/topic owns this task" and moves only when a page changes,
	// so a short TTL serves a burst of question registrations from one build.
	vaultIndexCache := fleetboard.NewVaultIndexCache(fleetboard.DefaultVaultIndexCacheTTL, nil)
	// The answer-tier resolver answers a worker's own page from the flagged
	// tick's shared index snapshot when it is fresh and the page is unchanged,
	// instead of walking every vault page directory per question.
	taskIndexCache.Shared = shared
	startBoardDelivery(supervisor, decider, attentionURL, sessions, taskIndexCache, vaultIndexCache)
	a2aManager := newA2AManager(ctx)
	// Answer parked A2A worker gates through the same guard the answer surfaces use.
	go startA2AGatePoll(ctx, a2aManager, attentionURL)
	// The fleet-facing MCP face: a Claude session reading and steering the roster,
	// a third face beside /mcp and --mcp-stdio. The local-tab spawn path opens a
	// tab under the vault's cc-* launcher; without it every `local` spawn is
	// refused by name.
	tabs := pkg.NewTabClient("")
	vaults := newCachedVaults()
	ownVault := daemonVaultForLog(ctx, vaults, daemonVault, sweepVaultPath, families)
	// One spawn directory for every tab spawn path and the tab record writer: the
	// spawn call records a tab's role and owner, and the writer posts both in the
	// first record before the spawn ledger row exists.
	tabSpawnDirectory := pkg.NewTabSpawnDirectory()
	ownerResolver := pkg.NewSessionOwnerResolver(
		pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		pkg.NewLedgerLookup(attentionURL, nil, now),
	)
	tabSpawner := pkg.NewTabSpawner(
		tabs, registry, pkg.NewRoleMapReader(""), vaults, ledger, now,
		// No exit recorder: the daemon ships no copy of the script, and an empty
		// path omits the hook rather than naming one that does not exist.
		"",
		tabSpawnDirectory,
		ownerResolver,
	)
	// The fleet-wide caps; shared with the flagged tick so both read one limit.
	caps := pkg.NewSpawnCaps(ledger, heartbeats, registry, now, "", nil)
	roster := pkg.NewRoster(
		supervisor, ledgerSnapshot, pkg.NewRegistryLiveness(registry, heartbeats),
		pkg.NewTranscriptReader(now), registry,
	)
	// The manager wake is installed after the roster because it resolves a parked
	// session's spawner from it.
	installParkWaker(supervisor, roster, registry, heartbeats, stateDir, now, taskIndexCache, vaultIndexCache)
	// One holder, two ends: the flagged tick publishes the session-id index from
	// the task rows it already reads, and the roster server answers the resume
	// guard from it. Created here because this is the only scope that constructs
	// both; either end works without it, falling back to the full scan.
	taskIndex := &pkg.TaskIndexHolder{}
	// Same loopback gate as the pprof surface: a debug route is withheld when
	// the listener cannot be proven loopback.
	handler.RegisterTaskIndexStatsIfLoopback(mux, listen, taskIndex, taskIndexCache.Rebuilds)
	rosterServer := newRosterServer(
		roster, supervisor, ledger, decider, attentionURL, a2aManager, tabSpawner,
		vaults, ownVault, tabs, now, caps, registry, locks, openPaths, taskIndex,
		pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		taskIndexCache,
		vaultIndexCache,
	)
	openExecutor, stalls := mountOpenSurface(mux, rosterServer, tabs, registry, vaults,
		caps, ledger, attentionURL, now, openPaths, families, tabSpawnDirectory, ownerResolver)
	mux.Handle("/supervisor/mcp", rosterServer)
	mux.Handle("/api/1.0/reload-fleet", handler.ReloadFleet(rosterServer))
	mux.Handle("/api/1.0/fleet-slash-command", handler.FleetSlashCommand(rosterServer))
	mux.Handle("/api/1.0/fleet-set-goal", handler.FleetSetGoal(rosterServer))
	// A wrapper-child manager is closed only with no live workers: the spawn
	// ledger's edge against the same liveness verdicts the manager reapers read.
	liveWorkers := pkg.NewLiveSpawnedWorkers(
		ledger, pkg.NewKeepaliveVerdicts(registry, supervisor.List, heartbeats.Rows))
	stopper := mountManagerDrive(
		mux, rosterServer, registry, tabs, ownVault, now, supervisor, liveWorkers,
	)

	// The card's session toggle nudge: one row's wanted state (`running`,
	// `mode`) against its actual state, decided by the same function the flagged
	// tick runs, with a close through the Stop click's guards, an open through
	// the open decision and a mode switch through the restart primitive.
	// Contract: docs/reconcile-endpoint.md.
	mux.Handle("/api/1.0/reconcile", handler.Reconcile(&pkg.ReconcileSurface{
		Vaults:   vaults,
		OwnVault: ownVault,
		Liveness: pkg.LiveVerdictLiveness{
			Registry:   registry,
			Children:   supervisor.List,
			Heartbeats: heartbeats.Rows,
		},
		Open:      openExecutor,
		Closer:    stopper,
		Restarter: rosterServer,
		VaultCLI:  pkg.ExecCommandRunner{},
		Pages:     pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
	}))

	rowStateRows := pkg.NewRowStateRowsCache(
		pkg.DefaultRowStateRowsCacheTTL, nil,
		pkg.VaultAPIRowStateSource{Client: pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)},
	)

	// The row-state surfaces answer the board's per-row polls back to back, so
	// their launch-state check shares one sessionholds snapshot for a short TTL
	// instead of re-reading the hold store, role map, pane list and registry
	// names on every poll. The resume guard and reconcile decisions keep the
	// uncached NewResumeHold.
	rowStateLaunch := pkg.NewCachedLaunchState(
		supervisor, sessionholds.DefaultDeps(), pkg.DefaultRowStateLaunchStateTTL,
		func() time.Time { return now.Now().Time() },
	)

	// The per-row session-state read: one row's recorded session against the
	// wrapper's own liveness sources, launch state and pane, reported as the five
	// RowSessionState values. vault-ui renders the answer as-is and derives no
	// state of its own. Contract: docs/row-state-endpoint.md.
	mux.Handle("/api/1.0/row-state", handler.RowState(&pkg.RowStateSurface{
		Vaults:      vaults,
		OwnVault:    ownVault,
		Rows:        rowStateRows,
		Registry:    registry,
		Children:    supervisor.List,
		Heartbeats:  heartbeatRows.Rows,
		LaunchState: rowStateLaunch.LaunchState,
		Joiner:      pkg.NewWeztermPaneJoiner(""),
	}))

	// The batch session-state read: many rows' actual session state in one call,
	// reading each vault's rows once through the vault index and the liveness
	// sources once for the whole batch. Contract: docs/row-state-endpoint.md.
	mux.Handle("/api/1.0/row-states", handler.RowStates(&pkg.RowStateBatchSurface{
		Vaults:      vaults,
		OwnVault:    ownVault,
		Rows:        rowStateRows,
		Registry:    registry,
		Children:    supervisor.List,
		Heartbeats:  heartbeatRows.Rows,
		LaunchState: rowStateLaunch.LaunchState,
		Joiner:      pkg.NewWeztermPaneJoiner(""),
	}))

	// The session page: every running session, with or without a vault page, and the
	// buttons that open and close its tab. Contract: docs/session-page.md.
	runningSessions := pkg.NewRunningSessions(
		registry, pkg.NewWeztermPaneDriver(""), pkg.ReadDtachSnapshot, vaults, rowStateRows, now,
	)
	mux.Handle("/api/1.0/running-sessions", handler.RunningSessions(runningSessions))
	mux.Handle("/api/1.0/running-sessions/events",
		handler.RunningSessionEvents(ctx, runningSessions, 3*time.Second))
	handler.RegisterSessionPage(mux, sessionPageFiles())

	// One flagged tick per vault family. Each carries its own vault, its own row
	// cache and its own cadence, so a consolidated daemon keeps every family's
	// value instead of inheriting the primary's; with no -family the list holds
	// the single family the global flags describe, which is today's behaviour.
	//
	// The loops partition the row set by vault family, so no two ticks can select
	// the same row — the one-owner guarantee the family gate used to police.
	ticks := startFamilyTicks(ctx, mux, families, func(family pkg.FamilyConfig) *pkg.FlaggedTick {
		return newFlaggedTick(
			supervisor, heartbeats,
			openExecutor,
			pkg.NewFlaggedReopener(supervisor, tabSpawner, vaults, ledger, now),
			caps,
			registry,
			ledger,
			ledgerSnapshot,
			now,
			parked,
			family.Vault,
			family.StateDir,
			family.Interval,
			attentionURL, stalls.For(family.Vault.Name), stopper, rosterServer, taskIndex, shared,
		)
	}, ledgerSnapshot, registry, now)

	tabRecords := startTabRecordWriter(
		ctx, registry, supervisor, sessions, attentionURL, tabSpawnDirectory, ownerResolver,
	)
	startHeartbeatPoster(
		ctx, registry, heartbeats, ledgerSnapshot, heartbeatInterval, supervisor, tabRecords,
		attentionURL,
	)
	startTickJobs(
		ctx, supervisor, keepalive, registry, heartbeats, vaults, tabs, rosterServer.Open,
		stateDir, now, attentionURL, *vaultProbeIntervalFlag, clearResumeChurn(ticks),
		newFinishedCloser(supervisor, heartbeats, registry, tabs, stopper, families, attentionURL, now),
	)

	startFleetPusherJobs(
		ctx, registry, attentionURL, fleetPusherHeartbeat,
		fleetPusherInterval, fleetPusherWatchInterval, fleetPusherWatchMaxAge, now,
		families, sessions,
	)
}

// startFamilyTicks starts one flagged tick per vault family, mounts the merged
// openable read when any tick is live, and returns the started ticks.
//
// The read half reports what every family's tick would open or hold, from the
// ticks' own gates: one merged payload, so the board keeps its single URL.
//
// A family whose interval is <= 0 is skipped, and the skip is logged: an
// operator who disables the tick (`-flagged-tick-interval=0`) must be able to
// tell an intentional disable from a broken tick-less daemon in the log, which
// is why the skip cannot be silent. Measured 2026-12-17: a daemon deliberately
// started with the tick disabled logged no `flagged-tick` line for its whole
// 11m22s life, and the 24 h window measurement read the gap as a tick-less
// daemon defect.
func startFamilyTicks(
	ctx context.Context,
	mux *http.ServeMux,
	families []pkg.FamilyConfig,
	makeTick func(pkg.FamilyConfig) *pkg.FlaggedTick,
	ledger pkg.LedgerReader,
	registry pkg.SessionRegistry,
	now libtime.CurrentDateTimeGetter,
) []*pkg.FlaggedTick {
	ticks := make([]*pkg.FlaggedTick, 0, len(families))
	openableSources := make([]handler.OpenableSource, 0, len(families))
	stateSources := make([]handler.FlaggedStatesSource, 0, len(families))
	for _, family := range families {
		if family.Interval <= 0 {
			log.Printf(
				"flagged tick disabled family=%s (--flagged-tick-interval=%s)",
				family.Vault.Family(), family.Interval,
			)
			continue
		}
		tick := makeTick(family)
		ticks = append(ticks, tick)
		openableSources = append(openableSources, tick)
		stateSources = append(stateSources, tick)
		go startFlaggedTick(ctx, family.Interval, tick, ledger, registry, now)
	}
	if len(openableSources) > 0 {
		mux.Handle("/api/1.0/openable", handler.NewMultiOpenableHandler(openableSources...))
		mux.Handle("/api/1.0/flagged-states", handler.NewFlaggedStatesHandler(stateSources...))
	}
	return ticks
}

// clearResumeChurn lifts the resume-churn hold of rows in every family's tick. A
// key belongs to one family; the others do not know it and ignore it.
func clearResumeChurn(ticks []*pkg.FlaggedTick) func(ctx context.Context, keys []string) {
	return func(ctx context.Context, keys []string) {
		for _, tick := range ticks {
			tick.ClearResumeChurn(ctx, keys)
		}
	}
}

// pusherFamilies is the set of vault families the fleet pusher may wake.
//
// Nil means every family, which is the single-family deployment: with one
// `-family`-less daemon there is nothing to gate and the tick behaves exactly as
// it did before. A family that disables the pusher is left out, so the seibert
// family keeps its zero wakes when the consolidated daemon runs.
func pusherFamilies(families []pkg.FamilyConfig) map[string]bool {
	if len(families) <= 1 {
		return nil
	}
	woken := make(map[string]bool, len(families))
	for _, family := range families {
		if !family.FleetPusher {
			continue
		}
		if name := family.Vault.Family(); name != "" {
			woken[name] = true
		}
	}
	return woken
}

// sessionVault reads a session's vault from the store, so the pusher can gate a
// wake by family. An unreadable record resolves to "", which the pusher treats as
// "not gated" rather than as a foreign family.
func sessionVault(sessions pkg.SessionStore) func(context.Context, string) string {
	if sessions == nil {
		return nil
	}
	return func(ctx context.Context, sessionID string) string {
		record, err := sessions.Load(ctx, sessionID)
		if err != nil {
			return ""
		}
		return record.Vault
	}
}

// daemonVaultForLog resolves the vault family this daemon serves and logs whether
// the guard is on, so an off guard is visible rather than assumed on.
//
// Both production daemons name their own vault in -sweep-gate-vault; -vault
// overrides it explicitly. A daemon that names neither runs the guard disabled.
func daemonVaultForLog(
	ctx context.Context,
	vaults pkg.VaultLister,
	daemonVault string,
	sweepVaultPath string,
	families []pkg.FamilyConfig,
) pkg.DaemonVault {
	ownVault := pkg.DaemonVaultForFamilies(
		pkg.ResolveDaemonVault(ctx, vaults, daemonVault, sweepVaultPath),
		families,
	)
	if ownVault.Enabled() {
		log.Printf(
			"vault guard: this daemon serves vault %q (families %s); spawns and opens into another family are refused",
			ownVault.Name, strings.Join(ownVault.Families(), ", "),
		)
		return ownVault
	}
	log.Printf(
		"WARNING: vault guard disabled — neither -vault nor -sweep-gate-vault names a vault, so a cross-vault open would not be refused",
	)
	return ownVault
}

// newRosterServer builds the fleet-facing MCP face. Extracted from
// startFleetFaces so that function stays inside its funlen budget.
func newRosterServer(
	roster pkg.Roster,
	supervisor pkg.Supervisor,
	ledger pkg.LedgerReader,
	decider *pkg.PermissionDecider,
	attentionURL string,
	a2aManager *a2a.Manager,
	tabSpawner pkg.TabSpawner,
	vaults pkg.VaultLister,
	ownVault pkg.DaemonVault,
	tabs pkg.TabClient,
	now libtime.CurrentDateTimeGetter,
	caps pkg.SpawnCaps,
	registry pkg.SessionRegistry,
	locks *pkg.SessionLocks,
	openPaths openScriptPaths,
	taskIndex *pkg.TaskIndexHolder,
	vaultAPI pkg.VaultTaskRows,
	taskIndexCache *fleetsessions.TaskIndexCache,
	vaultIndexCache *fleetboard.VaultIndexCache,
) *pkg.RosterToolServer {
	board := boardStoreFromURL(attentionURL)
	return &pkg.RosterToolServer{
		Roster:       roster,
		Supervisor:   supervisor,
		Ledger:       ledger,
		LedgerLookup: pkg.NewLedgerLookup(attentionURL, nil, now),
		TaskIndex:    taskIndex,
		// The resume guard, the restart prompt and the headless model chain read a
		// task's status, launcher and session set from the index rather than by
		// opening every task page in every vault. Left nil, each of them fails
		// CLOSED — an unreadable index must never authorise a resume it could not
		// verify — so it is wired here, once, for the whole fleet face.
		VaultAPI: vaultAPI,
		// A restart runs the launcher the session's own page names, through the same
		// rule `claude-wrapper resolve-launcher` prints.
		ResumeLauncher: resumeLauncher,
		Decider:        decider,
		Board:          board, // closes a settled answer's card
		// The store's open set, unioned into pending_permissions so a park held
		// by another daemon still lists. Cached briefly — a manager polls this.
		OpenCards: pkg.NewCachedOpenCards(pkg.NewBoardOpenCards(board), 2*time.Second, nil),
		A2A:       a2aManager,
		Spawner:   tabSpawner,
		// The operator's spawn mode: SUPERVISOR_SPAWN_MODE, then `spawn.mode` in
		// ~/.config/claude-supervisor/config.json. Without it every spawn that
		// omits `interactive` opens a tab regardless of the configured mode.
		SpawnMode:  pkg.NewSpawnModeSourcesReader("", nil),
		Vaults:     vaults,
		OwnVault:   ownVault,
		Tabs:       tabs,
		PaneJoiner: pkg.NewWeztermPaneJoiner(""),
		Now:        now,
		Caps:       caps,
		// The id → name join send_agent_message needs: it holds the session id,
		// the caller's `SendMessage` takes the registry name, and this maps one to the other.
		Registry: registry,
		// The same lock set the REST and /mcp faces take, so a mode change refuses
		// with `running a sequence` instead of queuing on this face only.
		Locks: locks,
		// The same census GET /api/1.0/managers serves, as the manager_census tool.
		Census: newManagerCensus(registry),
		// The append-only switch history; without it every reply says `recorded: false`.
		PermissionModeLog: pkg.NewPermissionModeLog("", now),
		// Answer-path guard on the live spawn path: spawn_agent refuses a headless
		// spawn from a session whose probe reads non-OK (its parks would die). The
		// check runs in process — answerpath.Check — so the guard spawns no Python.
		Scripts:               pkg.ExecScriptRunner{},
		AnswerPathCheck:       pkg.AnswerPathCheck,
		PermissionTierEntries: loadPermissionTierAllowlist(),
		// Persist an operator-tier refusal against the park it refused, so the timeout
		// denial can name its cause rather than returning one sentence for a refused
		// park and one that reached nobody.
		TierRefusalRecorder: &pkg.FileRefusalRecorder{Path: pkg.TierRefusalRecordPath("")},
		// The expected manager tier for a worker's park: answer_permission records
		// which tier must answer and whether the caller is it (observation, not a
		// gate — see RosterToolServer.AnswerTier).
		AnswerTier: answerTierResolver{cache: taskIndexCache, vaultIndexes: vaultIndexCache},
		// The vault-cli bind of a spawned session to its task: spawn_agent writes the
		// spawned id onto the task it was given, honouring vault-cli's ownership rule.
		Runner: pkg.ExecCommandRunner{},
		// The hold store restart_session refuses on. Without it the held-session
		// refusal could never fire and a held session would be killed.
		Hold: pkg.NewKeepaliveHold(sessionholds.DefaultDeps()),
	}
}

// mountOpenSurface wires the one open operation onto both its surfaces.
//
// POST /api/1.0/open and the open_rows MCP tool share the same pkg.OpenSurface,
// so they decode, validate, open and marshal through the same code and cannot
// drift (AC4). The contract is docs/open-endpoint.md.
func mountOpenSurface(
	mux *http.ServeMux,
	rosterServer *pkg.RosterToolServer,
	tabs pkg.TabClient,
	registry pkg.SessionRegistry,
	vaults pkg.VaultLister,
	caps pkg.SpawnCaps,
	ledger pkg.LedgerReader,
	attentionURL string,
	now libtime.CurrentDateTimeGetter,
	paths openScriptPaths,
	families []pkg.FamilyConfig,
	spawnDirectory pkg.TabSpawnDirectory,
	ownerResolver pkg.OwnerResolver,
) (pkg.OpenExecutor, pkg.StallClocksReader) {
	// One progress clock per family, shared by that family's flagged tick and by
	// the open executor: a resume through either must clear the same instance, or
	// the other's in-memory copy writes the cleared entry straight back.
	stalls := pkg.NewStallClocks(families)
	opener := pkg.NewOpenTabOpener(
		tabs, registry, vaults, pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		caps, ledger, pkg.ExecScriptRunner{}, now,
		paths.managerLauncher,
		// No exit recorder: the daemon ships no copy of the script, and an empty
		// path omits the hook rather than naming one that does not exist.
		"",
		spawnDirectory,
		ownerResolver,
		// Stamps a goal manager's page at open time, before its start commands
		// run, so a start command that never lands cannot cost the stamp.
		pkg.NewVaultCLIPageBinder(pkg.ExecCommandRunner{}),
	)
	executor := pkg.NewOpenExecutor(pkg.OpenExecutorDeps{
		Vaults:          vaults,
		Pages:           pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		OwnVault:        rosterServer.OwnVault,
		Registry:        registry,
		Panes:           pkg.NewWeztermPaneJoiner(""),
		RoleMap:         pkg.NewRoleMapReader(""),
		Tabs:            tabs,
		TabOpener:       opener,
		Headless:        rosterServer,
		Runner:          pkg.ExecCommandRunner{},
		Park:            pkg.NewSweepGateParkReader("", now),
		OperatorCard:    operatorCardChecker(attentionURL),
		Scripts:         pkg.ExecScriptRunner{},
		AnswerPathCheck: pkg.AnswerPathCheck,
		Stall:           stalls,
		// A recorded session id whose transcript is gone is created fresh, not
		// resumed — `claude --resume` exits at once with "No conversation found".
		TranscriptExists: pkg.TranscriptExists,
		ForeignWork:      pkg.NewVaultCLIForeignWorkReader(pkg.ExecCommandRunner{}),
	})
	surface := &pkg.OpenSurface{
		Executor: executor,
		Vaults:   vaults,
		Pages:    pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		Now:      now,
	}
	rosterServer.Open = surface
	// The REST half of the one open operation; contract: docs/open-endpoint.md.
	mux.Handle("/api/1.0/open", handler.Open(surface))
	return executor, stalls
}

// newA2AManager builds the A2A spawn targets: docker and k8s workers, created on
// an a2a-worker-controller.
//
// A configuration that cannot be read disables the tools rather than failing the
// daemon — a daemon with no controller is a daemon whose local work still runs.
func newA2AManager(ctx context.Context) *a2a.Manager {
	a2aConfig, err := a2a.LoadConfig(context.Background(), "")
	if err != nil {
		log.Printf("WARNING: A2A spawn targets disabled: %v", err)
		a2aConfig = a2a.Config{}
	}
	pushRegistry := a2a.NewPushRegistry("host.docker.internal")
	manager := a2a.NewManager(a2a.NewClient(a2a.NewID), pushRegistry, a2aConfig)
	// ⚠️ THE MAC CANNOT ACCEPT AN INBOUND CONNECTION FROM THE CLUSTER, so a
	// cluster worker's push is pulled from an in-cluster relay instead. No relay
	// configured means no cluster status channel, and the spawn still works.
	if tunnel, tunnelErr := a2a.NewTunnel(
		a2aConfig.RelayURL, a2aConfig.RelaySecret, pushRegistry,
	); tunnelErr == nil {
		go tunnel.Run(ctx)
	}
	return manager
}

// startFleetPusherJobs runs the wake tick and its watchdog in-process.
//
// Both are interval jobs over the same heartbeat file: the tick stamps it before
// any work, the watchdog reports when it ages. Neither runs a model turn — this is
// the cheap layer, and `/supervisor:fleet-triage` (a model round) is deliberately
// not on it.
func startFleetPusherJobs(
	ctx context.Context,
	registry pkg.SessionRegistry,
	attentionURL string,
	heartbeatPath string,
	tickInterval time.Duration,
	watchInterval time.Duration,
	watchMaxAge time.Duration,
	now libtime.CurrentDateTimeGetter,
	families []pkg.FamilyConfig,
	sessions pkg.SessionStore,
) {
	tabs := pkg.NewTabClient("")
	store := pkg.NewBoardStore(attentionURL, nil)

	if tickInterval > 0 {
		pusher := newFleetPusher(registry, tabs, store, now)
		pusher.Families = pusherFamilies(families)
		pusher.VaultOf = sessionVault(sessions)
		pusher.HeartbeatPath = heartbeatPath
		pusher.Interval = tickInterval
		// ⚠️ The long-running job's whole purpose is to TYPE. `Send` defaults to
		// false so the one-shot probe is a dry run unless `--send`, but without
		// this line the daemon's tick would inherit that default and never deliver
		// anything — a permanent dry run with a healthy-looking log line.
		pusher.Send = true
		go func() {
			if err := pusher.Run(ctx); err != nil && ctx.Err() == nil {
				log.Printf("fleet pusher stopped: %v", err)
			}
		}()
	} else {
		log.Printf("fleet pusher disabled (--fleet-pusher-interval=%s)", tickInterval)
	}

	if watchInterval > 0 {
		watch := &pkg.FleetPusherWatch{
			HeartbeatPath: heartbeatPath,
			Now:           now,
			MaxAge:        watchMaxAge,
			Poster:        pkg.NewAttentionPoster(attentionURL, nil),
			Cards:         pkg.NewBoardCardLookup(store),
			Interval:      watchInterval,
		}
		go func() {
			if err := watch.Run(ctx); err != nil && ctx.Err() == nil {
				log.Printf("fleet pusher watch stopped: %v", err)
			}
		}()
	} else {
		log.Printf("fleet pusher watch disabled (--fleet-pusher-watch-interval=%s)", watchInterval)
	}
}

// newFleetPusher builds the wake tick with the live fleet's collaborators.
func newFleetPusher(
	registry pkg.SessionRegistry,
	tabs pkg.TabClient,
	store pkg.BoardStore,
	now libtime.CurrentDateTimeGetter,
) *pkg.FleetPusher {
	return &pkg.FleetPusher{
		Registry: registry,
		Joiner:   pkg.NewWeztermPaneJoiner(""),
		Tabs:     tabs,
		Cards:    pkg.NewBoardOpenCards(store),
		Subject: pkg.NewSubjectStateReaderWithPages(
			"", "", newVaultAPILister(),
			pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
			now,
		),
		Anchors: pkg.VaultAPIAnchorReader{
			Client: pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		},
		Now:         now,
		SelfSession: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		SelfPane:    os.Getenv("WEZTERM_PANE"),
	}
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// ExitDeadline is how long to wait for the pid and its registry entry to
// disappear after SIGTERM (`EXIT_DEADLINE`, 8 s).
const ExitDeadline = 8 * time.Second

// Args is one parsed `reap-idle-headless` argv.
type Args struct {
	SessionIDs  []string
	All         bool
	DryRun      bool
	SessionsDir string
}

// ParseArgs parses `reap-idle-headless [--all] [--dry-run] [--sessions-dir DIR] [ids...]`.
func ParseArgs(argv []string, errOut io.Writer) (Args, int, bool) {
	args := Args{SessionIDs: make([]string, 0)}
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--all":
			args.All = true
		case "--dry-run":
			args.DryRun = true
		case "--sessions-dir":
			if i+1 >= len(argv) || strings.HasPrefix(argv[i+1], "--") {
				fmt.Fprintln(errOut, "reap-idle-headless: argument --sessions-dir: expected one argument")
				return args, 2, false
			}
			i++
			args.SessionsDir = argv[i]
		default:
			if strings.HasPrefix(argv[i], "--sessions-dir=") {
				args.SessionsDir = strings.TrimPrefix(argv[i], "--sessions-dir=")
				continue
			}
			if strings.HasPrefix(argv[i], "--") {
				fmt.Fprintf(errOut, "reap-idle-headless: unrecognized arguments: %s\n", argv[i])
				return args, 2, false
			}
			args.SessionIDs = append(args.SessionIDs, argv[i])
		}
	}
	if !args.All && len(args.SessionIDs) == 0 {
		fmt.Fprintln(errOut, "reap-idle-headless: pass at least one session id, or --all")
		return args, 2, false
	}
	return args, 0, true
}

// Deps is what one `reap-idle-headless` invocation reads. Every directory and
// URL is explicit so a test can point at a fabricated tree or httptest server.
type Deps struct {
	// RegistryDir is the session registry (`--sessions-dir` overrides it).
	RegistryDir string
	// ProjectsDir holds the session transcripts.
	ProjectsDir string
	// WrapperURL is the claude-wrapper base URL.
	WrapperURL string
	// LedgerURL is the session-ledger base URL.
	LedgerURL string
	// AttentionURL is the attention store base URL.
	AttentionURL string
	// Now is the clock, injected so a test never races the wall.
	Now time.Time
	// Client is the HTTP client.
	Client *http.Client
	// Run executes pgrep/ps; nil uses ExecRunner.
	Run CommandRunner
	// PidAlive probes a pid; nil uses PidAlive.
	PidAlive func(int) bool
	// Signal sends SIGTERM; nil uses syscall.Kill(pid, SIGTERM).
	Signal func(pid int) error
	// Sleep waits between deadline polls; nil uses time.Sleep.
	Sleep func(time.Duration)
	// Anchor answers the task gate's questions. Nil refuses every close
	// `task-unresolved` — a task gate with no reader must not read as "no page".
	Anchor managerfleet.AnchorReader
	// InFlight reports the open tool marker for a session; nil means none.
	InFlight func(sessionID string) *string
}

// Run is `reap-idle-headless.py`'s `main()`: parse, guard and close each session
// id, print, and return the exit code (0 reaped, 1 refusal or error, 2 usage).
func Run(ctx context.Context, argv []string, out, errOut io.Writer, deps Deps) int {
	args, code, ok := ParseArgs(argv, errOut)
	if !ok {
		return code
	}
	d := withCLIDefaults(deps)
	if args.SessionsDir != "" {
		d.RegistryDir = args.SessionsDir
	}
	sessionIDs := append([]string{}, args.SessionIDs...)
	if args.All {
		for _, sid := range CandidateSessionIDs(d.RegistryDir, float64(d.Now.UnixNano())/1e9) {
			if !containsString(sessionIDs, sid) {
				sessionIDs = append(sessionIDs, sid)
			}
		}
		if len(sessionIDs) == 0 {
			fmt.Fprintln(out, "nothing to do: no headless idle session in the registry")
			return 0
		}
	}
	exitCode := 0
	for _, sessionID := range sessionIDs {
		if sessionCode := runOneSession(ctx, d, args.DryRun, sessionID, out, errOut); sessionCode != 0 {
			exitCode = sessionCode
		}
	}
	return exitCode
}

func withCLIDefaults(deps Deps) Deps {
	if deps.Client == nil {
		deps.Client = &http.Client{}
	}
	if deps.Run == nil {
		deps.Run = ExecRunner
	}
	if deps.PidAlive == nil {
		deps.PidAlive = PidAlive
	}
	if deps.Signal == nil {
		deps.Signal = func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }
	}
	if deps.Sleep == nil {
		deps.Sleep = time.Sleep
	}
	if deps.Now.IsZero() {
		deps.Now = time.Now()
	}
	return deps
}

// runOneSession is one iteration of the reference's main loop.
func runOneSession(
	ctx context.Context,
	d Deps,
	dryRun bool,
	sessionID string,
	out, errOut io.Writer,
) int {
	entries := RegistryEntries(d.RegistryDir, sessionID)
	owned := ResolveOwnedTarget(ctx, d.Run, entries, sessionID, d.PidAlive)
	if owned.Note != "" {
		fmt.Fprintf(errOut, "note: %s\n", owned.Note)
	}
	if owned.Path == "" {
		return refuse(out, "unknown-session-id", "no registry entry carries "+sessionID)
	}
	if owned.Path == "ambiguous" {
		names := make([]string, 0, len(owned.Ambiguous))
		for _, entry := range owned.Ambiguous {
			names = append(names, filepath.Base(entry.Path))
		}
		return refuse(out, "ambiguous-pid", fmt.Sprintf(
			"%d registry entries claim %s (%s) and none owns it — no live pid, or several "+
				"unrelated live pids; nothing was signalled",
			len(owned.Ambiguous), sessionID, strings.Join(names, ", ")))
	}
	rec := owned.Record
	pid, pidOK := intValue(rec["pid"])
	startedAt := ""
	if pidOK {
		startedAt = ProcessStart(ctx, d.Run, pid)
	}
	wrapper := WrapperRecord(ctx, d.Client, d.WrapperURL, d.LedgerURL, sessionID)
	cards, cardsReadable := OpenCards(ctx, d.Client, d.AttentionURL, sessionID)
	children, watchersOK := Watchers(ctx, d.Run, pid)
	if !watchersOK {
		children = nil
	}
	var inFlight *string
	if d.InFlight != nil {
		inFlight = d.InFlight(sessionID)
	}
	now := float64(d.Now.UnixNano()) / 1e9
	verdictToken, verdictDetail, clear := Guard(rec, Readings{
		Now:           now,
		PidAlive:      pidOK && d.PidAlive(pid),
		Wrapper:       wrapper,
		Cards:         cards,
		CardsReadable: cardsReadable,
		Children:      children,
		InFlight:      inFlight,
	})
	unanchored := false
	if clear {
		unanchored, verdictToken, verdictDetail = taskGate(ctx, d.Anchor, sessionID)
	}
	if verdictToken != "" {
		code := refuse(out, verdictToken, verdictDetail)
		if verdictToken == "already-gone" {
			if err := os.Remove(owned.Path); err == nil {
				fmt.Fprintf(out, "   ℹ️ removed the stale registry entry for dead pid %d\n", pid)
			} else {
				fmt.Fprintf(out, "   ⚠️ stale registry entry %s could not be removed: %v\n",
					owned.Path, err)
			}
		}
		return code
	}
	return closeSession(ctx, d, dryRun, sessionID, pid, owned.Path, rec, startedAt,
		unanchored, out)
}

// taskGate is the reference's task gate: `task-terminal` refuses a finished or
// deferred task; a session no page carries is `unanchored` (closed, named
// `unanchored-closed`); an incomplete or empty search refuses `task-unresolved`.
func taskGate(
	ctx context.Context,
	anchor managerfleet.AnchorReader,
	sessionID string,
) (unanchored bool, token, detail string) {
	if anchor == nil {
		return false, "task-unresolved",
			"the task lookup did not complete, so absence is unproven — no anchor reader is wired"
	}
	carried, complete := anchor.Sessions(ctx)
	if !complete {
		return false, "task-unresolved",
			"the task lookup did not complete, so absence is unproven — the vault index could not be read"
	}
	if len(carried) == 0 {
		return false, "task-unresolved",
			"no page carries any session id, so the search proved nothing — absence is unproven"
	}
	if !carried[sessionID] {
		return true, "", ""
	}
	if !anchor.Open(ctx, sessionID) {
		return false, "task-terminal",
			fmt.Sprintf("session %s holds a terminal task; use close-worker.py", sessionID)
	}
	return false, "", ""
}

// closeSession is the pre-signal re-read, the dry-run line, SIGTERM and the
// deadline wait, and the final summary line.
func closeSession(
	ctx context.Context,
	d Deps,
	dryRun bool,
	sessionID string,
	pid int,
	path string,
	rec map[string]any,
	startedAt string,
	unanchored bool,
	out io.Writer,
) int {
	transcript := TranscriptPath(stringValue(rec["cwd"]), sessionID, d.ProjectsDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		return refuse(out, "ambiguous-pid", fmt.Sprintf(
			"the registry entry changed during the guards (pid %d → %s); nothing was signalled",
			pid, pyStr(nil)))
	}
	var fresh map[string]any
	if !decodeJSON(raw, &fresh) {
		fresh = map[string]any{}
	}
	if !samePidAndSession(fresh, pid, sessionID) {
		return refuse(out, "ambiguous-pid", fmt.Sprintf(
			"the registry entry changed during the guards (pid %d → %s); nothing was signalled",
			pid, pyStr(fresh["pid"])))
	}
	now := float64(d.Now.UnixNano()) / 1e9
	freshWrapper := WrapperRecord(ctx, d.Client, d.WrapperURL, d.LedgerURL, sessionID)
	freshStatus := strings.TrimSpace(stringValue(fresh["status"]))
	var inFlight *string
	if d.InFlight != nil {
		inFlight = d.InFlight(sessionID)
	}
	if freshStatus != "idle" && !StaleBusy(freshWrapper, inFlight) {
		return refuse(out, "busy-target", fmt.Sprintf(
			"registry status became %s during the guards; nothing was signalled",
			pyRepr(orNone(freshStatus))))
	}
	if freshWrapper == nil || !pyEqual(freshWrapper["state"], "idle") {
		return refuse(out, "wrapper-busy",
			"the wrapper record became unreadable or non-idle during the guards; nothing was signalled")
	}
	if question := freshWrapper["question"]; truthy(question) {
		parkAge, ok := QuestionAgeSeconds(question, now)
		if !ok {
			return refuse(out, "wrapper-busy",
				"the question parked during the guards cannot be aged; nothing was signalled")
		}
		if parkAge < IdleFloorSeconds {
			return refuse(out, "wrapper-busy", fmt.Sprintf(
				"the question has been parked %ds < %ds floor; nothing was signalled",
				int(parkAge), int(IdleFloorSeconds)))
		}
	} else {
		idle, ok := IdleSeconds(fresh, now)
		if !ok || idle < IdleFloorSeconds {
			return refuse(out, "not-idle-long-enough", fmt.Sprintf(
				"idle dropped to %ds during the guards; nothing was signalled", int(idle)))
		}
	}
	if !isZero(freshWrapper["pending_turns"]) && !LeakedPendingTurn(freshWrapper, inFlight) {
		return refuse(out, "wrapper-busy",
			"a turn arrived during the guards; nothing was signalled")
	}
	if startedAt == "" {
		return refuse(out, "ambiguous-pid", fmt.Sprintf(
			"the start time of pid %d could not be read before the guards, so its "+
				"identity was never established; nothing was signalled", pid))
	}
	if ProcessStart(ctx, d.Run, pid) != startedAt {
		return refuse(out, "ambiguous-pid", fmt.Sprintf(
			"pid %d was recycled during the guards (start time changed); nothing was signalled", pid))
	}
	if unanchored {
		fmt.Fprintln(out, "unanchored-closed")
	}
	fmt.Fprintf(out, "🧹 reap-idle-headless · session %s · pid %d · %s\n",
		shortSession(sessionID), pid, pyRepr(rec["name"]))
	idleNow, _ := IdleSeconds(rec, now)
	fmt.Fprintf(out, "   idle %ds · transcript %s\n", int(idleNow), transcript)
	if dryRun {
		fmt.Fprintf(out, "   ✅ would close pid %d (transcript kept)\n", pid)
		return 0
	}
	if d.PidAlive(pid) {
		if err := d.Signal(pid); err != nil && !errors.Is(err, syscall.ESRCH) {
			fmt.Fprintf(out, "❌ error: cannot signal pid %d: %v\n", pid, err)
			return 1
		}
	}
	waited := time.Duration(0)
	for waited < ExitDeadline && d.PidAlive(pid) {
		if ctx.Err() != nil {
			break
		}
		d.Sleep(200 * time.Millisecond)
		waited += 200 * time.Millisecond
	}
	for waited < ExitDeadline {
		if ctx.Err() != nil {
			break
		}
		if _, err := os.Stat(path); os.IsNotExist(err) {
			break
		}
		d.Sleep(200 * time.Millisecond)
		waited += 200 * time.Millisecond
	}
	alive := d.PidAlive(pid)
	_, statErr := os.Stat(path)
	entryPresent := statErr == nil
	if !alive && entryPresent {
		if err := os.Remove(path); err == nil {
			entryPresent = false
			fmt.Fprintf(out, "   ℹ️ removed the stale registry entry for dead pid %d\n", pid)
		} else {
			fmt.Fprintf(out, "   ⚠️ registry entry %s survived pid %d: %v\n", path, pid, err)
		}
	}
	kept := ResolveTranscript(stringValue(rec["cwd"]), sessionID, d.ProjectsDir)
	transcriptKept := kept != ""
	ok := !alive && !entryPresent && transcriptKept
	icon := "⚠️"
	if ok {
		icon = "✅"
	}
	processWord := "STILL ALIVE"
	if !alive {
		processWord = "dead"
	}
	entryWord := "STILL PRESENT"
	if !entryPresent {
		entryWord = "removed"
	}
	transcriptWord := "MISSING"
	if transcriptKept {
		transcriptWord = "kept"
	}
	fmt.Fprintf(out, "   %s reaped pid %d · process %s · registry entry %s · transcript %s\n",
		icon, pid, processWord, entryWord, transcriptWord)
	if !ok {
		return 1
	}
	return 0
}

// refuse prints the token line, then the sentence, and returns exit code 1.
func refuse(out io.Writer, token, detail string) int {
	fmt.Fprintln(out, token)
	fmt.Fprintf(out, "❌ %s: %s\n", token, detail)
	return 1
}

func samePidAndSession(fresh map[string]any, pid int, sessionID string) bool {
	freshPID, ok := intValue(fresh["pid"])
	if !ok || freshPID != pid {
		return false
	}
	sid, ok := fresh["sessionId"].(string)
	return ok && sid == sessionID
}

func shortSession(sessionID string) string {
	if len(sessionID) > 8 {
		return sessionID[:8]
	}
	return sessionID
}

// decodeJSON decodes keeping numbers as json.Number; false on malformed input.
func decodeJSON(raw []byte, out any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

// ToolMarkerWindowSeconds is `close_worker.TOOL_MARKER_WINDOW`: how recent an
// open tool marker must be to count as work in flight.
const ToolMarkerWindowSeconds = 1200.0

// InFlightTool is `close_worker.in_flight_tool`: an open tool marker younger
// than ToolMarkerWindowSeconds names the tool; nil when none is in flight.
func InFlightTool(attentionDir, sessionID string, now float64) *string {
	body, err := os.ReadFile(filepath.Join(attentionDir, sessionID+".tool.json"))
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var rec map[string]any
	if dec.Decode(&rec) != nil {
		return nil
	}
	if state, _ := rec["state"].(string); state != "open" {
		return nil
	}
	age := ToolMarkerWindowSeconds
	if ts, ok := numberValue(rec["ts"]); ok {
		age = now - ts
	}
	if age >= ToolMarkerWindowSeconds {
		return nil
	}
	tool := "tool"
	if v, ok := rec["tool"].(string); ok && v != "" {
		tool = v
	} else if v, ok := rec["detail"].(string); ok && v != "" {
		tool = v
	}
	return &tool
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package closeidletab is the Go port of `scripts/close-idle-tab.py`: close an
// idle TAB worker's pane, keeping its task and transcript.
//
// The task stays `in_progress` with its `claude_session_id` intact so
// `/supervisor:open --task` resumes the same session in a new tab. The pane kill
// and the guards are the close path's, with the task gate INVERTED: this verb
// closes a parked task and refuses a finished one.
package closeidletab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
	"github.com/bborbe/claude-supervisor/pkg/stuckidle"
)

// Refusal tokens, each exit 1 with a stable token as the first line of output.
const (
	TokenUnknownSessionID  = "unknown-session-id"
	TokenAmbiguousPID      = "ambiguous-pid"
	TokenHeldSession       = "held-session"
	TokenAlreadyGone       = "already-gone"
	TokenNotTab            = "not-tab"
	TokenBusyTarget        = "busy-target"
	TokenNotIdleLongEnough = "not-idle-long-enough"
	TokenDirtyWorktree     = "dirty-worktree"
	TokenGateHeld          = "gate-held"
	TokenWatcherAlive      = "watcher-alive"
	TokenTaskUnresolved    = "task-unresolved"
	TokenUnanchoredClosed  = "unanchored-closed"
	TokenTaskTerminal      = "task-terminal"
)

// IdleFloorSeconds is `reap.IDLE_FLOOR`: how long a tab worker must have been
// idle before its pane may be closed. The round's own cadence — the nudge is
// drafted in one round and the close acts in the next — so a floor of one round
// is the interval the rule already assumes. It is the headless verb's constant
// (`pkg.DefaultIdleFloor`), kept as seconds so the refusal reads in seconds.
const IdleFloorSeconds = int(pkg.DefaultIdleFloor / time.Second)

// defaultAttentionURL is the attention store's default address when neither
// ATTENTION_STORE_URL nor SUPERVISOR_ATTENTION_STORE is set.
const defaultAttentionURL = "http://localhost:18080"

// Card is one open attention card for a session.
type Card struct {
	ItemID     string
	ProducerID string
	State      string
}

// Deps is what one close-idle-tab invocation reads. Every directory is explicit so
// a test can point at a fabricated tree rather than the live fleet.
type Deps struct {
	// RegistryDir is the session registry (`--sessions-dir` overrides it).
	RegistryDir string
	// HoldStore is the operator's session-holds JSON.
	HoldStore string
	// ProjectsDir holds the session transcripts.
	ProjectsDir string
	// AttentionURL is the attention store base URL.
	AttentionURL string
	// Now is the clock, injected so a test never races the wall.
	Now time.Time
	// Anchor answers the task gate's three questions. Nil refuses every close
	// `task-unresolved` — a task gate with no reader must not read as "no page".
	Anchor managerfleet.AnchorReader
	// Store reads the attention store for the transcript classifier.
	Store managerfleet.StoreGetter
	// Pane resolves a session's pid to its pane and kills it.
	Pane PaneResolver
	// KillPane closes a pane. Nil uses managerfleet.KillPane.
	KillPane func(ctx context.Context, paneID string) error

	// The seams below exist so the parity fixture can replay captured Python
	// invocations without live processes or a live WezTerm. Nil means the
	// production implementation.
	Entries           func(dir string) ([]sessionidentity.Record, bool)
	PidAlive          func(pid int) bool
	OpenCards         func(ctx context.Context, baseURL, sessionID string) ([]Card, bool)
	Watchers          func(ctx context.Context, pid int) ([]string, bool)
	WorktreeProbe     func(ctx context.Context, cwd string) (string, []string)
	OtherOccupants    func(records []sessionidentity.Record, cwd, sessionID string) int
	Classify          func(transcriptPath, entrypoint, sessionID string, get managerfleet.StoreGetter) (string, string)
	TranscriptPath    func(sessionID string) string
	ResolveTranscript func(cwd, sessionID string) string
}

// PaneResolver resolves a session's pid to the pane it runs in, and kills it.
type PaneResolver interface {
	PaneFor(ctx context.Context, pid int) (paneID string, err error)
}

// Run is `close-idle-tab.py`'s `main()`: parse, guard and close each session id,
// print, and return the exit code (0 closed, 1 refusal or error, 2 usage).
func Run(ctx context.Context, argv []string, out, errOut io.Writer, deps Deps) int {
	args, code, ok := ParseArgs(argv, out, errOut)
	if !ok {
		// ParseArgs already printed the help or the usage error.
		return code
	}
	d := withDefaults(deps)
	if args.SessionsDir != "" {
		d.RegistryDir = args.SessionsDir
	}
	exitCode := 0
	for _, sessionID := range args.SessionIDs {
		if sessionCode := runOne(ctx, d, args.DryRun, sessionID, out, errOut); sessionCode != 0 {
			exitCode = sessionCode
		}
	}
	return exitCode
}

// runOne runs the guard sequence for one session id and, when every guard passes,
// closes its pane.
func runOne(
	ctx context.Context,
	d Deps,
	dryRun bool,
	sessionID string,
	out, errOut io.Writer,
) int {
	records, readable := d.Entries(d.RegistryDir)
	if !readable {
		where := d.RegistryDir
		if where == "" {
			where = "the default location"
		}
		return refuse(out, TokenUnknownSessionID, fmt.Sprintf(
			"the registry at %s could not be read, so %s cannot be resolved", where, sessionID,
		))
	}
	rec, ambiguous, note := resolveOwnedTarget(ctx, records, sessionID, d.PidAlive, parentPID)
	if note != "" {
		fmt.Fprintf(errOut, "note: %s\n", note)
	}
	if ambiguous != nil {
		names := make([]string, 0, len(ambiguous))
		for _, candidate := range ambiguous {
			names = append(names, filepath.Base(candidate.Path))
		}
		return refuse(out, TokenAmbiguousPID, fmt.Sprintf(
			"%d registry entries claim session %s (%s) and none owns it — no live pid, or several unrelated live pids; nothing is closed",
			len(ambiguous), sessionID, strings.Join(names, ", "),
		))
	}
	if rec == nil {
		return refuse(out, TokenUnknownSessionID, fmt.Sprintf(
			"no registry entry carries session id %s", sessionID,
		))
	}
	data := rec.Data
	heldReason, isHeld := managerfleet.HeldReason(d.HoldStore, sessionID)
	var held *string
	if isHeld {
		held = &heldReason
	}
	cards, cardsReadable := d.OpenCards(ctx, d.AttentionURL, sessionID)
	pid, pidOK := asInt(data["pid"])
	var children []string
	childrenReadable := false
	if pidOK {
		children, childrenReadable = d.Watchers(ctx, pid)
	}
	idle, idleOK := idleSeconds(data, d.Now)
	if token, detail, refused := tabGate(gateInput{
		data:             data,
		pid:              pid,
		pidOK:            pidOK,
		pidAlive:         pidOK && d.PidAlive(pid),
		idle:             idle,
		idleOK:           idleOK,
		cards:            cards,
		cardsReadable:    cardsReadable,
		children:         children,
		childrenReadable: childrenReadable,
		held:             held,
	}); refused {
		return refuse(out, token, detail)
	}

	cwd := strings.TrimSpace(asString(data["cwd"]))
	verdict, tracked := d.WorktreeProbe(ctx, cwd)
	if verdict == "dirty" && d.OtherOccupants(records, cwd, sessionID) == 0 {
		return refuse(out, TokenDirtyWorktree, fmt.Sprintf(
			"session %s is the only live session in %s and that worktree has %d tracked change(s); a close strands them with nothing coming back to finish the work",
			sessionID, cwd, len(tracked),
		))
	}

	branch, closer := d.Classify(
		d.TranscriptPath(sessionID), strings.TrimSpace(asString(data["entrypoint"])),
		sessionID, d.Store,
	)
	if branch == string(managerfleet.CloseGateHeld) {
		return refuse(out, TokenGateHeld, fmt.Sprintf(
			"session %s holds an unanswered operator gate (%s); closing it discards a question the operator never answered",
			sessionID, closer,
		))
	}

	unanchored, token, detail, refused := taskGate(ctx, d.Anchor, sessionID)
	if refused {
		return refuse(out, token, detail)
	}

	if d.Pane == nil {
		fmt.Fprintf(out,
			"❌ error: session %s resolved and every guard passed, but no single live pane maps to it (no tty join) — an operational failure, not a target refusal\n",
			sessionID,
		)
		return 1
	}
	pane, paneErr := d.Pane.PaneFor(ctx, pid)
	if paneErr != nil || pane == "" {
		why := "no tty join"
		if paneErr != nil {
			why = "wezterm cli list unavailable"
		}
		fmt.Fprintf(out,
			"❌ error: session %s resolved and every guard passed, but no single live pane maps to it (%s) — an operational failure, not a target refusal\n",
			sessionID, why,
		)
		return 1
	}

	if dryRun {
		suffix := ""
		if unanchored {
			suffix = " — unanchored-closed"
		}
		fmt.Fprintf(out, "✅ would close pane %s (session %s)%s\n", pane, sessionID, suffix)
		return 0
	}

	// Re-resolve immediately before the kill: a pane id is a lease, not an
	// identifier, and `kill-pane` re-resolves the id in a new process.
	fresh, freshErr := d.Pane.PaneFor(ctx, pid)
	if freshErr != nil || fresh != pane {
		why := "no single live pane maps to it"
		if freshErr != nil {
			why = "wezterm cli list unavailable"
		} else if fresh != "" {
			why = "a different pane holds it"
		}
		freshText := fresh
		if freshText == "" {
			freshText = "None"
		}
		fmt.Fprintf(out,
			"❌ error: the pane for %s changed before the kill (pane %s → %s, %s); nothing was signalled\n",
			sessionID, pane, freshText, why,
		)
		return 1
	}
	if err := d.KillPane(ctx, pane); err != nil {
		fmt.Fprintf(out,
			"❌ error: wezterm refused to close pane %s (exit 1): %v\n", pane, err,
		)
		return 1
	}

	transcript := d.ResolveTranscript(cwd, sessionID)
	if transcript == "" {
		fmt.Fprintf(out,
			"❌ error: pane %s closed but no transcript was found for %s — the resume consumer needs it\n",
			pane, sessionID,
		)
		return 1
	}
	if unanchored {
		fmt.Fprintln(out, TokenUnanchoredClosed)
		fmt.Fprintf(out,
			"✅ closed pane %s (session %s); no page owned it, so there is no task state to preserve; transcript %s intact\n",
			pane, sessionID, filepath.Base(transcript),
		)
	} else {
		fmt.Fprintf(out,
			"✅ closed pane %s (session %s); task stays in_progress, claude_session_id kept, transcript %s intact\n",
			pane, sessionID, filepath.Base(transcript),
		)
	}
	return 0
}

// gateInput is every reading tabGate decides on.
type gateInput struct {
	data             map[string]any
	pid              int
	pidOK            bool
	pidAlive         bool
	idle             float64
	idleOK           bool
	cards            []Card
	cardsReadable    bool
	children         []string
	childrenReadable bool
	held             *string
}

// tabGate is `tab_gate()`: the first failing pure guard, or refused=false when
// the close may proceed.
//
// Order matters: the hold outranks everything, then identity and liveness, then
// the cheap state reads, then the attention store, then the watcher tree.
func tabGate(in gateInput) (token, detail string, refused bool) {
	if in.held != nil {
		return TokenHeldSession, fmt.Sprintf(
			"session %s carries an operator hold (%s); only the operator releases it -- see the /supervisor:hold skill",
			asString(in.data["sessionId"]), *in.held,
		), true
	}
	if !in.pidOK {
		return TokenAmbiguousPID, "the registry entry carries no integer pid", true
	}
	if !in.pidAlive {
		return TokenAlreadyGone, fmt.Sprintf("pid %d is not alive; nothing to close", in.pid), true
	}
	entrypoint := strings.ToLower(strings.TrimSpace(asString(in.data["entrypoint"])))
	if entrypoint != "cli" {
		return TokenNotTab, fmt.Sprintf(
			"entrypoint is '%s', not 'cli'; a headless close is reap-idle-headless.py's",
			orNone(entrypoint),
		), true
	}
	status := strings.ToLower(strings.TrimSpace(asString(in.data["status"])))
	if status != "idle" {
		return TokenBusyTarget, fmt.Sprintf(
			"registry status is '%s', not 'idle'", orNone(status),
		), true
	}
	if !in.idleOK {
		return TokenNotIdleLongEnough, "the entry carries no statusUpdatedAt/updatedAt", true
	}
	if in.idle < float64(IdleFloorSeconds) {
		return TokenNotIdleLongEnough, fmt.Sprintf(
			"idle %ds < %ds floor", int(in.idle), IdleFloorSeconds,
		), true
	}
	if !in.cardsReadable {
		return TokenGateHeld, "the attention store could not be read; failing closed", true
	}
	if len(in.cards) > 0 {
		return TokenGateHeld, fmt.Sprintf(
			"%d open attention card(s): %s", len(in.cards), in.cards[0].ItemID,
		), true
	}
	if !in.childrenReadable {
		return TokenWatcherAlive, "the process tree could not be read, so a background watcher cannot be ruled out", true
	}
	if len(in.children) > 0 {
		return TokenWatcherAlive, fmt.Sprintf(
			"non-helper child(ren) still running: %s", strings.Join(in.children, " "),
		), true
	}
	return "", "", false
}

// taskGate is `task_gate()`: the INVERTED task gate.
//
// `close-worker` refuses a non-terminal task and closes a finished one; this verb
// closes a parked one and refuses a finished one. unanchored=true means a
// COMPLETE search found no page carrying the session — the close proceeds and its
// success line names `unanchored-closed`.
//
// The absent-search guard is the Python's `unanchored_verdict` proof, in the
// vault-api world: the anchor's `complete` is "every kind's row index was read"
// (the vault API serves every configured vault, so there is no per-cwd vault to
// miss), and the empty-search check below is the analogue of Python's `not dirs`
// guard — a search that found NO page at all cannot prove any single session
// unanchored. Without it an empty or misconfigured read would read the whole
// fleet as unanchored and close every tab in one tick.
func taskGate(
	ctx context.Context, anchor managerfleet.AnchorReader, sessionID string,
) (unanchored bool, token, detail string, refused bool) {
	if anchor == nil {
		return false, TokenTaskUnresolved,
			"the task lookup did not complete, so absence is unproven — no anchor reader is wired", true
	}
	carried, complete := anchor.Sessions(ctx)
	if !complete {
		return false, TokenTaskUnresolved,
			"the task lookup did not complete, so absence is unproven — the vault index could not be read", true
	}
	if len(carried) == 0 {
		return false, TokenTaskUnresolved,
			"no page carries any session id, so the search proved nothing — absence is unproven", true
	}
	if !carried[sessionID] {
		return true, "", "", false
	}
	if !anchor.Open(ctx, sessionID) {
		return false, TokenTaskTerminal, fmt.Sprintf(
			"session %s holds a terminal task; use close-worker.py", sessionID,
		), true
	}
	return false, "", "", false
}

// refuse is `restart_worker.refuse()`: the token line, then the sentence. Returns
// exit code 1.
func refuse(out io.Writer, token, detail string) int {
	fmt.Fprintln(out, token)
	fmt.Fprintf(out, "❌ %s: %s\n", token, detail)
	return 1
}

// ResolveOwnedTarget is the exported form of the owning-pid guard, shared with
// `claude-wrapper restart-worker` (the Python `restart_worker.resolve_owned_target`):
// the record that owns sid, the ambiguous claimants when none can be told apart, or
// nil when no entry claims it — plus the note naming the pid chosen when several
// entries claimed the id.
func ResolveOwnedTarget(
	ctx context.Context,
	records []sessionidentity.Record,
	sid string,
) (*sessionidentity.Record, []sessionidentity.Record, string) {
	return resolveOwnedTarget(ctx, records, sid, pidAlive, parentPID)
}

// resolveOwnedTarget is `restart_worker.resolve_owned_target()`: the entry that
// owns sid, `ambiguous` when the claimants cannot be told apart, or nil when no
// entry claims it.
//
// Several entries for one id are not automatically a refusal: a shell wrapper and
// the child it launched are ONE logical process. Resolution order, each step
// refusing rather than guessing:
//  1. exactly one entry claims the id -> it;
//  2. several claim it, exactly one pid is alive -> the live one;
//  3. several are alive and exactly one is a descendant of every other -> it;
//  4. anything else -> ambiguous.
func resolveOwnedTarget(
	ctx context.Context,
	records []sessionidentity.Record,
	sid string,
	alive func(int) bool,
	parent func(context.Context, int) int,
) (rec *sessionidentity.Record, ambiguous []sessionidentity.Record, note string) {
	matches := make([]sessionidentity.Record, 0, 1)
	for _, candidate := range records {
		if asString(candidate.Data["sessionId"]) == sid {
			matches = append(matches, candidate)
		}
	}
	if len(matches) == 0 {
		return nil, nil, ""
	}
	if len(matches) == 1 {
		return &matches[0], nil, ""
	}
	live := make([]sessionidentity.Record, 0, len(matches))
	for _, candidate := range matches {
		if pid, ok := asInt(candidate.Data["pid"]); ok && alive(pid) {
			live = append(live, candidate)
		}
	}
	if len(live) == 1 {
		return &live[0], nil, fmt.Sprintf(
			"%d registry entries claim %s; resolved to the only live pid %d (%s)",
			len(matches), sid, asIntOrZero(live[0].Data["pid"]), filepath.Base(live[0].Path),
		)
	}
	if len(live) < 2 {
		return nil, matches, ""
	}
	ancestors := map[string]bool{}
	for _, candidate := range live {
		candidatePID := asIntOrZero(candidate.Data["pid"])
		for _, other := range live {
			if other.Path == candidate.Path {
				continue
			}
			if isAncestor(ctx, candidatePID, asIntOrZero(other.Data["pid"]), parent) {
				ancestors[candidate.Path] = true
			}
		}
	}
	descendants := make([]sessionidentity.Record, 0, len(live))
	for _, candidate := range live {
		if !ancestors[candidate.Path] {
			descendants = append(descendants, candidate)
		}
	}
	if len(descendants) == 1 {
		return &descendants[0], nil, fmt.Sprintf(
			"%d registry entries claim %s; resolved to the descendant pid %d (%s)",
			len(matches), sid, asIntOrZero(descendants[0].Data["pid"]),
			filepath.Base(descendants[0].Path),
		)
	}
	return nil, matches, ""
}

// isAncestor reports whether ancestorPID sits anywhere above descendantPID in the
// process tree. An unreadable parent reads as "no parent" — the close then treats
// the id as ambiguous and refuses rather than guessing.
func isAncestor(
	ctx context.Context, ancestorPID, descendantPID int, parent func(context.Context, int) int,
) bool {
	seen := map[int]bool{}
	pid := parent(ctx, descendantPID)
	for pid > 1 && !seen[pid] {
		if pid == ancestorPID {
			return true
		}
		seen[pid] = true
		pid = parent(ctx, pid)
	}
	return false
}

// processProbeTimeout is the Python's `timeout=5` on every ps/pgrep probe: a hung
// process query must read as unreadable (which refuses) rather than hang the close.
const processProbeTimeout = 5 * time.Second

// parentPID is the pid's parent: 0 when unreadable or no parent.
func parentPID(ctx context.Context, pid int) int {
	runCtx, cancel := context.WithTimeout(ctx, processProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	value, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0
	}
	return value
}

// idleSeconds is `reap.idle_seconds()`: seconds since the registry last moved
// this session to `idle`, or ok=false when the entry carries no timestamp.
func idleSeconds(data map[string]any, now time.Time) (seconds float64, ok bool) {
	stamp, found := asFloat(data["statusUpdatedAt"])
	if !found {
		stamp, found = asFloat(data["updatedAt"])
	}
	if !found {
		return 0, false
	}
	seconds = now.Sub(time.UnixMilli(int64(stamp))).Seconds()
	if seconds < 0 {
		seconds = 0
	}
	return seconds, true
}

// isHelper is `reap.is_helper()`: True when a child's command line is one of the
// session's MCP / stdio / LSP helpers.
//
// Biased toward "not a helper": a helper read as a watcher costs one refusal,
// while a watcher read as a helper reaps a process that was still working. The
// match is anchored on the executable, not on a bare substring.
func isHelper(args string) bool {
	parts := strings.Fields(args)
	if len(parts) == 0 {
		return false
	}
	if strings.Contains(args, "--mcp-stdio") {
		return true
	}
	exe := filepath.Base(parts[0])
	if exe == "bun" && contains(parts, "run") && contains(parts, "--cwd") {
		index := indexOf(parts, "--cwd")
		cwd := ""
		if index+1 < len(parts) {
			cwd = parts[index+1]
		}
		trimmed := strings.TrimRight(cwd, "/")
		return strings.HasSuffix(trimmed, "/server") && strings.Contains(trimmed, "claude-supervisor")
	}
	if exe == "gopls" && len(parts) == 1 {
		return true
	}
	if !contains([]string{"uv", "uvx", "npm", "npx", "bun", "node"}, exe) {
		return false
	}
	if strings.Contains(args, "@playwright/mcp") || strings.Contains(args, "@modelcontextprotocol/") {
		return true
	}
	for _, token := range parts {
		name := filepath.Base(token)
		if (strings.HasPrefix(name, "mcp-") || strings.HasPrefix(name, "mcp-server-")) &&
			!strings.HasSuffix(name, ".js") && !strings.HasSuffix(name, ".mjs") &&
			!strings.HasSuffix(name, ".cjs") && !strings.HasSuffix(name, ".py") &&
			!strings.HasSuffix(name, ".ts") && !strings.HasSuffix(name, ".sh") {
			return true
		}
	}
	return false
}

// watchers is `reap.watchers()`: child pids of pid that are not MCP/stdio/LSP
// helpers. readable=false means the process tree could not be read (the Python
// `None`), which refuses rather than reading as "no watcher".
//
// Every probe is bounded by processProbeTimeout, as the Python's `timeout=5` is:
// a hung pgrep/ps is unreadable, never an empty child list.
func watchers(ctx context.Context, pid int) (children []string, readable bool) {
	runCtx, cancel := context.WithTimeout(ctx, processProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "pgrep", "-P", strconv.Itoa(pid)).Output()
	if err != nil {
		// pgrep exits 1 when nothing matches; that is the zero-match case, not a
		// failure.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, true
		}
		return nil, false
	}
	listed := strings.Fields(string(out))
	result := make([]string, 0, len(listed))
	for _, child := range listed {
		argsOut, psErr := exec.CommandContext(runCtx, "ps", "-o", "args=", "-p", child).Output()
		if psErr != nil {
			return nil, false
		}
		args := strings.TrimSpace(string(argsOut))
		if args != "" && !isHelper(args) {
			result = append(result, child)
		}
	}
	return result, true
}

// maxAttentionBodyBytes caps the attention store's response body read: a
// misbehaving store must not be able to make the close allocate without bound.
// An answer over the cap is unreadable, which fails closed (`gate-held`).
const maxAttentionBodyBytes = 4 << 20

// openCards is `reap.open_cards()`: the session's open attention cards and
// whether the store answered.
//
// An unrecognised payload is unreadable, not empty: collapsing it into `[]`
// would let a store answering `{"error": …}` satisfy the `gate-held` guard.
func openCards(ctx context.Context, baseURL, sessionID string) ([]Card, bool) {
	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/1.0/attention", nil)
	if err != nil {
		return nil, false
	}
	response, err := client.Do(req) //nolint:gosec // the store URL is operator configuration
	if err != nil {
		return nil, false
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxAttentionBodyBytes+1))
	if err != nil || len(raw) > maxAttentionBodyBytes {
		// An oversized answer is unreadable, not a card list: fail closed.
		return nil, false
	}
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false
	}
	var items []any
	switch typed := payload.(type) {
	case []any:
		items = typed
	case map[string]any:
		value, ok := typed["items"]
		if !ok {
			value = typed["data"]
		}
		list, ok := value.([]any)
		if !ok {
			return nil, false
		}
		items = list
	default:
		return nil, false
	}
	cards := make([]Card, 0, len(items))
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if asString(entry["producer_id"]) != sessionID {
			continue
		}
		if asString(entry["state"]) != "open" {
			continue
		}
		cards = append(cards, Card{
			ItemID:     asString(entry["item_id"]),
			ProducerID: asString(entry["producer_id"]),
			State:      asString(entry["state"]),
		})
	}
	return cards, true
}

// otherOccupants is `precheck.other_occupants()`: how many OTHER live sessions
// share this worktree.
func otherOccupants(
	records []sessionidentity.Record, cwd, sid string, alive func(int) bool,
) int {
	if cwd == "" {
		return 0
	}
	others := 0
	for _, candidate := range records {
		if asString(candidate.Data["cwd"]) != cwd {
			continue
		}
		if asString(candidate.Data["sessionId"]) == sid {
			continue
		}
		if pid, ok := asInt(candidate.Data["pid"]); ok && alive(pid) {
			others++
		}
	}
	return others
}

// resolveTranscript is `reap.resolve_transcript()`: the transcript this session
// actually wrote, or "".
//
// The cwd-derived path is preferred, with a `*/<sid>.jsonl` glob as the fallback:
// a vault reached through a symlink produces two project directories, and the
// derived one can be the copy that does not exist. Both `/` and `.` munge to `-`.
// The session id is glob-escaped before it enters the pattern, so a value carrying
// `*`, `?` or `[` cannot widen the search beyond that one session's transcript.
func resolveTranscript(cwd, sessionID, projectsDir string) string {
	escaped := strings.ReplaceAll(strings.ReplaceAll(cwd, "/", "-"), ".", "-")
	derived := filepath.Join(projectsDir, escaped, sessionID+".jsonl")
	if info, err := os.Stat(derived); err == nil && !info.IsDir() {
		return derived
	}
	hits, err := filepath.Glob(filepath.Join(projectsDir, "*", globEscape(sessionID)+".jsonl"))
	if err == nil && len(hits) > 0 {
		sort.Strings(hits)
		return hits[0]
	}
	return ""
}

// globEscape quotes filepath.Glob's metacharacters so a session id is matched
// literally.
func globEscape(value string) string {
	var builder strings.Builder
	for _, r := range value {
		switch r {
		case '*', '?', '[', ']', '\\':
			builder.WriteByte('\\')
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

// transcriptPathFor is the classifier's transcript lookup: the newest transcript
// under the projects directory that carries the session id.
func transcriptPathFor(projectsDir, sessionID string) string {
	return stuckidle.ResolveTranscript(sessionID, projectsDir)
}

// withDefaults fills the unset directories, clock and seams with the production
// implementations.
func withDefaults(deps Deps) Deps {
	if deps.RegistryDir == "" {
		deps.RegistryDir = os.Getenv("SUPERVISOR_SESSIONS_DIR")
	}
	if deps.HoldStore == "" {
		deps.HoldStore = defaultHoldStorePath()
	}
	if deps.ProjectsDir == "" {
		deps.ProjectsDir = envPath("SUPERVISOR_PROJECTS_DIR", ".claude/projects")
	}
	if deps.AttentionURL == "" {
		deps.AttentionURL = strings.TrimRight(
			firstNonEmpty(
				os.Getenv("ATTENTION_STORE_URL"),
				os.Getenv("SUPERVISOR_ATTENTION_STORE"),
				defaultAttentionURL,
			), "/",
		)
	}
	if deps.Now.IsZero() {
		deps.Now = libtime.NewCurrentDateTime().Now().Time()
	}
	if deps.Entries == nil {
		deps.Entries = func(dir string) ([]sessionidentity.Record, bool) {
			return sessionidentity.NewRegistry(dir).ReadEntries()
		}
	}
	if deps.PidAlive == nil {
		deps.PidAlive = pidAlive
	}
	if deps.OpenCards == nil {
		deps.OpenCards = openCards
	}
	if deps.Watchers == nil {
		deps.Watchers = watchers
	}
	if deps.WorktreeProbe == nil {
		deps.WorktreeProbe = func(ctx context.Context, cwd string) (string, []string) {
			verdict, tracked, _ := managerfleet.WorktreeProbe(ctx, cwd)
			return string(verdict), tracked
		}
	}
	if deps.OtherOccupants == nil {
		deps.OtherOccupants = func(records []sessionidentity.Record, cwd, sid string) int {
			return otherOccupants(records, cwd, sid, deps.PidAlive)
		}
	}
	if deps.Classify == nil {
		deps.Classify = func(
			transcriptPath, entrypoint, sessionID string, get managerfleet.StoreGetter,
		) (string, string) {
			branch, closer := managerfleet.Classify(transcriptPath, entrypoint, sessionID, get)
			return string(branch), closer
		}
	}
	if deps.TranscriptPath == nil {
		deps.TranscriptPath = func(sessionID string) string {
			return transcriptPathFor(deps.ProjectsDir, sessionID)
		}
	}
	if deps.ResolveTranscript == nil {
		deps.ResolveTranscript = func(cwd, sessionID string) string {
			return resolveTranscript(cwd, sessionID, deps.ProjectsDir)
		}
	}
	if deps.KillPane == nil {
		deps.KillPane = managerfleet.KillPane
	}
	return deps
}

// pidAlive reports whether pid names a running process. EPERM is a live process
// this user does not own — folding it into "dead" would make a sibling user's
// session look gone.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return err == syscall.EPERM
}

// defaultHoldStorePath resolves the hold store the closer reads:
// `SUPERVISOR_SESSION_HOLDS`, else the moved
// `$XDG_STATE_HOME/claude-supervisor/session-holds.json` when it exists, else
// the pre-move `~/.claude/state/session-holds.json`, else the moved path.
func defaultHoldStorePath() string {
	if value := strings.TrimSpace(os.Getenv("SUPERVISOR_SESSION_HOLDS")); value != "" {
		return value
	}
	current := statehome.ServiceStateDir("session-holds.json")
	if current == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		return filepath.Join(home, ".claude", "state", "session-holds.json")
	}
	if _, err := os.Stat(current); err == nil {
		return current
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return current
	}
	legacy := filepath.Join(home, ".claude", "state", "session-holds.json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return current
}

// envPath reads one path from the environment, falling back to a home-relative
// default.
func envPath(name, homeRelative string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, homeRelative)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func orNone(value string) string {
	if value == "" {
		return "(none)"
	}
	return value
}

func asString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func asInt(value any) (int, bool) {
	number, ok := asFloat(value)
	if !ok {
		return 0, false
	}
	return int(number), true
}

func asIntOrZero(value any) int {
	number, _ := asInt(value)
	return number
}

func asFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		number, err := typed.Float64()
		return number, err == nil
	default:
		return 0, false
	}
}

func contains(values []string, want string) bool {
	return indexOf(values, want) >= 0
}

func indexOf(values []string, want string) int {
	for index, value := range values {
		if value == want {
			return index
		}
	}
	return -1
}

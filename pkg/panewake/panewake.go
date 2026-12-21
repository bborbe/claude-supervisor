// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package panewake is the Go home of `scripts/pane-wake.py` — the guarded pane wake
// `/supervisor:fleet-triage` uses to reach an idle TAB session, dry-run by default.
//
// The CLI contract is the Python's byte for byte: one JSON row per requested session
// on stdout, the same exit codes (0 clean, 1 a send did not confirm, 2 a read failed
// or a pane was unreadable), and the same skip vocabulary.
package panewake

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// DefaultMessage is the text typed when `--message` is omitted — the Python's
// DEFAULT_MESSAGE verbatim.
const DefaultMessage = "Fleet wake: you are idle at the prompt with open work. Take the next " +
	"unchecked subtask on your anchored task. Nothing was authorised on your behalf and " +
	"this is not a green light past any gate."

const (
	// EnterAttempts is how many bare Enters a send gets before it reports unverified.
	EnterAttempts = 3
	// SettleDelay is the pause after each Enter before re-reading the pane.
	SettleDelay = 1500 * time.Millisecond
	// FleetManagerName is the tab title a wake never targets.
	FleetManagerName = "Fleet Manager"
	// Unreadable is the sentinel for "a subject resolved but the read failed".
	Unreadable = "UNREADABLE"
)

// LiveRecord is one row of `liveness-oracle.py --list --json`.
type LiveRecord struct {
	SessionID string `json:"sessionId"`
	PID       *int   `json:"pid"`
	Name      string `json:"name"`
	Alive     bool   `json:"alive"`
}

// Pane is one WezTerm pane, in the order `wezterm cli list` returned it.
type Pane struct {
	ID  string
	TTY string
}

// Effects are every external edge the wake reads or writes. Production wires the
// real readers in `main_subcmd_pane_wake.go`; the parity test injects the captured
// fixture inputs, so every branch is testable without a terminal.
type Effects struct {
	// LiveRecords returns the liveness-oracle records; errText non-empty means the read failed.
	LiveRecords func(ctx context.Context) (records []LiveRecord, errText string)
	// Panes returns the pane list in wezterm order; ok=false when the read failed.
	Panes func(ctx context.Context) (panes []Pane, ok bool)
	// PIDTTYs returns pid -> tty; ok=false when `ps` could not run.
	PIDTTYs func(ctx context.Context, pids []int) (ttys map[int]string, ok bool)
	// DtachSnapshot returns the process table the dtach join reads; ok=false when
	// the read failed. Nil means no dtach join — the pre-dtach behaviour, wired
	// only by a caller with no process table to read.
	DtachSnapshot func(ctx context.Context) (snap pkg.DtachSnapshot, ok bool)
	// ReadPane returns the visible screen with escapes, or nil when unreadable.
	ReadPane func(ctx context.Context, paneID string) *string
	// OpenCard returns an open attention card id naming the session, or nil.
	OpenCard func(ctx context.Context, sessionID string) *string
	// SubjectOf returns the worker-manager record's (subject, branch, vault).
	SubjectOf func(sessionID string) (subject, branch, vault string, ok bool)
	// ManagerLiveness runs `manager-liveness --state`; ok=false on non-zero exit or exec failure.
	ManagerLiveness func(ctx context.Context, subject, branch, vaultRoot string) (stdout string, ok bool)
	// ManagerQuiet runs `manager-quiet --read-only`; ok=false on non-zero exit or exec failure.
	ManagerQuiet func(ctx context.Context, subject, vaultRoot string) (stdout string, ok bool)
	// SendText types payload into the pane and returns (exitCode, execError).
	SendText func(ctx context.Context, paneID, payload string) (int, error)
	// Sleep pauses between the Enter and the re-read. Nil uses the real clock.
	Sleep func(ctx context.Context, d time.Duration)
	// SelfSession is this process's own session id; SelfPane its own pane id.
	SelfSession string
	SelfPane    string
	// ObsidianDir overrides the root a relative vault name resolves under.
	ObsidianDir string
}

// Row is one session's JSON line. The field order is the Python dict's insertion order
// and is load-bearing: the parity fixture compares bytes.
type Row struct {
	SessionID        string
	PID              *int
	TTY              *string
	Pane             *string
	Verdict          *string
	Card             string
	HasCard          bool
	SubjectState     *string
	HasSubjectState  bool
	BlockedReason    *string
	HasBlockedReason bool
	Outcome          string
	WouldSend        string
	HasWouldSend     bool
}

// options is the parsed CLI surface.
type options struct {
	sessions []string
	send     bool
	message  string
}

// Run is `pane-wake.py`'s main: parse argv, read the fleet, plan, optionally send,
// print one JSON row per session and return the exit code.
func Run(ctx context.Context, argv []string, out, errOut io.Writer, fx Effects) int {
	opts, code, ok := parseArgs(argv, out, errOut)
	if !ok {
		return code
	}
	if fx.Sleep == nil {
		fx.Sleep = func(_ context.Context, d time.Duration) { time.Sleep(d) }
	}

	records, errText := fx.LiveRecords(ctx)
	if errText != "" {
		writeError(out, "liveness: "+errText)
		return 2
	}
	panes, ok := fx.Panes(ctx)
	if !ok {
		writeError(out, "wezterm cli list failed")
		return 2
	}
	pidTTYs, ok := fx.PIDTTYs(ctx, collectPIDs(records))
	if !ok {
		writeError(out, "ps failed")
		return 2
	}
	snap, ok := readDtachSnapshot(ctx, fx)
	if !ok {
		writeError(out, "dtach snapshot failed")
		return 2
	}
	rows := plan(ctx, opts.sessions, records, panes, pidTTYs, snap, fx, memoReason(ctx, fx))
	return applyOutcomes(ctx, fx, rows, opts, out)
}

// readDtachSnapshot reads the dtach process snapshot through the seam. A nil
// seam is an empty snapshot, so a caller with no process table keeps the
// plain pid → tty → pane join.
func readDtachSnapshot(ctx context.Context, fx Effects) (pkg.DtachSnapshot, bool) {
	if fx.DtachSnapshot == nil {
		return nil, true
	}
	return fx.DtachSnapshot(ctx)
}

// parseArgs reads argv into options, returning the exit code when it refuses.
func parseArgs(argv []string, out, errOut io.Writer) (options, int, bool) {
	flags := flag.NewFlagSet("pane-wake", flag.ContinueOnError)
	helpRequested := false
	for _, arg := range argv {
		if arg == "-h" || arg == "--help" {
			helpRequested = true
			break
		}
	}
	if helpRequested {
		flags.SetOutput(out)
	} else {
		flags.SetOutput(errOut)
	}
	var sessions sessionsFlag
	flags.Var(&sessions, "session", "target session id (repeatable)")
	send := flags.Bool("send", false, "actually type; without it this is a dry run")
	message := flags.String("message", DefaultMessage, "the wake message")
	if err := flags.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return options{}, 0, false
		}
		return options{}, 2, false
	}
	if len(sessions) == 0 {
		fmt.Fprintln(errOut, "pane-wake: the following arguments are required: --session")
		return options{}, 2, false
	}
	return options{sessions: sessions, send: *send, message: *message}, 0, true
}

// collectPIDs returns the truthy pids of the live records.
func collectPIDs(records []LiveRecord) []int {
	pids := make([]int, 0, len(records))
	for _, record := range records {
		if record.PID != nil && *record.PID != 0 {
			pids = append(pids, *record.PID)
		}
	}
	return pids
}

// applyOutcomes fills each row's outcome, prints it and returns the exit code.
func applyOutcomes(ctx context.Context, fx Effects, rows []Row, opts options, out io.Writer) int {
	rc := 0
	for index := range rows {
		row := &rows[index]
		verdict := deref(row.Verdict)
		switch {
		case strings.HasPrefix(verdict, "wake"):
			rc = maxInt(rc, applyWakeOutcome(ctx, fx, row, opts))
		case verdict != "":
			row.Outcome = verdict
			if strings.HasPrefix(verdict, "error:") {
				rc = maxInt(rc, 2)
			}
		}
		_, _ = io.WriteString(out, row.pyJSON())
	}
	return rc
}

// applyWakeOutcome handles a wakeable row: dry-run or send, returning its exit contribution.
func applyWakeOutcome(ctx context.Context, fx Effects, row *Row, opts options) int {
	if !opts.send {
		row.Outcome = "dry-run"
		row.WouldSend = opts.message
		row.HasWouldSend = true
		return 0
	}
	row.Outcome = sendOutcome(ctx, fx, deref(row.Pane), opts.message,
		row.SubjectState, row.BlockedReason)
	if row.Outcome != "delivered" {
		return 1
	}
	return 0
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

type sessionsFlag []string

func (s *sessionsFlag) String() string { return strings.Join(*s, ",") }

func (s *sessionsFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// plan decides one row per requested session, in the order `pane-wake.py` checks them.
func plan(
	ctx context.Context,
	sessionIDs []string,
	records []LiveRecord,
	panes []Pane,
	pidTTYs map[int]string,
	snap pkg.DtachSnapshot,
	fx Effects,
	reason func(sessionID string) *string,
) []Row {
	bySID := make(map[string]LiveRecord, len(records))
	for _, record := range records {
		bySID[record.SessionID] = record
	}
	byTTY := map[string]string{}
	panesByID := make(map[string]string, len(panes))
	for _, pane := range panes {
		panesByID[pane.ID] = pane.TTY
		tty := strings.ReplaceAll(pane.TTY, "/dev/", "")
		if tty == "" {
			continue
		}
		if _, exists := byTTY[tty]; !exists {
			byTTY[tty] = pane.ID
		}
	}
	resolved, paneCounts := resolvePanes(
		sessionIDs, bySID, byTTY, panesByID, pidTTYs, snap, fx)
	rows := make([]Row, 0, len(sessionIDs))
	for _, sid := range sessionIDs {
		row := Row{SessionID: sid}
		rec, listed := bySID[sid]
		if listed {
			row.PID = rec.PID
		}
		verdict := ""
		switch {
		case sid == fx.SelfSession:
			verdict = "skip:self"
		case listed && strings.TrimSpace(rec.Name) == FleetManagerName:
			verdict = "skip:fleet-manager"
		case listed && isPusher(rec.Name):
			verdict = "skip:pusher"
		case !listed || !rec.Alive:
			verdict = "skip:not-live"
		default:
			verdict = decideForLiveSession(ctx, &row, resolved[sid], paneCounts, fx, reason)
		}
		row.Verdict = &verdict
		rows = append(rows, row)
	}
	return rows
}

// resolvedPane is one live session's pane resolution: the pid's tty, the pane
// the direct or dtach join found ("" on a miss), and whether the session is a
// detached dtach session (live socket, no attach client).
type resolvedPane struct {
	tty      string
	pane     string
	detached bool
}

// resolvePanes resolves every live, unrefused requested session once, and
// counts how many live sessions resolved to each pane so a shared pane is
// refused.
//
// The count covers EVERY live session in the registry, not only the requested
// ones: production calls pane-wake with a single `--session`, and a requested
// session that resolves to a pane another live session also holds is an
// unverified binding that must still be refused. Each session id counts once,
// so a duplicate `--session` argument does not manufacture an ambiguity.
func resolvePanes(
	sessionIDs []string,
	bySID map[string]LiveRecord,
	byTTY map[string]string,
	panesByID map[string]string,
	pidTTYs map[int]string,
	snap pkg.DtachSnapshot,
	fx Effects,
) (map[string]resolvedPane, map[string]int) {
	resolved := make(map[string]resolvedPane, len(sessionIDs))
	paneCounts := map[string]int{}
	for _, rec := range bySID {
		if !rec.Alive || rec.SessionID == "" {
			continue
		}
		if entry := resolveSessionPane(rec, byTTY, panesByID, pidTTYs, snap); entry.pane != "" {
			paneCounts[entry.pane]++
		}
	}
	for _, sid := range sessionIDs {
		rec, listed := bySID[sid]
		if !listed || !rec.Alive || sid == fx.SelfSession ||
			strings.TrimSpace(rec.Name) == FleetManagerName || isPusher(rec.Name) {
			continue
		}
		resolved[sid] = resolveSessionPane(rec, byTTY, panesByID, pidTTYs, snap)
	}
	return resolved, paneCounts
}

// resolveSessionPane joins one session's pid to its pane: the direct
// pid → tty → pane join first, then the shared dtach join (a dtach-wrapped
// session's claude runs on the dtach server's pty while the pane carries the
// attach client's tty). The dtach join maps a pid only when an attach client
// sits on a pane tty, so a detached session is reported as detached, not mapped.
func resolveSessionPane(
	rec LiveRecord,
	byTTY map[string]string,
	panesByID map[string]string,
	pidTTYs map[int]string,
	snap pkg.DtachSnapshot,
) resolvedPane {
	entry := resolvedPane{}
	if rec.PID == nil {
		return entry
	}
	if tty, ok := pidTTYs[*rec.PID]; ok {
		entry.tty = tty
	}
	if entry.tty != "" {
		if pane, ok := byTTY[entry.tty]; ok {
			entry.pane = pane
			return entry
		}
	}
	if snap == nil {
		return entry
	}
	if joined := pkg.JoinDtachPanes(panesByID, snap, []int{*rec.PID}); len(joined) > 0 {
		if pane, ok := joined[*rec.PID]; ok {
			entry.pane = pane
			return entry
		}
	}
	if isDetachedDtach(snap, *rec.PID) {
		entry.detached = true
	}
	return entry
}

// decideForLiveSession applies the pane join result, the card, the subject reads
// and the guard verdict for a session that is live and not refused by name.
func decideForLiveSession(
	ctx context.Context,
	row *Row,
	resolved resolvedPane,
	paneCounts map[string]int,
	fx Effects,
	reason func(string) *string,
) string {
	if resolved.tty != "" {
		value := resolved.tty
		row.TTY = &value
	}
	if resolved.pane != "" {
		value := resolved.pane
		row.Pane = &value
	}
	if row.Pane == nil {
		if resolved.detached {
			return "skip:detached"
		}
		return "skip:no-pane"
	}
	if paneCounts[*row.Pane] > 1 {
		// Two sessions resolving to one pane is an unverified binding: no send.
		return "skip:ambiguous-pane"
	}
	if fx.SelfPane != "" && *row.Pane == fx.SelfPane {
		return "skip:self"
	}
	if card := fx.OpenCard(ctx, row.SessionID); card != nil {
		row.Card = *card
		row.HasCard = true
		return "skip:open-card"
	}
	state := readSubjectState(ctx, fx, row.SessionID)
	row.SubjectState = state
	row.HasSubjectState = true
	blocked := reason(row.SessionID)
	row.BlockedReason = blocked
	row.HasBlockedReason = true
	text := fx.ReadPane(ctx, *row.Pane)
	return pkg.PaneGuardVerdictWithReason(text, false, deref(state), deref(blocked))
}

// isDetachedDtach reports a live dtach-held session with no attach client: the
// pid is dtach-wrapped (its socket resolves) and no process attaches to that
// socket. A plain session with no dtach socket is not detached.
func isDetachedDtach(snap pkg.DtachSnapshot, pid int) bool {
	socket := snap.SocketForPID(pid)
	if socket == "" {
		return false
	}
	return snap.ClientTTYForSocket(socket) == ""
}

// isPusher reports a fleet-command session title.
func isPusher(name string) bool {
	trimmed := strings.TrimSpace(name)
	for _, prefix := range pkg.PusherNamePrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// memoReason memoizes the blocked-reason classification per RESOLVED SUBJECT — one
// walk per subject per run, never per session, exactly as the Python's memo_reason.
func memoReason(ctx context.Context, fx Effects) func(string) *string {
	cache := map[[3]string]*string{}
	return func(sessionID string) *string {
		subject, branch, vault, ok := fx.SubjectOf(sessionID)
		if !ok {
			return nil
		}
		key := [3]string{subject, branch, vault}
		if cached, found := cache[key]; found {
			return cached
		}
		value := readBlockedReason(ctx, fx, subject, vault)
		cache[key] = value
		return value
	}
}

// readSubjectState is the Python's read_subject_state: nil when no subject resolved,
// Unreadable when a subject resolved but its state could not be read.
func readSubjectState(ctx context.Context, fx Effects, sessionID string) *string {
	subject, branch, vault, ok := fx.SubjectOf(sessionID)
	if !ok {
		return nil
	}
	root := VaultRoot(vault, fx.ObsidianDir)
	stdout, ok := fx.ManagerLiveness(ctx, subject, branch, root)
	if !ok {
		return ptr(Unreadable)
	}
	lines := pyLines(stdout)
	if len(lines) == 0 {
		return ptr(Unreadable)
	}
	state := lines[0]
	if index := strings.Index(state, "\t"); index >= 0 {
		state = state[:index]
	}
	if state == "" {
		return ptr(Unreadable)
	}
	return &state
}

// readBlockedReason is the Python's read_blocked_reason: the subject's own answer to
// "why is nothing moving", read from the manager-quiet verdict.
func readBlockedReason(ctx context.Context, fx Effects, subject, vault string) *string {
	root := VaultRoot(vault, fx.ObsidianDir)
	if root == "" {
		return ptr(Unreadable)
	}
	stdout, ok := fx.ManagerQuiet(ctx, subject, root)
	if !ok {
		return ptr(Unreadable)
	}
	lines := pyLines(stdout)
	if len(lines) == 0 {
		return ptr(Unreadable)
	}
	fields := strings.Split(lines[0], "\t")
	if len(fields) < 2 {
		return ptr(Unreadable)
	}
	verdict := strings.TrimSpace(fields[0])
	switch verdict {
	case "sleep-until":
		for _, line := range lines[1:] {
			if strings.HasPrefix(line, "Sleep until ") {
				instant := strings.TrimSpace(strings.TrimPrefix(line, "Sleep until "))
				return ptr("future-date:" + instant)
			}
		}
		return ptr(Unreadable)
	case "stood-down":
		return ptr("stood-down")
	case "self-close":
		return ptr("self-close")
	}
	return nil
}

// sendOutcome is the Python's send: re-run the guard, type, then confirm positively
// (composer clear AND spinner) or report unverified.
func sendOutcome(
	ctx context.Context,
	fx Effects,
	paneID, message string,
	subjectState, blockedReason *string,
) string {
	before := fx.ReadPane(ctx, paneID)
	verdict := pkg.PaneGuardVerdictWithReason(
		before, false, deref(subjectState), deref(blockedReason))
	if !strings.HasPrefix(verdict, "wake") {
		return "failed:guard-flipped " + verdict
	}
	code, err := fx.SendText(ctx, paneID, message)
	if err != nil {
		return "failed:send-text " + err.Error()
	}
	if code != 0 {
		return fmt.Sprintf("failed:send-text exit %d", code)
	}
	for attempt := 0; attempt < EnterAttempts; attempt++ {
		_, _ = fx.SendText(ctx, paneID, "\r")
		fx.Sleep(ctx, SettleDelay)
		after := fx.ReadPane(ctx, paneID)
		if after == nil {
			continue
		}
		if pkg.PaneGuardVerdict(after, false, "") == pkg.VerdictSkipSpinner && pkg.PaneIsReady(*after) {
			return "delivered"
		}
	}
	return "unverified"
}

// VaultRoot is the Python's vault_root: an absolute path as-is, a bare vault NAME
// resolved under the Obsidian root (OBSIDIAN_DIR overrides).
func VaultRoot(vault, obsidianDir string) string {
	if vault == "" {
		return ""
	}
	expanded := expandHome(vault)
	if filepath.IsAbs(expanded) {
		return expanded
	}
	root := obsidianDir
	if root == "" {
		root = "~/Documents/Obsidian"
	}
	return filepath.Join(expandHome(root), vault)
}

// SubjectOf reads the worker-manager record for a session: (subject, branch, vault).
// ok=false when the record is absent or carries no subject/branch.
func SubjectOf(workerManagerDir, sessionID string) (string, string, string, bool) {
	raw, err := os.ReadFile(filepath.Join(workerManagerDir, sessionID+".json"))
	if err != nil {
		return "", "", "", false
	}
	var record map[string]any
	if unmarshalErr := json.Unmarshal(raw, &record); unmarshalErr != nil {
		return "", "", "", false
	}
	subject, _ := record["subject"].(string)
	branch, _ := record["branch"].(string)
	if subject == "" || branch == "" {
		return "", "", "", false
	}
	vault, _ := record["vault"].(string)
	return subject, branch, vault, true
}

// OpenCardFromDir is the Python's open_card: the first OPEN attention gate naming the
// session, read from `<attentionDir>/<sessionID>*.open.json` and polled through poll.
func OpenCardFromDir(
	ctx context.Context,
	sessionID, attentionDir string,
	poll func(context.Context, string) *string,
) *string {
	entries, err := os.ReadDir(attentionDir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, sessionID) && strings.HasSuffix(name, ".open.json") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		raw, readErr := os.ReadFile(filepath.Join(attentionDir, name))
		if readErr != nil {
			return ptr(name)
		}
		var record map[string]any
		if unmarshalErr := json.Unmarshal(raw, &record); unmarshalErr != nil {
			return ptr(name)
		}
		if pyTruthy(record["cleared_by"]) {
			continue
		}
		item, _ := record["item_id"].(string)
		if item == "" {
			return ptr(name)
		}
		state := poll(ctx, item)
		if state == nil || strings.HasPrefix(*state, "OPEN") {
			return ptr(item)
		}
	}
	return nil
}

// pyLines mirrors Python's `(text or "").strip().splitlines()`.
func pyLines(text string) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	raw := strings.Split(trimmed, "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		lines = append(lines, strings.TrimSuffix(line, "\r"))
	}
	return lines
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

func pyTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case float64:
		return typed != 0
	case string:
		return typed != ""
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

func ptr(value string) *string { return &value }

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// writeError prints the Python's `{"error": ...}` line (ensure_ascii=True).
func writeError(out io.Writer, message string) {
	var builder strings.Builder
	builder.WriteString(`{"error": `)
	appendPyString(&builder, message, true)
	builder.WriteString("}\n")
	_, _ = io.WriteString(out, builder.String())
}

// pyJSON renders the row the way Python's json.dumps(row, ensure_ascii=False) does:
// insertion order, `", "` / `": "` separators, raw non-ASCII.
func (r Row) pyJSON() string {
	var builder strings.Builder
	builder.WriteString(`{"session_id": `)
	appendPyString(&builder, r.SessionID, false)
	builder.WriteString(`, "pid": `)
	appendPyOptionalInt(&builder, r.PID)
	builder.WriteString(`, "tty": `)
	appendPyOptionalString(&builder, r.TTY)
	builder.WriteString(`, "pane": `)
	appendPyOptionalString(&builder, r.Pane)
	builder.WriteString(`, "verdict": `)
	appendPyOptionalString(&builder, r.Verdict)
	if r.HasCard {
		builder.WriteString(`, "card": `)
		appendPyString(&builder, r.Card, false)
	}
	if r.HasSubjectState {
		builder.WriteString(`, "subject_state": `)
		appendPyOptionalString(&builder, r.SubjectState)
	}
	if r.HasBlockedReason {
		builder.WriteString(`, "blocked_reason": `)
		appendPyOptionalString(&builder, r.BlockedReason)
	}
	builder.WriteString(`, "outcome": `)
	appendPyString(&builder, r.Outcome, false)
	if r.HasWouldSend {
		builder.WriteString(`, "would_send": `)
		appendPyString(&builder, r.WouldSend, false)
	}
	builder.WriteString("}\n")
	return builder.String()
}

func appendPyOptionalInt(builder *strings.Builder, value *int) {
	if value == nil {
		builder.WriteString("null")
		return
	}
	fmt.Fprintf(builder, "%d", *value)
}

func appendPyOptionalString(builder *strings.Builder, value *string) {
	if value == nil {
		builder.WriteString("null")
		return
	}
	appendPyString(builder, *value, false)
}

// appendPyString writes a JSON string the way Python's json.dumps does for the
// requested ensure_ascii mode.
func appendPyString(builder *strings.Builder, value string, ensureASCII bool) {
	builder.WriteByte('"')
	for _, char := range value {
		switch char {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		default:
			switch {
			case char < 0x20:
				fmt.Fprintf(builder, `\u%04x`, char)
			case ensureASCII && char > 0x7e:
				if char > 0xffff {
					value := char - 0x10000
					fmt.Fprintf(builder, `\u%04x\u%04x`,
						0xd800+(value>>10), 0xdc00+(value&0x3ff))
				} else {
					fmt.Fprintf(builder, `\u%04x`, char)
				}
			default:
				builder.WriteRune(char)
			}
		}
	}
	builder.WriteByte('"')
}

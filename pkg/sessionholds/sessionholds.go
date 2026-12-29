// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sessionholds is the operator's durable "do not work on this" mark —
// ported from `scripts/session-holds.py` with identical arguments, stdout and
// exit codes.
//
// A hold is a statement of OPERATOR POLICY about a SESSION: *"I do not currently
// want to work on this, push it forward, or have any manager handle it."* It is
// not a work disposition — `status: hold` on a task already means "blocked/paused,
// no resume date", and the two are orthogonal. A hold is therefore keyed on the
// SESSION ID, never on a task.
//
// THE ONE RULE THAT MATTERS — the row stays visible; only the message stops. A
// hold does NOT hide a row and does NOT pause the session: every consumer must
// still RENDER the held row and must stop every ACT on it. A row that disappears
// from a sweep is indistinguishable from a row that got fixed.
//
// A pane in the role map's HOLD WINDOW is held with no store entry at all. The
// Hold window is a parking lot, not a role, so the statement is made by the pane's
// POSITION and resolved at READ time — never persisted, because a stored entry
// would outlive the pane leaving the window.
package sessionholds

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	"golang.org/x/sys/unix"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Exit codes, identical to the Python's.
const (
	// ExitOK — the verb succeeded (held, listed, written, released).
	ExitOK = 0
	// ExitNotHeld — `is-held` read the store and the session is not held.
	ExitNotHeld = 1
	// ExitBadTarget — a target could not be resolved, the pane list could not be
	// read, or the invocation is a usage error.
	ExitBadTarget = 2
)

// HoldWindowReason is what `is-held` prints for a pane held only by the WINDOW it
// sits in. Never written to the store.
const HoldWindowReason = "hold-window"

// Entry is one hold's payload.
type Entry struct {
	Reason string `json:"reason"`
	HeldAt string `json:"held_at"`
	HeldBy string `json:"held_by"`
}

// Verdict is the three-state answer to "is this session held".
//
// ⚠️ **It is a tri-state, not a bool.** The tick must report `skipped reason=hold`
// for a HELD session and `skipped reason=hold-unknown` for one whose heldness
// could not be read; a bool would collapse the two. Both states skip the act, but
// the reason distinguishes them so an unreadable pane list is visible rather than
// reported as a clean hold.
type Verdict int

const (
	// NotHeld — the session may be acted on.
	NotHeld Verdict = iota
	// Held — the session is held (store entry or Hold window).
	Held
	// Unknown — heldness could not be read; a consumer must refuse, not act.
	Unknown
)

// Pane is one WezTerm pane record, reduced to the fields the hold join needs.
type Pane struct {
	// PaneID is the pane's id, compared as a string (the Python compares `str()`).
	PaneID string
	// WindowID is the owning window, or nil when the record carries no integer id.
	WindowID *int
	// Title is the pane title — the registry name with WezTerm's activity glyph.
	Title string
}

// Deps is everything the package reads from outside itself. Zero values resolve
// to the same defaults the Python used, so a production caller passes
// DefaultDeps() and a test passes its own seams.
type Deps struct {
	// StorePath is the holds store (`SUPERVISOR_SESSION_HOLDS`).
	StorePath string
	// LegacyStorePath is the pre-move hold store (`~/.claude/state/session-holds.json`),
	// read only when StorePath does not exist and no explicit override was set. Empty
	// disables the fallback; writes always land at StorePath.
	LegacyStorePath string
	// LockPath is the sidecar lock (`StorePath + ".lock"`).
	LockPath string
	// RegistryDir is Claude Code's session registry (`~/.claude/sessions`).
	RegistryDir string
	// RoleMapPath is the WezTerm role map (`SUPERVISOR_ROLE_MAP`).
	RoleMapPath string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Panes reads every WezTerm pane.
	//
	// ⚠️ **Three states, and they are not interchangeable.** An error is a FAILED
	// read — the caller must refuse rather than report "not held", because a hold
	// suppresses ACTS and collapsing a broken read into "not held" is what lets a
	// manager nudge a session the operator parked. An empty slice is a transport
	// that ANSWERED with zero panes, which is a real answer. nil means the default
	// claude-wrapper pane route.
	Panes func(ctx context.Context) ([]Pane, error)
	// RegistryNames maps a registry `name` to its session id; nil means the default
	// reader over RegistryDir.
	RegistryNames func(ctx context.Context) (map[string]string, error)
	// LiveSessions is the set of session ids the registry currently holds; nil
	// means the default reader over RegistryDir.
	LiveSessions func(ctx context.Context) (map[string]bool, error)
	// Environ reads the environment; nil means os.Getenv.
	Environ func(string) string
}

// defaultStorePath is this service's own hold store — outside `~/.claude/state`,
// which belongs to the claude-wrapper daemon — honouring `XDG_STATE_HOME` as the
// Python readers do. It must resolve to the same file `pkg/sweepgate` and
// `pkg/managerfleet` read, or a hold stops suppressing sweeps.
func defaultStorePath() string {
	return statehome.ServiceStateDir("session-holds.json")
}

// DefaultDeps resolves every path from the environment and the home directory,
// exactly as the Python does at import time.
func DefaultDeps() Deps {
	store := os.Getenv("SUPERVISOR_SESSION_HOLDS")
	if store == "" {
		store = defaultStorePath()
	}
	roleMap := os.Getenv("SUPERVISOR_ROLE_MAP")
	if roleMap == "" {
		roleMap = filepath.Join(homeDir(), ".cache", "wezterm-role-map.json")
	}
	legacyStore := ""
	if os.Getenv("SUPERVISOR_SESSION_HOLDS") == "" {
		legacyStore = legacyStorePath()
	}
	return Deps{
		StorePath:       store,
		LegacyStorePath: legacyStore,
		LockPath:        store + ".lock",
		RegistryDir:     filepath.Join(homeDir(), ".claude", "sessions"),
		RoleMapPath:     roleMap,
		Now:             time.Now,
		Environ:         os.Getenv,
	}
}

// legacyStorePath is the pre-move hold store (`~/.claude/state/session-holds.json`),
// read as a fallback when the moved store does not exist yet so an operator hold set
// before the move is not read as "not held".
func legacyStorePath() string {
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "session-holds.json")
}

// homeDir is the operator's home, or "." when it cannot be resolved — the same
// degradation the Python's expanduser gives a machine with no HOME.
func homeDir() string {
	home, err := statehome.HomeDir()
	if err != nil {
		return "."
	}
	return home
}

// resolved fills the zero-valued seams with their production implementations.
func (d Deps) resolved() Deps {
	if d.StorePath == "" {
		d = mergeDefaults(d, DefaultDeps())
	}
	if d.LockPath == "" {
		d.LockPath = d.StorePath + ".lock"
	}
	if d.RegistryDir == "" {
		d.RegistryDir = filepath.Join(homeDir(), ".claude", "sessions")
	}
	if d.RoleMapPath == "" {
		d.RoleMapPath = filepath.Join(homeDir(), ".cache", "wezterm-role-map.json")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Panes == nil {
		d.Panes = wrapperPanes
	}
	if d.RegistryNames == nil {
		d.RegistryNames = func(ctx context.Context) (map[string]string, error) {
			return registryNames(ctx, d.RegistryDir)
		}
	}
	if d.LiveSessions == nil {
		d.LiveSessions = func(ctx context.Context) (map[string]bool, error) {
			return liveSessions(ctx, d.RegistryDir)
		}
	}
	if d.Environ == nil {
		d.Environ = os.Getenv
	}
	return d
}

// mergeDefaults keeps the caller's explicit paths and fills the rest.
func mergeDefaults(caller, defaults Deps) Deps {
	if caller.StorePath == "" {
		caller.StorePath = defaults.StorePath
		if caller.LegacyStorePath == "" {
			caller.LegacyStorePath = defaults.LegacyStorePath
		}
	}
	if caller.RegistryDir == "" {
		caller.RegistryDir = defaults.RegistryDir
	}
	if caller.RoleMapPath == "" {
		caller.RoleMapPath = defaults.RoleMapPath
	}
	return caller
}

// Run dispatches one invocation and returns its exit code. argv excludes the
// program name.
func Run(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	deps = deps.resolved()
	argv = translate(argv)
	if len(argv) == 0 {
		fmt.Fprintln(errOut, "usage: session-holds <hold|release|list|is-held> [args]")
		return ExitBadTarget
	}
	switch argv[0] {
	case "hold":
		return cmdHold(ctx, deps, argv[1:], out, errOut)
	case "release":
		return cmdRelease(ctx, deps, argv[1:], out, errOut)
	case "list":
		return cmdList(ctx, deps, argv[1:], out, errOut)
	case "is-held":
		return cmdIsHeld(ctx, deps, argv[1:], out, errOut)
	default:
		fmt.Fprintf(errOut, "usage: session-holds <hold|release|list|is-held> [args]\n")
		return ExitBadTarget
	}
}

// RunCLI is Run plus the `probe` producer verb.
//
// `probe` is not one of the Python's verbs: it is the producer SC2 requires — a Go
// command that emits this row's own `action=session-holds result=…` line, so the
// port is observable from outside the daemon rather than only through a call the
// tick never logged. The tick runs the same Probe in-process.
func RunCLI(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	if len(argv) > 0 && argv[0] == "probe" {
		err := Probe(ctx, deps)
		fmt.Fprintln(out, ActionLine(err))
		if err != nil {
			return ExitBadTarget
		}
		return ExitOK
	}
	return Run(ctx, deps, argv, out, errOut)
}

// ActionLine renders the row's own producer line.
//
// `result=none` means the store read and parsed; `result=error` means it did not,
// which is the flip the row's verification drives by breaking the Go predicate.
func ActionLine(err error) string {
	if err == nil {
		return "action=session-holds result=none"
	}
	return fmt.Sprintf("action=session-holds result=error reason=%s", err.Error())
}

// translate maps the skill's documented flag-first shape onto the subcommands.
//
// `--release <id>` and `--list` are the verbs the skill passes through verbatim,
// and a bare `<session|pane>` means "hold" — the shape has exactly one home: here.
func translate(argv []string) []string {
	for _, token := range argv {
		if token == "--list" {
			return append([]string{"list"}, without(argv, "--list")...)
		}
	}
	for _, token := range argv {
		if token == "--release" {
			return append([]string{"release"}, without(argv, "--release")...)
		}
	}
	if len(argv) > 0 {
		switch argv[0] {
		case "hold", "release", "list", "is-held":
			return argv
		}
		return append([]string{"hold"}, argv...)
	}
	return argv
}

// without removes every occurrence of token.
func without(argv []string, token string) []string {
	kept := make([]string, 0, len(argv))
	for _, item := range argv {
		if item != token {
			kept = append(kept, item)
		}
	}
	return kept
}

// cmdHold marks a session held.
func cmdHold(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	target, reason, by, ok := parseHoldArgs(argv)
	if !ok {
		fmt.Fprintln(errOut, "usage: session-holds hold <session|pane> --reason \"...\" [--by <who>]")
		return ExitBadTarget
	}
	sid, ok := resolve(ctx, deps, target)
	if !ok {
		fmt.Fprintf(errOut,
			"error: cannot resolve '%s' to a session id.\n"+
				"note: a session id is a uuid; a pane id resolves through its WezTerm\n"+
				"      tab title to the registry `name`. Re-resolve after any WezTerm\n"+
				"      restart -- pane ids do not survive one.\n", target)
		return ExitBadTarget
	}
	var existing *Entry
	err := withLock(ctx, deps, func() error {
		doc := readStore(deps)
		holds := holdsOf(doc)
		if raw, present := holds[sid]; present {
			entry := entryOf(raw)
			existing = &entry
		}
		heldAt := nowString(deps)
		// A re-hold keeps the ORIGINAL held_at: the age of a hold is how long the
		// operator's policy has stood, not how long ago they last edited the reason.
		if existing != nil && existing.HeldAt != "" {
			heldAt = existing.HeldAt
		}
		holds[sid] = map[string]any{
			"reason":  reason,
			"held_at": heldAt,
			"held_by": orDefault(by, heldBy(deps)),
		}
		doc["holds"] = holds
		return writeStore(deps, doc)
	})
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return ExitBadTarget
	}
	suffix := ""
	if existing != nil {
		suffix = fmt.Sprintf(" (reason updated; held_at kept at %s)", existing.HeldAt)
	}
	fmt.Fprintf(out, "⏸️ HELD %s — %s%s\n", sid, reason, suffix)
	return ExitOK
}

// parseHoldArgs reads the positional target and the two flags.
//
// Both spellings argparse accepts are honoured — `--reason x` and `--reason=x` —
// because the skill passes the operator's `$ARGUMENTS` through verbatim.
func parseHoldArgs(argv []string) (target, reason, by string, ok bool) {
	haveReason := false
	set := func(flag, value string) bool {
		switch flag {
		case "--reason":
			reason = value
			haveReason = true
			return true
		case "--by":
			by = value
			return true
		default:
			return false
		}
	}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if name, value, found := strings.Cut(arg, "="); found && strings.HasPrefix(name, "--") {
			if !set(name, value) {
				return "", "", "", false
			}
			continue
		}
		switch arg {
		case "--reason", "--by":
			if index+1 >= len(argv) {
				return "", "", "", false
			}
			set(arg, argv[index+1])
			index++
		default:
			if strings.HasPrefix(arg, "--") {
				return "", "", "", false
			}
			if target != "" {
				return "", "", "", false
			}
			target = arg
		}
	}
	if target == "" || !haveReason {
		return "", "", "", false
	}
	return target, reason, by, true
}

// cmdRelease removes a hold.
func cmdRelease(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	if len(argv) != 1 {
		fmt.Fprintln(errOut, "usage: session-holds release <session|pane>")
		return ExitBadTarget
	}
	target := argv[0]
	sid, ok := resolve(ctx, deps, target)
	if !ok {
		fmt.Fprintf(errOut, "error: cannot resolve '%s' to a session id.\n", target)
		return ExitBadTarget
	}
	var released Entry
	missing := false
	err := withLock(ctx, deps, func() error {
		doc := readStore(deps)
		holds := holdsOf(doc)
		raw, present := holds[sid]
		if !present {
			missing = true
			return nil
		}
		released = entryOf(raw)
		delete(holds, sid)
		doc["holds"] = holds
		return writeStore(deps, doc)
	})
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return ExitBadTarget
	}
	if missing {
		fmt.Fprintf(errOut, "error: %s is not held.\n", sid)
		return ExitNotHeld
	}
	fmt.Fprintf(out, "▶️ RELEASED %s — was held %s: %s\n",
		sid, age(deps, released.HeldAt), released.Reason)
	return ExitOK
}

// cmdList renders every hold, flagging release candidates.
func cmdList(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	asJSON := false
	for _, token := range argv {
		if token == "--json" {
			asJSON = true
			continue
		}
		fmt.Fprintln(errOut, "usage: session-holds list [--json]")
		return ExitBadTarget
	}
	doc := readStore(deps)
	holds := holdsOf(doc)
	if asJSON {
		if err := writeJSON(out, doc); err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return ExitBadTarget
		}
		return ExitOK
	}
	if len(holds) == 0 {
		fmt.Fprintln(out, "⏸️ No session holds.")
		return ExitOK
	}
	live := map[string]bool{}
	if deps.LiveSessions != nil {
		if ids, err := deps.LiveSessions(ctx); err == nil {
			live = ids
		}
	}
	ordered := make([]string, 0, len(holds))
	for sid := range holds {
		ordered = append(ordered, sid)
	}
	sort.Slice(ordered, func(i, j int) bool {
		left, right := entryOf(holds[ordered[i]]), entryOf(holds[ordered[j]])
		if left.HeldAt != right.HeldAt {
			return left.HeldAt < right.HeldAt
		}
		return ordered[i] < ordered[j]
	})
	stale := 0
	for _, sid := range ordered {
		entry := entryOf(holds[sid])
		dead := !live[sid]
		label := "⏸️ HELD"
		if dead {
			label = "⚠️ RELEASE CANDIDATE"
			stale++
		}
		fmt.Fprintf(out, "%s %s — %s · %s · by %s\n",
			label, sid, entry.Reason, age(deps, entry.HeldAt), orDefault(entry.HeldBy, "?"))
		if dead {
			fmt.Fprintf(out,
				"   └─ session is gone (not in %s) — release with: claude-wrapper session-holds release %s\n",
				deps.RegistryDir, sid)
		}
	}
	fmt.Fprintf(out, "\n%d hold(s); %d release candidate(s).\n", len(holds), stale)
	return ExitOK
}

// cmdIsHeld prints the reason and exits 0 when held, 1 when not, 2 when unknown.
func cmdIsHeld(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	if len(argv) != 1 {
		fmt.Fprintln(errOut, "usage: session-holds is-held <session|pane>")
		return ExitBadTarget
	}
	target := argv[0]
	if raw, present := holdsOf(readStore(deps))[target]; present {
		fmt.Fprintln(out, entryOf(raw).Reason)
		return ExitOK
	}
	verdict, reason := inHoldWindow(ctx, deps, target)
	switch verdict {
	case Unknown:
		fmt.Fprintf(errOut,
			"error: the WezTerm pane list could not be read, so whether '%s' sits in\n"+
				"       the Hold window is unknown. Refusing to report it as not held.\n", target)
		return ExitBadTarget
	case Held:
		fmt.Fprintln(out, orDefault(reason, HoldWindowReason))
		return ExitOK
	default:
		return ExitNotHeld
	}
}

// State answers the three-state question for a consumer that holds a session id.
//
// A store entry wins and its own reason is returned; otherwise the Hold window is
// resolved at read time. The reason is empty when the answer is NotHeld.
func State(ctx context.Context, deps Deps, target string) (Verdict, string) {
	return NewSnapshot(deps).State(ctx, target)
}

// Snapshot answers State for many targets from one read of each source: the hold
// store, the role map's Hold window, the pane list and the registry names.
//
// It exists because State re-reads every source per call, and the default
// RegistryNames reads every file in ~/.claude/sessions — so a caller asking about
// N sessions paid N whole-registry reads. A Snapshot reads each source at most
// once and answers every target from it.
//
// A Snapshot is not safe for concurrent use and must not outlive one request: a
// hold written after it was read is not seen until the next snapshot.
type Snapshot struct {
	deps Deps

	holds       map[string]any
	holdsLoaded bool

	window       int
	windowOK     bool
	windowLoaded bool

	panes       []Pane
	panesErr    error
	panesLoaded bool

	names       map[string]string
	namesErr    error
	namesLoaded bool

	// paneBySession maps a session id to its pane id, built once from panes and
	// names on the first sessionPane call. Building it runs the glyph strip once
	// per pane; without it every sessionPane call re-scanned every pane and ran
	// the glyph regexp per pane, which cost 12.86 s (17.3 % of one core) on the
	// v0.587.3 300 s profile for the batch row-state surface.
	paneBySession       map[string]string
	paneBySessionLoaded bool
}

// NewSnapshot starts a hold-state snapshot over deps.
func NewSnapshot(deps Deps) *Snapshot {
	return &Snapshot{deps: deps.resolved()}
}

// State answers one target from the snapshot, reading any source it has not read
// yet. The first call reads the hold store; the role map, pane list and registry
// names are read on the first call that needs them.
func (s *Snapshot) State(ctx context.Context, target string) (Verdict, string) {
	if !s.holdsLoaded {
		s.holds = holdsOf(readStore(s.deps))
		s.holdsLoaded = true
	}
	if raw, present := s.holds[target]; present {
		return Held, entryOf(raw).Reason
	}
	return s.inHoldWindow(ctx, target)
}

// Probe reports whether the hold store is READABLE and parseable.
//
// ⚠️ **Stricter than the reader, on purpose.** `readStore` degrades every failure
// to an empty store, which is the safe direction for an ACT (a broken read must
// never licence a nudge). A probe's job is the opposite: it exists to make a
// store that silently dropped every hold VISIBLE, so a corrupt or unreadable file
// is an error here and an empty store is not. The tick logs it as `result=error`.
func Probe(ctx context.Context, deps Deps) error {
	deps = deps.resolved()
	path := effectiveStorePath(deps)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return errors.Wrapf(ctx, err, "read hold store %s failed", path)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return errors.Wrapf(ctx, err, "parse hold store %s failed", path)
	}
	object, ok := doc.(map[string]any)
	if !ok {
		return errors.Errorf(ctx, "hold store %s is not a JSON object", path)
	}
	if holds, present := object["holds"]; present {
		if _, ok := holds.(map[string]any); !ok {
			return errors.Errorf(ctx, "hold store %s carries a non-object `holds`", path)
		}
	}
	return nil
}

// HoldRefusal says why a session must not be ended: the operator holds it, by id or by
// the Hold window one of its panes sits in, or a hold cannot be ruled out. "" means
// there is no hold.
func HoldRefusal(ctx context.Context, deps Deps, sessionID string, panes []string) string {
	deps = deps.resolved()
	if err := Probe(ctx, deps); err != nil {
		return fmt.Sprintf("the hold store is unreadable (%v) — an operator hold cannot be ruled out", err)
	}
	// The snapshot reads a broken role map as "no Hold window".
	raw, err := os.ReadFile(deps.RoleMapPath)
	if (err != nil && !os.IsNotExist(err)) || (err == nil && !json.Valid(raw)) {
		return fmt.Sprintf("the role map %s is unreadable — an operator hold cannot be ruled out", deps.RoleMapPath)
	}
	snapshot := NewSnapshot(deps)
	for _, target := range append([]string{sessionID}, panes...) {
		switch verdict, reason := snapshot.State(ctx, target); verdict {
		case NotHeld:
		case Held:
			if reason == "" {
				reason = "none"
			}
			return fmt.Sprintf("the operator holds this session (%s)", reason)
		default:
			return "the pane list is unreadable — an operator hold cannot be ruled out"
		}
	}
	return ""
}

// resolve maps a session id or a pane id to a session id.
func resolve(ctx context.Context, deps Deps, target string) (string, bool) {
	if uuidShape.MatchString(target) {
		return target, true
	}
	title, ok := paneTitle(ctx, deps, target)
	if !ok || title == "" {
		return "", false
	}
	names, err := deps.RegistryNames(ctx)
	if err != nil {
		return "", false
	}
	sid, present := names[title]
	return sid, present
}

// uuidShape is the Python's own test: 36 characters from the uuid alphabet. It is
// a shape test, not a parse — a 36-dash string passes it there too.
var uuidShape = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

// glyph is the activity glyph WezTerm puts in front of a pane title (`✳` active,
// `◑`/`◐` otherwise). Decoration on the title, never part of the name.
var glyph = regexp.MustCompile(`^[^\w\s]{1,2}\s+`)

// paneTitle is the registry name this pane is showing, or "".
//
// Read from `title`, NOT `tab_title`: measured 2026-10-12, `tab_title` is empty for
// every pane in this setup, so a join through it resolves nothing while looking
// exactly like a pane nobody had named.
func paneTitle(ctx context.Context, deps Deps, paneID string) (string, bool) {
	listing, err := deps.Panes(ctx)
	if err != nil {
		return "", false
	}
	title := ""
	for _, pane := range listing {
		if pane.PaneID == paneID {
			title = pane.Title
			break
		}
	}
	if title == "" {
		return "", false
	}
	names, err := deps.RegistryNames(ctx)
	if err != nil {
		return "", false
	}
	if _, present := names[title]; present {
		return title, true
	}
	stripped := glyph.ReplaceAllString(title, "")
	if _, present := names[stripped]; present {
		return stripped, true
	}
	return "", false
}

// inHoldWindow answers whether target — a pane id or a session id — sits in the
// role map's Hold window.
//
// Three states: Held, NotHeld, and Unknown when the pane list could NOT be read.
// A missing role map, an unreadable one, or one carrying no `Hold` key is NOT the
// third state — it is the documented fallback to explicit holds only.
func inHoldWindow(ctx context.Context, deps Deps, target string) (Verdict, string) {
	return NewSnapshot(deps).inHoldWindow(ctx, target)
}

// inHoldWindow is the snapshot-backed form: the role map, the pane list and the
// registry names are each read at most once per snapshot.
func (s *Snapshot) inHoldWindow(ctx context.Context, target string) (Verdict, string) {
	if !s.windowLoaded {
		s.window, s.windowOK = holdWindowID(s.deps)
		s.windowLoaded = true
	}
	if !s.windowOK {
		return NotHeld, ""
	}
	if !s.panesLoaded {
		s.panes, s.panesErr = s.deps.Panes(ctx)
		s.panesLoaded = true
	}
	if s.panesErr != nil {
		return Unknown, ""
	}
	pane := target
	if !isDigits(target) {
		resolved, found := s.sessionPane(ctx, target)
		if !found {
			return NotHeld, ""
		}
		pane = resolved
	}
	paneWindow, found := paneWindow(pane, s.panes)
	if !found {
		return NotHeld, ""
	}
	if paneWindow == s.window {
		return Held, HoldWindowReason
	}
	return NotHeld, ""
}

// sessionPane is the reverse of paneTitle: a session id joins to its pane through
// the registry `name`, which is what the tab title carries.
func (s *Snapshot) sessionPane(ctx context.Context, sessionID string) (string, bool) {
	if !s.namesLoaded {
		s.names, s.namesErr = s.deps.RegistryNames(ctx)
		s.namesLoaded = true
	}
	if s.namesErr != nil {
		return "", false
	}
	if !s.paneBySessionLoaded {
		s.paneBySession = make(map[string]string, len(s.panes))
		for _, pane := range s.panes {
			name := pane.Title
			if _, present := s.names[name]; !present {
				name = glyph.ReplaceAllString(name, "")
			}
			sid := s.names[name]
			if sid == "" {
				continue
			}
			// The first pane naming the session wins, as the scan did.
			if _, exists := s.paneBySession[sid]; !exists {
				s.paneBySession[sid] = pane.PaneID
			}
		}
		s.paneBySessionLoaded = true
	}
	if sessionID == "" {
		return "", false
	}
	paneID, ok := s.paneBySession[sessionID]
	return paneID, ok
}

// paneWindow is the WezTerm window id owning this pane.
func paneWindow(paneID string, listing []Pane) (int, bool) {
	for _, pane := range listing {
		if pane.PaneID == paneID {
			if pane.WindowID == nil {
				return 0, false
			}
			return *pane.WindowID, true
		}
	}
	return 0, false
}

// holdWindowID is the role map's `Hold.window_id`, or false when it cannot be read.
func holdWindowID(deps Deps) (int, bool) {
	raw, err := os.ReadFile(deps.RoleMapPath)
	if err != nil {
		return 0, false
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		return 0, false
	}
	entry, ok := document["Hold"].(map[string]any)
	if !ok {
		return 0, false
	}
	return integerField(entry["window_id"])
}

// integerField accepts a JSON integer and nothing else: a bool, a float and a
// string all read as absent, the same fallback a malformed map gets.
func integerField(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok {
		return 0, false
	}
	if number != float64(int(number)) {
		return 0, false
	}
	return int(number), true
}

// isDigits reports whether every character is a digit.
func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// effectiveStorePath is the store a read resolves: the moved store when it exists,
// the pre-move store when the moved one does not and a legacy path is configured.
// A corrupt moved store still wins — only a missing file falls back.
func effectiveStorePath(deps Deps) string {
	if deps.LegacyStorePath != "" && deps.LegacyStorePath != deps.StorePath {
		if _, err := os.Stat(deps.StorePath); os.IsNotExist(err) {
			return deps.LegacyStorePath
		}
	}
	return deps.StorePath
}

// readStore returns the store document, degrading every failure to an empty one.
//
// ⚠️ Degrading is the SAFE direction for a reader: a consumer that reads a broken
// store as "nothing held" still renders the row, and a consumer that read it as
// "everything held" would refuse a healthy fleet. A corrupt store is surfaced by
// `Probe`, not by this reader.
func readStore(deps Deps) map[string]any {
	empty := func() map[string]any {
		return map[string]any{"version": float64(1), "holds": map[string]any{}}
	}
	raw, err := os.ReadFile(effectiveStorePath(deps))
	if err != nil {
		return empty()
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return empty()
	}
	object, ok := doc.(map[string]any)
	if !ok {
		return empty()
	}
	if _, ok := object["holds"].(map[string]any); !ok {
		return empty()
	}
	return object
}

// holdsOf is the store's `holds` map, never nil.
func holdsOf(doc map[string]any) map[string]any {
	holds, ok := doc["holds"].(map[string]any)
	if !ok {
		holds = map[string]any{}
		doc["holds"] = holds
	}
	return holds
}

// entryOf reads one hold entry. A non-object entry reads as empty rather than
// panicking — the Python raises there, and a crash is not a behaviour to port.
func entryOf(raw any) Entry {
	object, ok := raw.(map[string]any)
	if !ok {
		return Entry{}
	}
	return Entry{
		Reason: stringField(object["reason"]),
		HeldAt: stringField(object["held_at"]),
		HeldBy: stringField(object["held_by"]),
	}
}

// stringField reads a string field, or "".
func stringField(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

// writeStore writes the document atomically: a sidecar-locked read-modify-write
// already holds the lock, so this only has to make the replace atomic.
func writeStore(deps Deps, doc map[string]any) error {
	if parent := filepath.Dir(deps.StorePath); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o750); err != nil {
			return err
		}
	}
	tmp := fmt.Sprintf("%s.tmp.%d", deps.StorePath, os.Getpid())
	handle, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := writeJSON(handle, doc); err != nil {
		handle.Close()
		os.Remove(tmp)
		return err
	}
	if err := handle.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, deps.StorePath)
}

// writeJSON renders Python's `json.dump(…, indent=2, sort_keys=True)` shape: sorted
// keys, two-space indent, `": "` separators and exactly one trailing newline.
func writeJSON(out io.Writer, doc map[string]any) error {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(doc)
}

// withLock holds the sidecar lock across a read-modify-write. Every consumer races
// here, and a write that loses the race would silently drop a hold.
func withLock(ctx context.Context, deps Deps, body func() error) error {
	if parent := filepath.Dir(deps.LockPath); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o750); err != nil {
			return errors.Wrap(ctx, err, "create hold lock dir failed")
		}
	}
	handle, err := os.OpenFile(deps.LockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return errors.Wrap(ctx, err, "open hold lock failed")
	}
	defer handle.Close()
	if err := unix.Flock(int(handle.Fd()), unix.LOCK_EX); err != nil {
		return errors.Wrap(ctx, err, "lock hold store failed")
	}
	defer func() { _ = unix.Flock(int(handle.Fd()), unix.LOCK_UN) }()
	return body()
}

// nowString is the store's timestamp format.
func nowString(deps Deps) string {
	return deps.Now().UTC().Format("2006-01-02T15:04:05Z")
}

// age renders how long a hold has stood: `12m` / `4h` / `3d`, or `?` when the
// timestamp cannot be read. An unreadable `held_at` must never read as `0m`.
func age(deps Deps, heldAt string) string {
	started, err := time.Parse("2006-01-02T15:04:05Z", heldAt)
	if err != nil {
		return "?"
	}
	seconds := int(deps.Now().UTC().Sub(started).Seconds())
	if seconds < 0 {
		seconds = 0
	}
	switch {
	case seconds < 3600:
		return fmt.Sprintf("%dm", seconds/60)
	case seconds < 86400:
		return fmt.Sprintf("%dh", seconds/3600)
	default:
		return fmt.Sprintf("%dd", seconds/86400)
	}
}

// heldBy is who set the hold when the caller names nobody.
func heldBy(deps Deps) string {
	if value := deps.Environ("CLAUDE_CODE_SESSION_ID"); value != "" {
		return value
	}
	if value := deps.Environ("CLAUDE_SESSION_ID"); value != "" {
		return value
	}
	return "operator"
}

// orDefault returns fallback when value is empty.
func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// wrapperPanes reads the live pane list from the claude-wrapper pane route and
// reduces it to Panes.
//
// ⚠️ A FAILED read is an error, never an empty list (docs/pane-reads.md): a
// wrapper that answers badly is the Unknown third state, not "not held". An
// ABSENT daemon (connection refused) is the absent-transport case and answers an
// empty slice — a host with no claude-wrapper has no panes, and folding it into
// the failure state makes every `is-held <session>` exit non-zero on a headless
// runner (the false-refusal severity of docs/pane-reads.md, measured 2026-10-12
// on CI).
func wrapperPanes(ctx context.Context) ([]Pane, error) {
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := paneclient.FromEnv().List(callCtx)
	if err != nil {
		if errors.Is(err, paneclient.ErrPaneTransportAbsent) {
			return []Pane{}, nil
		}
		return nil, err
	}
	panes := make([]Pane, 0, len(list))
	for _, row := range list {
		window := row.WindowID
		panes = append(panes, Pane{
			PaneID:   strconv.Itoa(row.PaneID),
			WindowID: &window,
			Title:    row.Title,
		})
	}
	return panes, nil
}

// registryEntry is the slice of a registry file this package reads.
type registryEntry struct {
	SessionID string `json:"sessionId"`
	LegacyID  string `json:"session_id"`
	Name      string `json:"name"`
}

// sessionID is the entry's id under either spelling.
func (e registryEntry) sessionID() string {
	if e.SessionID != "" {
		return e.SessionID
	}
	return e.LegacyID
}

// registryFiles lists the registry's JSON files in sorted order, so two readers
// agree on which entry wins a name clash.
func registryFiles(ctx context.Context, dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errors.Wrapf(ctx, err, "read registry %s failed", dir)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		paths = append(paths, filepath.Join(dir, entry.Name()))
	}
	sort.Strings(paths)
	return paths, nil
}

// registryFileCached is one registry file's parsed entry and the stamp it was
// parsed at.
type registryFileCached struct {
	size    int64
	modTime time.Time
	entry   registryEntry
	ok      bool
}

// registryDirCache holds the parsed registry files of one directory. The file
// listing is re-read on every call, and only a file whose size or mtime moved is
// read and parsed again, so a name lookup does not read every session file on
// every call while still seeing a new, changed or removed entry immediately.
type registryDirCache struct {
	mu    sync.Mutex
	files map[string]registryFileCached
}

var registryDirCaches sync.Map // dir string -> *registryDirCache

// readRegistry parses every registry file, skipping the unreadable ones.
func readRegistry(ctx context.Context, dir string) ([]registryEntry, error) {
	paths, err := registryFiles(ctx, dir)
	if err != nil {
		return nil, err
	}
	cacheAny, _ := registryDirCaches.LoadOrStore(dir, &registryDirCache{
		files: map[string]registryFileCached{},
	})
	cache := cacheAny.(*registryDirCache)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	present := make(map[string]bool, len(paths))
	entries := make([]registryEntry, 0, len(paths))
	for _, path := range paths {
		present[path] = true
		info, statErr := os.Stat(path)
		if statErr != nil {
			delete(cache.files, path)
			continue
		}
		if cached, ok := cache.files[path]; ok &&
			cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
			if cached.ok {
				entries = append(entries, cached.entry)
			}
			continue
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			delete(cache.files, path)
			continue
		}
		var entry registryEntry
		if unmarshalErr := json.Unmarshal(raw, &entry); unmarshalErr != nil {
			cache.files[path] = registryFileCached{size: info.Size(), modTime: info.ModTime()}
			continue
		}
		cache.files[path] = registryFileCached{
			size: info.Size(), modTime: info.ModTime(), entry: entry, ok: true,
		}
		entries = append(entries, entry)
	}
	for path := range cache.files {
		if !present[path] {
			delete(cache.files, path)
		}
	}
	return entries, nil
}

// registryNames is name → session id. Later files win on a clash, as the Python's
// directory order did; sorted file names make that deterministic.
func registryNames(ctx context.Context, dir string) (map[string]string, error) {
	entries, err := readRegistry(ctx, dir)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(entries))
	for _, entry := range entries {
		sid := entry.sessionID()
		if sid != "" && entry.Name != "" {
			names[entry.Name] = sid
		}
	}
	return names, nil
}

// liveSessions is the set of session ids the registry currently holds.
func liveSessions(ctx context.Context, dir string) (map[string]bool, error) {
	entries, err := readRegistry(ctx, dir)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if sid := entry.sessionID(); sid != "" {
			ids[sid] = true
		}
	}
	return ids, nil
}

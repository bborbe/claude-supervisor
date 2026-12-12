// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

// Ported from `scripts/who-needs-me.py`'s `pane_for` / `pane_for_maps`: the two
// functions are one rule set, and `pane_for` only reads the three inputs that
// `pane_for_maps` decides on. Every refusal lives in `PaneForMaps`, so a batch
// caller and the render cannot drift.
//
// The port exists because a digest render resolved each `[<sid8>]` cell by
// spawning `python3 who-needs-me.py --pane-for <sid>` — one interpreter per cell,
// and the last Python load the Go sweep made.
//
// Two behaviours are preserved deliberately, because both are load-bearing:
//
//   - **Liveness comes from the session registry, never from the recorded pane.**
//     An entry is deleted when its session exits, so presence means live. A pane
//     id is a lease — WezTerm renumbers and reuses them — so a live session whose
//     attention records predate a renumber carries a pane that is gone, and
//     trusting it reports a session the operator could have jumped to as dead.
//   - **A failed pane read is not an empty pane table.** "Could not ask" and
//     "there are none" are different answers, and only the second licenses a
//     claim about a pane.

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Pane is one WezTerm pane reduced to the two fields pane_for reads.
type Pane struct {
	// ID is the pane id as WezTerm prints it. It is a LEASE, not an identifier:
	// resolve it against the live listing rather than trusting a stored value.
	ID string
	// Title is the pane's title, which carries the session name behind Claude
	// Code's leading status glyph.
	Title string
}

// RecordedPane is the two fields of one attention record that pane_for reads.
//
// The recorded pane is preferred when it still exists, because it is the pane the
// sweep itself resolved; the title match is the fallback for when a renumber or a
// restart moved it.
type RecordedPane struct {
	SessionID string `json:"session_id"`
	Pane      string `json:"pane"`
}

// PaneReadFailure names WHICH way a pane listing failed, because the two failures
// license different refusals.
//
// A timeout means the mux is slow, and saying the socket is dead sends the
// operator to restart a GUI that is running. Measured 2026-11-08: three watcher
// deaths in 15 minutes on a healthy mux whose worst read was 88.78 s.
type PaneReadFailure string

const (
	// PaneReadOK means the listing was read.
	PaneReadOK PaneReadFailure = ""
	// PaneReadTimeout means neither attempt answered inside its budget.
	PaneReadTimeout PaneReadFailure = "timeout"
	// PaneReadUnreadable means the read failed for a reason a retry cannot fix:
	// a missing binary, a non-zero exit, or a listing that does not parse.
	PaneReadUnreadable PaneReadFailure = "unreadable"
)

// The Python's two budgets, kept as they are: the second attempt is shorter
// because it exists only to survive one contended mux.
//
// Worst case is 150 s, not 120 s. The caller pays it once per render rather than
// once per cell — that is what PaneResolver is for, and it is the improvement
// `pane_for_maps` was split out to enable.
const (
	paneListTimeout      = 120 * time.Second
	paneListRetryTimeout = 30 * time.Second
)

// StripStatusGlyph returns a name without Claude Code's leading status glyph.
//
// Claude Code prefixes a pane title with a status glyph (✳ ◐ ◑ ◒ ◓ ⠿ …) and a
// session's own name may carry one too (`⚙ …`), so the strip is applied to BOTH
// sides of the ownership comparison — otherwise a title match fails on the glyph
// alone and the row loses its link.
func StripStatusGlyph(text string) string {
	text = strings.TrimSpace(text)
	for text != "" {
		r, size := utf8.DecodeRuneInString(text)
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("/~._-", r) {
			break
		}
		text = strings.TrimSpace(text[size:])
	}
	return text
}

// PaneReadRefusal is the refusal text for a failed pane read, naming WHICH failure
// happened.
//
// `subject` and `consequence` are the only parts that differ between callers, so a
// wording fix cannot leave a sibling asserting the claim this retires.
func PaneReadRefusal(kind PaneReadFailure, subject, consequence string) string {
	switch kind {
	case PaneReadTimeout:
		// Integer seconds, as the Python prints them: `{TIMEOUT} s`. A Duration's
		// own String() would render "2m0s" and make the ported line diverge.
		return "WezTerm pane list slow — neither attempt answered within " +
			strconv.Itoa(int(paneListTimeout/time.Second)) + " s then " +
			strconv.Itoa(int(paneListRetryTimeout/time.Second)) + " s" +
			", so no " + subject + ". The socket is not proven dead; it is too slow " +
			"to certify. Refusing to " + consequence + "."
	case PaneReadOK, PaneReadUnreadable:
		return "WezTerm pane list unreadable — the mux socket is not answering, so no " +
			subject + ". Refusing to " + consequence + "."
	default:
		// A kind this renderer does not know must not silently borrow the socket
		// wording — that would be the same defect one level up.
		return "WezTerm pane list unreadable (" + string(kind) + ") — the read failed " +
			"for a reason this message does not model, so no " + subject +
			". Refusing to " + consequence + "."
	}
}

// PaneForMaps resolves one session id against an ALREADY-READ registry, pane map
// and record set.
//
// It returns the pane and an empty reason on success, or an empty pane and the
// exact refusal line on failure. `registry` maps session id to the name the
// session holds NOW; `registryOK` false means the registry could not be read,
// which is a different answer from an empty map. A nil `panes` means the listing
// could not be read, with `failure` naming why.
//
// Resolution order, and the reason for it: the recorded pane when it still
// exists, otherwise the registry's current name against the pane titles. The name
// match is sound only because of WHICH name — it is read from the registry at
// call time, so `/rename` is tracked rather than broken. A name carried in from
// anywhere else is the stale join that goes wrong silently.
func PaneForMaps(
	sessionID string,
	registry map[string]string,
	registryOK bool,
	panes map[string]Pane,
	failure PaneReadFailure,
	records []RecordedPane,
) (string, string) {
	sid := strings.ToLower(strings.TrimSpace(sessionID))
	if sid == "" {
		return "", "pane-for: no session id given"
	}
	if !registryOK {
		return "", "pane-for: session registry unreadable — cannot decide liveness"
	}
	matches := prefixMatches(registry, sid)
	sort.Strings(matches)
	if len(matches) == 0 {
		return "", "pane-for: no live session id matches " + sid
	}
	if len(matches) > 1 {
		return "", "pane-for: " + strconv.Itoa(len(matches)) + " live session ids match " +
			sid + " — pass the full id"
	}
	full := matches[0]
	name := StripStatusGlyph(registry[full])
	if panes == nil {
		// The same distinction main() makes: `--pane-for` is the per-row lookup
		// every fleet sweep takes, so it is the path most likely to meet a
		// contended mux, and a failed read cannot prove a pane is gone any more
		// than it can prove one is live.
		return "", "pane-for: " + PaneReadRefusal(
			failure, "pane can be proven live", "answer")
	}
	recorded := firstRecordedPane(records, full)
	if pane, ok := recordedPaneIfOwned(panes, recorded, name); ok {
		return pane, ""
	}

	if name == "" {
		return "", "pane-for: session " + shortSessionID(full) + " is live but carries no name, " +
			"and its recorded pane " + orNone(recorded) + " is gone"
	}
	hits := panesTitled(panes, name)
	sort.Strings(hits)
	if len(hits) == 1 {
		return hits[0], ""
	}
	if len(hits) == 0 {
		return "", "pane-for: session " + shortSessionID(full) + " is live but no pane resolves — " +
			"recorded pane " + orNone(recorded) + " is gone and no WezTerm pane is titled " +
			pyRepr(name)
	}
	return "", "pane-for: session " + shortSessionID(full) + " is live but " + strconv.Itoa(len(hits)) +
		" WezTerm panes are titled " + pyRepr(name) + " — ambiguous"
}

// prefixMatches returns every registry key whose lowercased form starts with the
// already-lowercased `sid`. Unsorted: the caller sorts so the ambiguity refusal
// counts a stable set.
func prefixMatches(registry map[string]string, sid string) []string {
	matches := make([]string, 0, len(registry))
	for id := range registry {
		if strings.HasPrefix(strings.ToLower(id), sid) {
			matches = append(matches, id)
		}
	}
	return matches
}

// firstRecordedPane returns the first recorded pane the session holds.
//
// A session holds several records at once — the store returns one item per open
// item — so take the first that carries a pane rather than the first record
// outright, which may have none while a sibling does.
func firstRecordedPane(records []RecordedPane, full string) string {
	for _, rec := range records {
		if rec.SessionID == full && rec.Pane != "" {
			return rec.Pane
		}
	}
	return ""
}

// recordedPaneIfOwned reports whether the recorded pane still exists AND still
// belongs to this session, and returns it when it does.
//
// Existence is not ownership. A pane id is recycled across tab moves and WezTerm
// restarts, so an existing pane can be ANOTHER session's — the wrong answer
// wearing the appearance of a resolved one, which is strictly worse than a
// blank. Ask for the title as well, and accept the recorded pane when either
// side carries no name to compare.
func recordedPaneIfOwned(panes map[string]Pane, recorded, name string) (string, bool) {
	if recorded == "" {
		return "", false
	}
	pane, ok := panes[recorded]
	if !ok {
		return "", false
	}
	title := StripStatusGlyph(pane.Title)
	if name == "" || title == "" || title == name {
		return recorded, true
	}
	return "", false
}

// panesTitled returns every pane id whose stripped title equals `name`.
func panesTitled(panes map[string]Pane, name string) []string {
	hits := make([]string, 0, 1)
	for id, pane := range panes {
		if StripStatusGlyph(pane.Title) == name {
			hits = append(hits, id)
		}
	}
	return hits
}

// ReadRegistryNames reads a session registry directory as session id -> the name
// the session holds now, and reports whether the directory could be read at all.
//
// A false second return and an empty map are different answers and must stay so:
// an empty map is "read it, no session is live", false is "could not read it".
// Collapsing them is how a permissions error becomes a confident all-clear.
//
// ⚠️ Presence means live. This reader applies NO pid check, exactly as the Python
// it ports does: an entry is deleted when its session exits, and a caller that
// needs the three-state `alive` verdict reads it elsewhere.
func ReadRegistryNames(dir string) (map[string]string, bool) {
	if dir == "" {
		return nil, false
	}
	// `glob` on a missing directory returns nothing rather than raising, so the
	// directory is checked explicitly — otherwise an absent registry reads as
	// "no session is live".
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var record struct {
			SessionID string `json:"sessionId"`
			Name      string `json:"name"`
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			continue
		}
		if record.SessionID == "" {
			continue
		}
		out[record.SessionID] = record.Name
	}
	return out, true
}

// WeztermPanes reads the live pane listing as pane id -> pane, or reports which
// way the read failed.
//
// A timeout is retried at the shorter budget; every other failure is
// deterministic and breaks out, so the timeout wording is reachable only when
// EVERY attempt timed out.
func WeztermPanes(ctx context.Context) (map[string]Pane, PaneReadFailure) {
	failure := PaneReadUnreadable
	for _, budget := range []time.Duration{paneListTimeout, paneListRetryTimeout} {
		panes, kind := weztermPanesOnce(ctx, budget)
		if kind == PaneReadOK {
			return panes, PaneReadOK
		}
		failure = kind
		if kind != PaneReadTimeout {
			break
		}
	}
	return nil, failure
}

// weztermPanesOnce makes one `wezterm cli list` attempt inside budget.
func weztermPanesOnce(
	ctx context.Context,
	budget time.Duration,
) (map[string]Pane, PaneReadFailure) {
	runCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// #nosec G204 -- the binary is resolved from a fixed candidate list and the
	// argument list is constant.
	raw, err := exec.CommandContext(
		runCtx, weztermBinary(), "cli", "list", "--format", "json",
	).Output()
	if err != nil {
		// Only OUR budget expiring is a timeout. A cancelled parent is not the mux
		// being slow, and reporting it as such would send the operator to restart a
		// healthy GUI.
		if stderrors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return nil, PaneReadTimeout
		}
		return nil, PaneReadUnreadable
	}
	return ParseWeztermListing(raw)
}

// ParseWeztermListing reads a `wezterm cli list --format json` listing into pane
// id -> pane.
//
// A row with no pane id makes the whole listing unreadable rather than being
// skipped: the Python raises KeyError there and its caller reads that as an
// unreadable listing, and a row that cannot key a lookup would otherwise vanish
// silently from the table a jump link is resolved against.
func ParseWeztermListing(raw []byte) (map[string]Pane, PaneReadFailure) {
	var rows []struct {
		PaneID json.Number `json:"pane_id"`
		Title  string      `json:"title"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, PaneReadUnreadable
	}
	panes := make(map[string]Pane, len(rows))
	for _, row := range rows {
		id := row.PaneID.String()
		if id == "" {
			return nil, PaneReadUnreadable
		}
		panes[id] = Pane{ID: id, Title: row.Title}
	}
	return panes, PaneReadOK
}

// weztermBinary resolves the WezTerm CLI, preferring PATH and falling back to the
// macOS app bundle — the daemon runs under launchd, whose PATH is not the shell's.
func weztermBinary() string {
	for _, candidate := range []string{
		"wezterm",
		"/Applications/WezTerm.app/Contents/MacOS/wezterm",
	} {
		if candidate == "wezterm" {
			if _, err := exec.LookPath(candidate); err == nil {
				return candidate
			}
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return "wezterm"
}

// PaneResolver resolves session ids against ONE read of the registry and the pane
// listing, for a caller that resolves many ids at once.
//
// The Python's `pane_for` re-reads both per call, which cost a batch caller 17
// `wezterm cli list` spawns and 40.7 s of a 51 s run; `pane_for_maps` exists so a
// batch caller reads once. A render is exactly that caller: one read for the whole
// table, not one per cell.
type PaneResolver struct {
	// RegistryDir is the session registry to read.
	RegistryDir string
	// Records are the attention records' (session, pane) pairs.
	Records []RecordedPane
	// ListPanes overrides the WezTerm read; nil means WeztermPanes.
	ListPanes func(ctx context.Context) (map[string]Pane, PaneReadFailure)

	once       sync.Once
	registry   map[string]string
	registryOK bool
	panes      map[string]Pane
	failure    PaneReadFailure
}

// Pane resolves one session id, reading the registry and pane listing on the
// first call only.
func (r *PaneResolver) Pane(ctx context.Context, sessionID string) (string, string) {
	if r == nil {
		return "", "pane-for: session registry unreadable — cannot decide liveness"
	}
	r.once.Do(func() {
		r.registry, r.registryOK = ReadRegistryNames(r.RegistryDir)
		list := r.ListPanes
		if list == nil {
			list = WeztermPanes
		}
		r.panes, r.failure = list(ctx)
	})
	return PaneForMaps(sessionID, r.registry, r.registryOK, r.panes, r.failure, r.Records)
}

// orNone renders an absent recorded pane the way the Python's `or "(none)"` does.
func orNone(pane string) string {
	if pane == "" {
		return "(none)"
	}
	return pane
}

// pyRepr quotes a name the way the Python's `%r` does for the common case.
//
// ⚠️ One recorded divergence: a name containing a single quote renders with
// single quotes here where Python switches to double quotes. The refusal is a log
// line, not a contract, so it is named rather than modelled.
func pyRepr(text string) string {
	return "'" + text + "'"
}

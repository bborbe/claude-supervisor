// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bborbe/errors"
	"golang.org/x/text/unicode/norm"
)

// This file is the Go port of `topic-keepalive.py` — the topic tier's keep-alive
// decision: is this subject's manager running, and may we resume it?
//
// The ACTION LADDER is what lives here; the two probes stay where they are. A
// session's liveness is `session-liveness.py --check`'s answer and a loop's state
// is the Go `manager-liveness --state`'s (in-process), both reached through
// the seams below. Re-deriving either would put two implementations of one
// judgement in the fleet, and they would disagree — the same reason the keep-alive
// tick execs its predicates today. What moved is the part this task owns: the
// combination of the two signals (`VerdictOf`, ported from `owner.py`), the action
// ladder, the resume claim, the resume cap and the stand-down marker.
//
// ⚠️ **`--receipt` is deliberately absent.** The source records a `resume` /
// `restart` verdict on the topic round's receipt when `--receipt <topic>` is
// passed. The wrapper never passes it (the round owns its own receipt), so the
// port has no caller for that path; adding it would be an untested branch with
// no consumer. `manager-receipt.py` keeps its own contract for the round.

// topicKeepaliveDirs are the default subject directories, per tier. A vault may
// rename them; the caller passes Dir when it knows better.
var topicKeepaliveDirs = map[string]string{
	"goal":  "24 Goals",
	"topic": "23 Topics",
}

// SessionLivenessProbe answers `session-liveness.py --check <id>`'s verdict:
// LIVE / ABSENT / UNKNOWN / AMBIGUOUS / MALFORMED. An error means the probe could
// not answer, which the decider reads as UNKNOWN — never death.
type SessionLivenessProbe func(ctx context.Context, sessionID string) (string, error)

// LoopStateProbe answers `claude-wrapper manager-liveness --state --subject <s> --branch <b>`
// with `(state, detail)`. An error means the probe could not answer, which the
// decider reads as UNREADABLE — never INVALID.
type LoopStateProbe func(
	ctx context.Context,
	subject, branch, vault string,
) (state, detail string, err error)

// LiveSessionNamesProbe answers `session-liveness.py --list --json` with the names
// LIVE sessions carry.
//
// ⚠️ **`readable` is not `len(names) > 0`, and the difference decides whether a
// duplicate manager is spawned.** "No live session carries this name" is the
// answer that licenses an open, so a probe that failed must be undecidable rather
// than empty. An unreadable roster reads as `cannot-tell` and opens nothing.
type LiveSessionNamesProbe func(ctx context.Context) (names []string, readable bool, err error)

// TopicKeepaliveDecision is the verdict token on the first line of the script's
// stdout, the detail line after it, and the session the page records.
type TopicKeepaliveDecision struct {
	// Verdict is `jump` / `open` / `open-unflagged` / `resume` / `restart` /
	// `leave` / `cannot-tell` / `crash-loop` / `claimed` / `stand-down` /
	// `page-defect`.
	Verdict string
	// Detail is the human line the script prints under the verdict. The tick does
	// not log it; it is carried so a reader (and the parity test) can see WHY.
	Detail string
	// SessionID is the subject's recorded `claude_session_id`. Empty for the
	// `open` / `open-unflagged` case.
	SessionID string
}

// TopicKeepaliveDecider decides one subject's keep-alive action.
type TopicKeepaliveDecider struct {
	// VaultPath is the vault ROOT path.
	VaultPath string
	// Subject is the topic or goal page name.
	Subject string
	// Branch is the tier: `goal` or `topic`.
	Branch string
	// Dir overrides the subject directory. Empty means topicKeepaliveDirs[Branch].
	Dir string
	// Session, Loop and Names are the probes. Session and Loop are required; Names
	// is required for the no-session-id branch, where an absent probe reads as an
	// unreadable roster and therefore cannot-tell.
	Session SessionLivenessProbe
	Loop    LoopStateProbe
	Names   LiveSessionNamesProbe
	// Store is the resume ledger, claim and marker. Nil builds the default.
	Store *TopicKeepaliveStore
}

// NewTopicKeepaliveDecider builds a decider with the default store.
func NewTopicKeepaliveDecider(
	vaultPath, subject, branch string,
	session SessionLivenessProbe,
	loop LoopStateProbe,
	names LiveSessionNamesProbe,
) *TopicKeepaliveDecider {
	return &TopicKeepaliveDecider{
		VaultPath: vaultPath,
		Subject:   subject,
		Branch:    branch,
		Session:   session,
		Loop:      loop,
		Names:     names,
		Store:     NewTopicKeepaliveStore(vaultPath, subject, branch),
	}
}

// Decide runs the ladder and returns the verdict.
//
// Every branch returns a verdict and a nil error: the script's exit code is not
// part of the contract its caller reads (`ParseTopicKeepaliveVerdict` ignores it
// too), and `cannot-tell` is an answer, not a failure.
func (d *TopicKeepaliveDecider) Decide(ctx context.Context) (TopicKeepaliveDecision, error) {
	if d.Session == nil || d.Loop == nil {
		return TopicKeepaliveDecision{}, errors.New(ctx, "topic keepalive needs both probes")
	}
	store := d.store()
	block, detail := d.pageBlock()
	if block == nil {
		return TopicKeepaliveDecision{Verdict: "cannot-tell", Detail: detail}, nil
	}

	sessionID := pageSessionID(string(block))
	loop, loopDetail := d.loopState(ctx)
	session := SessionVerdictNone
	if sessionID != "" {
		session = d.sessionVerdict(ctx, sessionID)
	}
	_, reason := VerdictOf(session, loop)

	if verdict, decided := leaveDecision(reason, loopDetail, sessionID); decided {
		return verdict, nil
	}

	// Unflagging IS the stand-down — but only a flag that was SET and then
	// cleared. This is a TRANSITION detector: an admitted flag writes a marker,
	// and a later round that finds the page no longer admitted prints the
	// stand-down. A subject never seen flagged is untouched.
	flagged := FlagAdmits(string(block), "goal")
	if verdict, decided := d.standDownDecision(ctx, store, sessionID, flagged); decided {
		return verdict, nil
	}

	if sessionID == "" {
		return d.noSessionDecision(ctx, flagged)
	}
	if reason == "session-undecidable" {
		return topicDecision("cannot-tell", fmt.Sprintf(
			"session %s → %s; an undecidable probe is never death", sessionID, session,
		), sessionID), nil
	}
	if session == SessionVerdictLive {
		return d.liveDecision(store, sessionID, loop), nil
	}
	// ABSENT — the only verdict that licenses a resume.
	return d.absentDecision(store, sessionID, loop), nil
}

// leaveDecision answers the two reasons that leave a manager alone, and whether
// one of them applied.
func leaveDecision(reason, loopDetail, sessionID string) (TopicKeepaliveDecision, bool) {
	switch reason {
	case "loop-stopped":
		return topicDecision("leave", "cadence STOPPED — a deliberate stand-down is not a lapse", sessionID), true
	case "loop-sleeping":
		line := "cadence SLEEPING — waiting on its own defer_date, not a lapse"
		if loopDetail != "" {
			line += " (" + loopDetail + ")"
		}
		return topicDecision("leave", line, sessionID), true
	default:
		return TopicKeepaliveDecision{}, false
	}
}

// standDownDecision records an admitted flag's marker, and reports the stand-down
// for a cleared one, and whether either applied.
func (d *TopicKeepaliveDecider) standDownDecision(
	ctx context.Context,
	store *TopicKeepaliveStore,
	sessionID string,
	flagged bool,
) (TopicKeepaliveDecision, bool) {
	switch {
	case flagged:
		// A write fault warns and does not fail the probe: the verdict is what the
		// round acts on. RememberFlagged returns the error; the tick's log carries
		// the verdict, so a silent unwritable marker is the only cost.
		_ = store.RememberFlagged(ctx)
		return TopicKeepaliveDecision{}, false
	case sessionID != "" && store.FlaggedMarkerExists():
		return topicDecision("stand-down", fmt.Sprintf(
			`claude-wrapper manager-liveness --stop --subject "%s" --branch %s  `+
				"(the flag was cleared — the manager is retired and never resumed; the page keeps its status)",
			d.Subject, d.Branch,
		), sessionID), true
	default:
		return TopicKeepaliveDecision{}, false
	}
}

// noSessionDecision answers the no-recorded-id branch: an open, a held row, a
// page defect, or cannot-tell when the roster could not be read.
//
// ⚠️ No recorded id is an OPEN, not a resume — a resume continues a session that
// already has a subject and an id. Rule 4 makes opening the operator's act.
//
// ⚠️ **"No id" is not "no manager".** A live manager whose page lost its id read
// as unmanaged, and the line it printed — "start one with /supervisor:open …" —
// is the instruction that produced duplicate managers. The page is the only
// record of WHICH session serves the subject, so once it is empty the roster is
// the only evidence left: a LIVE session carrying one of this subject's MANAGER
// names means the PAGE is wrong, not that nobody is home. An unreadable roster is
// never read as "nobody".
func (d *TopicKeepaliveDecider) noSessionDecision(
	ctx context.Context,
	flagged bool,
) (TopicKeepaliveDecision, error) {
	names, readable := d.liveNames(ctx)
	if !readable {
		return topicDecision("cannot-tell", fmt.Sprintf(
			"%s records no session id and the live roster could not be read — an undecidable read never opens",
			d.Subject,
		), ""), nil
	}
	if found, ok := liveManagerName(names, d.Subject); ok {
		return topicDecision("page-defect", fmt.Sprintf(
			"%s records no session id, but live session %q serves it — the page lost its id; repair the page, do not open a second manager",
			d.Subject, found,
		), ""), nil
	}
	if flagged {
		return topicDecision("open", fmt.Sprintf(
			`%s has no session id and it carries the flag — start one with /supervisor:open %s "%s"`,
			d.Subject, d.opener(), d.Subject,
		), ""), nil
	}
	return topicDecision("open-unflagged", fmt.Sprintf(
		"%s has no session id and does not carry the flag "+
			"(`flag: true` set by the operator) — rule 4 forbids opening a manager for "+
			"it; the wrapper's flagged tick still opens its workers, so the work "+
			"moves without one",
		d.Subject,
	), ""), nil
}

// liveDecision answers the LIVE branch: restart a stale or invalid loop, else jump.
//
// ⚠️ `STALE` restarts even though the resolver calls it an OWNER: ownership
// answers "does it hold the subject", the action answers "is its loop still
// running". UNARMED/UNREADABLE are cannot-tell and jump instead.
func (d *TopicKeepaliveDecider) liveDecision(
	store *TopicKeepaliveStore,
	sessionID, loop string,
) TopicKeepaliveDecision {
	if loop != LoopStateStale && loop != LoopStateInvalid {
		return topicDecision("jump", fmt.Sprintf("session %s is live and its loop is %s", sessionID, loop), sessionID)
	}
	if refusal := store.ClaimState(sessionID); refusal != "" {
		return topicDecision("claimed", fmt.Sprintf(
			"⚠️ %s — a restart of %s is already claimed (%s); this writer skips",
			d.Subject, sessionID, refusal,
		), sessionID)
	}
	return topicDecision("restart", fmt.Sprintf("/supervisor:restart %s  (cadence %s)", sessionID, loop), sessionID)
}

// absentDecision answers the ABSENT branch: the cap, the claim, then the resume.
func (d *TopicKeepaliveDecider) absentDecision(
	store *TopicKeepaliveStore,
	sessionID, loop string,
) TopicKeepaliveDecision {
	spent := store.RecentResumes()
	if spent >= TopicResumeCap {
		return topicDecision("crash-loop", fmt.Sprintf(
			"⚠️ MANAGER CRASH-LOOP: %s — %d resumes in 30 min; stop restarting", d.Subject, spent,
		), sessionID)
	}
	if refusal := store.ClaimState(sessionID); refusal != "" {
		return topicDecision("claimed", fmt.Sprintf(
			"⚠️ %s — a resume of %s is already claimed (%s); this writer skips",
			d.Subject, sessionID, refusal,
		), sessionID)
	}
	return topicDecision("resume", fmt.Sprintf(
		`session %s is ABSENT (cadence %s); resume with /supervisor:open %s "%s" — attempt %d of %d`,
		sessionID, loop, d.opener(), d.Subject, spent+1, TopicResumeCap,
	), sessionID)
}

// opener is the open surface's tier flag — `--topic` for the topic tier.
func (d *TopicKeepaliveDecider) opener() string {
	if d.Branch == "topic" {
		return "--topic"
	}
	return "--goal"
}

// store returns the decider's store, building the default when none was set.
func (d *TopicKeepaliveDecider) store() *TopicKeepaliveStore {
	if d.Store != nil {
		return d.Store
	}
	return NewTopicKeepaliveStore(d.VaultPath, d.Subject, d.Branch)
}

// pageBlock returns the subject page's frontmatter block, or nil and the
// `cannot-tell` detail when no page resolves.
func (d *TopicKeepaliveDecider) pageBlock() ([]byte, string) {
	dir := d.Dir
	if dir == "" {
		dir = topicKeepaliveDirs[d.Branch]
	}
	// ⚠️ `Dir` may be ABSOLUTE. The keep-alive tick resolves a vault's folder
	// through `resolve-folders.py`, which prints `filepath.Join(vaultRoot, folder)`,
	// and hands that value straight through. Joining it again would nest it
	// (`/vault/vault/23 Topics`), `os.ReadDir` would fail, and the verdict would be
	// `cannot-tell` for a page that exists — the silent wrong answer this field
	// exists to remove. A relative value keeps the original meaning, so both forms
	// are accepted.
	directory := dir
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(d.VaultPath, dir)
	}
	requested := filepath.Join(directory, d.Subject+".md")
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, "no goal page at " + requested
	}
	target := strings.ToLower(d.Subject) + ".md"
	for _, entry := range entries {
		if strings.ToLower(entry.Name()) != target {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(directory, entry.Name()))
		if readErr != nil {
			return nil, "no goal page at " + requested
		}
		return []byte(topicFrontmatter(string(raw))), ""
	}
	return nil, "no goal page at " + requested
}

// loopState reads the loop probe, folding a failed or unknown answer to
// UNREADABLE — never INVALID, which the ladder restarts a LIVE manager on.
func (d *TopicKeepaliveDecider) loopState(ctx context.Context) (string, string) {
	state, detail, err := d.Loop(ctx, d.Subject, d.Branch, d.VaultPath)
	if err != nil {
		return LoopStateUnreadable, ""
	}
	state = strings.TrimSpace(state)
	detail = strings.TrimSpace(detail)
	if !LoopStateKnown(state) {
		return LoopStateUnreadable, detail
	}
	return state, detail
}

// sessionVerdict reads the liveness probe, folding a failed or unknown answer to
// UNKNOWN — never ABSENT, which licenses a resume.
func (d *TopicKeepaliveDecider) sessionVerdict(ctx context.Context, sessionID string) string {
	verdict, err := d.Session(ctx, sessionID)
	if err != nil {
		return SessionVerdictUnknown
	}
	switch strings.TrimSpace(verdict) {
	case SessionVerdictLive, SessionVerdictAbsent, SessionVerdictUnknown,
		SessionVerdictAmbiguous, SessionVerdictMalformed:
		return strings.TrimSpace(verdict)
	default:
		return SessionVerdictUnknown
	}
}

// decision builds a decision.
func topicDecision(verdict, detail, sessionID string) TopicKeepaliveDecision {
	return TopicKeepaliveDecision{Verdict: verdict, Detail: detail, SessionID: sessionID}
}

// topicFrontmatter is the block between the first two `---` lines, matching the
// source's `frontmatter()` byte for byte.
func topicFrontmatter(text string) string {
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	end := strings.Index(text[3:], "\n---")
	if end == -1 {
		return ""
	}
	return text[3 : 3+end]
}

// topicScalarPattern is one frontmatter scalar read.
//
// ⚠️ `[ \t]*`, never `\s*`: `\s` matches the newline, so an EMPTY value makes the
// pattern swallow the line break and return the NEXT key's line as this key's
// value. A page carrying `claude_session_id:` with no id would then read as
// having one — and the decider would resume a session that does not exist
// instead of reporting an open.
var topicScalarPattern = regexp.MustCompile(`^([A-Za-z0-9_]+):[ \t]*(.*)$`)

// topicScalar reads one frontmatter scalar with quotes stripped, or "".
func topicScalar(block, key string) string {
	for _, line := range strings.Split(block, "\n") {
		match := topicScalarPattern.FindStringSubmatch(line)
		if match == nil || match[1] != key {
			continue
		}
		return strings.Trim(strings.TrimSpace(match[2]), `"'`)
	}
	return ""
}

// topicEmptySessionIDs is every spelling of "no id recorded".
var topicEmptySessionIDs = []string{"", "[]", "null", "~"}

// pageSessionID is the manager a goal or topic page records, or "" for every
// spelling of "none recorded".
//
// ⚠️ Folded here, never in topicScalar: `defer_date: null` must keep reaching its
// reader as the unreadable value that parks a row, not as "no defer".
func pageSessionID(block string) string {
	value := strings.TrimSpace(topicScalar(block, "claude_session_id"))
	for _, empty := range topicEmptySessionIDs {
		if strings.EqualFold(value, empty) {
			return ""
		}
	}
	return value
}

// liveNames reads the roster, folding a failed or absent probe to unreadable.
func (d *TopicKeepaliveDecider) liveNames(ctx context.Context) ([]string, bool) {
	if d.Names == nil {
		return nil, false
	}
	names, readable, err := d.Names(ctx)
	if err != nil {
		return nil, false
	}
	return names, readable
}

// managerNameCandidates is every session name a manager serving subject may
// carry, most specific first.
//
// ⚠️ **The bare subject is not the name a manager registers under.** The open
// endpoint mints `<subject> Goal Manager` or `<subject> Topic Manager`, and a
// manager opened before the 2026-11 rename still carries the legacy
// `<subject> Manager`. Comparing the bare subject alone never fires for a real
// manager. The bare subject stays last because `/rename` lets an operator name a
// session anything, and the cost of a match is a REPORT — never a spawn.
func managerNameCandidates(subject string) []string {
	base := strings.TrimSpace(subject)
	if base == "" {
		return nil
	}
	return []string{
		base + " Goal Manager",
		base + " Topic Manager",
		base + " Manager",
		base,
	}
}

// truncationMinPrefix is the shortest label that may be read as a truncation of a
// candidate. A registry label is a TRUNCATED title (measured 46 characters on
// 2026-10-07); the floor stops a short name that merely opens a title from
// matching.
const truncationMinPrefix = 20

// normalizeSessionName is a casefolded, decoration-stripped session label.
//
// A registry label carries the `⚙ ` status marker a page title does not, so a raw
// equality test never matches. This mirrors `fleet-board.py`'s helper of the same
// name, so every name fallback agrees about what a name IS.
func normalizeSessionName(name string) string {
	text := strings.TrimSpace(norm.NFKC.String(name))
	// Strip the leading decoration (the status marker and any spacing) — every
	// leading rune that is neither a word character nor an opening parenthesis.
	offset := 0
	for offset < len(text) {
		r, size := utf8.DecodeRuneInString(text[offset:])
		if r == '(' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			break
		}
		offset += size
	}
	text = text[offset:]
	text = strings.Join(strings.Fields(text), " ")
	return strings.ToLower(text)
}

// liveManagerName returns the live session that serves subject, or false.
//
// ⚠️ **The roster label is neither the bare title nor a clean `<subject> Topic
// Manager`.** It carries the `⚙ ` status marker and it is TRUNCATED, so an exact
// comparison never fires for a real manager. Normalise both sides, then accept an
// exact match or a truncation prefix.
//
// The prefix branch needs no "exactly one" guard: every candidate is a manager
// name for THIS subject, so an ambiguous prefix still identifies the same
// manager. A hit only produces a `page-defect` REPORT, never a spawn.
func liveManagerName(names []string, subject string) (string, bool) {
	candidates := make([]string, 0, len(managerNameCandidates(subject)))
	for _, candidate := range managerNameCandidates(subject) {
		candidates = append(candidates, normalizeSessionName(candidate))
	}
	if len(candidates) == 0 {
		return "", false
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	for _, raw := range sorted {
		key := normalizeSessionName(raw)
		if key == "" {
			continue
		}
		if containsString(candidates, key) {
			return raw, true
		}
		if utf8.RuneCountInString(key) >= truncationMinPrefix {
			for _, candidate := range candidates {
				if strings.HasPrefix(candidate, key) {
					return raw, true
				}
			}
		}
	}
	return "", false
}

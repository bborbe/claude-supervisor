// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// Crashed managers: raise a card for a manager that is LIVE but whose loop has
// lapsed, where nothing else covers it.
//
// This is a faithful port of the retired Python carder. The carding path is
// the whole behaviour: a subject carrying a `<branch>--<base>.cadence` record is
// evaluated, and a LIVE-but-lapsed manager on an in_progress goal, or on a topic
// that is neither finished nor on hold, is carded exactly once. The retired predicates the Python file also carried
// (`goals_section`, `declares`, `declaring_topics`, `fleet_keeps`, `unkept_topics`,
// `topic_manager_live`) are NOT part of this port — `evaluate` never consults them;
// their two shared readers moved to `owner.py` when the Python file was deleted.
const (
	// CrashedGoalsDir and CrashedTopicsDir are the two vault folders a subject
	// record is resolved against.
	CrashedGoalsDir  = "24 Goals"
	CrashedTopicsDir = "23 Topics"
	// CrashedCardPrefix namespaces the dedup key. The branch is part of the key: a
	// goal and a topic may share a name, so a subject-only key let one card
	// suppress the other.
	CrashedCardPrefix = "fleet-crashed-manager:"
	// CrashedCardOptionRestart and CrashedCardOptionNotNow are the card's answers;
	// CrashedCardRecommend is the recommended one.
	CrashedCardOptionRestart = "restart it"
	CrashedCardOptionNotNow  = "not now"
	CrashedCardRecommend     = "restart it"
	// CrashedKeptStatus is the goal status that has a manager to keep. A
	// todo/backlog/completed goal is reported, never carded.
	CrashedKeptStatus = "in_progress"
	// CrashedProbeFailed is this port's own word for a cadence probe that could
	// not answer — a fact about the probe, distinct from INVALID, a fact about the
	// record. Neither is STALE, so neither cards.
	CrashedProbeFailed = "UNREADABLE"
	// CrashedStale and CrashedLapsed are the two lapsed cadence states: a dead loop, and one
	// past the hard cap whose transcript still moves (alive but never re-armed).
	CrashedStale  = "STALE"
	CrashedLapsed = "LAPSED"
)

// crashedCadenceStates is the vocabulary `manager-liveness --state` can answer,
// plus this port's own probe failure. `IDLE`, `WORKING`, `LAPSED` and `EXITED` are
// here so a positive identification is not folded into PROBE_FAILED; none of them
// is STALE, so none cards.
var crashedCadenceStates = map[string]bool{
	"OK": true, "WORKING": true, "LAPSED": true, "IDLE": true,
	"STALE": true, "STOPPED": true, "SLEEPING": true, "UNARMED": true,
	"INVALID": true, "WRONG-BRANCH": true, "EXITED": true,
}

// CrashedManagersRow is one subject's verdict, serialized exactly as the Python
// `--json` row. `Subject`, `Detail` and `Posted` are conditional in the source, so
// they are omitted when empty.
type CrashedManagersRow struct {
	Branch  string `json:"branch"`
	Base    string `json:"base"`
	Card    bool   `json:"card"`
	Reason  string `json:"reason"`
	Session string `json:"session"`
	State   string `json:"state"`
	Subject string `json:"subject,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Posted  string `json:"posted,omitempty"`
}

// CrashedManagersProbes are the two instruments and the poster, injected so the
// decision can be tested without the live fleet.
type CrashedManagersProbes struct {
	// CadenceState answers `manager-liveness --state` for one subject, and its
	// detail (`age=…s limit=…s`), which reaches the card.
	CadenceState func(ctx context.Context, name, branch string) (state, detail string)
	// SessionState answers `liveness-oracle.py --check` for one session id.
	SessionState func(ctx context.Context, sessionID string) string
	// Post raises one card and returns the store's line.
	Post func(ctx context.Context, row CrashedManagersRow) (string, error)
}

// CrashedManagersConfig is one scan's inputs.
type CrashedManagersConfig struct {
	// Vault is the vault root the subject pages are read from. It is kept for the
	// report's own wording; the facts come from the index (see Rows).
	Vault string
	// StateDir holds the `<branch>--<base>.cadence` records.
	StateDir string
	// Post raises cards; false is the diagnosis form (`--json`), which posts nothing.
	Post bool
	// Probes override the live instruments; empty builds the default wiring.
	Probes CrashedManagersProbes
	// Rows reads the vault's goal and topic rows, so a subject's `status` and
	// `claude_session_id` come from the index instead of a page read. Nil uses the
	// local vault-api; an unreachable index REFUSES the run rather than reporting
	// no crashed managers.
	Rows VaultTaskRows
	// Vaults resolves the vault NAME from Vault's path, which the index needs and
	// the flag does not carry. Nil shells `vault-cli config list`.
	Vaults VaultLister
}

// crashedJSONOutput is the `--json` envelope.
type crashedJSONOutput struct {
	Rows          []CrashedManagersRow `json:"rows"`
	Cards         int                  `json:"cards"`
	LegacyRecords int                  `json:"legacy_records"`
}

type crashedPair struct {
	branch string
	base   string
}

// RunCrashedManagers runs one scan and returns the process exit code: 0 for a
// completed run (carding or not), 2 for a REFUSED read. A 2 prints its own reason
// to stderr and must never be read as "no crashed managers".
func RunCrashedManagers(
	ctx context.Context,
	cfg CrashedManagersConfig,
	stdout, stderr io.Writer,
) int {
	vault := crashedAbs(cfg.Vault)
	stateDir := crashedAbs(cfg.StateDir)
	probes := cfg.Probes
	if probes.CadenceState == nil || probes.SessionState == nil || probes.Post == nil {
		probes = crashedDefaultProbes(vault, stateDir)
	}
	vaultName, err := crashedVaultName(ctx, cfg.Vaults, vault)
	if err != nil {
		fmt.Fprintf(stderr, "REFUSED: %v\n", err)
		return 2
	}
	// ⚠️ The default is applied HERE, not by the caller. `main_crashed_managers.go`
	// passes no Rows, so a scan that did not default would hand a nil reader to
	// every subject lookup and refuse every run — the command would silently never
	// card a crashed manager.
	scanned, legacy, err := crashedScan(
		ctx, crashedRowsOrDefault(cfg.Rows), vault, vaultName, stateDir, probes,
	)
	if err != nil {
		fmt.Fprintf(stderr, "REFUSED: %v\n", err)
		return 2
	}
	if cfg.Post {
		if err := crashedPostCards(ctx, scanned, probes.Post); err != nil {
			fmt.Fprintf(stderr, "REFUSED: %v\n", err)
			return 2
		}
		crashedPrintSummary(stdout, scanned, legacy)
		return 0
	}
	crashedPrintJSON(stdout, scanned, legacy)
	return 0
}

// crashedVaultName resolves the vault NAME the index is queried by from the vault
// ROOT the flag carries.
//
// A root that no configured vault claims is an error, never a guess: the index
// would answer an empty row set for a wrong name, and an empty set reads as "no
// crashed managers" — the silent direction this scan must not take.
func crashedVaultName(
	ctx context.Context,
	lister VaultLister,
	root string,
) (string, error) {
	if lister == nil {
		lister = NewVaultAPILister(VaultAPIClientFromEnv(DefaultVaultAPIURL))
	}
	listed, err := lister.List(ctx)
	if err != nil {
		return "", errors.Wrap(ctx, err, "list the configured vaults")
	}
	for _, candidate := range listed {
		// Symlink-resolved on both sides: a vault configured through `~` or a
		// symlinked Obsidian path and a flag given as the real path are the same
		// vault, and a string compare would refuse a run that should work.
		if crashedRealPath(candidate.Path) == crashedRealPath(root) {
			return candidate.Name, nil
		}
	}
	return "", errors.Errorf(ctx, "no configured vault has root %s", root)
}

// crashedRealPath is the absolute, symlink-resolved form of path. It falls back to
// the absolute form when the path cannot be resolved, which is the comparison the
// caller had before rather than an error.
func crashedRealPath(path string) string {
	abs := crashedAbs(path)
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

// crashedRowsOrDefault returns rows, or the local vault-api client when the caller
// supplied none.
//
// The default lives here rather than in each caller because the only production
// caller passes none: a nil reader reaches every subject lookup and refuses the
// whole run, so a missed default is invisible except as "crashed-managers always
// refuses".
func crashedRowsOrDefault(rows VaultTaskRows) VaultTaskRows {
	if rows != nil {
		return rows
	}
	return VaultAPIClientFromEnv(DefaultVaultAPIURL)
}

// crashedRowCache answers one scan's row lookups from a per-(kind, vault) memo.
//
// A scan evaluates one subject per cadence record and asks the index for the same
// vault each time, so without this a scan over N records issues N identical
// vault-scoped lists. The memo is per RUN, never shared across runs: the whole
// point of reading the index is that a later run sees a page that changed.
type crashedRowCache struct {
	inner VaultTaskRows
	memo  map[string][]VaultAPIRow
}

// newCrashedRowCache wraps inner for one scan.
func newCrashedRowCache(inner VaultTaskRows) *crashedRowCache {
	return &crashedRowCache{inner: inner, memo: map[string][]VaultAPIRow{}}
}

// ListVault serves the memo, filling it on a miss. An outage is never cached: the
// next subject must be able to report it rather than read a stored empty set.
func (c *crashedRowCache) ListVault(
	ctx context.Context,
	kind, vault string,
) ([]VaultAPIRow, error) {
	key := kind + "/" + vault
	if rows, ok := c.memo[key]; ok {
		return rows, nil
	}
	rows, err := c.inner.ListVault(ctx, kind, vault)
	if err != nil {
		return nil, err
	}
	c.memo[key] = rows
	return rows, nil
}

// crashedScan enumerates the records and evaluates every attributed subject.
func crashedScan(
	ctx context.Context,
	rows VaultTaskRows,
	vault, vaultName, stateDir string,
	probes CrashedManagersProbes,
) ([]CrashedManagersRow, int, error) {
	pairs, legacy, err := crashedSubjects(ctx, stateDir)
	if err != nil {
		return nil, 0, err
	}
	cache := newCrashedRowCache(rows)
	out := make([]CrashedManagersRow, 0, len(pairs))
	for _, pair := range pairs {
		row, err := crashedEvaluate(ctx, cache, vault, vaultName, pair.branch, pair.base, probes)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, row)
	}
	return out, legacy, nil
}

// crashedPostCards posts one card per uncovered subject, mutating each row's Posted.
func crashedPostCards(
	ctx context.Context,
	rows []CrashedManagersRow,
	post func(context.Context, CrashedManagersRow) (string, error),
) error {
	for i := range rows {
		if !rows[i].Card {
			continue
		}
		posted, err := post(ctx, rows[i])
		if err != nil {
			return err
		}
		rows[i].Posted = posted
	}
	return nil
}

// crashedSubjects returns every `(branch, base)` carrying a `<branch>--<base>.cadence`
// record, plus the legacy count. A flat pre-split `<base>.cadence` carries no
// branch, so it cannot be attributed and is counted, never carded.
func crashedSubjects(ctx context.Context, stateDir string) ([]crashedPair, int, error) {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return nil, 0, errors.Wrapf(ctx, err, "cannot read %s", stateDir)
	}
	pairs := make([]crashedPair, 0, len(entries))
	legacy := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".cadence") {
			continue
		}
		branch, base, found := strings.Cut(strings.TrimSuffix(name, ".cadence"), "--")
		if found && crashedKnownBranch(branch) && base != "" {
			pairs = append(pairs, crashedPair{branch: branch, base: base})
			continue
		}
		legacy++
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].branch != pairs[j].branch {
			return pairs[i].branch < pairs[j].branch
		}
		return pairs[i].base < pairs[j].base
	})
	return pairs, legacy, nil
}

// crashedKnownBranch reports whether a record's branch is one this scan attributes.
func crashedKnownBranch(branch string) bool {
	return branch == "goal" || branch == "topic" || branch == "fleet"
}

// crashedEvaluate is one subject's verdict. Card is true only for an uncovered,
// live, lapsed manager.
func crashedEvaluate(
	ctx context.Context,
	rows VaultTaskRows,
	vault, vaultName, branch, base string,
	probes CrashedManagersProbes,
) (CrashedManagersRow, error) {
	row := CrashedManagersRow{Branch: branch, Base: base}
	if branch == "fleet" {
		row.Reason = "fleet record — nothing sits above a fleet manager, but it has no page to " +
			"carry a session id, so live-but-lapsed cannot be established and it is never carded"
		return row, nil
	}
	if branch == "goal" {
		carded, err := crashedGoalIsInProgress(ctx, rows, vaultName, base, &row)
		if err != nil || !carded {
			return row, err
		}
	}
	kind := "topic"
	directory := filepath.Join(vault, CrashedTopicsDir)
	if branch != "topic" {
		kind = "goal"
		directory = filepath.Join(vault, CrashedGoalsDir)
	}
	subject, found, err := crashedSubjectRow(ctx, rows, vaultName, kind, base)
	if err != nil {
		return row, err
	}
	if !found {
		row.Reason = fmt.Sprintf("no page under %s — an abandoned record, never a card", directory)
		return row, nil
	}
	if status := strings.TrimSpace(subject.Status); branch == "topic" && crashedTopicIsDown(status) {
		row.Reason = fmt.Sprintf(
			"topic status %s — a topic with no manager to keep is reported, never carded", status,
		)
		return row, nil
	}
	return crashedEvaluateRow(ctx, subject, branch, probes, row)
}

// crashedTopicIsDown reports a topic with no manager to keep: finished, or put on
// hold by the operator. Any other status, an absent one included, still cards.
func crashedTopicIsDown(status string) bool {
	return terminalTaskStatus(status) || status == "hold"
}

// crashedSubjectRow returns the vault's row of one kind whose title slugifies to
// base — the same match the directory scan made on a page's stem.
//
// An unreadable index is an ERROR, never "not found": the caller reports
// "abandoned record, never a card" for a miss, and an outage must not produce that
// verdict.
func crashedSubjectRow(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, kind, base string,
) (VaultAPIRow, bool, error) {
	if rows == nil {
		return VaultAPIRow{}, false, ErrVaultAPIUnavailable
	}
	list, err := rows.ListVault(ctx, kind, vaultName)
	if err != nil {
		return VaultAPIRow{}, false, err
	}
	for _, candidate := range list {
		if baseSlug(strings.TrimSpace(candidate.Title)) == base {
			return candidate, true, nil
		}
	}
	return VaultAPIRow{}, false, nil
}

// crashedGoalIsInProgress reports whether the goal row is in_progress; when it is
// not, it fills the row's reason. The goal-manager tier is a real tier again, so a
// live-but-lapsed in_progress goal is carded exactly like a topic.
func crashedGoalIsInProgress(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, base string,
	row *CrashedManagersRow,
) (bool, error) {
	goal, found, err := crashedSubjectRow(ctx, rows, vaultName, "goal", base)
	if err != nil {
		return false, err
	}
	status := ""
	if found {
		status = goal.Status
	}
	if status != CrashedKeptStatus {
		row.Reason = fmt.Sprintf(
			"goal status %s — a goal with no running manager is reported, never carded",
			crashedOrNone(status),
		)
		return false, nil
	}
	return true, nil
}

// crashedEvaluateRow runs the shared live-but-lapsed test on a resolved subject row.
func crashedEvaluateRow(
	ctx context.Context,
	subject VaultAPIRow,
	branch string,
	probes CrashedManagersProbes,
	row CrashedManagersRow,
) (CrashedManagersRow, error) {
	row.Subject = strings.TrimSpace(subject.Title)
	row.State, row.Detail = probes.CadenceState(ctx, row.Subject, branch)
	if row.State == CrashedProbeFailed {
		row.Detail = ""
		row.Reason = "cadence probe could not answer — a probe failure is never a lapse"
		return row, nil
	}
	if row.State != CrashedStale && row.State != CrashedLapsed {
		row.Reason = fmt.Sprintf(
			"cadence %s — only STALE / LAPSED is a lapse "+
				"(STOPPED is a stand-down, SLEEPING is a date-gated wait)",
			row.State,
		)
		return row, nil
	}
	session := strings.TrimSpace(subject.SessionID)
	if session == "" {
		row.Reason = "no session id on the page — unverifiable, never abandoned"
		return row, nil
	}
	row.Session = session
	if verdict := probes.SessionState(ctx, session); verdict != "LIVE" {
		row.Reason = fmt.Sprintf("session %s — not a live-but-lapsed manager", verdict)
		return row, nil
	}
	row.Card = true
	row.Reason = "live but lapsed, and no keep-alive covers it"
	return row, nil
}

// crashedOrNone renders an empty status as `<none>`, as the Python `or` does.
func crashedOrNone(status string) string {
	if status == "" {
		return "<none>"
	}
	return status
}

// crashedPrintJSON writes the `--json` envelope.
func crashedPrintJSON(w io.Writer, rows []CrashedManagersRow, legacy int) {
	out := crashedJSONOutput{Rows: rows, Cards: crashedCardCount(rows), LegacyRecords: legacy}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		fmt.Fprintf(w, "encode failed: %v\n", err)
		return
	}
	fmt.Fprintf(w, "%s\n", encoded)
}

// crashedPrintSummary writes the `--post` summary lines.
func crashedPrintSummary(w io.Writer, rows []CrashedManagersRow, legacy int) {
	cards := crashedCardCount(rows)
	fmt.Fprintf(w,
		"crashed-managers: %d attributed subject(s), %d legacy record(s) (never carded), %d card(s)\n",
		len(rows), legacy, cards,
	)
	for _, row := range rows {
		if !row.Card {
			continue
		}
		fmt.Fprintf(w, "  %s [%s] session %s — %s\n",
			row.Subject, row.Branch, crashedFirst8(row.Session), row.Posted)
	}
	if cards == 0 {
		fmt.Fprintln(w, "  (none)")
	}
}

// crashedCardCount counts the rows that card.
func crashedCardCount(rows []CrashedManagersRow) int {
	count := 0
	for _, row := range rows {
		if row.Card {
			count++
		}
	}
	return count
}

// crashedFirst8 is `session[:8]` for a non-empty id.
func crashedFirst8(session string) string {
	if len(session) > 8 {
		return session[:8]
	}
	return session
}

// crashedAbs expands a leading `~` and returns an absolute path.
func crashedAbs(path string) string {
	expanded := path
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = home
		}
	} else if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = filepath.Join(home, path[2:])
		}
	}
	if abs, err := filepath.Abs(expanded); err == nil {
		return abs
	}
	return expanded
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// This is the Go port of claude-supervisor's `scripts/decision-park-resume.py`.
//
// The Python decided which decision-parked workers may be resumed this round and
// which may not: an **approval** that landed after the worker was closed (kind a),
// and a **`blocked_by` set** that went terminal after the worker last spoke (kind
// d). It also carried the resume cap (kind `crash-loop`) and persisted the round's
// four readings beside the round's digest.
//
// The port keeps the script's observable behaviour: the same rows, the same
// `--record` store shape, the same `.decision` file and the same readings line. The
// parity fixtures in testdata/decisionpark were captured from the Python at
// claude-supervisor@9c01b8b49; `decision_park_test.go` asserts against them.
//
// ⚠️ **Kind (b) — an answered attention card — is deliberately absent**, exactly as
// the Python omits it: [[An Answered Card Resumes the Session Waiting On It]] owns
// that wait, and a second implementation would be a second owner of it.

const (
	// decisionParkResumeCap is how many resumes one task may take inside
	// decisionParkResumeWindow before the verdict becomes `crash-loop`.
	decisionParkResumeCap = 3
	// decisionParkResumeWindow is the cap's rolling window (30 minutes).
	decisionParkResumeWindow = 30 * time.Minute
	// decisionParkDecisionSuffix is the sibling artifact written beside a round's
	// `.digest`.
	decisionParkDecisionSuffix = ".decision"
)

// decisionParkLiveStatus is the set of task statuses still eligible to be a
// candidate. A terminal task is finished, not parked. "" is the pre-phase status.
var decisionParkLiveStatus = map[string]bool{
	"next": true, "todo": true, "in_progress": true, "": true,
}

// decisionParkDependencyMet is the only status that MET a dependency. `hold` is an
// ACTIVE block of unknown length and `aborted` is an abandoned one — neither is a
// finished dependency.
var decisionParkDependencyMet = map[string]bool{"completed": true}

// DecisionParkRow is one row of the decision-park leg's verdict.
type DecisionParkRow struct {
	Task      string `json:"task"`
	SessionID string `json:"sid"`
	Verdict   string `json:"verdict"`
	Kind      string `json:"kind,omitempty"`
	Detail    string `json:"detail"`
}

// DecisionParkUnread is one row the leg could not read.
type DecisionParkUnread struct {
	Task   string `json:"task"`
	Reason string `json:"reason"`
}

// DecisionParkReadings is the round's four readings and the rows behind them.
//
// JSON shape matches the Python's `decide()` return: `{ok, reason?, rows, unread,
// candidates}`. `rows` and `unread` are always present (empty arrays, never null)
// so the `.decision` file and the printed line never disagree on a count.
type DecisionParkReadings struct {
	OK         bool                 `json:"ok"`
	Reason     string               `json:"reason,omitempty"`
	Rows       []DecisionParkRow    `json:"rows"`
	Unread     []DecisionParkUnread `json:"unread"`
	Candidates int                  `json:"candidates"`
}

// DecisionParkDecider decides which decision-parked workers may be resumed.
//
// The two seams the Python patched in tests are injected here: `Session` is the
// liveness instrument (the only external call), and `TranscriptDir`/`ResumesDir`
// relocate the transcript glob and the resume store for a test.
type DecisionParkDecider struct {
	// VaultPath is the vault ROOT path — the resume store is keyed on its realpath
	// basename, exactly as the Python's `resume_path` is.
	VaultPath string
	// Vault is the registered vault name the row lookup asks vault-api for.
	Vault string
	// Rows lists the vault's task rows through vault-api. Nil reads as unreadable.
	Rows VaultScopedTaskLister
	// ResumesDir overrides the resume store root. Empty means the store default
	// (`$MANAGER_RESUMES_STATE_DIR` then `~/.claude/state/manager-resumes`).
	ResumesDir string
	// Session answers the liveness verdict for a session id. Nil reads UNKNOWN,
	// which is `unread` — never death.
	Session SessionLivenessProbe
	// TranscriptDir overrides the projects directory the last-turn read globs.
	// Empty means `~/.claude/projects`.
	TranscriptDir string
	// Now supplies the clock. Nil means the process clock.
	Now func() time.Time
}

// Decide returns the round's readings: the rows to act on, the rows it could not
// read, and the candidate count.
func (d *DecisionParkDecider) Decide(ctx context.Context) DecisionParkReadings {
	readings := DecisionParkReadings{
		OK:     true,
		Rows:   []DecisionParkRow{},
		Unread: []DecisionParkUnread{},
	}
	rows, err := d.taskRows(ctx)
	if err != nil {
		return DecisionParkReadings{
			OK:     false,
			Reason: "task rows unreadable: " + err.Error(),
			Rows:   []DecisionParkRow{},
			Unread: []DecisionParkUnread{},
		}
	}
	byName := make(map[string]VaultAPIRow, len(rows))
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSuffix(filepath.Base(row.Path), ".md")
		if name == "" || name == "." {
			name = strings.TrimSpace(row.Title)
		}
		if name == "" {
			continue
		}
		if _, seen := byName[name]; !seen {
			names = append(names, name)
		}
		byName[name] = row
	}
	sort.Strings(names)
	// One listing of the transcript tree for the whole round, built on the first
	// candidate: the glob path listed every project folder once per candidate
	// session (measured 2026-12-19: 1.01 s of a 300 s CPU profile).
	var transcripts map[string][]string
	for _, task := range names {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return DecisionParkReadings{
				OK:     false,
				Reason: "task rows read cancelled: " + ctxErr.Error(),
				Rows:   []DecisionParkRow{},
				Unread: []DecisionParkUnread{},
			}
		}
		row := byName[task]
		sid := decisionParkSessionID(row.SessionID)
		if sid == "" || !decisionParkLiveStatus[row.Status] {
			continue
		}
		verdict := d.sessionVerdict(ctx, sid)
		if verdict == "LIVE" {
			continue
		}
		if verdict == "UNKNOWN" || verdict == "AMBIGUOUS" || verdict == "MALFORMED" {
			readings.Unread = append(readings.Unread, DecisionParkUnread{Task: task, Reason: "session " + sid + " → " + verdict})
			continue
		}

		readings.Candidates++
		if transcripts == nil {
			transcripts = d.transcriptIndex()
		}
		turn, turnOK := d.lastTurn(ctx, sid, transcripts)
		approved := decisionParkApprovalCleared(ctx, row.ApprovedAt, row.ReapprovedAt, turn, turnOK)
		blocked := d.blockedByCleared(ctx, decisionParkBlockedByRow(row.BlockedBy), byName, turn, turnOK)

		// ⚠️ Per-wait, never all-or-nothing: one unreadable wait must not strand a row
		// whose other wait DID clear — that turns a partial read into a silent no-op.
		var kind string
		switch {
		case approved != nil && *approved:
			kind = "a"
		case blocked != nil && *blocked:
			kind = "d"
		case approved == nil || blocked == nil:
			reason := "blocked_by unresolvable"
			if approved == nil {
				reason = "approved_at unreadable"
			}
			readings.Unread = append(readings.Unread, DecisionParkUnread{Task: task, Reason: reason})
			continue
		default:
			continue
		}

		count := d.spent(task)
		if count >= decisionParkResumeCap {
			readings.Rows = append(readings.Rows, DecisionParkRow{
				Task:      task,
				SessionID: sid,
				Verdict:   "crash-loop",
				Detail:    strconv.Itoa(count) + " resumes in 30 min; stop resuming",
			})
			continue
		}
		readings.Rows = append(readings.Rows, DecisionParkRow{
			Task:      task,
			SessionID: sid,
			Verdict:   "resume",
			Kind:      kind,
			Detail:    "attempt " + strconv.Itoa(count+1) + " of " + strconv.Itoa(decisionParkResumeCap),
		})
	}
	return readings
}

// sessionVerdict folds a probe error to UNKNOWN — never death.
func (d *DecisionParkDecider) sessionVerdict(ctx context.Context, sid string) string {
	if d.Session == nil {
		return "UNKNOWN"
	}
	verdict, err := d.Session(ctx, sid)
	if err != nil {
		return "UNKNOWN"
	}
	return verdict
}

// storeFor builds the per-task decision-park resume store, keyed the way the
// Python's `state_path(vault, task, "decision-park")` keys it.
func (d *DecisionParkDecider) storeFor(task string) *TopicKeepaliveStore {
	store := NewTopicKeepaliveStore(d.VaultPath, task, "decision-park")
	store.ResumesDir = d.ResumesDir
	store.Now = d.Now
	return store
}

// spent is how many resumes the task took inside the window — the cap's input.
func (d *DecisionParkDecider) spent(task string) int {
	return d.storeFor(task).RecentResumes()
}

// lastTurn is the session's last transcript message timestamp — the `LAST-ACTIVE`
// instant. Never the file mtime: `who-needs-me.py:session_transcript_age` reads
// mtime and says the two answer different questions on purpose. `ok` is false when
// no transcript can be read, which the callers read as "cannot compare".
//
// transcripts is the round's one index of the projects tree (see transcriptIndex);
// it holds every match filepath.Glob would have returned for sid, in the same order.
func (d *DecisionParkDecider) lastTurn(
	ctx context.Context,
	sid string,
	transcripts map[string][]string,
) (time.Time, bool) {
	for _, path := range transcripts[sid] {
		lines, ok := decisionParkTailLines(path)
		if !ok {
			return time.Time{}, false
		}
		for i := len(lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(lines[i])
			if line == "" {
				continue
			}
			var record map[string]any
			if json.Unmarshal([]byte(line), &record) != nil {
				continue
			}
			stamp, isString := record["timestamp"].(string)
			if !isString || stamp == "" {
				continue
			}
			parsed, parseErr := decisionParkParseISO(ctx, stamp)
			if parseErr != nil {
				continue
			}
			return parsed, true
		}
	}
	return time.Time{}, false
}

// transcriptIndex lists the transcript projects directory once: session id →
// every `<sid>.jsonl` under a non-dot project entry, in the order filepath.Glob
// returns them.
//
// The glob path read the projects directory once per candidate session. A listing
// that fails answers an empty index, which reads as no transcript — the same as a
// glob that matched nothing.
func (d *DecisionParkDecider) transcriptIndex() map[string][]string {
	index := map[string][]string{}
	dir := d.TranscriptDir
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return index
		}
		dir = filepath.Join(home, ".claude", "projects")
	}
	projects, err := os.ReadDir(dir)
	if err != nil {
		return index
	}
	for _, project := range projects {
		// filepath.Glob's `*` skips dot-names; match it exactly.
		if strings.HasPrefix(project.Name(), ".") {
			continue
		}
		projectDir := filepath.Join(dir, project.Name())
		files, err := os.ReadDir(projectDir)
		if err != nil {
			continue
		}
		for _, file := range files {
			name := file.Name()
			if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			sid := strings.TrimSuffix(name, ".jsonl")
			index[sid] = append(index[sid], filepath.Join(projectDir, name))
		}
	}
	return index
}

// decisionParkTailLines reads the last 8192 bytes of a transcript and returns its
// lines, oldest first — the same window the Python reads.
func decisionParkTailLines(path string) ([]string, bool) {
	handle, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = handle.Close() }()
	info, err := handle.Stat()
	if err != nil {
		return nil, false
	}
	size := info.Size()
	start := int64(0)
	if size > 8192 {
		start = size - 8192
	}
	if _, err := handle.Seek(start, 0); err != nil {
		return nil, false
	}
	buffer := make([]byte, size-start)
	read, err := handle.Read(buffer)
	if err != nil && read == 0 {
		return nil, false
	}
	return strings.Split(string(buffer[:read]), "\n"), true
}

// decisionParkApprovalCleared is kind (a). `approved_at` alone is NOT the read —
// every candidate carries it. The event is ordering: the approval must be later
// than the session's last turn. `reapproved_at`, when present, is the most recent
// act and the only stamp worth comparing. nil = could not compare.
func decisionParkApprovalCleared(ctx context.Context, approved, reapproved string, turn time.Time, turnOK bool) *bool {
	stampText := reapproved
	if stampText == "" {
		stampText = approved
	}
	if stampText == "" {
		notCleared := false
		return &notCleared
	}
	stamp, err := decisionParkParseISO(ctx, stampText)
	if err != nil {
		return nil
	}
	if !turnOK {
		return nil
	}
	cleared := stamp.After(turn)
	return &cleared
}

// taskRows lists the vault's task rows through vault-api.
func (d *DecisionParkDecider) taskRows(ctx context.Context) ([]VaultAPIRow, error) {
	if d.Rows == nil {
		return nil, errors.New(ctx, "no vault-api row source")
	}
	return d.Rows.ListVault(ctx, "task", d.Vault)
}

// decisionParkSessionID reads a row's claude_session_id, mapping every spelling
// of "no id recorded" to "".
func decisionParkSessionID(raw string) string {
	value := strings.TrimSpace(raw)
	switch strings.ToLower(value) {
	case "", "[]", "null", "~":
		return ""
	}
	return strings.Trim(value, `"'`)
}

// blockedByCleared is kind (d). An EMPTY set is not a cleared wait. Completion
// alone is not the event either — ordering is: the latest dependency
// `completed_date` must be later than the session's last turn. nil = could not
// compare.
func (d *DecisionParkDecider) blockedByCleared(
	ctx context.Context,
	names []string,
	rows map[string]VaultAPIRow,
	turn time.Time,
	turnOK bool,
) *bool {
	if len(names) == 0 {
		notCleared := false
		return &notCleared
	}
	var latest time.Time
	haveLatest := false
	for _, name := range names {
		row, ok := rows[name]
		if !ok {
			return nil
		}
		if !decisionParkDependencyMet[row.Status] {
			notCleared := false
			return &notCleared
		}
		stamp, parseErr := decisionParkParseISO(ctx, row.CompletedDate)
		if parseErr != nil {
			return nil
		}
		if !haveLatest || stamp.After(latest) {
			latest = stamp
			haveLatest = true
		}
	}
	if !turnOK {
		return nil
	}
	cleared := latest.After(turn)
	return &cleared
}

// decisionParkBlockedByRow parses the `blocked_by` members off the typed row.
// `[]` and an empty value are BOTH "no dependencies". Members arrive either as
// wikilinks or as bare names.
func decisionParkBlockedByRow(values []string) []string {
	names := []string{}
	for _, value := range values {
		raw := strings.TrimSpace(value)
		if raw == "" || raw == "[]" {
			continue
		}
		for _, chunk := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == '[' || r == ']' || r == '\n'
		}) {
			name := strings.TrimSpace(chunk)
			name = strings.TrimLeft(name, "-")
			name = strings.TrimSpace(name)
			name = strings.Trim(name, `'"`)
			if name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

// decisionParkParseISO parses an ISO-8601 instant, raising on anything else so the
// caller can answer `unread`. A `Z` suffix and a zone-less value both resolve.
func decisionParkParseISO(ctx context.Context, value string) (time.Time, error) {
	text := strings.TrimSpace(value)
	if strings.HasSuffix(text, "Z") || strings.HasSuffix(text, "z") {
		text = text[:len(text)-1] + "+00:00"
	}
	zoned := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999-0700",
		"2006-01-02T15:04:05-0700",
	}
	for _, layout := range zoned {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed, nil
		}
	}
	// A zone-less value is read as UTC by Python's `datetime.fromisoformat` + replace.
	local := []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02",
	}
	for _, layout := range local {
		if parsed, err := time.ParseInLocation(layout, text, time.UTC); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, errors.Errorf(ctx, "%q is not an ISO datetime", value)
}

// RecordDecisionPark records one resume in the counter `spent` reads — the
// `--record <task> --sid <session-id>` contract, in Go.
func RecordDecisionPark(ctx context.Context, vaultPath, task, sid string, now time.Time) error {
	store := NewTopicKeepaliveStore(vaultPath, task, "decision-park")
	store.Now = func() time.Time { return now }
	return store.RecordResume(ctx, sid)
}

// DecisionParkDecisionPath derives `<dir>/<round>.decision` from a round `.digest`.
//
// ⚠️ The digest's stem, never a re-derived round timestamp, so the two filenames
// cannot drift. A path that is not a round digest is refused rather than turned
// into a sibling of something else.
func DecisionParkDecisionPath(ctx context.Context, digest string) (string, error) {
	ext := filepath.Ext(digest)
	root := strings.TrimSuffix(digest, ext)
	if ext != ".digest" || filepath.Base(root) == "" || filepath.Base(root) == "." {
		return "", errors.Errorf(ctx, "not a round digest path: %q", digest)
	}
	return root + decisionParkDecisionSuffix, nil
}

// PersistDecisionPark writes the round's four readings beside its digest,
// atomically. Returns the path.
func PersistDecisionPark(ctx context.Context, digest string, readings DecisionParkReadings, now time.Time) (string, error) {
	path, err := DecisionParkDecisionPath(ctx, digest)
	if err != nil {
		return "", err
	}
	roundTag := strings.TrimSuffix(filepath.Base(path), decisionParkDecisionSuffix)
	written := now.UTC().Format("2006-01-02T15:04:05-07:00")
	body := strings.Join([]string{
		"round=" + roundTag,
		"written_at=" + written,
		"status=" + decisionParkStatusLine(readings),
		decisionParkSummaryLine(readings),
	}, "\n") + "\n"
	if mkErr := os.MkdirAll(filepath.Dir(path), 0o750); mkErr != nil {
		return "", mkErr
	}
	tmp := path + ".tmp"
	if writeErr := os.WriteFile(tmp, []byte(body), 0o600); writeErr != nil {
		_ = os.Remove(tmp)
		return "", writeErr
	}
	if renameErr := os.Rename(tmp, path); renameErr != nil {
		_ = os.Remove(tmp)
		return "", renameErr
	}
	return path, nil
}

// decisionParkSummaryLine renders the four readings as ONE line — printed AND
// persisted, so the two cannot disagree. Per wait kind, never one total.
func decisionParkSummaryLine(readings DecisionParkReadings) string {
	if !readings.OK {
		return "decision-candidates=0 · decision-resumed-a=0 · decision-resumed-d=0 · decision-unread=1"
	}
	resumedA, resumedD := 0, 0
	for _, row := range readings.Rows {
		if row.Verdict != "resume" {
			continue
		}
		switch row.Kind {
		case "a":
			resumedA++
		case "d":
			resumedD++
		}
	}
	return "decision-candidates=" + strconv.Itoa(readings.Candidates) +
		" · decision-resumed-a=" + strconv.Itoa(resumedA) +
		" · decision-resumed-d=" + strconv.Itoa(resumedD) +
		" · decision-unread=" + strconv.Itoa(len(readings.Unread))
}

// decisionParkStatusLine is `ok` / `unread` — the field that says whether the
// counts beside it describe a read at all.
func decisionParkStatusLine(readings DecisionParkReadings) string {
	if readings.OK {
		return "ok"
	}
	return "unread"
}

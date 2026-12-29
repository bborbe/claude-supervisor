// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

const (
	exitRefused = 3
	exitPending = 4
)

const (
	defaultWakeTimeout = 180 * time.Second
	wakePollInterval   = 5 * time.Second
)

// recurringCreator stamps the tasks whose defer_date is their schedule, not a park.
const recurringCreator = "recurring-task-creator"

// refusal is why a row is not woken. Nothing was written.
type refusal struct {
	verdict Verdict
	reason  string
}

// Error renders the refusal as the verb prints it.
func (r refusal) Error() string { return "refused: " + r.detail() }

func (r refusal) detail() string { return string(r.verdict) + ": " + r.reason }

type wakeRequest struct {
	checkFile, readingsFile, outcomesFile string
	number                                int
	timeout                               time.Duration

	key    Key
	reason string
	// row is what the check said, and resume the wake that failed on it after writing.
	row          Row
	resume       *wakeOutcome
	read         bool
	checkedAt    time.Time
	censusReason string
}

func runWake(ctx context.Context, argv []string, stdout, stderr io.Writer, deps Deps) int {
	var req wakeRequest
	var row, timeout string
	if !parseArgs(argv, map[string]*string{"check": &req.checkFile, "row": &row,
		"readings": &req.readingsFile, "outcomes": &req.outcomesFile, "timeout": &timeout}, nil) ||
		req.checkFile == "" {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	req.timeout = defaultWakeTimeout
	req.number, _ = strconv.Atoi(row)
	if timeout != "" {
		req.timeout, _ = time.ParseDuration(timeout)
	}
	if req.number < 1 || req.timeout <= 0 {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	deps = deps.withDefaults()
	if err := req.load(ctx, deps.Now.Now().Time()); err != nil {
		_, _ = fmt.Fprintf(stderr, "flagged-triage wake: %v\n", err)
		return exitFailed
	}
	done, err := wake(ctx, &req, deps)
	code := map[string]int{resultOpened: exitOK, resultPending: exitPending}[done.Result]
	var refused refusal
	switch {
	case stderrors.As(err, &refused):
		done.Result, done.Detail, code = resultRefused, refused.detail(), exitRefused
	case err != nil:
		done.Result, done.Detail, code = resultFailed, err.Error(), exitFailed
		_, _ = fmt.Fprintf(stderr, "flagged-triage wake: %v\n", err)
	}
	if code != exitFailed {
		_, _ = fmt.Fprintf(stdout, "%s: %s\n", done.Result, done.Detail)
	}
	if err := req.record(ctx, done); err != nil {
		_, _ = fmt.Fprintf(stderr, "flagged-triage wake: %s, but not recorded: %v\n", done.Result, err)
		return exitFailed
	}
	return code
}

func (r *wakeRequest) record(ctx context.Context, done wakeOutcome) error {
	done.Row, done.CheckedAt, done.Page = r.number, r.checkedAt, r.key.page()
	return appendOutcome(ctx, r.outcomesFile, done)
}

func (r *wakeRequest) load(ctx context.Context, now time.Time) error {
	check, err := readCheck(ctx, r.checkFile)
	if err != nil {
		return err
	}
	if age := now.Sub(check.CheckedAt); age > checkMaxAge || age < -time.Minute {
		return errors.Errorf(ctx, "the check is %s old, run it again", age.Round(time.Minute))
	}
	if r.number > len(check.Rows) {
		return errors.Errorf(ctx, "the check has no row %d", r.number)
	}
	r.row, r.checkedAt = check.Rows[r.number-1], check.CheckedAt
	r.key, r.reason = r.row.Key, r.row.Reason
	readings, err := readReadings(ctx, r.readingsFile, check)
	if err != nil {
		return err
	}
	if read, ok := readings[r.number]; ok {
		r.row.Verdict, r.reason, r.read = read.verdict, read.reason, true
	}
	outcomes, err := readOutcomes(ctx, r.outcomesFile, check)
	if err != nil {
		return err
	}
	if last, ok := outcomes[r.number]; ok && last.Entry != "" &&
		(last.Result == resultStarted || last.Result == resultFailed ||
			last.Result == resultRefused) {
		r.resume = &last
	}
	return nil
}

// keepResume returns the continuation a failed wake recorded, so a retry can continue.
func keepResume(req *wakeRequest, none wakeOutcome) wakeOutcome {
	if req.resume != nil {
		return *req.resume
	}
	return none
}

func wake(ctx context.Context, req *wakeRequest, deps Deps) (wakeOutcome, error) {
	none := wakeOutcome{}
	if req.row.Verdict != ShouldRun {
		return none, refusal{req.row.Verdict, "the check or its reader did not say should-run: " + req.reason}
	}
	park, err := deps.Park(ctx)
	if err != nil {
		return keepResume(req, none), errors.Wrap(ctx, err, "open park watch store")
	}
	park.VaultCLI = boundedCLI(park.VaultCLI, deps.ProbeTimeout)
	path, err := parkevent.PagePath(ctx, park.VaultCLI, req.key.Kind, req.key.Name, req.key.Vault)
	if err != nil {
		return keepResume(req, none), errors.Wrap(ctx, err, "resolve page")
	}
	// Read before the evaluation, so any edit from here on fails the write.
	before, err := os.ReadFile(path) // #nosec G304 -- vault-cli resolved it
	if err != nil {
		return keepResume(req, none), errors.Wrap(ctx, err, "read page")
	}
	if req.resume != nil && req.resume.Result == resultStarted {
		found, err := logHasEntry(ctx, park.VaultCLI, req.key, req.resume.Entry)
		if err != nil {
			return keepResume(req, none), errors.Wrap(ctx, err, "check the log entry")
		}
		if !found {
			// It was stopped before the log entry was written, so there is nothing to continue.
			req.resume = nil
		}
	}
	var written wakeOutcome
	var sessionID string
	if req.resume != nil {
		written = *req.resume
		if session, _ := openedSession(ctx, deps, req.key, written.WrittenAt); session != "" {
			return wakeOutcome{Result: resultOpened, Detail: session}, nil
		}
		sessionID, err = admitResume(ctx, req, deps, park.VaultCLI, string(before))
	} else {
		written, sessionID, err = begin(ctx, req, deps, park, path, before)
	}
	if err != nil {
		if req.resume != nil {
			// Still to be continued: a failed read must not lose what was written.
			return *req.resume, err
		}
		return none, err
	}
	written.Detail = ""
	if err := unpark(ctx, req, deps, park, sessionID, written); err != nil {
		return written, err
	}
	return awaitOpen(ctx, req, deps, park.VaultCLI, written)
}

func begin(
	ctx context.Context,
	req *wakeRequest,
	deps Deps,
	park *parkevent.Deps,
	path string,
	before []byte,
) (wakeOutcome, string, error) {
	none := wakeOutcome{}
	page, sessionID, err := admit(ctx, req, deps)
	if err != nil {
		return none, "", err
	}
	if err := confirmOnDisk(ctx, req.key, park.VaultCLI, page, string(before)); err != nil {
		return none, "", err
	}
	// Read before the first write: an unreadable store must leave the page alone.
	if _, err := park.Store.MembersOf(ctx, req.key.Kind, req.key.Name, sessionID); err != nil {
		return none, "", errors.Wrap(ctx, err, "read park watches")
	}
	now := deps.Now.Now().Time()
	written := wakeOutcome{
		Result: resultStarted, WrittenAt: now,
		Entry:     wakeEntryText(req.reason, page.DeferDate, page.ParkEvent),
		DeferDate: page.DeferDate, ParkEvent: oneLine(page.ParkEvent), BlockedBy: listText(page.BlockedBy),
	}
	// The entry goes to the task's log file through `vault-cli log append`, never
	// into the page's `# Progress` section.
	logContent, err := appendWakeEntry(ctx, park.VaultCLI, req.key, written.Entry)
	if err != nil {
		return none, "", err
	}
	after, err := os.ReadFile(path) // #nosec G304 -- vault-cli resolved it
	if err != nil {
		return none, "", errors.Wrap(ctx, err, "read page after the log entry")
	}
	written.BodyHash = bodyHash(string(after))
	if (strings.HasPrefix(req.censusReason, "resume-churn") || strings.HasPrefix(req.censusReason, "progress-stalled")) &&
		!strings.Contains(logContent, written.Entry) {
		return none, "", refusal{CouldNotVerify, "the daemon reads the task's log file, " +
			"so its " + req.censusReason + " hold would stay"}
	}
	// Recorded first: a wake that is killed from here on can be continued.
	if err := req.record(ctx, written); err != nil {
		return none, "", err
	}
	return written, sessionID, nil
}

// appendWakeEntry writes the wake's entry to the task's log file through
// `vault-cli log append`, which dates the entry and adds the page's `Log:` link
// line when missing, and returns the log file content read back after the write.
func appendWakeEntry(ctx context.Context, cli parkevent.VaultCLI, key Key, entry string) (string, error) {
	args := []string{"log", "append", key.Name, "--text", entry}
	if key.Vault != "" {
		args = append(args, "--vault", key.Vault)
	}
	stdout, stderr, code, err := cli(ctx, args...)
	if err != nil {
		return "", errors.Wrap(ctx, err, "run vault-cli log append")
	}
	if code != 0 {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		if detail == "" {
			detail = "vault-cli failed"
		}
		return "", errors.New(ctx, "could not write the wake entry to the log file: "+detail)
	}
	logPath := strings.TrimSpace(stdout)
	if logPath == "" {
		return "", errors.New(ctx, "vault-cli log append named no log file")
	}
	content, err := os.ReadFile(logPath) // #nosec G304 -- the path vault-cli printed
	if err != nil {
		return "", errors.Wrap(ctx, err, "read the log file "+logPath)
	}
	return string(content), nil
}

// logHasEntry reports whether the page's log file carries the entry text, read
// through `vault-cli log tail`. A failed read is an error, never "absent": the
// caller keeps its resume rather than writing a second entry.
func logHasEntry(ctx context.Context, cli parkevent.VaultCLI, key Key, entry string) (bool, error) {
	args := []string{"log", "tail", key.Name, "--lines", "100"}
	if key.Vault != "" {
		args = append(args, "--vault", key.Vault)
	}
	stdout, stderr, code, err := cli(ctx, args...)
	if err != nil {
		return false, errors.Wrap(ctx, err, "read the log tail")
	}
	if code != 0 {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = "vault-cli failed"
		}
		return false, errors.New(ctx, "could not read the log tail: "+detail)
	}
	return strings.Contains(stdout, entry), nil
}

var errPageChanged = refusal{CouldNotVerify, "the page changed since it was checked"}

// admitResume lets a failed wake continue: the verdict was reached before the entry was written, so only what forbids any wake is asked again, and the page on disk must be the one the wake wrote.
func admitResume(
	ctx context.Context,
	req *wakeRequest,
	deps Deps,
	cli parkevent.VaultCLI,
	text string,
) (string, error) {
	entry, found, err := censusRow(ctx, deps, req.key)
	if err != nil {
		return "", err
	}
	if !found {
		return "", refusal{CouldNotVerify, "the row is not flagged in the census"}
	}
	eval := newEvaluator(ctx, deps, deps.Now.Now().Time(), []pkg.OpenableEntry{entry})
	if eval.sessionsErr != nil {
		return "", errors.Wrap(ctx, eval.sessionsErr, "read session registry")
	}
	if session := eval.sessions[entry.SessionID]; session.Live {
		return "", refusal{CouldNotVerify, "its session is live (" + session.Status + ")"}
	}
	card, err := eval.probes.openCardFor(ctx, entry.SessionID)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read open cards")
	}
	if card != nil {
		return "", refusal{NeedsOperator, "the session has an open question"}
	}
	if d := eval.respectHold(ctx, entry, SessionState{}, decision{verdict: ShouldRun}); d.verdict != ShouldRun {
		return "", refusal{d.verdict, d.reason}
	}
	disk, err := diskFields(ctx, cli, req.key)
	if err != nil {
		return "", err
	}
	if bodyHash(text) != req.resume.BodyHash || disk["claude_session_id"] != entry.SessionID ||
		disk["status"] != "in_progress" || !pkg.FlagSet("flag: "+disk["flag"], req.key.Kind) ||
		disk["blocked_by"] != req.resume.BlockedBy ||
		!slices.Contains(pkg.OpeningActors, disk["flag_set_by"]) ||
		(disk["defer_date"] != "" && !sameInstant(ctx, disk["defer_date"], req.resume.DeferDate)) ||
		(disk["park_event"] != "" && disk["park_event"] != req.resume.ParkEvent) {
		return "", errPageChanged
	}
	return entry.SessionID, nil
}

// boundedCLI gives every vault-cli call a deadline, so a hanging one cannot leave the wake half done.
func boundedCLI(cli parkevent.VaultCLI, timeout time.Duration) parkevent.VaultCLI {
	return func(ctx context.Context, args ...string) (string, string, int, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		stdout, stderr, code, err := cli(ctx, args...)
		if err == nil && code != 0 && ctx.Err() != nil {
			err = errors.Wrap(ctx, ctx.Err(), "vault-cli ran out of time")
		}
		return stdout, stderr, code, err
	}
}

// admit evaluates the row afresh and returns its page and session when it may be woken.
func admit(ctx context.Context, req *wakeRequest, deps Deps) (pkg.VaultWaitPage, string, error) {
	ctx, cancel := context.WithTimeout(ctx, deps.TotalTimeout)
	defer cancel()
	none := pkg.VaultWaitPage{}
	entry, found, err := censusRow(ctx, deps, req.key)
	if err != nil {
		return none, "", err
	}
	if !found {
		return none, "", refusal{CouldNotVerify, "the row is not flagged in the census"}
	}
	eval := newEvaluator(ctx, deps, deps.Now.Now().Time(), []pkg.OpenableEntry{entry})
	res := eval.row(ctx, entry)
	if res.flagOff != nil {
		return none, "", refusal{CouldNotVerify, "the page's flag is not on"}
	}
	row := res.row
	if row.SessionLive {
		return none, "", refusal{row.Verdict, "its session is live (" + row.SessionStatus + ")"}
	}
	switch {
	case row.Verdict == ShouldRun:
	case row.needsReader() && req.read:
		// The check asks the hold store about should-run rows only.
		if d := eval.respectHold(ctx, entry, SessionState{}, decision{verdict: ShouldRun}); d.verdict != ShouldRun {
			return none, "", refusal{d.verdict, d.reason}
		}
	default:
		return none, "", refusal{row.Verdict, row.Reason}
	}
	answer, err := eval.probes.page(ctx, req.key)
	if err != nil {
		return none, "", errors.Wrap(ctx, err, "read page")
	}
	page := answer.page
	if pageHash(page) != req.row.PageHash {
		// A verdict, a reader's above all, holds for the page it was reached on.
		return none, "", errPageChanged
	}
	state, _, _ := pkg.DeferState(ctx, page.DeferDate, eval.now)
	if (page.Recurring != "" || page.CreatedBy == recurringCreator) && state == pkg.DeferDeferred {
		return none, "", refusal{row.Verdict, "its defer_date is a schedule date"}
	}
	req.censusReason = entry.Reason
	return page, entry.SessionID, nil
}

func censusRow(ctx context.Context, deps Deps, key Key) (pkg.OpenableEntry, bool, error) {
	raw, err := bounded(ctx, deps.ProbeTimeout, deps.Census)
	if err != nil {
		return pkg.OpenableEntry{}, false, errors.Wrap(ctx, err, "read openable census")
	}
	entries, _, err := parseCensus(ctx, raw)
	if err != nil {
		return pkg.OpenableEntry{}, false, errors.Wrap(ctx, err, "openable census is malformed")
	}
	for _, entry := range entries {
		if keyOf(entry) == key {
			return entry, true, nil
		}
	}
	return pkg.OpenableEntry{}, false, nil
}

// confirmOnDisk refuses when the index the evaluation read lags the page: a hold, a new session or a new defer_date set a moment ago must not be overwritten.
func confirmOnDisk(
	ctx context.Context,
	key Key,
	cli parkevent.VaultCLI,
	page pkg.VaultWaitPage,
	text string,
) error {
	if strings.TrimSpace(bodyOf(text)) != strings.TrimSpace(page.Body) {
		return errPageChanged
	}
	disk, err := diskFields(ctx, cli, key)
	if err != nil {
		return err
	}
	if disk["claude_session_id"] != page.SessionID || disk["status"] != page.Status ||
		pkg.FlagSet("flag: "+disk["flag"], key.Kind) != page.Flagged ||
		disk["park_event"] != oneLine(page.ParkEvent) || disk["recurring"] != page.Recurring ||
		disk["created_by"] != page.CreatedBy || disk["blocked_by"] != listText(page.BlockedBy) ||
		!slices.Contains(pkg.OpeningActors, disk["flag_set_by"]) ||
		!sameInstant(ctx, disk["defer_date"], page.DeferDate) {
		return errPageChanged
	}
	return nil
}

func diskFields(ctx context.Context, cli parkevent.VaultCLI, key Key) (map[string]string, error) {
	disk := map[string]string{}
	for _, field := range []string{
		"status", "flag", "flag_set_by", "defer_date", "park_event", "blocked_by", "recurring",
		"created_by", "claude_session_id",
	} {
		value, err := parkevent.GetField(ctx, cli, key.Kind, key.Name, field, key.Vault)
		if err != nil {
			return nil, errors.Wrap(ctx, err, "confirm page on disk")
		}
		disk[field] = oneLine(value)
	}
	// A list prints as `[[[A]] [[B]]]`, a single value as `[[A]]`.
	if list := disk["blocked_by"]; strings.HasPrefix(list, "[[[") || !strings.HasPrefix(list, "[[") {
		disk["blocked_by"] = strings.TrimSuffix(strings.TrimPrefix(list, "["), "]")
	}
	return disk, nil
}

func listText(values []string) string { return oneLine(strings.Join(values, " ")) }

func bodyHash(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(bodyOf(text))))
	return hex.EncodeToString(sum[:8])
}

func bodyOf(text string) string {
	rest, ok := strings.CutPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "---\n")
	if !ok {
		return text
	}
	_, body, ok := strings.Cut("\n"+rest, "\n---\n")
	if !ok {
		return text
	}
	return body
}

func sameInstant(ctx context.Context, a, b string) bool {
	left, leftSet, leftErr := pkg.ParseDeferDate(ctx, a)
	right, rightSet, rightErr := pkg.ParseDeferDate(ctx, b)
	if leftErr != nil || rightErr != nil {
		return a == b
	}
	return leftSet == rightSet && left.Equal(right)
}

// unpark clears the park whose end the Progress entry records. The entry comes first: a page whose park vanished without a record would hide why the row restarted. The park watch and the closer's park go before the two keys: the daemon writes defer_date back from either one.
func unpark(
	ctx context.Context,
	req *wakeRequest,
	deps Deps,
	park *parkevent.Deps,
	sessionID string,
	written wakeOutcome,
) error {
	members, err := park.Store.MembersOf(ctx, req.key.Kind, req.key.Name, sessionID)
	if err != nil {
		return errors.Wrap(ctx, err, "progress entry written, park watches not read")
	}
	for _, member := range members {
		if err := parkevent.Release(ctx, park, member); err != nil {
			return errors.Wrap(ctx, err, "progress entry written, park watch not released")
		}
	}
	if sessionID != "" {
		if err := deps.ReleasePark(ctx, sessionID, deps.Now.Now().Time()); err != nil {
			return errors.Wrap(ctx, err, "progress entry written, park watch released, closer park not released")
		}
	}
	for _, field := range []struct{ name, value string }{
		{"defer_date", written.DeferDate}, {"park_event", written.ParkEvent},
	} {
		if field.value == "" {
			continue
		}
		now, err := parkevent.GetField(ctx, park.VaultCLI, req.key.Kind, req.key.Name, field.name, req.key.Vault)
		if err != nil {
			return errors.Wrapf(ctx, err, "progress entry written, both parks released, %s not read", field.name)
		}
		if now = oneLine(now); now == "" {
			continue
		}
		if now != field.value && (field.name != "defer_date" || !sameInstant(ctx, now, field.value)) {
			return errors.Errorf(ctx, "progress entry written, both parks released, but %s is now %q and was left alone",
				field.name, clip(now, 100))
		}
		err = parkevent.ClearField(ctx, park.VaultCLI, req.key.Kind, req.key.Name, field.name, req.key.Vault)
		if err != nil {
			return errors.Wrapf(ctx, err, "progress entry written, both parks released, %s not cleared", field.name)
		}
	}
	return nil
}

// awaitOpen polls the census until the row's session is live. A session that was already running at the write is not the one this wake started.
func awaitOpen(
	ctx context.Context,
	req *wakeRequest,
	deps Deps,
	cli parkevent.VaultCLI,
	written wakeOutcome,
) (wakeOutcome, error) {
	deadline := deps.Now.Now().Time().Add(req.timeout)
	recleared := false
	for {
		session, reason := openedSession(ctx, deps, req.key, written.WrittenAt)
		if session != "" {
			return wakeOutcome{Result: resultOpened, Detail: session}, nil
		}
		// A tick that was past its release check when the park was released writes the date back once. That one is cleared again; any other date is somebody's own.
		date, err := parkevent.GetField(ctx, cli, req.key.Kind, req.key.Name, "defer_date", req.key.Vault)
		if err != nil {
			return written, errors.Wrap(ctx, err, "row un-parked, defer_date not read again")
		}
		if date != "" && !recleared && sameInstant(ctx, date, written.DeferDate) {
			recleared = true
			err := parkevent.ClearField(ctx, cli, req.key.Kind, req.key.Name, "defer_date", req.key.Vault)
			if err != nil {
				return written, errors.Wrap(ctx, err, "row un-parked, defer_date came back and was not cleared")
			}
			date = ""
		}
		left := deadline.Sub(deps.Now.Now().Time())
		if left <= 0 {
			if strings.HasPrefix(reason, string(pkg.ParkedUntil)) ||
				strings.HasPrefix(reason, string(pkg.ParkedNoDeclaration)) {
				reason += " (the release of the closer's park did not take)"
			}
			if date != "" {
				reason += " (defer_date was set again to " + date + ")"
			}
			return wakeOutcome{Result: resultPending, Detail: reason}, nil
		}
		if err := deps.Sleep(ctx, min(wakePollInterval, left)); err != nil {
			return written, errors.Wrap(ctx, err, "row un-parked, waiting for its session")
		}
	}
}

// openedSession returns the row's new session, or why there is none yet. A failed read is a reason to poll again: the page is already written.
func openedSession(ctx context.Context, deps Deps, key Key, written time.Time) (string, string) {
	entry, found, err := censusRow(ctx, deps, key)
	switch {
	case err != nil:
		return "", clip(oneLine(err.Error()), 200)
	case !found:
		return "", "the row is not in the census"
	}
	if entry.SessionID != "" {
		sessions, err := bounded(ctx, deps.ProbeTimeout,
			func(ctx context.Context) (map[string]SessionState, error) {
				return deps.Sessions(ctx, []string{entry.SessionID})
			})
		if err != nil {
			return "", "session registry: " + clip(oneLine(err.Error()), 200)
		}
		if session := sessions[entry.SessionID]; session.Live && session.StartedAt.After(written) {
			return entry.SessionID, ""
		}
	}
	if entry.Reason == "" {
		return "", "the daemon has not started it yet (census: " + entry.Decision + ")"
	}
	return "", entry.Reason
}

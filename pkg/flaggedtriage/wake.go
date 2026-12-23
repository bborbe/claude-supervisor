// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	stderrors "errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

// The wake verb's own exit codes.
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
func (r refusal) Error() string { return "refused: " + string(r.verdict) + ": " + r.reason }

type wakeRequest struct {
	key           Key
	reason        string
	acceptReading bool
	timeout       time.Duration
}

func runWake(ctx context.Context, argv []string, stdout, stderr io.Writer, deps Deps) int {
	var req wakeRequest
	flags := flag.NewFlagSet("wake", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&req.key.Vault, "vault", "", "vault name")
	flags.StringVar(&req.key.Kind, "kind", "", "task, goal or topic")
	flags.StringVar(&req.key.Name, "name", "", "page title")
	flags.StringVar(&req.reason, "reason", "", "why the wait is over")
	flags.BoolVar(&req.acceptReading, "accept-reading", false, "a reader decided a `needs reading` row")
	flags.DurationVar(&req.timeout, "timeout", defaultWakeTimeout, "how long to wait for the session")
	err := flags.Parse(argv)
	if err != nil || flags.NArg() > 0 || req.key.Vault == "" || req.key.Name == "" || req.timeout <= 0 ||
		!slices.Contains([]string{"task", "goal", "topic"}, req.key.Kind) {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	line, code, err := wake(ctx, req, deps.withDefaults())
	var refused refusal
	switch {
	case stderrors.As(err, &refused):
		line, code = refused.Error(), exitRefused
	case err != nil:
		_, _ = fmt.Fprintf(stderr, "flagged-triage wake: %v\n", err)
		return exitFailed
	}
	_, _ = fmt.Fprintln(stdout, line)
	return code
}

// wake re-checks one row, un-parks its page and waits for the daemon to open it.
func wake(ctx context.Context, req wakeRequest, deps Deps) (string, int, error) {
	if neutral(req.reason) == "" {
		return "", 0, refusal{CouldNotVerify, "--reason is empty"}
	}
	park, err := deps.Park(ctx)
	if err != nil {
		return "", 0, errors.Wrap(ctx, err, "open park watch store")
	}
	park.VaultCLI = boundedCLI(park.VaultCLI, deps.ProbeTimeout)
	path, err := parkevent.PagePath(ctx, park.VaultCLI, req.key.Kind, req.key.Name, req.key.Vault)
	if err != nil {
		return "", 0, errors.Wrap(ctx, err, "resolve page")
	}
	// Read before the evaluation, so any edit from here on fails the write.
	before, err := os.ReadFile(path) // #nosec G304 -- vault-cli resolved it
	if err != nil {
		return "", 0, errors.Wrap(ctx, err, "read page")
	}
	page, sessionID, err := admit(ctx, req, deps)
	if err != nil {
		return "", 0, err
	}
	if err := confirmOnDisk(ctx, req.key, park.VaultCLI, page, string(before)); err != nil {
		return "", 0, err
	}
	written, err := unpark(ctx, req, deps, park, page, sessionID, path, before)
	if err != nil {
		return "", 0, err
	}
	return awaitOpen(ctx, req, deps, written)
}

// boundedCLI gives every vault-cli call a deadline. A hanging one would otherwise
// leave the wake half done with nobody told.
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

// admit evaluates the row afresh and returns its page and session when it may be
// woken.
func admit(ctx context.Context, req wakeRequest, deps Deps) (pkg.VaultWaitPage, string, error) {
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
	case row.Verdict == CouldNotVerify && row.Reason == needsReading && req.acceptReading:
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
	if page.Recurring != "" {
		return none, "", refusal{row.Verdict, "a recurring row runs on its own date"}
	}
	state, _, _ := pkg.DeferState(ctx, page.DeferDate, eval.now)
	if page.CreatedBy == recurringCreator && state == pkg.DeferDeferred {
		return none, "", refusal{row.Verdict, "its defer_date is a schedule date"}
	}
	return page, entry.SessionID, nil
}

// censusRow reads the census afresh and picks one flagged row.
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

// confirmOnDisk refuses when the index the evaluation read lags the page: a hold, a
// new session or a new defer_date set a moment ago must not be overwritten.
func confirmOnDisk(
	ctx context.Context,
	key Key,
	cli parkevent.VaultCLI,
	page pkg.VaultWaitPage,
	text string,
) error {
	changed := refusal{CouldNotVerify, "the page changed since it was checked"}
	if !strings.HasSuffix(strings.TrimSpace(text), strings.TrimSpace(page.Body)) {
		return changed
	}
	disk := map[string]string{}
	for _, field := range []string{"status", "flag", "flag_set_by", "defer_date", "claude_session_id"} {
		value, err := parkevent.GetField(ctx, cli, key.Kind, key.Name, field, key.Vault)
		if err != nil {
			return errors.Wrap(ctx, err, "confirm page on disk")
		}
		disk[field] = value
	}
	if disk["claude_session_id"] != page.SessionID || disk["status"] != page.Status || disk["flag"] != page.Flag ||
		!slices.Contains(pkg.OpeningActors, disk["flag_set_by"]) ||
		!sameInstant(ctx, disk["defer_date"], page.DeferDate) {
		return changed
	}
	return nil
}

func sameInstant(ctx context.Context, a, b string) bool {
	left, leftSet, leftErr := pkg.ParseDeferDate(ctx, a)
	right, rightSet, rightErr := pkg.ParseDeferDate(ctx, b)
	if leftErr != nil || rightErr != nil {
		return a == b
	}
	return leftSet == rightSet && left.Equal(right)
}

// unpark records the wake and then clears the park, in that order: a page whose
// park vanished without a record would hide why the row restarted. It returns when
// the record was written.
//
// The park watch and the closer's park go before the two keys: the daemon writes
// defer_date back from either one.
func unpark(
	ctx context.Context,
	req wakeRequest,
	deps Deps,
	park *parkevent.Deps,
	page pkg.VaultWaitPage,
	sessionID string,
	path string,
	before []byte,
) (time.Time, error) {
	members, err := park.Store.MembersOf(ctx, req.key.Kind, req.key.Name)
	if err != nil {
		return time.Time{}, errors.Wrap(ctx, err, "read park watches")
	}
	entry := wakeEntry(deps.Now.Now().Time(), req.reason, page.DeferDate, page.ParkEvent)
	err = parkevent.ReplacePage(ctx, path, before, []byte(insertProgress(string(before), entry)))
	if stderrors.Is(err, parkevent.ErrPageChanged) {
		return time.Time{}, refusal{CouldNotVerify, "the page changed since it was checked"}
	}
	if err != nil {
		return time.Time{}, errors.Wrap(ctx, err, "write progress entry")
	}
	written := deps.Now.Now().Time()
	for _, member := range members {
		if err := parkevent.Release(ctx, park, member); err != nil {
			return written, errors.Wrap(ctx, err, "progress entry written, park watch not released")
		}
	}
	if sessionID != "" {
		if err := deps.ReleasePark(ctx, sessionID, written); err != nil {
			return written, errors.Wrap(ctx, err, "progress entry written, closer park not released")
		}
	}
	for _, field := range []struct{ name, value string }{
		{"defer_date", page.DeferDate}, {"park_event", page.ParkEvent},
	} {
		if field.value == "" {
			continue
		}
		err := parkevent.ClearField(ctx, park.VaultCLI, req.key.Kind, req.key.Name, field.name, req.key.Vault)
		if err != nil {
			return written, errors.Wrapf(ctx, err, "progress entry written, %s not cleared", field.name)
		}
	}
	return written, nil
}

// awaitOpen polls the census until the row's session is live. A session that was
// already running at the write is not the one this wake started.
func awaitOpen(
	ctx context.Context,
	req wakeRequest,
	deps Deps,
	written time.Time,
) (string, int, error) {
	deadline := written.Add(req.timeout)
	for {
		session, reason := openedSession(ctx, deps, req.key, written)
		if session != "" {
			return "opened: " + session, exitOK, nil
		}
		left := deadline.Sub(deps.Now.Now().Time())
		if left <= 0 {
			if strings.HasPrefix(reason, string(pkg.ParkedUntil)) ||
				strings.HasPrefix(reason, string(pkg.ParkedNoDeclaration)) {
				reason += " (the release of the closer's park did not take)"
			}
			return "pending: " + reason, exitPending, nil
		}
		if err := deps.Sleep(ctx, min(wakePollInterval, left)); err != nil {
			return "", 0, errors.Wrap(ctx, err, "row un-parked, waiting for its session")
		}
	}
}

// openedSession returns the row's new session, or why there is none yet. A failed
// read is a reason to poll again: the page is already written.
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

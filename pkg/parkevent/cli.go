// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/bborbe/errors"
)

// Deps is everything the verbs need from the outside world, so a test can drive
// the clock, the store path and the liveness probe without a real fleet.
type Deps struct {
	// Now is the clock; `$PARK_EVENT_NOW` overrides it in DefaultDeps.
	Now func() time.Time
	// Store is the watch store.
	Store *Store
	// Liveness answers yes / no / unknown for one session id.
	Liveness func(ctx context.Context, sessionID string) string
	// VaultCLI runs `vault-cli`.
	VaultCLI VaultCLI
}

// DefaultDeps wires the real clock, store, liveness probe and vault-cli.
func DefaultDeps(ctx context.Context) (*Deps, error) {
	store, err := NewStore(ctx)
	if err != nil {
		return nil, err
	}
	return &Deps{
		Now:      clock,
		Store:    store,
		Liveness: probeLiveness,
		VaultCLI: runVaultCLI,
	}, nil
}

// clock honours `$PARK_EVENT_NOW` so tests can drive `due` without sleeping.
func clock() time.Time {
	if raw := strings.TrimSpace(os.Getenv("PARK_EVENT_NOW")); raw != "" {
		if parsed, err := ParseInstant(raw, "PARK_EVENT_NOW"); err == nil {
			return parsed
		}
	}
	return time.Now().UTC()
}

// probeLiveness asks the liveness oracle: exit 0 is LIVE, 1 is ABSENT.
//
// Everything else — 2 UNKNOWN, 3 AMBIGUOUS, a missing probe, a timeout — is
// `unknown`, never `no`. Folding a failed read into `no` is the defect this field
// exists to remove: `no` is the value that authorises abandoning the row.
func probeLiveness(ctx context.Context, sessionID string) string {
	timeoutCtx, cancel := context.WithTimeout(ctx, LivenessTimeout)
	defer cancel()
	// `PARK_EVENT_LIVENESS` overrides the probe binary (tests point it at a stub);
	// otherwise the Go home answers — `claude-wrapper liveness-oracle --check`,
	// with no interpreter on the path.
	binary := strings.TrimSpace(os.Getenv("PARK_EVENT_LIVENESS"))
	args := []string{"--check", sessionID}
	if binary == "" {
		binary = strings.TrimSpace(os.Getenv("CLAUDE_WRAPPER_BIN"))
		if binary == "" {
			binary = "/opt/homebrew/bin/claude-wrapper"
		}
		args = append([]string{"liveness-oracle"}, args...)
	}
	// #nosec G702 -- argv, never a shell: the session id is one argument to
	// the probe and cannot break out of it. The store is the only writer.
	cmd := exec.CommandContext(timeoutCtx, binary, args...)
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if exitErr.ExitCode() == 1 {
				return "no"
			}
		}
		return "unknown"
	}
	return "yes"
}

func runVaultCLI(ctx context.Context, args ...string) (string, string, int, error) {
	cmd := exec.CommandContext(ctx, "vault-cli", args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.String(), stderr.String(), exitErr.ExitCode(), nil
	}
	return stdout.String(), stderr.String(), -1, err
}

// ScriptRunner adapts the Go implementation to the daemon's script-runner seam.
//
// `pkg.NewParkEventDue` and `pkg.NewParkEventRelease` take a
// `func(ctx, args...) (stdout, exitCode, error)`; this closure satisfies it with
// the in-process implementation, so those two constructors keep their shape and
// the only thing that changes is what runs behind them.
func ScriptRunner(deps *Deps) func(ctx context.Context, args ...string) (string, int, error) {
	return func(ctx context.Context, args ...string) (string, int, error) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, deps, args, &stdout, &stderr)
		return stdout.String(), code, nil
	}
}

// RunCLI is the binary's entry point: argv without the program name.
func RunCLI(ctx context.Context, deps *Deps, argv []string, stdout io.Writer, stderr io.Writer) int {
	if len(argv) == 0 {
		fmt.Fprintln(stderr, "usage: park-event <threshold|register|list|due|release> [flags]")
		return ExitUsage
	}
	verb, rest := argv[0], argv[1:]
	var err error
	switch verb {
	case "threshold":
		err = cmdThreshold(ctx, rest, stdout)
	case "register":
		err = cmdRegister(ctx, deps, rest, stdout)
	case "list":
		err = cmdList(ctx, deps, rest, stdout)
	case "due":
		err = cmdDue(ctx, deps, rest, stdout)
	case "release":
		err = cmdRelease(ctx, deps, rest, stdout)
	default:
		fmt.Fprintln(stderr, "unknown command: "+verb)
		return ExitUsage
	}
	if err != nil {
		var missing WatchMissingError
		if errors.As(err, &missing) {
			fmt.Fprintln(stderr, "REFUSED\t"+err.Error())
			return ExitMissing
		}
		// ⚠️ An unreadable store is exit 4, not a usage error, and it prints
		// NOTHING to stderr: `due` has already written its own UNREADABLE line to
		// stdout, and the Python's `main` returns EXIT_STORE_UNREADABLE without
		// the REFUSED line every other refusal carries. Folding it into
		// ExitUsage (2) makes the Go binary's exit code disagree with the
		// oracle on the one path where a caller distinguishes "the store could
		// not be read" from "you passed bad arguments".
		var unreadable *storeUnreadableError
		if errors.As(err, &unreadable) {
			return ExitStoreUnreadable
		}
		fmt.Fprintln(stderr, "REFUSED\t"+err.Error())
		return ExitUsage
	}
	return ExitOK
}

func cmdThreshold(ctx context.Context, argv []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("threshold", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	seconds := flags.Bool("seconds", false, "raw seconds instead of 15m")
	if err := flags.Parse(argv); err != nil {
		return errors.Wrap(ctx, err, "parse threshold flags")
	}
	if *seconds {
		fmt.Fprintln(stdout, ThresholdSeconds)
		return nil
	}
	fmt.Fprintln(stdout, Humanize(ThresholdSeconds))
	return nil
}

func cmdRegister(ctx context.Context, deps *Deps, argv []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("register", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	task := flags.String("task", "", "task name; its park_event frontmatter is written")
	event := flags.String("event", "", "what is being waited on, in words")
	recheckRaw := flags.String("recheck", "", "ISO-8601 instant with offset")
	sessionFlag := flags.String("session", "", "session id (default: $CLAUDE_CODE_SESSION_ID)")
	vault := flags.String("vault", "", "vault name for the task write")
	action := flags.String("action", "", "what replaces the session's live watcher")
	repark := flags.Bool("repark", false, "count this as a re-park of the same event")
	subjectFlag := flags.String("subject", "", "stable subject identity (e.g. topic:<name>, goal:<name>, task:<name>); a re-park of a due watch with the same subject updates that watch in place")
	wakeRaw := flags.String("wake-on", "", "machine-checkable event that ends the wait early: "+
		"pr:owner/repo#N:<reviewed|merged|closed|conflicting>, release:owner/repo@<sha>[:<tag prefix>] or task:[<vault>/]<title>")
	if err := flags.Parse(argv); err != nil {
		return errors.Wrap(ctx, err, "parse register flags")
	}
	if strings.TrimSpace(*event) == "" {
		return errors.New(ctx, "--event is required — name the event, not 'waiting'")
	}
	subject := strings.TrimSpace(*subjectFlag)
	if subject == "" && strings.TrimSpace(*task) != "" {
		subject = "task:" + strings.TrimSpace(*task)
	}
	rawEvent := strings.TrimSpace(stripWakeField(*event))
	normalisedEvent := normaliseKey(rawEvent)
	recheck, err := ParseInstant(*recheckRaw, "--recheck")
	if err != nil {
		return err
	}
	session := strings.TrimSpace(*sessionFlag)
	if session == "" {
		session = strings.TrimSpace(os.Getenv("CLAUDE_CODE_SESSION_ID"))
	}
	if session == "" {
		return errors.New(ctx, "no session id — pass --session or set $CLAUDE_CODE_SESSION_ID; a watch "+
			"with no member can never be released and names no resume owner")
	}
	wake, err := parseRegisterWake(ctx, deps, *wakeRaw, *task, *vault)
	if err != nil {
		return err
	}
	var result *registerResult
	// The whole resolve → lookup → lock → register sequence runs under the
	// subject lock when a subject is given: the watch key is chosen before the
	// watch lock can be taken, so two registers of one subject could otherwise
	// both miss the existing watch and mint two records.
	register := func() error {
		key, resolveErr := deps.Store.Resolve(rawEvent)
		if resolveErr != nil {
			return resolveErr
		}
		// The caller may name the event by its slug (the keep-alive tick's re-park
		// does). Resolve maps a slug back to the stored event text; keep that text
		// rather than overwriting the record's event with the slug.
		eventText := normalisedEvent
		if key != normalisedEvent {
			eventText = key
		}
		// The record's stored Slug is its stable identity: the event text is
		// rewritten on every re-park, the slug never is. Carry the slug as the key
		// so the lock, the read and the write all name the same file even if a
		// concurrent re-park rewrites the event text while this call waits.
		if existing := deps.Store.Find(key); existing != nil && existing.Slug != "" {
			key = existing.Slug
		}
		reusing := false
		if subject != "" {
			// An exact event-key match keeps the join path. Only a NEW event text —
			// the re-park case, where the new defer instant is embedded in the text —
			// reuses the subject's watch in place.
			if _, readErr := deps.Store.Read(ctx, key); readErr != nil {
				var missing WatchMissingError
				if errors.As(readErr, &missing) {
					if match := deps.Store.FindBySubject(subject); match != nil && match.Slug != "" {
						key = match.Slug
						reusing = true
					}
				}
			}
		}
		return deps.Store.WithLock(ctx, key, func() error {
			var registerErr error
			result, registerErr = registerLocked(
				ctx, deps, key, eventText, subject, recheck, session, *task, *vault, *action, *repark || reusing, wake)
			return registerErr
		})
	}
	if lockErr := deps.Store.WithSubjectLock(ctx, subject, register); lockErr != nil {
		return lockErr
	}
	printRegistered(deps, stdout, result)
	return nil
}

// parseRegisterWake reads `--wake-on`, or returns nil when it was not given.
func parseRegisterWake(ctx context.Context, deps *Deps, raw string, task string, vault string) (*WakeOn, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	if strings.TrimSpace(task) == "" {
		return nil, errors.New(ctx, "--wake-on needs --task — an event wake resumes a task, and this watch would name none")
	}
	wake, err := ParseWakeOn(ctx, raw)
	if err != nil {
		return nil, err
	}
	if wake.Kind == WakeKindTask {
		if err := resolveWakeTask(ctx, deps.VaultCLI, wake, task, vault); err != nil {
			return nil, err
		}
	}
	return wake, nil
}

// registerResult is what `register` reports: the record, whether this call
// created it, and the peers a re-park moved.
type registerResult struct {
	record  *Watch
	created bool
	moved   []string
	// notMoved names the peers whose page does not follow an earlier re-check.
	notMoved []string
}

func registerLocked(
	ctx context.Context,
	deps *Deps,
	key string,
	event string,
	subject string,
	recheck time.Time,
	session string,
	task string,
	vault string,
	action string,
	repark bool,
	wake *WakeOn,
) (*registerResult, error) {
	record, err := deps.Store.Read(ctx, key)
	var missing WatchMissingError
	if err != nil && !errors.As(err, &missing) {
		// An UNREADABLE record is not an absent one: it may hold live
		// memberships, and replacing it would silently unpark every session it
		// carried.
		return nil, err
	}
	created := record == nil
	reparked := false
	previousEvent, previousRecheck := "", ""
	if created {
		record = &Watch{
			Event:       event,
			Slug:        mustSlug(key),
			RecheckAt:   Iso(recheck),
			CreatedAt:   Iso(deps.Now()),
			Sessions:    []string{},
			Tasks:       map[string]string{},
			ReparkCount: 0,
			Subject:     subject,
		}
	} else {
		previousEvent, previousRecheck = record.Event, record.RecheckAt
		held := heldInstant(record.RecheckAt)
		// A RE-PARK (the --repark flag, or a subject-matched reuse carrying a new
		// event text) reuses the record in place — same slug and created_at — with
		// the new event text and recheck instant; members and tasks are kept and
		// moved to the new instant by advanceMembers. A plain join against the
		// same event text is NOT a re-park, even when the watch is already due: it
		// must not move the instant (a peer could delay an already-due member),
		// rewrite the event text, or overwrite the subject.
		reparked = repark
		if reparked || held == nil || recheck.Before(*held) {
			// A later re-check never shortens a watch another session is already
			// parked on — the earliest wake wins, so joining cannot delay a peer. A
			// RE-PARK sets the instant unconditionally: the event has not fired, the
			// old instant is in the past, and keeping it would leave the watch due so
			// `due` re-fired it every round.
			record.RecheckAt = Iso(recheck)
		}
		if reparked {
			record.Event = event
			if subject != "" {
				record.Subject = subject
			}
		}
	}
	if err := applyWakeOn(ctx, record, wake, previousEvent, session, task, deps.Now()); err != nil {
		return nil, err
	}
	if !containsString(record.Sessions, session) {
		record.Sessions = append(record.Sessions, session)
	}
	if task != "" {
		if record.Tasks == nil {
			record.Tasks = map[string]string{}
		}
		record.Tasks[session] = task
	}
	if reparked {
		record.ReparkCount++
	}
	if _, err := deps.Store.Write(ctx, key, record); err != nil {
		return nil, err
	}
	if task != "" {
		if err := writeTaskKey(ctx, deps.VaultCLI, task, record, event, previousEvent, vault, action, deps.Now()); err != nil {
			return nil, err
		}
	}
	result := &registerResult{record: record, created: created}
	if reparked {
		moved, moveErr := advanceMembers(ctx, deps.VaultCLI, record, event, previousEvent, record.RecheckAt, vault, task, action, deps.Now())
		if moveErr != nil {
			result.moved = moved
			return result, moveErr
		}
		result.moved = moved
	} else if !created && record.WakeOn != nil && record.RecheckAt != previousRecheck {
		result.moved, result.notMoved = followEarlierRecheck(ctx, deps, record, previousRecheck, vault, task)
	}
	return result, nil
}

func printRegistered(deps *Deps, stdout io.Writer, result *registerResult) {
	record := result.record
	state := "joined"
	if result.created {
		state = "created"
	}
	path, _ := deps.Store.Path(record.Slug)
	fmt.Fprintln(stdout, state+" "+record.Slug)
	fmt.Fprintln(stdout, "watch: "+path)
	fmt.Fprintln(stdout, "recheck: "+record.RecheckAt)
	fmt.Fprintf(stdout, "sessions: %d (%s)\n", len(record.Sessions), shortMembers(record.Sessions))
	if len(result.moved) > 0 {
		fmt.Fprintln(stdout, "advanced: "+strings.Join(result.moved, ", "))
	}
	if len(result.notMoved) > 0 {
		fmt.Fprintln(stdout, "not advanced: "+strings.Join(result.notMoved, "; "))
	}
	printWake(stdout, record)
}

// printWake reports what, besides the clock, ends the wait.
//
// The hint never becomes an inference: "PR merged, then a 24 h window" names a
// pull request and must not wake at the merge.
func printWake(stdout io.Writer, record *Watch) {
	switch {
	case record.WakeOn != nil && record.FiredAt != "":
		fmt.Fprintf(stdout, "wake-on: NOT ARMED — %s already fired (%s), only the clock wakes this park; "+
			"to wait for it again, register with --wake-on\n", record.WakeOn.Spec(), record.FiredEvent)
	case record.WakeOn != nil && record.FiredEvent != "":
		fmt.Fprintf(stdout, "wake-on: %s (already woke for %s — that occurrence does not wake it again)\n",
			record.WakeOn.Spec(), record.FiredEvent)
	case record.WakeOn != nil:
		fmt.Fprintln(stdout, "wake-on: "+record.WakeOn.Spec())
	case namesPRPattern.MatchString(record.Event):
		fmt.Fprintln(stdout, "hint: the event names a pull request but no --wake-on was given, so only the "+
			"clock wakes this park. When the pull request is the whole wait, register again with "+
			"--wake-on pr:owner/repo#N:<reviewed|merged|closed|conflicting>")
	}
}

func cmdList(ctx context.Context, deps *Deps, argv []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print JSON")
	if err := flags.Parse(argv); err != nil {
		return errors.Wrap(ctx, err, "parse list flags")
	}
	records, corrupt := deps.Store.All()
	reportCorrupt(stdout, corrupt)
	if *asJSON {
		encoded, err := encodeJSON(watchMaps(records))
		if err != nil {
			return errors.Wrap(ctx, err, "encode watches")
		}
		fmt.Fprintln(stdout, string(encoded))
		return nil
	}
	if len(records) == 0 {
		fmt.Fprintln(stdout, "no park watches")
		return nil
	}
	for _, record := range records {
		fmt.Fprintln(stdout, describe(record))
	}
	return nil
}

func cmdDue(ctx context.Context, deps *Deps, argv []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("due", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print JSON")
	if err := flags.Parse(argv); err != nil {
		return errors.Wrap(ctx, err, "parse due flags")
	}
	clockNow := deps.Now()
	// The store is read BEFORE any verdict, because "nothing due" is a claim about
	// a store that was read, and an unreadable store cannot make it.
	state, reason := deps.Store.State()
	if state == StoreUnreadable {
		if *asJSON {
			encoded, _ := encodeJSON(map[string]any{"store": state, "reason": reason, "due": []any{}})
			fmt.Fprintln(stdout, string(encoded))
		} else {
			fmt.Fprintf(stdout, "UNREADABLE store=%s reason=%s — the store is there but could not be "+
				"read, so no claim about what is parked can be made and no parked row may be "+
				"recorded abandoned on it\n", deps.Store.Dir, reason)
		}
		return &storeUnreadableError{reason: reason}
	}
	records, corrupt := deps.Store.All()
	reportCorrupt(stdout, corrupt)
	due := dueWatches(ctx, deps, records, clockNow)
	if *asJSON {
		encoded, err := encodeJSON(map[string]any{"store": state, "reason": reason, "due": dueMaps(due)})
		if err != nil {
			return errors.Wrap(ctx, err, "encode due watches")
		}
		fmt.Fprintln(stdout, string(encoded))
		return nil
	}
	if len(due) == 0 {
		fmt.Fprintf(stdout, "no park watches due at %s store=%s\n", Iso(clockNow), state)
		return nil
	}
	for _, watch := range due {
		fmt.Fprintln(stdout, describeDue(watch))
	}
	return nil
}

func cmdRelease(ctx context.Context, deps *Deps, argv []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("release", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	event := flags.String("event", "", "event key")
	session := flags.String("session", "", "session id")
	if err := flags.Parse(argv); err != nil {
		return errors.Wrap(ctx, err, "parse release flags")
	}
	key, err := deps.Store.Resolve(*event)
	if err != nil {
		return err
	}
	member := strings.TrimSpace(*session)
	var kept int
	var slug string
	lockErr := deps.Store.WithLock(ctx, key, func() error {
		record, readErr := deps.Store.Read(ctx, key)
		if readErr != nil {
			return readErr
		}
		slug = record.Slug
		// A session that was never a member is reported, never "released": a typo
		// in the session id must not read as a completed release.
		if !containsString(record.Sessions, member) {
			return errors.New(ctx, truncate(member)+" is not a member of watch '"+record.Slug+"' "+
				"(members: "+shortMembers(record.Sessions)+")")
		}
		remaining := make([]string, 0, len(record.Sessions))
		for _, existing := range record.Sessions {
			if existing != member {
				remaining = append(remaining, existing)
			}
		}
		releasedTask := record.Tasks[member]
		record.Sessions = remaining
		delete(record.Tasks, member)
		if record.WakeOn != nil && record.Subject == "task:"+releasedTask && !parksTask(record, releasedTask) {
			// The watch stays with peers on other tasks. Keeping this subject would
			// route the released task's next register straight back to it; a peer
			// still on the task keeps it so the one-watch-per-subject rule holds.
			record.Subject = ""
		}
		if len(remaining) == 0 {
			return deps.Store.Remove(ctx, key)
		}
		kept = len(remaining)
		_, writeErr := deps.Store.Write(ctx, key, record)
		return writeErr
	})
	if lockErr != nil {
		return lockErr
	}
	if kept == 0 {
		fmt.Fprintf(stdout, "released %s — watch %s removed (no sessions left)\n", truncate(member), slug)
		return nil
	}
	fmt.Fprintf(stdout, "released %s — watch %s keeps %d session(s)\n", truncate(member), slug, kept)
	return nil
}

// parksTask reports whether any remaining session of the watch parks task.
func parksTask(record *Watch, task string) bool {
	for _, session := range record.Sessions {
		if record.Tasks[session] == task {
			return true
		}
	}
	return false
}

type storeUnreadableError struct{ reason string }

func (s *storeUnreadableError) Error() string { return "store unreadable: " + s.reason }

func dueWatches(ctx context.Context, deps *Deps, records []*Watch, now time.Time) []*DueWatch {
	due := make([]*DueWatch, 0, len(records))
	for _, record := range records {
		when, err := ParseInstant(record.RecheckAt, "recheck_at")
		if err != nil {
			continue
		}
		if when.After(now) {
			continue
		}
		watch := &DueWatch{Watch: *record, Live: map[string]string{}}
		for _, member := range record.Sessions {
			watch.Live[member] = deps.Liveness(ctx, member)
		}
		due = append(due, watch)
	}
	sort.Slice(due, func(i, j int) bool { return due[i].Slug < due[j].Slug })
	return due
}

func describe(record *Watch) string {
	return record.Slug + " · event: " + record.Event + " · recheck: " + record.RecheckAt +
		" · sessions: " + memberCount(record.Sessions)
}

func describeDue(watch *DueWatch) string {
	members := watch.Sessions
	tasks := watch.Tasks
	var resume string
	if len(members) == 0 {
		// A third shape, named so it cannot be mistaken for either of the other
		// two: the watch carries no member at all.
		resume = "none recorded live=none"
	} else {
		named := make([]string, 0, len(members))
		for _, member := range members {
			live := watch.Live[member]
			if task := tasks[member]; task != "" {
				named = append(named, task+" ["+member+"] live="+live)
				continue
			}
			named = append(named, member+" live="+live)
		}
		resume = strings.Join(named, ", ")
	}
	return watch.Slug + " · event: " + watch.Event + " · due since " + watch.RecheckAt +
		" · re-parks: " + itoa(watch.ReparkCount) + " · resume: " + resume
}

func reportCorrupt(stdout io.Writer, corrupt []string) {
	for _, name := range corrupt {
		fmt.Fprintln(stdout, "CORRUPT "+name+" — unreadable watch; memberships inside are invisible "+
			"until it is repaired")
	}
}

func memberCount(members []string) string {
	short := make([]string, 0, len(members))
	for _, member := range members {
		short = append(short, truncate(member))
	}
	joined := strings.Join(short, ", ")
	if joined == "" {
		joined = "none"
	}
	return itoa(len(members)) + " (" + joined + ")"
}

func shortMembers(members []string) string {
	if len(members) == 0 {
		return "none"
	}
	short := make([]string, 0, len(members))
	for _, member := range members {
		short = append(short, truncate(member))
	}
	return strings.Join(short, ", ")
}

func heldInstant(raw string) *time.Time {
	parsed, err := ParseInstant(raw, "recheck_at")
	if err != nil {
		return nil
	}
	return &parsed
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func mustSlug(key string) string {
	slug, err := Slugify(key)
	if err != nil {
		return ""
	}
	return slug
}

// shortIDLen is how much of a session id a human-readable line shows.
const shortIDLen = 8

func truncate(value string) string {
	if len(value) <= shortIDLen {
		return value
	}
	return value[:shortIDLen]
}

func itoa(n int) string { return fmt.Sprintf("%d", n) }

// encodeJSON renders a payload the way the Python's
// `json.dumps(..., indent=2, sort_keys=True)` does.
//
// ⚠️ Maps, not structs: Go marshals a struct in declaration order and a map in
// key order, and only the map order matches the oracle. The parity fixtures
// compare bytes, so the ordering is load-bearing rather than cosmetic.
func encodeJSON(payload any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	// ⚠️ Python's `json.dumps` escapes neither `<`/`>`/`&` (Go's default does) nor
	// leaves non-ASCII bare (Python escapes it to `\uXXXX`, Go does not). Both
	// divergences were measured against the live store on 2026-12-12: 58 due
	// records, identical except every em dash in an event name.
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	encoded := bytes.TrimRight(buffer.Bytes(), "\n")
	return escapeNonASCII(encoded), nil
}

// escapeNonASCII renders every rune outside ASCII as `\uXXXX`, which is what
// Python's `json.dumps` does by default (`ensure_ascii=True`). A rune above the
// BMP becomes a surrogate pair, matching Python.
func escapeNonASCII(encoded []byte) []byte {
	if isASCII(encoded) {
		return encoded
	}
	var out bytes.Buffer
	out.Grow(len(encoded))
	for _, r := range string(encoded) {
		switch {
		case r < 0x80:
			// #nosec G115 -- the case guard is `r < 0x80`, so the conversion cannot truncate.
			out.WriteByte(byte(r))
		case r > 0xFFFF:
			high, low := utf16.EncodeRune(r)
			writeUnicodeEscape(&out, high)
			writeUnicodeEscape(&out, low)
		default:
			writeUnicodeEscape(&out, r)
		}
	}
	return out.Bytes()
}

func isASCII(encoded []byte) bool {
	for _, b := range encoded {
		if b >= 0x80 {
			return false
		}
	}
	return true
}

func writeUnicodeEscape(out *bytes.Buffer, r rune) {
	const hexDigits = "0123456789abcdef"
	out.WriteString(`\u`)
	out.WriteByte(hexDigits[(r>>12)&0xf])
	out.WriteByte(hexDigits[(r>>8)&0xf])
	out.WriteByte(hexDigits[(r>>4)&0xf])
	out.WriteByte(hexDigits[r&0xf])
}

func watchMaps(records []*Watch) []map[string]any {
	encoded := make([]map[string]any, 0, len(records))
	for _, record := range records {
		encoded = append(encoded, watchMap(record))
	}
	return encoded
}

func dueMaps(due []*DueWatch) []map[string]any {
	encoded := make([]map[string]any, 0, len(due))
	for _, watch := range due {
		payload := watchMap(&watch.Watch)
		payload["live"] = watch.Live
		encoded = append(encoded, payload)
	}
	return encoded
}

func watchMap(record *Watch) map[string]any {
	sessions := record.Sessions
	if sessions == nil {
		sessions = []string{}
	}
	tasks := record.Tasks
	if tasks == nil {
		tasks = map[string]string{}
	}
	payload := map[string]any{
		"event":        record.Event,
		"slug":         record.Slug,
		"recheck_at":   record.RecheckAt,
		"created_at":   record.CreatedAt,
		"sessions":     sessions,
		"tasks":        tasks,
		"repark_count": record.ReparkCount,
	}
	// Omitted when empty so the captured Python oracle fixtures — whose records
	// carry no subject — stay byte-identical.
	if record.Subject != "" {
		payload["subject"] = record.Subject
	}
	if record.WakeOn != nil {
		payload["wake_on"] = record.WakeOn
	}
	if record.FiredAt != "" {
		payload["fired_at"] = record.FiredAt
	}
	if record.FiredEvent != "" {
		payload["fired_event"] = record.FiredEvent
	}
	return payload
}

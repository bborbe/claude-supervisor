// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// budget is the delegate's brake: exit 14 once the round's time bound is spent.
func (r *Runner) budget(ctx context.Context, topic, branch string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	started := roundStarted(r.readReceipt(s))
	if started == nil {
		fmt.Fprintf(r.Err, "no round in progress for %s — run --start first\n", s)
		return 2, nil
	}
	_, limit, basis := r.window(ctx, s, r.epoch())
	elapsed := r.epoch() - *started
	left := limit - elapsed
	if limit == 0 {
		left = -elapsed
	}
	if left > 0 {
		fmt.Fprintf(r.Out, "budget left %ds (round started %ds ago, limit %ds %s)\n",
			int(left), int(elapsed), ceilInt(limit), basis)
		return 0, nil
	}
	fmt.Fprintf(r.Out, "%s — budget spent: round started %ds ago, limit %ds %s. "+
		"Hand back NOW: dispatch no further leg, mark every leg not yet returned "+
		"`not-run`, and put each reason on the payload\n",
		Sentinel, int(elapsed), ceilInt(limit), basis)
	return ExitBudgetSpent, nil
}

// inFlightLine is the pinned ABSORBED line.
func (r *Runner) inFlightLine(topic string, d map[string]any, started *float64, s string) string {
	return fmt.Sprintf("ABSORBED  %s  in flight: %s  re-armed %ds",
		topic, r.legInFlight(d, started), r.rearmSeconds(s))
}

// legInFlight returns the leg the round is waiting on.
func (r *Runner) legInFlight(d map[string]any, started *float64) string {
	fields := asMap(d["fields"])
	if fields == nil {
		fields = map[string]any{}
	}
	recorded := fields["digest"]
	if text := asString(recorded); text != "" {
		if _, err := os.Stat(text); err == nil {
			return "drive leg"
		}
	}
	if !truthy(recorded) {
		guessed := r.legPayloadReadPath(started, "digest")
		if guessed != "" {
			if _, err := os.Stat(guessed); err == nil {
				return "drive leg"
			}
		}
	}
	return "sweep reader"
}

// roundLapsed reports whether the open round is older than its own limit.
func (r *Runner) roundLapsed(ctx context.Context, s string, started *float64) bool {
	_, limit, _ := r.window(ctx, s, r.epoch())
	return limit != 0 && (r.epoch()-*started) > limit
}

// start begins a round.
func (r *Runner) start(ctx context.Context, topic, branch string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	previous := r.readReceipt(s)
	started := roundStarted(previous)
	if branch == "fleet" && started != nil && !truthy(previous["round_ended_at"]) &&
		!truthy(previous["forced_finish"]) && !r.handbackPresent(started) {
		fmt.Fprintln(r.Out, r.inFlightLine(topic, previous, started, s))
		if r.roundLapsed(ctx, s, started) {
			fmt.Fprintf(r.Out, "LAPSED  %s  round open %ds, past its limit, no hand-back — "+
				"if the delegate's turn is GONE close it with --finish --subject \"%s\" "+
				"--branch fleet --force --reason \"<why>\"; if it may still be running, "+
				"keep absorbing and raise it to the operator\n",
				topic, int(r.epoch()-*started), topic)
		}
		return ExitInFlight, nil
	}
	previousEnd := r.previousEnd(previous, started, branch, s)
	roundStartedAt := r.epoch()
	d := map[string]any{
		"topic":            topic,
		"round_started_at": roundStartedAt,
		"fields":           map[string]any{},
	}
	if previousEnd != nil {
		d["window_started_at"] = *previousEnd
	}
	if truthy(previous["round_ended_at"]) && started != nil {
		d["previous_round_started_at"] = *started
		d["previous_round_ended_at"] = previous["round_ended_at"]
	} else if started != nil && branch == "fleet" && r.handbackPresent(started) {
		d["previous_round_started_at"] = *started
		if modified, ok := mtime(r.handbackReadPath(started)); ok {
			d["previous_round_ended_at"] = modified
		}
	} else if started != nil {
		d["previous_round_started_at"] = *started
		if previousEnd != nil {
			d["previous_round_ended_at"] = *previousEnd
		}
	}
	if err := r.writeReceipt(s, d); err != nil {
		return 1, err
	}
	fmt.Fprintf(r.Out, "started %s round=%s\n", s, handbackStem(floatPtr(roundStartedAt)))
	return 0, nil
}

// previousEnd resolves the previous round's end before this write replaces it.
func (r *Runner) previousEnd(previous map[string]any, started *float64, branch, s string) *float64 {
	if value, ok := asFloat(previous["round_ended_at"]); ok {
		return &value
	}
	if started == nil {
		return nil
	}
	if branch == "fleet" && r.handbackPresent(started) {
		if modified, ok := mtime(r.handbackReadPath(started)); ok {
			return &modified
		}
		return nil
	}
	if modified, ok := mtime(r.path(s)); ok {
		return &modified
	}
	return nil
}

// floatPtr returns a pointer to value.
func floatPtr(value float64) *float64 {
	return &value
}

// finish closes the round: stamp round_ended_at on the receipt.
func (r *Runner) finish(ctx context.Context, topic, branch string, force bool, reason string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	d := r.readReceipt(s)
	started := roundStarted(d)
	if started == nil {
		fmt.Fprintf(r.Err, "no round in progress for %s — run --start first\n", s)
		return 2, nil
	}
	if truthy(d["round_ended_at"]) {
		fmt.Fprintf(r.Err, "round already closed for %s — round_ended_at is set; a close is "+
			"recorded once. Run --start to open the next round.\n", s)
		return 2, nil
	}
	if force {
		if stripSpace(reason) == "" {
			fmt.Fprintln(r.Err, "--force needs --reason: a forced close is recorded on the receipt")
			return 2, nil
		}
		d["forced_finish"] = map[string]any{"at": r.epoch(), "reason": stripSpace(reason)}
		fmt.Fprintf(r.Err, "%s — forced close: %s\n", Sentinel, stripSpace(reason))
	} else if !r.handbackPresent(started) && branch == "fleet" {
		fmt.Fprintf(r.Err, "%s — refused: hand-back — no %s; the delegate has not returned, so "+
			"this round is in flight, not over. Close a round whose delegate is GONE with "+
			"--finish --subject \"%s\" --branch fleet --force --reason \"<why>\"\n",
			Sentinel, r.handbackPath(started), topic)
		return ExitInFlight, nil
	}
	d["round_ended_at"] = r.epoch()
	if err := r.writeReceipt(s, d); err != nil {
		return 1, err
	}
	fmt.Fprintf(r.Out, "finished %s\n", s)
	return 0, nil
}

// handback writes a round's hand-back file.
func (r *Runner) handback(
	ctx context.Context, topic, branch, text string, roundID *string,
) (int, error) {
	if roundID == nil {
		fmt.Fprintln(r.Err, "--handback needs --round: the delegate's own round id from <inputs>")
		return 2, nil
	}
	started, err := strconv.ParseFloat(strings.TrimSpace(*roundID), 64)
	if err != nil {
		fmt.Fprintf(r.Err, "--round must be the numeric round id, got %s\n", pyRepr(*roundID))
		return 2, nil
	}
	_ = topic
	_ = branch
	startedPtr := &started
	p := r.handbackPath(startedPtr)
	prior := r.roundEndFromHandback(startedPtr)
	end := r.epoch()
	if prior != nil {
		end = *prior
	}
	body := fmt.Sprintf("ended_at=%.6f\n", end) + text
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if err := r.writeAtomicAt(p, body); err != nil {
		fmt.Fprintf(r.Err, "cannot write the hand-back at %s: %s\n", p, pyOSError(err, p))
		return 2, nil
	}
	fmt.Fprintln(r.Out, p)
	return 0, nil
}

// record records a step's artifact.
func (r *Runner) record(ctx context.Context, topic, branch, step, artifact string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	d := r.readReceipt(s)
	if !truthy(d["round_started_at"]) {
		fmt.Fprintf(r.Err, "no round in progress for %s — run --start first\n", s)
		return 2, nil
	}
	fields := asMap(d["fields"])
	if fields == nil {
		fields = map[string]any{}
		d["fields"] = fields
	}
	fields[step] = artifact
	if err := r.writeReceipt(s, d); err != nil {
		return 1, err
	}
	complete := true
	for _, owed := range stepsFor(branch, "goal") {
		if !truthy(fields[owed]) {
			complete = false
			break
		}
	}
	if complete {
		if err := r.recordDuration(ctx, s, d); err != nil {
			fmt.Fprintf(r.Err, "duration not recorded for %s: %s\n",
				s, pyOSError(err, r.durationsPath(s)))
		}
	}
	fmt.Fprintf(r.Out, "recorded %s %s\n", s, step)
	return 0, nil
}

// recordSweepSeconds records the sweep leg's wall clock on the receipt.
func (r *Runner) recordSweepSeconds(
	ctx context.Context, topic, branch, seconds string,
) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	d := r.readReceipt(s)
	if !truthy(d["round_started_at"]) {
		fmt.Fprintf(r.Err, "no round in progress for %s — run --start first\n", s)
		return 2, nil
	}
	value, parseErr := strconv.ParseFloat(strings.TrimSpace(seconds), 64)
	if parseErr != nil {
		fmt.Fprintf(r.Err, "--sweep-seconds must be a number, got %s\n", pyRepr(seconds))
		return 2, nil
	}
	if math.IsInf(value, 0) || math.IsNaN(value) || value < 0 {
		fmt.Fprintf(r.Err, "--sweep-seconds must be a finite non-negative number, got %s\n",
			pyRepr(seconds))
		return 2, nil
	}
	d["sweep_seconds"] = value
	if err := r.writeReceipt(s, d); err != nil {
		return 1, err
	}
	fmt.Fprintf(r.Out, "sweep_seconds=%d %s\n", int(value), s)
	return 0, nil
}

// recordDuration appends this round's duration to the ring.
func (r *Runner) recordDuration(ctx context.Context, s string, d map[string]any) error {
	started, ok := asFloat(d["round_started_at"])
	if !ok {
		return nil
	}
	end := roundEnd(d, started)
	if end == nil {
		return nil
	}
	seconds := int(math.Max(*end-started, 0))
	ring := r.readDurations(s)
	for _, entry := range ring {
		if math.Abs(float64((entry[0]-entry[1]))-started) <= 1 {
			return nil
		}
	}
	ring = append(ring, [2]int{int(*end), seconds})
	if len(ring) > 12 {
		ring = ring[len(ring)-12:]
	}
	var builder strings.Builder
	for _, entry := range ring {
		fmt.Fprintf(&builder, "%d %d\n", entry[0], entry[1])
	}
	return r.writeAtomic(r.durationsPath(s), builder.String())
}

// recordVerdict appends one keep-alive verdict the round owes an outcome for.
func (r *Runner) recordVerdict(
	ctx context.Context, topic, goal, vault, verdict, session string,
) (int, error) {
	if !contains([]string{"resume", "restart"}, verdict) {
		fmt.Fprintf(r.Err, "verdict must be one of ('resume', 'restart'), got %s\n", pyRepr(verdict))
		return 2, nil
	}
	if session == "" {
		fmt.Fprintln(r.Err, "--record-verdict needs the verdict's --session id")
		return 2, nil
	}
	s, err := slug(ctx, topic, "")
	if err != nil {
		return 1, err
	}
	d := r.readReceipt(s)
	if !truthy(d["round_started_at"]) {
		fmt.Fprintf(r.Err, "no round in progress for %s — run --start first\n", s)
		return 2, nil
	}
	entries := asSlice(d["keepalive"])
	if entries == nil {
		entries = []any{}
	}
	for _, raw := range entries {
		entry := asMap(raw)
		if entry == nil || truthy(entry["outcome"]) {
			continue
		}
		if baseSlug(asString(entry["goal"])) == baseSlug(goal) &&
			asString(entry["verdict"]) == verdict && asString(entry["session"]) == session {
			fmt.Fprintf(r.Out, "already owed %s keepalive %s %s\n", s, goal, verdict)
			return 0, nil
		}
	}
	entries = append(entries, map[string]any{
		"goal":    goal,
		"vault":   vault,
		"verdict": verdict,
		"session": session,
		"read_at": r.epoch(),
		"outcome": "",
	})
	d["keepalive"] = entries
	if err := r.writeReceipt(s, d); err != nil {
		return 1, err
	}
	fmt.Fprintf(r.Out, "recorded %s keepalive %s %s\n", s, goal, verdict)
	return 0, nil
}

// refusalTokens returns the valid refusal tokens for a verdict.
var refusalTokens = map[string][]string{
	"resume": {"waiting-approval", "cannot-tell", "start-rate", "launcher-refused"},
	"restart": {
		"unknown-session-id", "ambiguous-pid", "headless-target", "held-session",
		"hold-unreadable", "role-undetermined", "stale-load-path",
		"environment-fault", "dirty-worktree",
	},
}

// deferTokens returns the valid deferral tokens for a verdict.
var deferTokens = map[string][]string{
	"resume":  {},
	"restart": {"busy-target"},
}

// outcomeValid reports whether outcome is `executed` or a token the verdict's own
// command emits.
func outcomeValid(outcome, verdict string) bool {
	if outcome == "executed" {
		return true
	}
	kind, token, _ := strings.Cut(outcome, ":")
	if kind == "refused" {
		return contains(refusalTokens[verdict], token)
	}
	if kind == "deferred" {
		return contains(deferTokens[verdict], token)
	}
	return false
}

// recordOutcome accounts for the newest open verdict on goal.
func (r *Runner) recordOutcome(
	ctx context.Context, topic, goal, outcome, verdict string,
) (int, error) {
	s, err := slug(ctx, topic, "")
	if err != nil {
		return 1, err
	}
	d := r.readReceipt(s)
	if !truthy(d["round_started_at"]) {
		fmt.Fprintf(r.Err, "no round in progress for %s — run --start first\n", s)
		return 2, nil
	}
	entries := asSlice(d["keepalive"])
	open := []map[string]any{}
	for _, raw := range entries {
		entry := asMap(raw)
		if entry == nil || truthy(entry["outcome"]) {
			continue
		}
		if baseSlug(asString(entry["goal"])) != baseSlug(goal) {
			continue
		}
		if verdict != "" && asString(entry["verdict"]) != verdict {
			continue
		}
		open = append(open, entry)
	}
	if len(open) == 0 {
		which := ""
		if verdict != "" {
			which = " `" + verdict + "`"
		}
		fmt.Fprintf(r.Err, "no open%s keep-alive verdict for %s on %s\n", which, pyRepr(goal), s)
		return 2, nil
	}
	entry := open[len(open)-1]
	actualVerdict := asString(entry["verdict"])
	if !outcomeValid(outcome, actualVerdict) {
		refusals := strings.Join(refusalTokens[actualVerdict], ", ")
		if refusals == "" {
			refusals = "none"
		}
		defers := strings.Join(deferTokens[actualVerdict], ", ")
		if defers == "" {
			defers = "none"
		}
		fmt.Fprintf(r.Err, "unknown outcome %s for a `%s` verdict: use `executed`, "+
			"`refused:<token>` (%s) or `deferred:<token>` (%s)\n",
			pyRepr(outcome), actualVerdict, refusals, defers)
		return 2, nil
	}
	entry["outcome"] = outcome
	if err := r.writeReceipt(s, d); err != nil {
		return 1, err
	}
	fmt.Fprintf(r.Out, "recorded %s keepalive %s %s\n", s, goal, outcome)
	return 0, nil
}

// gate records that the frozen-tree predicate suppressed step for this round.
func (r *Runner) gate(ctx context.Context, topic, branch, step string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	if err := os.MkdirAll(r.cfg.StateDir, 0o700); err != nil {
		return 1, err
	}
	file, err := os.OpenFile(r.gatedPath(s), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 1, err
	}
	_, writeErr := fmt.Fprintf(file, "%.3f %s\n", r.epoch(), step)
	closeErr := file.Close()
	if writeErr != nil {
		return 1, writeErr
	}
	if closeErr != nil {
		return 1, closeErr
	}
	fmt.Fprintf(r.Out, "gated %s: %s\n", s, step)
	return 0, nil
}

// gated prints the steps the frozen-tree predicate suppressed in this round, one
// per line. A topic round reads it at row 5 to learn the round's head verdict
// without re-running the predicate after the sweep's own `--save`.
func (r *Runner) gated(ctx context.Context, topic, branch string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	now := r.epoch()
	// The gate window is the round start to now: only the receipt's
	// round_started_at is needed, so the liveness probe the other readers run
	// is skipped.
	d := r.readReceipt(s)
	started, ok := asFloat(d["round_started_at"])
	if !ok || !truthy(d["round_started_at"]) {
		return 0, nil
	}
	for _, entry := range r.readGated(s) {
		ts := entry[0].(float64)
		if float64(int(started)) <= ts && ts <= now+1 {
			fmt.Fprintln(r.Out, entry[1].(string))
		}
	}
	return 0, nil
}

// debt prints the open debt and exits 12 while any step is unpaid.
func (r *Runner) debt(
	ctx context.Context, topic, branch string, only []string, session string,
) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	now := r.epoch()
	started, limit, _ := r.window(ctx, s, now)
	d := r.readReceipt(s)
	var steps []string
	if started != nil && (now-*started) <= limit {
		skipped, _ := r.skips(ctx, s, branch, d, *started, limit, now, "goal")
		steps = make([]string, 0, len(skipped))
		for _, pair := range skipped {
			steps = append(steps, pair.step)
		}
		if !r.writeDebtFor(ctx, s, branch, skipped) {
			return 2, nil
		}
	} else {
		loaded, loadErr := r.readDebt(ctx, s)
		if loadErr != nil {
			fmt.Fprintf(r.Err, "cannot read %s: %s\n", r.debtPath(s), pyOSError(loadErr, r.debtPath(s)))
			return 2, nil
		}
		steps = loaded
	}
	if len(only) > 0 {
		filtered := []string{}
		for _, step := range steps {
			if contains(only, step) {
				filtered = append(filtered, step)
			}
		}
		steps = filtered
	}
	for _, step := range steps {
		fmt.Fprintf(r.Out, "debt: %s\n", step)
	}
	if len(only) == 0 {
		r.printChatBlockDebt(branch, session, d)
	}
	if len(steps) > 0 {
		return ExitDebtOpen, nil
	}
	return 0, nil
}

// abandon pays one skipped step.
func (r *Runner) abandon(ctx context.Context, topic, branch, step string) (int, error) {
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	steps, err := r.readDebt(ctx, s)
	if err != nil {
		fmt.Fprintf(r.Err, "cannot read %s: %s\n", r.debtPath(s), pyOSError(err, r.debtPath(s)))
		return 2, nil
	}
	if !contains(steps, step) {
		fmt.Fprintf(r.Err, "no open debt for %s on %s\n", step, s)
		return 2, nil
	}
	remaining := []string{}
	for _, existing := range steps {
		if existing != step {
			remaining = append(remaining, existing)
		}
	}
	if err := r.writeDebt(ctx, s, remaining); err != nil {
		return 1, err
	}
	still, err := r.readDebt(ctx, s)
	if err != nil {
		fmt.Fprintf(r.Err, "cannot re-read %s: %s\n", r.debtPath(s), pyOSError(err, r.debtPath(s)))
		return 2, nil
	}
	if contains(still, step) {
		fmt.Fprintf(r.Err, "could not pay %s on %s: the debt file is unchanged\n", step, s)
		return 2, nil
	}
	if err := os.MkdirAll(r.cfg.StateDir, 0o700); err != nil {
		return 1, err
	}
	file, err := os.OpenFile(r.abandonedPath(s), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 1, err
	}
	_, writeErr := fmt.Fprintf(file, "%.3f %s\n", r.epoch(), step)
	closeErr := file.Close()
	if writeErr != nil {
		return 1, writeErr
	}
	if closeErr != nil {
		return 1, closeErr
	}
	fmt.Fprintf(r.Out, "abandoned %s %s\n", s, step)
	return 0, nil
}

// skipPair is one skipped/refused step and its reason.
type skipPair struct {
	step   string
	reason string
}

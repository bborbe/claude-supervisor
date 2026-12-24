// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// resumeRow is one keepalive resume stamp.
type resumeRow struct {
	stamp   float64
	session string
}

// sameSession reports whether recorded and seen are equal or one is an 8+-char
// prefix of the other.
func sameSession(recorded, seen string) bool {
	if recorded == "" || seen == "" {
		return false
	}
	if recorded == seen {
		return true
	}
	short, long := recorded, seen
	if len(short) > len(long) {
		short, long = long, short
	}
	return len(short) >= 8 && strings.HasPrefix(long, short)
}

// keepaliveResumeRows reads `claude-wrapper keepalive-resumes`.
func (r *Runner) keepaliveResumeRows(
	ctx context.Context, vault, goal, branch string,
) []resumeRow {
	args := []string{"keepalive-resumes", "--vault", vault, "--subject", goal, "--branch", branch}
	stdout, _, code, ran := r.runWrapper(ctx, args, "", 20*time.Second, nil)
	if !ran || code != 0 || strings.TrimSpace(stdout) == "" {
		return nil
	}
	decoded, err := decodeJSON(stdout)
	if err != nil {
		return nil
	}
	document := asMap(decoded)
	if document == nil {
		return nil
	}
	rows := []resumeRow{}
	for _, raw := range asSlice(document["sessions"]) {
		pair := asSlice(raw)
		if len(pair) != 2 {
			continue
		}
		stamp, stampOK := asFloat(pair[0])
		session, sessionOK := pair[1].(string)
		if stampOK && sessionOK {
			rows = append(rows, resumeRow{stamp: stamp, session: session})
		}
	}
	return rows
}

// resumeRecorded reports whether a --record-resume stamp for this goal AND the
// verdict's session lies in the round window.
func (r *Runner) resumeRecorded(
	ctx context.Context, vault, goal, session string, started, now float64,
) bool {
	if vault == "" {
		return false
	}
	for _, row := range r.keepaliveResumeRows(ctx, vault, goal, "goal") {
		if float64(int(started)) <= row.stamp && row.stamp <= now+1 && sameSession(session, row.session) {
			return true
		}
	}
	return false
}

// restartSpawned reports whether a session-registry record for session started
// inside the round window.
func (r *Runner) restartSpawned(session string, started, now float64) bool {
	if session == "" {
		return false
	}
	entries, err := os.ReadDir(r.cfg.SessionsDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		body, readErr := os.ReadFile(filepath.Join(r.cfg.SessionsDir, entry.Name()))
		if readErr != nil {
			continue
		}
		decoded, decodeErr := decodeJSON(string(body))
		if decodeErr != nil {
			continue
		}
		record := asMap(decoded)
		if record == nil {
			continue
		}
		if !sameSession(session, pyStrOrEmpty(record["sessionId"])) {
			continue
		}
		startedAt, ok := asFloat(record["startedAt"])
		if !ok {
			continue
		}
		ts := startedAt / 1000.0
		if float64(int(started)) <= ts && ts <= now+1 {
			return true
		}
	}
	return false
}

// pyStrOrEmpty renders `str(value or "")`.
func pyStrOrEmpty(value any) string {
	if !truthy(value) {
		return ""
	}
	return pyStr(value)
}

// keepaliveSkips returns one skip per verdict the round read and did not account for.
func (r *Runner) keepaliveSkips(
	ctx context.Context, d map[string]any, started, now float64,
) []skipPair {
	out := []skipPair{}
	entries := asSlice(d["keepalive"])
	if entries == nil {
		return out
	}
	for _, raw := range entries {
		entry := asMap(raw)
		if entry == nil {
			continue
		}
		goal := asString(entry["goal"])
		if goal == "" {
			goal = "?"
		}
		verdict := asString(entry["verdict"])
		if verdict == "" {
			verdict = "?"
		}
		outcome := asString(entry["outcome"])
		if outcome == "" {
			out = append(out, skipPair{
				step:   "keepalive",
				reason: fmt.Sprintf("%s: `%s` verdict has no outcome", goal, verdict),
			})
			continue
		}
		if !outcomeValid(outcome, verdict) {
			out = append(out, skipPair{
				step:   "keepalive",
				reason: fmt.Sprintf("%s: `%s` is not a known outcome for `%s`", goal, outcome, verdict),
			})
			continue
		}
		if outcome != "executed" {
			continue
		}
		var ok bool
		var proof string
		if verdict == "resume" {
			ok = r.resumeRecorded(ctx, asString(entry["vault"]), goal,
				asString(entry["session"]), started, now)
			proof = "no --record-resume stamp for its session"
		} else {
			ok = r.restartSpawned(asString(entry["session"]), started, now)
			proof = "no session-registry record for its session"
		}
		if !ok {
			out = append(out, skipPair{
				step: "keepalive",
				reason: fmt.Sprintf("%s: `%s` marked executed but %s inside the round window",
					goal, verdict, proof),
			})
		}
	}
	return out
}

// window returns (started_at, limit, basis) for the round in progress.
func (r *Runner) window(
	ctx context.Context, s string, now float64,
) (*float64, float64, string) {
	d := r.readReceipt(s)
	started, ok := asFloat(d["round_started_at"])
	if !ok || !truthy(d["round_started_at"]) {
		return nil, 0, "no receipt"
	}
	live := r.livenessSlug(s)
	view := r.livenessJSON(ctx, []string{"--slug", live}, "")
	if view == nil {
		view = map[string]any{}
	}
	slack := 180.0
	if value, has := asFloat(view["slack"]); has {
		slack = value
	}
	period := 0.0
	if truthy(view["period_ok"]) {
		if value, has := asFloat(view["period"]); has {
			period = value
		}
	}
	if period != 0 {
		basis := fmt.Sprintf("period=%ds(observed,1x+%s)", int(period), formatNumber(view["slack"]))
		if _, has := view["slack"]; !has {
			basis = fmt.Sprintf("period=%ds(observed,1x+180)", int(period))
		}
		return &started, period + slack, basis
	}
	interval := 900.0
	if body, err := os.ReadFile(r.livenessResolve(live, "cadence")); err == nil {
		if parsed, parseErr := strconv.Atoi(strings.TrimSpace(string(body))); parseErr == nil {
			interval = float64(parsed)
		}
	}
	slackText := "180"
	if _, has := view["slack"]; has {
		slackText = formatNumber(view["slack"])
	}
	return &started, interval + slack, fmt.Sprintf("period=%ds(reported,1x+%s)", int(interval), slackText)
}

// inWindow reports whether mtime was produced THIS round and not so long ago
// that the round itself lapsed.
func inWindow(mtime, started, now, limit float64, windowStart *float64) bool {
	lower := started <= mtime
	if windowStart != nil {
		lower = *windowStart < mtime
	}
	return lower && mtime <= now && (now-started) <= limit
}

// slack reads the liveness view's slack value, 180 by default.
func (r *Runner) slack(ctx context.Context, s string) float64 {
	view := r.livenessJSON(ctx, []string{"--slug", r.livenessSlug(s)}, "")
	if view == nil {
		return 180
	}
	if value, ok := asFloat(view["slack"]); ok {
		return value
	}
	return 180
}

// durationBudget returns the subject's own round-duration budget, or nil below
// the threshold.
func (r *Runner) durationBudget(
	ctx context.Context, s string, started *float64, slack *float64,
) *float64 {
	rounds := []int{}
	for _, entry := range r.dedupedRounds(s) {
		if started == nil || math.Abs(float64(entry[0])-*started) > 1 {
			rounds = append(rounds, entry[1])
		}
	}
	if len(rounds) < 4 {
		return nil
	}
	maxValue := rounds[0]
	for _, value := range rounds[1:] {
		if value > maxValue {
			maxValue = value
		}
	}
	slackValue := 0.0
	if slack != nil {
		slackValue = *slack
	} else {
		slackValue = r.slack(ctx, s)
	}
	result := float64(maxValue) + slackValue
	return &result
}

// latestMtime returns the latest artifact mtime recorded against the receipt.
func latestMtime(d map[string]any, ceiling *float64) *float64 {
	fields := asMap(d["fields"])
	if fields == nil {
		return nil
	}
	var latest *float64
	for _, raw := range fields {
		artifact := asString(raw)
		if artifact == "" {
			continue
		}
		modified, ok := mtime(artifact)
		if !ok {
			continue
		}
		if ceiling != nil && modified > *ceiling {
			continue
		}
		if latest == nil || modified > *latest {
			value := modified
			latest = &value
		}
	}
	return latest
}

// roundEnd returns the round's own end, never below started.
func roundEnd(d map[string]any, started float64) *float64 {
	latest := latestMtime(d, nil)
	if latest == nil {
		return nil
	}
	value := math.Max(*latest, started)
	return &value
}

// roundEndWithin returns the latest artifact mtime at or before ceiling.
func roundEndWithin(d map[string]any, started float64, ceiling *float64) *float64 {
	latest := latestMtime(d, ceiling)
	if latest == nil {
		return nil
	}
	value := math.Max(*latest, started)
	return &value
}

// overBudget prints the verdict and returns true when the round ran past its own
// duration budget.
func (r *Runner) overBudget(
	ctx context.Context, s string, d map[string]any, started, limit float64,
) bool {
	slackValue := r.slack(ctx, s)
	budgetSeconds := r.durationBudget(ctx, s, &started, &slackValue)
	if budgetSeconds == nil {
		return false
	}
	ceiling := started + limit
	durationEnd := roundEndWithin(d, started, &ceiling)
	if durationEnd == nil {
		return false
	}
	ran := *durationEnd - started
	if ran <= *budgetSeconds {
		return false
	}
	earlier := 0
	for _, entry := range r.dedupedRounds(s) {
		if math.Abs(float64(entry[0])-started) > 1 {
			earlier++
		}
	}
	fmt.Fprintf(r.Out, "%s — ran %ds, duration budget %ds (longest of %d earlier rounds + %ds); "+
		"the round ran longer than this subject ever runs\n",
		OverBudgetSentinel, int(ran), ceilInt(*budgetSeconds), earlier, int(slackValue))
	return true
}

// noArtifact prints the verdict and returns true when a round ran past its
// budget and recorded no sweep.
func (r *Runner) noArtifact(
	ctx context.Context, s string, d map[string]any, started, now float64, branch, tier string,
) bool {
	if !contains(stepsFor(branch, tier), "sweep") {
		return false
	}
	budgetSeconds := r.durationBudget(ctx, s, &started, nil)
	if budgetSeconds == nil {
		return false
	}
	fields := asMap(d["fields"])
	if len(fields) == 0 || truthy(fields["sweep"]) {
		return false
	}
	elapsed := math.Max(now-started, 0.0)
	if elapsed <= *budgetSeconds {
		return false
	}
	fmt.Fprintf(r.Out, "%s — ran %ds, duration budget %ds; no sweep artifact recorded — "+
		"the round ran past its budget and produced nothing\n",
		NoArtifactSentinel, int(elapsed), ceilInt(*budgetSeconds))
	return true
}

// skips returns (skipped, refused) for the round in progress.
func (r *Runner) skips(
	ctx context.Context, s, branch string, d map[string]any,
	started, limit, now float64, tier string,
) ([]skipPair, []skipPair) {
	abandoned := map[string]bool{}
	for _, entry := range r.readAbandoned(s) {
		ts := entry[0].(float64)
		if float64(int(started)) <= ts && ts <= now+1 {
			abandoned[entry[1].(string)] = true
		}
	}
	gated := map[string]bool{}
	for _, entry := range r.readGated(s) {
		ts := entry[0].(float64)
		if float64(int(started)) <= ts && ts <= now+1 {
			gated[entry[1].(string)] = true
		}
	}
	var windowStart *float64
	if value, ok := asFloat(d["window_started_at"]); ok && !math.IsInf(value, 0) && !math.IsNaN(value) {
		windowStart = &value
	}
	fields := asMap(d["fields"])
	if fields == nil {
		fields = map[string]any{}
	}
	skipped := []skipPair{}
	refused := []skipPair{}
	for _, step := range stepsFor(branch, tier) {
		if abandoned[step] || gated[step] {
			continue
		}
		artifact := asString(fields[step])
		if artifact == "" {
			skipped = append(skipped, skipPair{step: step, reason: "no artifact recorded"})
			continue
		}
		if step == "re-arm" {
			if !r.rearmShape(ctx, artifact, started, now) {
				skipped = append(skipped, skipPair{
					step:   step,
					reason: fmt.Sprintf("no arm epoch inside the round window (%s)", artifact),
				})
			}
			continue
		}
		modified, ok := mtime(artifact)
		if !ok {
			skipped = append(skipped, skipPair{
				step: step, reason: fmt.Sprintf("missing (%s)", artifact),
			})
			continue
		}
		if !inWindow(modified, started, now, limit, windowStart) {
			skipped = append(skipped, skipPair{
				step: step, reason: fmt.Sprintf("not produced this round (%s)", artifact),
			})
			continue
		}
		body, readErr := os.ReadFile(artifact)
		if readErr != nil {
			skipped = append(skipped, skipPair{
				step: step, reason: fmt.Sprintf("unreadable (%s)", artifact),
			})
			continue
		}
		text := string(body)
		ok = shapeFor(step, text)
		if !ok {
			if token := refusalToken(text); token != "" {
				refused = append(refused, skipPair{
					step: step, reason: fmt.Sprintf("%s (%s)", token, artifact),
				})
			} else {
				skipped = append(skipped, skipPair{
					step: step, reason: fmt.Sprintf("not the producer's shape (%s)", artifact),
				})
			}
		}
	}
	if branch != "fleet" {
		skipped = append(skipped, r.keepaliveSkips(ctx, d, started, now)...)
	}
	return skipped, refused
}

// shapeFor applies the producer-shape predicate for one step.
func shapeFor(step, text string) bool {
	switch step {
	case "needs-you":
		return needsYouShape(text)
	case "readings":
		return readingsShape(text)
	case "digest":
		return digestShape(text)
	case "drive":
		return driveShape(text)
	default:
		return sweepShape(text)
	}
}

// rearmShape reports whether the arm ring carries a head epoch inside the window.
func (r *Runner) rearmShape(
	ctx context.Context, artifact string, started, now float64,
) bool {
	slugName := ""
	if strings.HasSuffix(artifact, ".arms") {
		slugName = strings.TrimSuffix(filepath.Base(artifact), ".arms")
	}
	if slugName == "" {
		return false
	}
	stateDir := filepath.Dir(artifact)
	if stateDir == "" {
		stateDir = "."
	}
	view := r.livenessJSON(ctx, []string{"--slug", slugName}, stateDir)
	if view == nil {
		return false
	}
	tail := tailEpochsBeside(artifact)
	values := []float64{}
	for _, raw := range asSlice(view["arms"]) {
		pair := asSlice(raw)
		if len(pair) < 3 {
			continue
		}
		epoch, ok := asFloat(pair[0])
		if !ok {
			continue
		}
		columnTail := truthy(pair[2])
		if columnTail {
			continue
		}
		if tail[fmt.Sprintf("%.0f", epoch)] {
			continue
		}
		values = append(values, epoch)
	}
	for _, value := range values {
		if float64(int(started)) <= value && value <= float64(int(now)+1) {
			return true
		}
	}
	return false
}

// writeDebtFor rewrites the debt from skipped; returns false when the write failed.
func (r *Runner) writeDebtFor(
	ctx context.Context, s, branch string, skipped []skipPair,
) bool {
	if branch != "fleet" {
		return true
	}
	steps := make([]string, 0, len(skipped))
	for _, pair := range skipped {
		steps = append(steps, pair.step)
	}
	if err := r.writeDebt(ctx, s, steps); err != nil {
		fmt.Fprintf(r.Err, "could not write %s: %s\n", r.debtPath(s), pyOSError(err, r.debtPath(s)))
		return false
	}
	return true
}

// check validates the round and prints its verdict.
func (r *Runner) check(ctx context.Context, topic, branch string, tier string, session string) (int, error) {
	now := r.epoch()
	s, err := slug(ctx, topic, branch)
	if err != nil {
		return 1, err
	}
	d := r.readReceipt(s)
	started, limit, basis := r.window(ctx, s, now)
	if started == nil {
		fmt.Fprintf(r.Out, "%s — skipped: receipt — no receipt for %s; the round did not write one\n",
			Sentinel, s)
		return ExitSkipped, nil
	}
	if now-*started > limit {
		return r.checkLapsed(ctx, s, branch, d, *started, limit, basis, now, tier, session)
	}
	skipped, refused := r.skips(ctx, s, branch, d, *started, limit, now, tier)
	r.writeDebtFor(ctx, s, branch, skipped)
	if r.noArtifact(ctx, s, d, *started, now, branch, tier) {
		return ExitNoArtifact, nil
	}
	for _, pair := range skipped {
		fmt.Fprintf(r.Out, "%s — skipped: %s — %s\n", Sentinel, pair.step, pair.reason)
	}
	for _, pair := range refused {
		fmt.Fprintf(r.Out, "%s — refused: %s — %s\n", RefusedSentinel, pair.step, pair.reason)
	}
	r.printChatBlockDebt(branch, session, d)
	if len(skipped) > 0 {
		return ExitSkipped, nil
	}
	if len(refused) > 0 {
		return ExitRefused, nil
	}
	if r.overBudget(ctx, s, d, *started, limit) {
		return ExitOverBudget, nil
	}
	return 0, nil
}

// printChatBlockDebt prints the previous round's chat-block report when it differs from its
// <round>.screen. It is a report, never a gate: it prints on exit 0 too and changes no exit
// code, so a round that already did its work is not refused.
func (r *Runner) printChatBlockDebt(branch, session string, d map[string]any) {
	if branch != "fleet" {
		return
	}
	if line := r.chatBlockDebt(session, d); line != "" {
		fmt.Fprintln(r.Out, line)
	}
}

// checkLapsed validates a round whose cadence limit has lapsed on its own step
// evidence.
func (r *Runner) checkLapsed(
	ctx context.Context, s, branch string, d map[string]any,
	started, limit float64, basis string, now float64, tier string, session string,
) (int, error) {
	roundEndValue := roundEnd(d, started)
	if roundEndValue == nil {
		fmt.Fprintf(r.Out, "%s — skipped: receipt — round started %ds ago, limit %ds %s; "+
			"the round recorded no artifact, so it cannot be judged complete\n",
			Sentinel, int(now-started), ceilInt(limit), basis)
		return ExitSkipped, nil
	}
	span := math.Max(*roundEndValue-started, 0.0)
	skipped, refused := r.skips(ctx, s, branch, d, started, span, *roundEndValue, tier)
	r.writeDebtFor(ctx, s, branch, skipped)
	if r.noArtifact(ctx, s, d, started, now, branch, tier) {
		return ExitNoArtifact, nil
	}
	for _, pair := range skipped {
		fmt.Fprintf(r.Out, "%s — skipped: %s — %s\n", Sentinel, pair.step, pair.reason)
	}
	for _, pair := range refused {
		fmt.Fprintf(r.Out, "%s — refused: %s — %s\n", RefusedSentinel, pair.step, pair.reason)
	}
	r.printChatBlockDebt(branch, session, d)
	if len(skipped) > 0 {
		return ExitSkipped, nil
	}
	if len(refused) > 0 {
		return ExitRefused, nil
	}
	if r.overBudget(ctx, s, d, started, limit) {
		return ExitOverBudget, nil
	}
	fmt.Fprintf(r.Out, "ROUND COMPLETE — started %ds ago, ran %ds (the cadence limit of %ds had "+
		"lapsed; judged on the round's own step evidence, %s)\n",
		int(now-started), int(span), ceilInt(limit), basis)
	return 0, nil
}

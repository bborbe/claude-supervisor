// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

type evalPayload struct {
	branch           string
	digest           string
	tracked          []*task
	busy             map[string]busyStamp
	recordedAt       any
	storedBucketSets any
	storedDigest     any
}

type evalResult struct {
	changed     bool
	reason      string
	payload     *evalPayload
	storedTable string
}

type gateSnapshot struct {
	branch           string
	tracked          []*task
	prev             *jsonObject
	prevBusy         map[string]busyStamp
	stored           *string
	table            string
	recordedAt       string
	digest           string
	liveDigest       string
	actionable       []any
	storedActionable any
	now              float64
}

func stringOrNil(value any, ok bool) *string {
	if !ok || value == nil {
		return nil
	}
	text, isString := value.(string)
	if !isString {
		return nil
	}
	return &text
}

func stringOrEmpty(value any, ok bool) string {
	if !ok || value == nil {
		return ""
	}
	text, isString := value.(string)
	if !isString {
		return ""
	}
	return text
}

func nowSeconds() float64 {
	return float64(time.Now().UnixNano()) / 1e9
}

// evaluate mirrors Python `evaluate`.
func (e *gateEnv) evaluate(vault, subject string) evalResult {
	branch, members, err := resolveSubject(e.ctx, vault, subject)
	if err != nil {
		return evalResult{changed: true, reason: "fail-open: subject unresolvable (" + err.Error() + ")"}
	}
	tracked, err := resolveTracked(e.ctx, vault, members)
	if err != nil {
		return evalResult{changed: true, reason: "fail-open: tracked set unreadable (" + err.Error() + ")"}
	}
	registry := e.readRegistry()
	feed := e.readFeed()
	stored, storedTable, failReason := e.loadStored(subject)
	prev := e.loadState(subject)
	prevBusy := parseBusy(prev)
	storedBucketSets, _ := prev.get("bucket_sets")
	if storedBucketSets != nil {
		// keep nil for absent/null
	}
	nowTS := nowSeconds()
	e.enrichLiveness(tracked, registry, feed)
	busy := e.applyStuck(tracked, registry, prevBusy, nowTS)
	digest := e.digestOf(tracked)
	digestMoved := stored == nil || *stored != digest
	actionableNow := e.actionableSignature(tracked, time.Now())
	storedActionable, hasStoredActionable := prev.get("actionable")
	actionableMoved := !hasStoredActionable || storedActionable == nil ||
		!jsonValuesEqual(storedActionable, actionableNow)
	actionable := e.actionableNames(storedBucketSets, tracked, time.Now())
	parkedReason := parkedReplayReason(mustGet(prev, "parked"), e.parkedNames(tracked))
	deferredNow := e.deferredNames(tracked, time.Now())
	deferReason := deferReplayReason(mustGet(prev, "deferred"), deferredNow)
	changed := failReason != nil || actionableMoved || len(actionable) > 0 ||
		parkedReason != nil || deferReason != nil
	reason := ""
	switch {
	case failReason != nil:
		reason = *failReason
	case actionableMoved:
		reason = "actionable set differs"
	case len(actionable) > 0:
		shown := strings.Join(actionable[:minInt(3, len(actionable))], ", ")
		if len(actionable) > 3 {
			shown += fmt.Sprintf(" +%d more", len(actionable)-3)
		}
		reason = fmt.Sprintf("%d actionable row(s) waiting: %s", len(actionable), shown)
	case parkedReason != nil:
		reason = *parkedReason
	case deferReason != nil:
		reason = *deferReason
	default:
		reason = "actionable set equal"
		if digestMoved {
			reason += " (digest differs)"
		}
	}
	recordedAt := any("")
	if value, ok := prev.get("recorded_at"); ok {
		recordedAt = value
	}
	storedDigest := any(nil)
	if stored != nil {
		storedDigest = *stored
	}
	payload := &evalPayload{
		branch:           branch,
		digest:           digest,
		tracked:          tracked,
		busy:             busy,
		recordedAt:       recordedAt,
		storedBucketSets: storedBucketSets,
		storedDigest:     storedDigest,
	}
	return evalResult{changed: changed, reason: reason, payload: payload, storedTable: storedTable}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func mustGet(object *jsonObject, key string) any {
	if object == nil {
		return nil
	}
	value, ok := object.get(key)
	if !ok {
		return nil
	}
	return value
}

// gateSnapshot mirrors Python `gate_snapshot`.
func (e *gateEnv) gateSnapshot(vault, subject string, now float64) (*gateSnapshot, error) {
	branch, members, err := resolveSubject(e.ctx, vault, subject)
	if err != nil {
		return nil, err
	}
	tracked, err := resolveTracked(e.ctx, vault, members)
	if err != nil {
		return nil, err
	}
	prev := e.loadState(subject)
	prevBusy := parseBusy(prev)
	stored := stringOrNil(prev.get("digest"))
	table := stringOrEmpty(prev.get("table"))
	recordedAt := stringOrEmpty(prev.get("recorded_at"))
	registry := e.readRegistry()
	feed := e.readFeed()
	e.enrichLiveness(tracked, registry, feed)
	e.applyStuck(tracked, registry, prevBusy, now)
	storedActionable, _ := prev.get("actionable")
	return &gateSnapshot{
		branch:           branch,
		tracked:          tracked,
		prev:             prev,
		prevBusy:         prevBusy,
		stored:           stored,
		table:            table,
		recordedAt:       recordedAt,
		digest:           e.digestOf(tracked),
		liveDigest:       e.liveDigestOf(tracked, time.Now()),
		actionable:       e.actionableSignature(tracked, time.Now()),
		storedActionable: storedActionable,
		now:              now,
	}, nil
}

type frozenVerdict struct {
	frozen           bool
	tracked          int
	newestMtime      *float64
	quietSeconds     *int
	windowSeconds    int
	openAsks         []string
	liveStable       bool
	digestStable     bool
	actionableStable bool
	renderCurrent    bool
	recordPresent    bool
	recordUnreadable bool
	deferredKnown    bool
	statePath        string
	deferredMoved    []string
	deferMap         map[string]any
	retryDue         []string
	now              float64
}

// frozenTree mirrors Python `frozen_tree`.
func (e *gateEnv) frozenTree(vault, subject string, now float64, snapshot *gateSnapshot) (*frozenVerdict, error) {
	if snapshot == nil {
		loaded, err := e.gateSnapshot(vault, subject, now)
		if err != nil {
			return nil, err
		}
		snapshot = loaded
	}
	tracked := snapshot.tracked
	var newest *float64
	for _, item := range tracked {
		if item.Mtime != 0 {
			value := item.Mtime
			if newest == nil || value > *newest {
				newest = &value
			}
		}
	}
	window := 2 * 900
	asks := e.openAskedOfYou()
	storedLive, _ := snapshot.prev.get("live_digest")
	storedLiveText, storedLiveIsString := storedLive.(string)
	liveStable := storedLiveIsString && storedLiveText == snapshot.liveDigest
	renderCurrent := renderPostdates(snapshot.recordedAt, newest)
	digestStable := snapshot.stored != nil && *snapshot.stored == snapshot.digest
	storedActionable := snapshot.storedActionable
	actionableList, actionableIsList := storedActionable.([]any)
	actionableStable := actionableIsList && jsonValuesEqual(actionableList, snapshot.actionable)
	storedDeferred, hasDeferred := snapshot.prev.get("deferred")
	storedDeferredList, deferredKnown := storedDeferred.([]any)
	_ = hasDeferred
	deferredNow := e.deferredNames(tracked, time.Unix(int64(now), 0))
	deferredNowSorted := append([]string(nil), deferredNow...)
	sort.Strings(deferredNowSorted)
	deferredStable := deferredKnown && strings.Join(sortedPyStrings(storedDeferredList), "\x00") ==
		strings.Join(deferredNowSorted, "\x00")
	deferredMoved := []string{}
	if deferredKnown {
		storedSet := map[string]bool{}
		for _, item := range sortedPyStrings(storedDeferredList) {
			storedSet[item] = true
		}
		nowSet := map[string]bool{}
		for _, item := range deferredNowSorted {
			nowSet[item] = true
		}
		all := map[string]bool{}
		for key := range storedSet {
			all[key] = true
		}
		for key := range nowSet {
			all[key] = true
		}
		for key := range all {
			if storedSet[key] != nowSet[key] {
				deferredMoved = append(deferredMoved, key)
			}
		}
		sort.Strings(deferredMoved)
	}
	deferMap := map[string]any{}
	for _, item := range tracked {
		if item.Name != "" {
			deferMap[item.Name] = item.DeferDate
		}
	}
	recordPath := e.statePath(subject)
	recordPresent := snapshot.prev.len() > 0
	recordUnreadable := !recordPresent && existsWithLegacy(recordPath)
	var quietSeconds *int
	if newest != nil {
		value := int(now - *newest)
		quietSeconds = &value
	}
	askTexts := make([]string, 0, len(asks))
	for _, item := range asks {
		askTexts = append(askTexts, jsonStringField(item, "text"))
	}
	retryDue := e.retryReasons(vault, tracked, time.Unix(int64(now), 0))
	return &frozenVerdict{
		frozen:           actionableStable && len(asks) == 0 && liveStable && deferredStable && len(retryDue) == 0,
		tracked:          len(tracked),
		newestMtime:      newest,
		quietSeconds:     quietSeconds,
		windowSeconds:    window,
		openAsks:         askTexts,
		liveStable:       liveStable,
		digestStable:     digestStable,
		actionableStable: actionableStable,
		renderCurrent:    renderCurrent,
		recordPresent:    recordPresent,
		recordUnreadable: recordUnreadable,
		deferredKnown:    deferredKnown,
		statePath:        recordPath,
		deferredMoved:    deferredMoved,
		deferMap:         deferMap,
		retryDue:         retryDue,
		now:              now,
	}, nil
}

func sortedPyStrings(items []any) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, pyString(item))
	}
	sort.Strings(out)
	return out
}

// runPredicate mirrors Python `predicate(vault, subject)`.
func runPredicate(ctx context.Context, vault, subject string, stdout, stderr io.Writer) int {
	env := newGateEnv(ctx)
	snapshot, err := env.gateSnapshot(vault, subject, nowSeconds())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	verdict, err := env.frozenTree(vault, subject, snapshot.now, snapshot)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if verdict.frozen {
		fmt.Fprintf(stdout, "FROZEN — actionable set unchanged, 0 open asked-of-you, %d tracked\n", verdict.tracked)
		return 0
	}
	why := []string{}
	if !verdict.recordPresent {
		if verdict.recordUnreadable {
			why = append(why, fmt.Sprintf(
				"the stored record at %s is unreadable (corrupt or not JSON) — nothing to diff against",
				verdict.statePath))
		} else {
			why = append(why, fmt.Sprintf(
				"no stored record at %s — nothing to diff against (first run for this subject, or its tier never saves)",
				verdict.statePath))
		}
	} else if !verdict.actionableStable {
		why = append(why,
			"actionable set differs (a row entered or left the live-work set — next or in_progress and not future-deferred — or changed status within it)")
	}
	if verdict.recordPresent && !verdict.deferredKnown {
		why = append(why,
			"the stored record carries no deferred set (written before that field) — cannot say which defers moved")
	}
	if len(verdict.openAsks) > 0 {
		why = append(why, fmt.Sprintf("%d open asked-of-you", len(verdict.openAsks)))
	}
	if !verdict.liveStable && verdict.recordPresent {
		why = append(why,
			"the stored sweep's live inputs moved (death, stuck, hold, parked, defer or membership)")
	}
	for _, name := range verdict.deferredMoved {
		stamp := pyTimeISO(verdict.now)
		why = append(why, fmt.Sprintf("defer moved for %s (defer_date %s, now %s)",
			pyRepr(name), pyReprValue(verdict.deferMap[name]), stamp))
	}
	for _, reason := range verdict.retryDue {
		why = append(why, reason)
	}
	joined := strings.Join(why, "; ")
	if joined == "" {
		joined = "no tracked files"
	}
	fmt.Fprintf(stdout, "NOT-FROZEN — %s\n", joined)
	return 1
}

func pyReprValue(value any) string {
	if text, ok := value.(string); ok {
		return pyRepr(text)
	}
	if value == nil {
		return "None"
	}
	return pyRepr(pyString(value))
}

// runCheck mirrors the `--check` branch.
func runCheck(ctx context.Context, vault, subject string, stdout, stderr io.Writer) int {
	env := newGateEnv(ctx)
	result := env.evaluate(vault, subject)
	if result.changed {
		fmt.Fprintf(stdout, "CHANGE %s\n", result.reason)
		return exitChange
	}
	fmt.Fprintln(stdout, "NOCHANGE")
	return exitNoChange
}

// runPrint mirrors the `--print` branch.
func runPrint(ctx context.Context, vault, subject string, stdout, stderr io.Writer) int {
	env := newGateEnv(ctx)
	result := env.evaluate(vault, subject)
	if result.changed {
		fmt.Fprintf(stdout, "CHANGE %s\n", result.reason)
		return exitChange
	}
	recordedAt := "the last sweep"
	if result.payload != nil && pyTruthy(result.payload.recordedAt) {
		recordedAt = pyString(result.payload.recordedAt)
	}
	fmt.Fprintf(stdout, "⏸ %s since %s — prior sweep replayed, 0 agents dispatched\n",
		noChangeMarker, recordedAt)
	fmt.Fprintln(stdout, strings.TrimRight(result.storedTable, "\n"))
	return exitNoChange
}

// runSave mirrors the `--save` branch.
func runSave(
	ctx context.Context,
	options cliOptions,
	stdin io.Reader,
	stdout, stderr io.Writer,
) int {
	env := newGateEnv(ctx)
	result := env.evaluate(options.vault, options.subject)
	payloadFile := options.payload
	if payloadFile == "" {
		payloadFile = env.payloadPath(options.subject)
	}
	tablePtr := readStdinBounded(ctx, stdin, stdinWaitSeconds*time.Second)
	if tablePtr == nil {
		fmt.Fprintf(stderr,
			"refusing to wait on stdin: no EOF within %d s. `--save` reads the payload the render wrote (%s), so it does not need a table on stdin — re-run it with `< /dev/null`, or with no redirect at all.\n",
			stdinWaitSeconds, payloadFile)
		return exitStdinTimeout
	}
	if strings.TrimSpace(*tablePtr) != "" {
		fmt.Fprintf(stderr,
			"refusing a table on stdin: `--save` reads the payload the render wrote (%s) so the record is dated from its mtime, not from save time. Write the table to that path with `--write-payload` — when the render wrote somewhere else, name that file with `--payload` — then re-run `--save` with no stdin.\n",
			payloadFile)
		return exitUsage
	}
	table := ""
	var renderedAt *string
	if data, err := readFileWithLegacy(payloadFile); err == nil {
		table = string(data)
		statPath := payloadFile
		if _, statErr := os.Stat(statPath); statErr != nil {
			if legacy := legacyPathFor(payloadFile); legacy != "" {
				statPath = legacy
			}
		}
		info, statErr := os.Stat(statPath)
		if statErr == nil {
			stamp := pyTimeISO(float64(info.ModTime().UnixNano()) / 1e9)
			renderedAt = &stamp
		}
	}
	if result.payload == nil {
		fmt.Fprintf(stdout, "CHANGE %s\n", result.reason)
		return exitChange
	}
	if strings.TrimSpace(table) == "" {
		fmt.Fprintln(stderr,
			"refusing to save an empty table: the snapshot is left unchanged, and this run reports CHANGE so the next one re-sweeps rather than replaying nothing.")
		return exitChange
	}
	staged := stagedTrackedNamesFor(env, options.subject)
	if len(staged) > 0 && !payloadSharesTrackedName(table, staged) {
		fmt.Fprintf(stderr,
			"⛔ PAYLOAD wrong-subject — the payload at %s shares no name with the staged tracked set for %s; refusing to save a record whose table belongs to another subject. The snapshot is left unchanged.\n",
			payloadFile, pyRepr(options.subject))
		return exitUsage
	}
	var bucketSets any
	bucketsFrom := options.buckets
	if bucketsFrom == "" {
		bucketsFrom = env.bucketsPath(options.subject)
		if reason := staleBucketSetsReason(env, options.subject, payloadFile); reason != "" {
			fmt.Fprintf(stderr,
				"refusing stale bucket sets: %s — the snapshot is left unchanged.\n", reason)
			return exitUsage
		}
	}
	if options.buckets != "" || existsWithLegacy(bucketsFrom) {
		data, err := readFileWithLegacy(bucketsFrom)
		if err != nil {
			fmt.Fprintf(stderr, "could not read bucket sets from %s: %s\n", pyRepr(bucketsFrom), err.Error())
			return exitUsage
		}
		parsed, err := parseJSONValue(ctx, data)
		if err != nil {
			fmt.Fprintf(stderr, "could not read bucket sets from %s: %s\n", pyRepr(bucketsFrom), err.Error())
			return exitUsage
		}
		bucketSets = parsed
		declared, declarationError := declaredBucketNamesFor(ctx, options.vault, options.runbook)
		if declarationError != "" {
			fmt.Fprintln(stderr, declarationError)
			return exitUsage
		}
		if shapeError := bucketShapeError(bucketSets, declared); shapeError != "" {
			fmt.Fprintf(stderr, "bucket sets at %s cannot gate: %s\n", pyRepr(bucketsFrom), shapeError)
			return exitUsage
		}
	}
	bucketsMoved := bucketSets != nil && !jsonValuesEqual(bucketSets, result.payload.storedBucketSets)
	digestMoved := !jsonValuesEqual(result.payload.storedDigest, result.payload.digest)
	// A bucket move is a change-wake tick too: the snapshot carries each row's
	// bucket, and a liveness-driven bucket move does not move the digest, so
	// without bucketsMoved here the snapshot would stay on the old bucket and
	// the next tick's delta would keep reporting the same move.
	writeSnapshot := digestMoved || bucketsMoved ||
		!pathExists(env.loopSnapshotPath(options.vault, options.subject))
	saved := result.changed || bucketsMoved || digestMoved
	if saved {
		if err := env.saveStored(
			options.subject,
			result.payload.branch,
			result.payload.digest,
			table,
			result.payload.tracked,
			result.payload.busy,
			bucketSets,
			renderedAt,
		); err != nil {
			fmt.Fprintf(stderr, "fail-open: could not record state (%s)\n", err.Error())
			return exitChange
		}
		label := result.reason
		if !result.changed {
			if digestMoved {
				label = "digest differs"
			} else {
				label = "bucket sets differ"
			}
		}
		fmt.Fprintf(stdout, "SAVED %s\n", label)
	} else {
		// A no-change save still advances the store's provenance stamp: clause
		// (0)(b) of agents/goal-drive.md compares a handed recorded_at with this
		// store's own, and a stamp left at the prior tick holds a correct row on
		// a mismatch. Only the stamp moves — the digest and bucket_sets stay.
		if err := env.advanceRecordedAt(options.subject, renderedAt); err != nil {
			fmt.Fprintf(stderr, "fail-open: could not record state (%s)\n", err.Error())
			return exitChange
		}
		fmt.Fprintf(stdout, "SAVED no-change (%s)\n", result.reason)
	}
	if writeSnapshot {
		if _, err := env.saveLoopSnapshot(
			options.vault,
			options.subject,
			result.payload.tracked,
			env.classifierRowBuckets(options.subject),
			renderedAt,
		); err != nil {
			fmt.Fprintf(stderr, "fail-open: could not write the loop snapshot (%s)\n", err.Error())
			return exitChange
		}
	}
	env.printProvenance(options.subject, options.vault, bucketSets != nil, stdout)
	if saved {
		return exitChange
	}
	return exitNoChange
}

func stagedTrackedNamesFor(env *gateEnv, subject string) []string {
	data, err := readFileWithLegacy(env.trackedPath(subject))
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, line := range splitLines(string(data)) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

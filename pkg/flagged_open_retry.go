// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"strconv"
	"strings"
)

// transientOpenRetryLimit is the number of consecutive ticks a row's transient
// open failure is retried before the row is reported in the tick's broken count.
//
// Three, because the tick's interval is 15 minutes and the failure this exists
// for — a terminal that is not up yet in the first minutes after a boot — clears
// in a minute or two. Three ticks is 45 minutes, the bound the task names. A row
// still failing after that is not transient and belongs in the broken count,
// named, rather than retried forever.
const transientOpenRetryLimit = 3

// OpenRetryDisabledEnv names the comma-separated row keys whose transient retry
// is disabled, so a probe can force one row into the broken count.
//
// The row key is the same `<vault>/<kind>/<name>` the tick logs. It exists
// because the broken-count path can only be measured by forcing it: with the
// retry working, no row reaches the broken count, so a criterion worded on "a
// row appears in the broken count" would pass on absence and prove nothing.
const OpenRetryDisabledEnv = "CLAUDE_WRAPPER_OPEN_RETRY_DISABLED_ROWS"

// transientOpenFailures are the failure substrings that mark an open as
// transient: the terminal not being up yet, or the attention store unreachable.
//
// Everything else is permanent and goes to the broken count on its first
// occurrence — an unknown reason must never be retried, because a row retried
// forever is the silent drop this whole tick exists to remove.
var transientOpenFailures = []string{
	"could not open a tab",
	"connection refused",
	"attention store",
	"vault-api-unavailable",
}

// transientOpenFailure reports whether an open failure may be retried.
func transientOpenFailure(message string) bool {
	lower := strings.ToLower(message)
	for _, needle := range transientOpenFailures {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// ParseRowKeySet reads a comma-separated row-key list from an env var's value.
// A blank value names nothing, which is the daemon's normal state.
//
// Shared by both probe switches, so their parsing cannot drift apart.
func ParseRowKeySet(raw string) map[string]bool {
	keys := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		key := strings.TrimSpace(part)
		if key != "" {
			keys[key] = true
		}
	}
	return keys
}

// OpenFailOnceEnv names the comma-separated row keys whose open fails exactly
// once, with a transient message, before the real open runs.
//
// It exists so the retry can be exercised end to end without waiting for a real
// terminal or attention-store outage: disabling the retry only changes what
// happens after a failure, it cannot cause one, so a probe that measures the
// broken-count path needs a failure it can summon. The message deliberately
// carries "could not open a tab", the same transient class a boot produces.
//
// Test-only in intent but harmless in production: an empty value names nothing,
// and a named row simply fails its first open and is retried like any other
// transient failure.
const OpenFailOnceEnv = "CLAUDE_WRAPPER_OPEN_FAIL_ONCE_ROWS"

// openFailOnceMessage is the injected failure. It carries a transient class
// string so the retry path treats it exactly as it treats a real one.
const openFailOnceMessage = "could not open a tab: injected once by " + OpenFailOnceEnv

// openFailOnceDue reports whether this row's open should be failed once instead
// of run, and has not been failed yet in this process.
//
// The memory is per process, so a restart re-arms it. That is deliberate for a
// probe — each probe run wants a fresh failure — and it cannot affect a row the
// switch does not name.
func (t *FlaggedTick) openFailOnceDue(row FlaggedRow) bool {
	if len(t.OpenFailOnce) == 0 {
		return false
	}
	key := row.Key()
	if !t.OpenFailOnce[key] {
		return false
	}
	t.openedMutex.Lock()
	defer t.openedMutex.Unlock()
	return !t.openFailedOnce[key]
}

// rememberOpenFailedOnce records that the row's single injected failure is spent.
func (t *FlaggedTick) rememberOpenFailedOnce(key string) {
	t.openedMutex.Lock()
	defer t.openedMutex.Unlock()
	if t.openFailedOnce == nil {
		t.openFailedOnce = map[string]bool{}
	}
	t.openFailedOnce[key] = true
}

// openRetryDisabled reports whether this row's transient retry is switched off.
func (t *FlaggedTick) openRetryDisabled(row FlaggedRow) bool {
	if len(t.OpenRetryDisabled) == 0 {
		return false
	}
	return t.OpenRetryDisabled[row.Key()]
}

// bumpOpenRetry counts one more transient failure for the row and returns the
// attempt number, counting from 1.
func (t *FlaggedTick) bumpOpenRetry(key string) int {
	t.openedMutex.Lock()
	defer t.openedMutex.Unlock()
	if t.openRetries == nil {
		t.openRetries = map[string]int{}
	}
	t.openRetries[key]++
	return t.openRetries[key]
}

// clearOpenRetry forgets a row's transient failures. It runs on every successful
// open, so a row that recovers is retried afresh the next time it fails instead
// of carrying an old count into a new episode.
func (t *FlaggedTick) clearOpenRetry(key string) {
	t.openedMutex.Lock()
	defer t.openedMutex.Unlock()
	delete(t.openRetries, key)
}

// recordOpenFailure folds one failed open into the tick's buckets.
//
// A transient failure is retried on later ticks and reported as a skip until the
// retry is exhausted; a permanent one, or one whose retry is disabled, goes
// straight to the broken count. Both end in the broken count, which is the point:
// the row is either retried or named, never dropped.
func (t *FlaggedTick) recordOpenFailure(
	row FlaggedRow,
	reason string,
	message string,
	result *FlaggedTickResult,
) {
	key := row.Key()
	if t.openRetryDisabled(row) || !transientOpenFailure(message) {
		result.Refused = append(result.Refused, key+": "+reason+": "+message)
		return
	}
	attempt := t.bumpOpenRetry(key)
	if attempt >= transientOpenRetryLimit {
		result.Refused = append(result.Refused, formatRetryExhausted(key, reason, message, attempt))
		return
	}
	result.Skipped = append(result.Skipped, formatRetryPending(key, reason, message, attempt))
}

// formatRetryExhausted is the broken-count entry for a row whose transient
// retries ran out. The attempt count is carried so a reader can tell a row that
// never worked from one that broke on its last attempt.
func formatRetryExhausted(key, reason, message string, attempt int) string {
	return key + ": " + reason + ": " + message + " (after " + strconv.Itoa(attempt) + " attempts)"
}

// formatRetryPending is the skip entry for a row whose open failed transiently
// and will be tried again on the next tick. The underlying message is carried so
// the line says why the row is being retried, not only that it is.
func formatRetryPending(key, reason, message string, attempt int) string {
	return key + ": " + reasonTransientRetry + ": " + reason + ": " + message + " (attempt " +
		strconv.Itoa(attempt) + " of " + strconv.Itoa(transientOpenRetryLimit) + ")"
}

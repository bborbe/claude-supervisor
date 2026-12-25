// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package observablereprobe probes the thing a parked session's `⏰ Ends:` names
// and prints a verdict.
//
// `⏰ Ends:` names the thing a parked session waits on. The declared-wait reader
// answers WHETHER a session declares one and how old the declaration is; it does
// not ask whether the thing it names still exists. So a `🔴 BLOCKED` row whose PR
// merged an hour ago keeps rendering as blocked, round after round. Measured
// 2026-11-10: of 8 blocked sessions, 2 had already cleared and were never
// re-checked.
//
// It does not resume anything and it does not read the transcript. It answers one
// question — has this observable cleared — and prints a verdict.
//
// ⚠️ Unprobeable is NEVER a clearance. A missing repo, an unrecognised
// observable, or a failed `gh` call all leave the row standing. Folding any of
// them into "resumed" would resume a session on no evidence.
//
// ⚠️ EVERY named PR must have cleared, not just the first. A declaration
// routinely names more than one ("PR #786 merged and PR #791 reviewed"), and
// probing the first match alone would report "resumed" off a merged PR while a
// second is still open.
//
// ⚠️ CLOSED is a clearance and it is not MERGED: both mean the wait cannot be
// waited on further, but they call for different next moves, so the reason keeps
// them apart.
//
// Ported from `scripts/observable-reprobe.py`.
package observablereprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PR is the only observable kind this package can probe today. A second kind (a
// tag, a deploy, a clock) is a new branch in Verdict and its own reasons — not a
// widened regex, because each kind has a different notion of "cleared".
const PR = "pr"

// Verdicts.
const (
	// Resumed means every named observable has cleared.
	Resumed = "resumed"
	// StillBlocked means at least one named observable is still being waited on.
	StillBlocked = "still-blocked"
	// Unprobeable means the declaration could not be read; never a clearance.
	Unprobeable = "unprobeable"
)

// urlPattern matches `https://github.com/<owner>/<repo>/pull/<n>`. The scheme is
// optional because a scheme-less copy is common, and the trailing fragment/query
// is part of the span so it is not re-read as a second observable.
var urlPattern = regexp.MustCompile(
	`(?:https?://)?(?:www\.)?github\.com/([\w.-]+)/([\w.-]+)/pull/(\d+)(?:[#?][\w=&.#-]*)?`)

// qualifiedPattern matches `<owner>/<repo>#<n>`.
var qualifiedPattern = regexp.MustCompile(`\b([\w.-]+)/([\w.-]+)#(\d+)\b`)

// barePattern matches `PR #<n>` / `pull request <n>`, which carries NO repo.
var barePattern = regexp.MustCompile(`(?i)\b(?:PR|pull\s+request)\s*#?\s*(\d+)\b`)

// hashPattern matches any `#<n>`, collected unconditionally.
var hashPattern = regexp.MustCompile(`#(\d+)\b`)

// repoPattern is the caller's `--repo` shape.
var repoPattern = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)

// Observable is one PR a declaration names.
type Observable struct {
	// Kind is always PR today.
	Kind string
	// Repo is the owner/repo the reference resolved to, or "" for a bare number.
	Repo string
	// Number is the PR number.
	Number int
}

// ProbeFunc reads one PR's state. It returns an error on any failure, which the
// caller turns into Unprobeable — it must never be caught into a clearance.
type ProbeFunc func(repo string, number int) (map[string]any, error)

// Observables returns every DISTINCT PR that text names.
//
// Empty when the text names no PR at all — a clock, a person, a vendor reply. An
// empty list is Unprobeable, never "cleared".
//
// ⚠️ EVERY `#<n>` is collected, wherever it sits. Under-collection is the only
// unsafe direction: Verdict ANDs, so an extra observable can only add a
// still-blocked or an unprobeable, never remove one.
//
// ⚠️ Dedup is on the RESOLVED target, never the number alone: `PR #536` and
// `bborbe/nuke#536` are different PRs. A bare number with no repo resolves to
// nothing, so it is never deduped against a qualified reference — it stays and
// makes the declaration unprobeable.
//
// The list is grouped by SHAPE, not position: URLs first, then owner/repo#n, then
// bare numbers. Verdict is order-independent.
func Observables(text, repo string) []Observable {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	found := make([]Observable, 0, 4)
	seen := make(map[string]bool, 4)
	add := func(obsRepo string, number int) {
		key := obsRepo
		if key == "" {
			key = repo
		}
		dedup := key + "#" + strconv.Itoa(number)
		if seen[dedup] {
			return
		}
		seen[dedup] = true
		found = append(found, Observable{Kind: PR, Repo: obsRepo, Number: number})
	}

	urlSpans := spans(urlPattern, text)
	for _, m := range urlPattern.FindAllStringSubmatchIndex(text, -1) {
		number, _ := strconv.Atoi(text[m[6]:m[7]])
		add(text[m[2]:m[3]]+"/"+text[m[4]:m[5]], number)
	}

	qualifiedSpans := make([][2]int, 0, 4)
	for _, m := range qualifiedPattern.FindAllStringSubmatchIndex(text, -1) {
		if inside(urlSpans, m[0]) {
			// A URL's own path is not a second observable: without this, a link
			// yielded a phantom `pull/786#1` whose probe failure turned a merged PR
			// into unprobeable.
			continue
		}
		number, _ := strconv.Atoi(text[m[6]:m[7]])
		add(text[m[2]:m[3]]+"/"+text[m[4]:m[5]], number)
		qualifiedSpans = append(qualifiedSpans, [2]int{m[0], m[1]})
	}

	prefixedSpans := make([][2]int, 0, 4)
	for _, m := range barePattern.FindAllStringSubmatchIndex(text, -1) {
		number, _ := strconv.Atoi(text[m[2]:m[3]])
		add("", number)
		prefixedSpans = append(prefixedSpans, [2]int{m[0], m[1]})
	}

	for _, m := range hashPattern.FindAllStringSubmatchIndex(text, -1) {
		// Skip a `#<n>` a richer pattern already collected — re-adding it as a bare
		// entry would duplicate one reference, and with no repo the duplicate cannot
		// be deduped away and would make the whole declaration unprobeable.
		if inside(prefixedSpans, m[0]) || inside(qualifiedSpans, m[0]) || inside(urlSpans, m[0]) {
			continue
		}
		number, _ := strconv.Atoi(text[m[2]:m[3]])
		add("", number)
	}

	if len(found) == 0 {
		return nil
	}
	return found
}

// Verdict returns (verdict, reason) for a declaration naming one or more PRs. It
// never raises.
//
// Cleared only when EVERY named PR has cleared — one still-blocked PR makes the
// whole declaration still-blocked, and one failed probe makes it unprobeable.
func Verdict(observables []Observable, probe ProbeFunc, repo string) (string, string) {
	if len(observables) == 0 {
		return Unprobeable, "no probeable observable in the declaration"
	}
	reasons := make([]string, 0, len(observables))
	cleared := true
	for _, obs := range observables {
		v, reason := one(obs, probe, repo)
		if v == Unprobeable {
			return Unprobeable, reason
		}
		if v == StillBlocked {
			cleared = false
		}
		reasons = append(reasons, reason)
	}
	if cleared {
		return Resumed, strings.Join(reasons, " · ")
	}
	return StillBlocked, strings.Join(reasons, " · ")
}

// one returns (verdict, reason) for a single observable. It never raises.
func one(obs Observable, probe ProbeFunc, repo string) (string, string) {
	target := obs.Repo
	if target == "" {
		target = repo
	}
	if target == "" {
		return Unprobeable, "PR #" + strconv.Itoa(obs.Number) + " names no repo and none was given"
	}
	ref := target + "#" + strconv.Itoa(obs.Number)
	data, err := probe(target, obs.Number)
	if err != nil {
		// Every failure is the same verdict, and never a clearance.
		return Unprobeable, ref + ": probe failed (" + err.Error() + ")"
	}
	state, err := field(data, "state")
	if err != nil {
		return Unprobeable, ref + ": probe failed (" + err.Error() + ")"
	}
	review, err := field(data, "reviewDecision")
	if err != nil {
		return Unprobeable, ref + ": probe failed (" + err.Error() + ")"
	}
	merge, err := field(data, "mergeStateStatus")
	if err != nil {
		return Unprobeable, ref + ": probe failed (" + err.Error() + ")"
	}
	if review == "" {
		review = "none"
	}
	if merge == "" {
		merge = "unknown"
	}
	if state == "MERGED" {
		return Resumed, ref + " MERGED"
	}
	if state == "CLOSED" {
		return Resumed, ref + " CLOSED without merging"
	}
	if state == "" {
		state = "UNKNOWN"
	}
	return StillBlocked, ref + " " + state + " · review " + review + " · merge " + merge
}

// field returns a probe field upper-cased, or "" when absent. A non-string value
// is an error: a malformed read must not escape as a clearance.
func field(data map[string]any, key string) (string, error) {
	value, ok := data[key]
	if !ok || value == nil {
		return "", nil
	}
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("non-string %s in probe payload", key)
	}
	return strings.ToUpper(strings.TrimSpace(s)), nil
}

// ProbePR returns one PR's state via `gh pr view`. Any failure is an error, which
// the caller turns into Unprobeable.
func ProbePR(repo string, number int) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return ProbePRFields(ctx, repo, number, "state,reviewDecision,mergeStateStatus")
}

// ProbePRFields is ProbePR with the caller's own field list and deadline, for a
// caller that also needs the head commit, the reviews or the checks. fields must
// name `state`: a payload without one is an error, never a reading.
func ProbePRFields(
	ctx context.Context,
	repo string,
	number int,
	fields string,
) (map[string]any, error) {
	cmd := exec.CommandContext(ctx, "gh", "pr", "view", strconv.Itoa(number),
		"-R", repo, "--json", fields)
	// A child of gh that keeps the pipe open must not outlive the deadline.
	cmd.WaitDelay = time.Second
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return nil, fmt.Errorf("%w: %s", err, detail)
		}
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(out, &data); err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("gh returned no state for %s#%d", repo, number)
	}
	if state, _ := data["state"].(string); state == "" {
		return nil, fmt.Errorf("gh returned no state for %s#%d", repo, number)
	}
	return data, nil
}

// Run is the CLI entry point: it validates the repo, probes the declaration and
// returns the verdict line and reason. A bad repo returns an error (usage).
func Run(ends, repo string) (string, string, error) {
	if repo != "" && !repoPattern.MatchString(repo) {
		return "", "", fmt.Errorf("not an owner/repo: %s", repo)
	}
	v, reason := Verdict(Observables(ends, repo), ProbePR, repo)
	return v, reason, nil
}

// spans returns the (start, end) of every match of pattern in text.
func spans(pattern *regexp.Regexp, text string) [][2]int {
	matches := pattern.FindAllStringIndex(text, -1)
	out := make([][2]int, 0, len(matches))
	for _, m := range matches {
		out = append(out, [2]int{m[0], m[1]})
	}
	return out
}

// inside reports whether pos falls inside any of the spans.
func inside(spans [][2]int, pos int) bool {
	for _, span := range spans {
		if span[0] <= pos && pos < span[1] {
			return true
		}
	}
	return false
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/answeredattribution"
	"github.com/bborbe/claude-supervisor/pkg/flaggedblockers"
	"github.com/bborbe/claude-supervisor/pkg/observablereprobe"
)

// outcome is what one probed observable says about the wait.
type outcome int

const (
	// unreadable: the probe failed or the reference cannot be probed.
	unreadable outcome = iota
	// asking: an open card waits on an answer.
	asking
	// actionable: the row's own session has something to do now.
	actionable
	// cleared: the observable is over.
	cleared
	// waiting: the observable is still pending.
	waiting
)

// finding is one probed observable.
type finding struct {
	outcome  outcome
	reason   string
	evidence string
	question string
	cardID   string
}

// memo runs one read per key and shares its answer, so two rows naming the same
// pull request cost one call.
type memo[V any] struct {
	mu      sync.Mutex
	entries map[string]func() (V, error)
}

func (m *memo[V]) get(key string, read func() (V, error)) (V, error) {
	m.mu.Lock()
	if m.entries == nil {
		m.entries = map[string]func() (V, error){}
	}
	once, ok := m.entries[key]
	if !ok {
		once = sync.OnceValues(read)
		m.entries[key] = once
	}
	m.mu.Unlock()
	return once()
}

type pageAnswer struct {
	page  pkg.VaultWaitPage
	found bool
}

type cardAnswer struct {
	card  map[string]any
	found bool
}

// probes reads observables, each at most once per run and under its own timeout.
type probes struct {
	now         time.Time
	deps        Deps
	pages       memo[pageAnswer]
	prs         memo[map[string]any]
	releases    memo[string]
	cards       memo[cardAnswer]
	openCards   memo[[]map[string]any]
	gitHubCalls atomic.Int64
}

func bounded[V any](
	ctx context.Context,
	timeout time.Duration,
	read func(ctx context.Context) (V, error),
) (V, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	value, err := read(ctx)
	if err == nil && ctx.Err() != nil {
		// A reader that swallowed its deadline has not answered.
		err = errors.Wrap(ctx, ctx.Err(), "probe ran out of time")
	}
	return value, err
}

func (p *probes) page(ctx context.Context, key Key) (pageAnswer, error) {
	return p.pages.get(key.Vault+"\x00"+key.Kind+"\x00"+key.Name, func() (pageAnswer, error) {
		return bounded(ctx, p.deps.ProbeTimeout, func(ctx context.Context) (pageAnswer, error) {
			page, found, err := p.deps.Page(ctx, key)
			return pageAnswer{page: page, found: found}, err
		})
	})
}

func (p *probes) openCardFor(ctx context.Context, sessionID string) (map[string]any, error) {
	if sessionID == "" {
		return nil, nil
	}
	cards, err := p.openCards.get("", func() ([]map[string]any, error) {
		return bounded(ctx, p.deps.ProbeTimeout, p.deps.OpenCards)
	})
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read open cards")
	}
	for _, card := range cards {
		if cardSession(card) == sessionID && cardIsOpen(card) {
			return card, nil
		}
	}
	return nil, nil
}

// cardSession is the session a card asks for. A manager relays a worker's question
// under the worker's liveness_ref, so that wins over the producer.
func cardSession(card map[string]any) string {
	ref := stringField(card, "liveness_ref")
	for _, prefix := range []string{"session:", "owner:"} {
		if id, ok := strings.CutPrefix(ref, prefix); ok {
			return id
		}
	}
	return stringField(card, "producer_id")
}

// cardIsOpen is true for a card still waiting on its answer. An answer that is
// recorded but not delivered yet leaves the state `open`, and is not a question.
func cardIsOpen(card map[string]any) bool {
	return stringField(card, "state") == answeredattribution.Open &&
		answeredattribution.Classify(card).Verdict == answeredattribution.Nothing
}

func stringField(record map[string]any, key string) string {
	text, _ := record[key].(string)
	return strings.TrimSpace(text)
}

var (
	cardIDRe = regexp.MustCompile(`\b[0-9a-f]{32}\b`)
	// shortCardRe is a card id somebody shortened; the store cannot look it up.
	shortCardRe = regexp.MustCompile("(?i)\\bcards?\\s+[`*\"']*([0-9a-f]{6,31})(?:…|\\.\\.\\.|\\b)")
	wikilinkRe  = regexp.MustCompile(`\[\[[^\[\]]+\]\]`)
	// referenceRe and referenceWordRe are all a wait on references alone consists of.
	referenceRe = regexp.MustCompile(`(?:https?://)?github\.com/[\w.-]+/[\w.-]+/pull/\d+[^\s)]*|` +
		`[\w.-]+/[\w.-]+#\d+|\[\[[^\[\]]+\]\]|\b[0-9a-f]{32}\b|\bhead\s+[0-9a-f]{7,40}\b`)
	referenceWordRe = regexp.MustCompile(`(?i)\b(?:PRs?|pull|requests?|merged?|closed?|(?:re-)?review(?:s|ed)?|` +
		`bot|verdict|operator\s+answers?|cards?|answer(?:s|ed)|approv(?:al|ed)|later|parked|ends|wait(?:s|ing)?|at|for|on|of|the|and|until|to|be|is|are|both|its|head)\b`)
	wordRe        = regexp.MustCompile(`[\p{L}\p{N}]`)
	prWordRe      = regexp.MustCompile(`(?i)\b(?:PRs?|pull\s+requests?)\b`)
	releaseWordRe = regexp.MustCompile(`(?i)\b(?:releases?d?|tag(?:ged)?|contain(?:s|ing)?|with|commit|in|a)\b`)
	releaseRe     = regexp.MustCompile(`(?i)\b(?:releases?d?|tag(?:ged)?)\b`)
	commitRe      = regexp.MustCompile("(?i)(\\b(?:head|session|worker|card)\\s+[`]?)?\\b([0-9a-f]{7,40})\\b")
	repoURLRe     = regexp.MustCompile(`(?:https?://)?github\.com/([\w.-]+/[\w.-]+)[^\s)]*`)
	repoRe        = regexp.MustCompile(`(?:^|[\s(\x60"'\[])([A-Za-z0-9][\w-]*/[A-Za-z0-9][\w.-]*)`)
)

// observables probes everything the wait text names.
func (p *probes) observables(ctx context.Context, self Key, text string) []finding {
	findings := p.pullRequests(ctx, text)
	if repo, commit, ok := namedRelease(text); ok {
		findings = append(findings, p.release(ctx, repo, commit))
	}
	findings = append(findings, p.namedCards(ctx, text)...)
	for _, link := range distinct(wikilinkRe.FindAllString(text, -1)) {
		findings = append(findings, p.blocker(ctx, self, link))
	}
	return findings
}

func distinct(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

// namesObservable reports whether text names anything a probe could decide.
func namesObservable(text string) bool {
	_, _, release := namedRelease(text)
	return release || len(pullRequestRefs(text)) > 0 || cardIDRe.MatchString(text) ||
		shortCardRe.MatchString(text) || wikilinkRe.MatchString(text)
}

// onlyReferences reports whether text names nothing to wait on but its references.
// "or" is no word of it: two references joined by it do not both have to end.
func onlyReferences(text string) bool {
	if repo, commit, ok := namedRelease(text); ok {
		text = strings.NewReplacer(repo, " ", commit, " ").Replace(text)
		text = releaseWordRe.ReplaceAllString(text, " ")
	}
	rest := referenceWordRe.ReplaceAllString(referenceRe.ReplaceAllString(text, " "), " ")
	return !wordRe.MatchString(rest)
}

// pullRequestRefs is observablereprobe's parse with its bare `#N` entries settled.
//
// A bare number repeating a qualified one is dropped. One beside references to a
// single repo belongs to that repo ("owner/repo#65 and #66"). Without any
// qualified reference it counts only in a text that says "PR", so "nightly
// reading #2" is no pull request; what stays bare is unprobeable.
func pullRequestRefs(text string) []observablereprobe.Observable {
	all := observablereprobe.Observables(text, "")
	repos := map[string]bool{}
	numbers := map[int]bool{}
	repo := ""
	for _, ref := range all {
		if ref.Repo != "" {
			repo = ref.Repo
			repos[strings.ToLower(ref.Repo)] = true
			numbers[ref.Number] = true
		}
	}
	refs := make([]observablereprobe.Observable, 0, len(all))
	for _, ref := range all {
		if ref.Repo == "" {
			if numbers[ref.Number] || (len(repos) == 0 && !prWordRe.MatchString(text)) {
				continue
			}
			if len(repos) == 1 {
				ref.Repo = repo
			}
		}
		refs = append(refs, ref)
	}
	return refs
}

func (p *probes) pullRequests(ctx context.Context, text string) []finding {
	refs := pullRequestRefs(text)
	findings := make([]finding, 0, len(refs))
	for _, ref := range refs {
		if ref.Repo == "" {
			findings = append(findings, finding{
				reason:   fmt.Sprintf("PR #%d names no repo", ref.Number),
				evidence: fmt.Sprintf("wait text names PR #%d without a repo", ref.Number),
			})
			continue
		}
		name := fmt.Sprintf("%s#%d", ref.Repo, ref.Number)
		data, err := p.prs.get(strings.ToLower(name), func() (map[string]any, error) {
			p.gitHubCalls.Add(1)
			return bounded(ctx, p.deps.ProbeTimeout,
				func(ctx context.Context) (map[string]any, error) {
					return p.deps.PullRequest(ctx, ref.Repo, ref.Number)
				})
		})
		if err != nil {
			findings = append(findings, failed(name, err))
			continue
		}
		findings = append(findings, pullRequestFinding(name, data, p.now))
	}
	return findings
}

func failed(what string, err error) finding {
	return finding{
		reason:   what + ": probe failed",
		evidence: what + ": " + clip(oneLine(err.Error()), 200),
	}
}

// pullRequestFinding reads one pull request.
//
// ⚠️ A review counts on the current head only. GitHub keeps `reviewDecision` at
// APPROVED or CHANGES_REQUESTED after a push, and in both cases the row is waiting
// for a fresh review of the new head.
func pullRequestFinding(name string, data map[string]any, now time.Time) finding {
	state := strings.ToUpper(stringField(data, "state"))
	switch state {
	case "MERGED", "CLOSED":
		return finding{outcome: cleared, reason: name + " is " + state, evidence: name + ": state " + state}
	case "OPEN":
	default:
		return finding{reason: name + ": unreadable state", evidence: fmt.Sprintf("%s: state %q", name, state)}
	}
	head := stringField(data, "headRefOid")
	draft, draftOK := data["isDraft"].(bool)
	held, labelsOK := hasLabel(data["labels"], "do-not-merge")
	mergeable := strings.ToUpper(stringField(data, "mergeable"))
	review, reviewsOK := headReview(data["reviews"], head)
	checks, checksOK := checkState(data["statusCheckRollup"])
	evidence := fmt.Sprintf("%s: OPEN · head %s · review on head %s · mergeable %s · checks %s",
		name, clip(head, 9), review, mergeable, checks)
	result := func(o outcome, reason string) finding {
		return finding{outcome: o, reason: name + " " + reason, evidence: evidence}
	}
	switch {
	case head == "" || !draftOK || !labelsOK || !reviewsOK || !checksOK:
		return result(unreadable, "answered an unreadable payload")
	case held:
		// Its own check fails by design, and only a person lifts it.
		return result(unreadable, "carries the label do-not-merge")
	case mergeable == "CONFLICTING":
		return result(actionable, "is CONFLICTING")
	case review == "CHANGES_REQUESTED":
		return result(actionable, "has changes requested on its head")
	case draft:
		// No bot reviews a draft, so there is no review to wait for.
		return result(actionable, "is a draft, waits for its author")
	case checks == "failed":
		return result(actionable, "has failed checks")
	case mergeable != "MERGEABLE":
		return result(unreadable, "has no computed mergeability yet")
	case checks == "pending":
		return result(waiting, "still waits for checks")
	case review == "APPROVED":
		return result(actionable, "is approved on its head")
	}
	submitted, onHead, superseded := supersededReview(data["reviews"], head)
	if !superseded {
		return result(waiting, "still waits for a review of its head")
	}
	at, err := time.Parse(time.RFC3339, submitted)
	if err != nil {
		return result(unreadable, "has a superseded review with an unreadable date")
	}
	age := now.Sub(at)
	switch {
	case age < requeueWindow:
		return result(waiting, "review superseded, re-queue expected")
	case !onHead:
		// When the head was pushed is not read, so its review may just be running.
		return result(unreadable, "has an old superseded review and none since")
	}
	return result(actionable, fmt.Sprintf(
		"review superseded %d min ago and not repeated; request it again", int(age.Minutes())))
}

// supersededPrefix opens the comment the review bot leaves when the head moved
// during its review. It reviews the new head only if somebody queues it again.
const supersededPrefix = "Automated review superseded — no review was posted"

// requeueWindow is how long a re-queue is still expected after that comment.
const requeueWindow = time.Hour

// supersededReview returns the newest such comment that no decisive review follows,
// and whether it is on head. Other comments say nothing about the review. GitHub
// lists reviews oldest first.
func supersededReview(value any, head string) (submitted string, onHead, ok bool) {
	reviews, _ := value.([]any)
	for i := len(reviews) - 1; i >= 0; i-- {
		review, _ := reviews[i].(map[string]any)
		if !strings.EqualFold(stringField(review, "state"), "COMMENTED") {
			break
		}
		if strings.HasPrefix(stringField(review, "body"), supersededPrefix) {
			commit, _ := review["commit"].(map[string]any)
			return stringField(review, "submittedAt"), stringField(commit, "oid") == head, true
		}
	}
	return "", false, false
}

// headReview folds each author's latest decisive review of head: one request for
// changes outweighs any approval. ok is false for a payload that is not a list.
func headReview(value any, head string) (string, bool) {
	reviews, ok := value.([]any)
	if !ok {
		return "unreadable", false
	}
	latest := map[string]string{}
	for _, entry := range reviews {
		review, ok := entry.(map[string]any)
		if !ok {
			return "unreadable", false
		}
		commit, _ := review["commit"].(map[string]any)
		author, _ := review["author"].(map[string]any)
		if stringField(commit, "oid") != head {
			continue
		}
		switch state := strings.ToUpper(stringField(review, "state")); state {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			latest[stringField(author, "login")] = state
		}
	}
	verdict := "none"
	for _, state := range latest {
		if state == "CHANGES_REQUESTED" {
			return state, true
		}
		if state == "APPROVED" {
			verdict = state
		}
	}
	return verdict, true
}

// hasLabel reports whether a pull request carries a label. ok is false for a payload
// that is not a list of labels.
func hasLabel(value any, name string) (found, ok bool) {
	labels, ok := value.([]any)
	if !ok {
		return false, false
	}
	for _, entry := range labels {
		label, ok := entry.(map[string]any)
		if !ok {
			return false, false
		}
		found = found || stringField(label, "name") == name
	}
	return found, true
}

// newestChecks keeps the newest run per workflow and name: GitHub lists a re-run
// beside the run it replaced. A run that has not started yet is the newest; a finished
// one without a start time cannot be ordered, so it neither hides a run nor is hidden.
func newestChecks(checks []any) ([]map[string]any, bool) {
	newest := map[string]map[string]any{}
	var unordered []map[string]any
	for _, entry := range checks {
		check, ok := entry.(map[string]any)
		if !ok {
			return nil, false
		}
		started := startOf(check)
		if started == "" {
			unordered = append(unordered, check)
			continue
		}
		key := stringField(check, "workflowName") + "\x00" + stringField(check, "name") +
			"\x00" + stringField(check, "context")
		if held, ok := newest[key]; !ok || started >= startOf(held) {
			newest[key] = check
		}
	}
	return slices.AppendSeq(unordered, maps.Values(newest)), true
}

// startOf orders runs of one check, "" when it cannot. GitHub sends the zero time, or
// none, before a run starts; RFC 3339 in UTC sorts as text.
func startOf(check map[string]any) string {
	started := stringField(check, "startedAt")
	if started != "" && !strings.HasPrefix(started, "0001-") {
		return started
	}
	if strings.EqualFold(stringField(check, "status"), "COMPLETED") {
		return ""
	}
	return "9999"
}

// checkState folds the check rollup, which mixes check runs (status and
// conclusion) with commit statuses (state).
func checkState(value any) (string, bool) {
	if value == nil {
		return "none", true
	}
	listed, ok := value.([]any)
	if !ok {
		return "unreadable", false
	}
	checks, ok := newestChecks(listed)
	if !ok {
		return "unreadable", false
	}
	state := "passed"
	if len(checks) == 0 {
		state = "none"
	}
	for _, check := range checks {
		result := strings.ToUpper(stringField(check, "state"))
		if status := strings.ToUpper(stringField(check, "status")); status != "" {
			result = "PENDING"
			if status == "COMPLETED" {
				result = strings.ToUpper(stringField(check, "conclusion"))
			}
		}
		switch result {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
		case "PENDING", "EXPECTED":
			if state != "failed" {
				state = "pending"
			}
		case "":
			return "unreadable", false
		default:
			state = "failed"
		}
	}
	return state, true
}

// namedRelease finds a wait on a release: the word, exactly one repo and exactly
// one commit. Anything less is not probeable as a release.
func namedRelease(text string) (repo, commit string, ok bool) {
	if !releaseRe.MatchString(text) {
		return "", "", false
	}
	commits := map[string]bool{}
	for _, match := range commitRe.FindAllStringSubmatch(text, -1) {
		if match[1] == "" && strings.ContainsAny(match[2], "abcdef") &&
			strings.ContainsAny(match[2], "0123456789") && len(match[2]) != 32 {
			commits[match[2]] = true
		}
	}
	repos := map[string]bool{}
	for _, match := range repoURLRe.FindAllStringSubmatch(text, -1) {
		repos[strings.TrimSuffix(match[1], ".git")] = true
	}
	for _, match := range repoRe.FindAllStringSubmatch(repoURLRe.ReplaceAllString(text, " "), -1) {
		repos[strings.TrimRight(match[1], ".")] = true
	}
	if len(commits) != 1 || len(repos) != 1 {
		return "", "", false
	}
	for value := range commits {
		commit = value
	}
	for value := range repos {
		repo = value
	}
	return repo, commit, true
}

func (p *probes) release(ctx context.Context, repo, commit string) finding {
	name := repo + "@" + clip(commit, 9)
	tag, err := p.releases.get(strings.ToLower(repo+"@"+commit), func() (string, error) {
		p.gitHubCalls.Add(1)
		return bounded(ctx, p.deps.ProbeTimeout, func(ctx context.Context) (string, error) {
			return p.deps.ReleaseTag(ctx, repo, commit)
		})
	})
	if err != nil {
		return failed("release of "+name, err)
	}
	if tag == "" {
		return finding{
			outcome: waiting, reason: name + " is in no release yet",
			evidence: "no recent tag contains " + name,
		}
	}
	return finding{
		outcome: cleared, reason: name + " is released in " + tag,
		evidence: "tag " + tag + " contains " + name,
	}
}

func (p *probes) namedCards(ctx context.Context, text string) []finding {
	ids := distinct(cardIDRe.FindAllString(text, -1))
	short := shortCardRe.FindAllStringSubmatch(text, -1)
	findings := make([]finding, 0, len(ids)+len(short))
	for _, id := range ids {
		findings = append(findings, p.card(ctx, id))
	}
	for _, match := range short {
		findings = append(findings, finding{
			reason:   "card " + match[1] + " is a shortened id",
			evidence: "wait text names card " + match[1] + ", which the store cannot look up",
		})
	}
	return findings
}

func (p *probes) card(ctx context.Context, id string) finding {
	name := "card " + id
	answer, err := p.cards.get(id, func() (cardAnswer, error) {
		return bounded(ctx, p.deps.ProbeTimeout, func(ctx context.Context) (cardAnswer, error) {
			card, found, err := p.deps.Card(ctx, id)
			return cardAnswer{card: card, found: found}, err
		})
	})
	if err != nil {
		return failed(name, err)
	}
	if !answer.found {
		return finding{outcome: actionable, cardID: id,
			reason: name + " does not exist (dead card)", evidence: name + ": not in the store"}
	}
	state := stringField(answer.card, "state")
	evidence := fmt.Sprintf("%s: state %s · target %s", name, state, stringField(answer.card, "target"))
	if cardIsOpen(answer.card) {
		return finding{outcome: asking, cardID: id, reason: name + " is open", evidence: evidence,
			question: cardQuestion(answer.card)}
	}
	switch state {
	case answeredattribution.Open, answeredattribution.Answered, answeredattribution.Closed:
	default:
		return finding{reason: name + " has an unreadable state", evidence: evidence}
	}
	if stringField(answer.card, "answered_at") != "" {
		return finding{outcome: actionable, cardID: id, reason: name + " is answered", evidence: evidence}
	}
	return finding{outcome: actionable, cardID: id,
		reason: name + " closed without an answer (dead card)", evidence: evidence}
}

func cardQuestion(card map[string]any) string {
	if payload := oneLine(stringField(card, "payload")); payload != "" {
		return clip(payload, 600)
	}
	return "card " + stringField(card, "item_id") + " carries no question text"
}

// blocker reads every page a wikilink can name. A task, a goal and a topic may share
// a title, so one that is done says nothing about the others: an open one holds.
func (p *probes) blocker(ctx context.Context, self Key, link string) finding {
	name := flaggedblockers.NormaliseGoalLink(link)
	if name == self.Name {
		// Found by title it would always be open, and hold the row for ever.
		return finding{
			reason:   fmt.Sprintf("blocked by its own title %q, drop the edge", name),
			evidence: "the row names itself as its blocker",
		}
	}
	var evidence []string
	statuses := map[string]bool{}
	for _, kind := range []string{"task", "goal", "topic"} {
		answer, err := p.page(ctx, Key{Vault: self.Vault, Kind: kind, Name: name})
		if err != nil {
			return failed("blocker "+name, err)
		}
		if !answer.found {
			continue
		}
		evidence = append(evidence, fmt.Sprintf("blocker %s %q: status %s", kind, name, answer.page.Status))
		status := answer.page.Status
		if status != "completed" && status != "aborted" {
			status = "open"
		}
		statuses[status] = true
	}
	found := finding{evidence: strings.Join(evidence, " · ")}
	switch {
	case statuses["open"]:
		found.outcome, found.reason = waiting, fmt.Sprintf("blocker %q is open", name)
	case statuses["aborted"]:
		// The daemon keeps the row blocked, and nobody said the work is not needed.
		found.reason = fmt.Sprintf("blocker %q aborted, drop the edge", name)
	case statuses["completed"]:
		found.outcome, found.reason = cleared, fmt.Sprintf("blocker %q is completed", name)
	default:
		found.reason = fmt.Sprintf("blocker %q has no page", name)
		found.evidence = fmt.Sprintf("no task, goal or topic %q in vault %s", name, self.Vault)
	}
	return found
}

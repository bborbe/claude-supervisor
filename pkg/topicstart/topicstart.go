// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package topicstart decides which approved goals a topic manager starts a goal
// manager for.
//
// The operator's rule (2026-12-28, docs/design.md R10): a topic manager opens
// the approved goals its own open boxes need. A goal is needed when it is one
// of the topic's declared goals and its `## Goals` entry names a closing item
// that is still open — its `closes G<n>` / `closes SC<n>` trace, matched against
// the open boxes of the topic's `# Success Criteria` and `# Completion Gate`.
//
// A topic manager starts nothing it does not need. Every refusal carries a
// named reason, and the limits hold: at most DefaultPerTopic goal managers per
// topic, and never past the fleet's manager ceiling.
//
// Everything the vault can answer — membership, the open items, the goal's
// phase, status and defer date — is read from the vault pages. The round
// supplies only what the vault does not hold: whether a live goal manager
// already owns the goal, and the two live counts against the two ceilings.
package topicstart

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// DefaultPerTopic is the most goal managers one topic may run at once.
const DefaultPerTopic = 3

// Reason is the named reason one goal's manager is not started.
type Reason string

// Refusal reasons, printed verbatim in the round's table.
const (
	// ReasonOtherTopic is a goal this topic does not declare in its `## Goals`.
	ReasonOtherTopic Reason = "goal-of-another-topic"
	// ReasonNoOpenItem is a declared goal whose entry names no open closing item
	// of the topic, or names only closed ones.
	ReasonNoOpenItem Reason = "closes-no-open-item"
	// ReasonNotApproved is a goal whose phase is not planning or execution.
	ReasonNotApproved Reason = "not-approved"
	// ReasonParked is a goal held by a future defer date or an operator hold.
	ReasonParked Reason = "parked"
	// ReasonLiveManager is a goal a live goal manager already owns.
	ReasonLiveManager Reason = "live-manager"
	// ReasonTerminal is a completed or aborted goal, which needs no manager.
	ReasonTerminal Reason = "goal-terminal"
	// ReasonDuplicateCandidate is a goal the request names more than once.
	ReasonDuplicateCandidate Reason = "duplicate-candidate"
	// ReasonTopicCap is a start refused because the topic already runs its
	// DefaultPerTopic goal managers.
	ReasonTopicCap Reason = "topic-cap"
	// ReasonManagerCap is a start refused because the fleet's manager ceiling is
	// reached.
	ReasonManagerCap Reason = "manager-cap"
	// ReasonUnreadable is a candidate whose page cannot be read, or a topic whose
	// page cannot be read.
	ReasonUnreadable Reason = "page-unreadable"
	// ReasonNoCapacity is a request whose cap counts were not given.
	ReasonNoCapacity Reason = "cap-not-given"
)

// Reasons lists every refusal reason the decision can return, in the order the
// checks run: a candidate is refused by the first reason that applies.
var Reasons = []Reason{
	ReasonOtherTopic,
	ReasonNoOpenItem,
	ReasonNotApproved,
	ReasonParked,
	ReasonLiveManager,
	ReasonTerminal,
	ReasonDuplicateCandidate,
	ReasonTopicCap,
	ReasonManagerCap,
	ReasonUnreadable,
	ReasonNoCapacity,
}

// Capacity is the live counts and the per-topic ceiling a start is checked
// against. The topic pair is the per-topic bound; the fleet live count is
// checked against the fleet-wide manager ceiling the command resolves from the
// supervisor config, which always wins.
type Capacity struct {
	TopicLive *int `json:"topic_live"`
	TopicSoft *int `json:"topic_soft"`
	FleetLive *int `json:"fleet_live"`
}

// Candidate is one goal the round asks about. Only the fact the vault does not
// hold — whether a live goal manager already owns the goal — is carried here.
type Candidate struct {
	Name        string `json:"name"`
	LiveManager bool   `json:"live_manager"`
}

// Request is one round's question.
type Request struct {
	Topic      string      `json:"-"`
	Capacity   Capacity    `json:"cap"`
	Candidates []Candidate `json:"candidates"`
}

// Start is one goal whose manager the topic manager starts now.
type Start struct {
	Name string `json:"name"`
	// Item is the open closing item of the topic the goal was opened for.
	Item string `json:"item"`
}

// Refusal is one goal whose manager is not started, with its named reason.
type Refusal struct {
	Name   string `json:"name"`
	Reason Reason `json:"reason"`
}

// Decision is the answer for one round.
type Decision struct {
	Start   []Start   `json:"start"`
	Refused []Refusal `json:"refused"`
}

// Page is one vault page as the decision needs it.
type Page struct {
	Body      string
	Status    string
	Phase     string
	DeferDate string
}

// Pages reads a page by kind and title. found is false when there is no such
// page.
type Pages interface {
	Page(ctx context.Context, kind, title string) (page Page, found bool, err error)
}

// Decider answers start requests for one vault.
type Decider struct {
	Pages Pages
	// FleetSoft is the fleet-wide manager ceiling. Zero means no ceiling was
	// resolved; the per-topic bound still holds.
	FleetSoft int
	// Now is the clock the defer-date comparison reads. Nil means time.Now.
	Now func() time.Time
}

// Decide answers one request. Candidates are judged in the given order, and a
// goal started for one candidate fills a slot for the next.
func (d Decider) Decide(ctx context.Context, request Request) Decision {
	decision := Decision{Start: []Start{}, Refused: []Refusal{}}
	if request.Capacity.TopicLive == nil || request.Capacity.TopicSoft == nil ||
		request.Capacity.FleetLive == nil {
		for _, candidate := range request.Candidates {
			decision.Refused = append(decision.Refused,
				Refusal{Name: candidate.Name, Reason: ReasonNoCapacity})
		}
		return decision
	}
	topic, found := d.readPage(ctx, "topic", request.Topic)
	if !found {
		for _, candidate := range request.Candidates {
			decision.Refused = append(decision.Refused,
				Refusal{Name: candidate.Name, Reason: ReasonUnreadable})
		}
		return decision
	}
	open := openItems(topic.Body)
	closes := declaredCloses(topic.Body)
	topicLive, topicSoft := *request.Capacity.TopicLive, *request.Capacity.TopicSoft
	fleetLive, fleetSoft := *request.Capacity.FleetLive, d.FleetSoft
	// The per-topic bound is the R10 limit; a caller-supplied value may lower it
	// but never raise it past DefaultPerTopic.
	if topicSoft <= 0 || topicSoft > DefaultPerTopic {
		topicSoft = DefaultPerTopic
	}
	started := 0
	seen := map[string]bool{}
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	for _, candidate := range request.Candidates {
		candidate.Name = strings.TrimSpace(candidate.Name)
		reason, item := d.judge(ctx, candidate, closes, open, now())
		if reason == "" && ctx.Err() != nil {
			reason = ReasonUnreadable
		}
		if reason == "" && seen[candidate.Name] {
			reason = ReasonDuplicateCandidate
		}
		if reason == "" && topicLive+started >= topicSoft {
			reason = ReasonTopicCap
		}
		if reason == "" && fleetSoft > 0 && fleetLive+started >= fleetSoft {
			reason = ReasonManagerCap
		}
		if reason != "" {
			decision.Refused = append(decision.Refused,
				Refusal{Name: candidate.Name, Reason: reason})
			continue
		}
		seen[candidate.Name] = true
		started++
		decision.Start = append(decision.Start, Start{Name: candidate.Name, Item: item})
	}
	return decision
}

// judge applies every rule that does not depend on the other candidates.
func (d Decider) judge(
	ctx context.Context,
	candidate Candidate,
	closes map[string][]string,
	open map[string]bool,
	now time.Time,
) (Reason, string) {
	labels, declared := closes[candidate.Name]
	if !declared {
		return ReasonOtherTopic, ""
	}
	item := firstOpen(labels, open)
	if item == "" {
		return ReasonNoOpenItem, ""
	}
	page, found := d.readPage(ctx, "goal", candidate.Name)
	if !found {
		return ReasonUnreadable, ""
	}
	if page.Status == "completed" || page.Status == "aborted" {
		return ReasonTerminal, ""
	}
	if page.Phase != "planning" && page.Phase != "execution" {
		return ReasonNotApproved, ""
	}
	if page.Status == "hold" || deferred(page.DeferDate, now) {
		return ReasonParked, ""
	}
	if candidate.LiveManager {
		return ReasonLiveManager, ""
	}
	return "", item
}

// readPage reads one page. An unreadable page and a missing one are the same
// answer here: nothing can be proven about it, so nothing is started.
func (d Decider) readPage(ctx context.Context, kind, name string) (Page, bool) {
	if strings.TrimSpace(name) == "" {
		return Page{}, false
	}
	page, found, err := d.Pages.Page(ctx, kind, name)
	return page, found && err == nil
}

// firstOpen returns the first of the goal's closing labels that is still an
// open item of the topic, in the order the entry names them.
func firstOpen(labels []string, open map[string]bool) string {
	for _, label := range labels {
		if open[label] {
			return label
		}
	}
	return ""
}

// deferred reports whether a goal's defer_date lies in the future. A date-only
// value is read as local midnight, as everywhere else in the wrapper.
func deferred(value string, now time.Time) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	at, ok := parseInstant(value)
	if !ok {
		// An unreadable defer date cannot prove the goal open; treat it as parked.
		return true
	}
	return at.After(now)
}

func parseInstant(value string) (time.Time, bool) {
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05Z0700",
		"2006-01-02",
	} {
		if at, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

var (
	boxLine  = regexp.MustCompile(`^\s*[-*+]\s+\[(.)\]\s+(.*)$`)
	boxLabel = regexp.MustCompile(`(?i)^\W*((?:SC|G)\s*\d+[a-z]?)\b`)
	goalLink = regexp.MustCompile(`\[\[([^\]|#]+)`)
	// closesRe matches the list a `## Goals` entry names after `closes`:
	// `closes G1`, `closes G1, G2`, `closes SC2 and G3` — the comma-separated
	// multi-item form the topic pages use.
	closesRe = regexp.MustCompile(`(?i)closes\s+((?:SC|G)\s*\d+[a-z]?\b(?:\s*(?:,|and|&)\s*(?:SC|G)\s*\d+[a-z]?\b)*)`)
	// closesItem extracts each label from the matched list.
	closesItem = regexp.MustCompile(`(?i)(?:SC|G)\s*\d+[a-z]?\b`)
)

// normaliseLabel folds a closing-item label to the form the two sides compare:
// `G 2` and `g2` both become `G2`.
func normaliseLabel(value string) string {
	value = strings.ToUpper(strings.Join(strings.Fields(value), ""))
	return value
}

// openItems returns the labels of the open boxes of a topic's closing
// sections — `# Success Criteria` and `# Completion Gate` — keyed by the
// normalised label (`SC1`, `G2`). A box with no label is no named item.
func openItems(body string) map[string]bool {
	open := map[string]bool{}
	inside := false
	for _, line := range strings.Split(body, "\n") {
		if heading := strings.TrimRight(line, " \t"); strings.HasPrefix(line, "# ") {
			title := strings.TrimSpace(strings.TrimPrefix(heading, "# "))
			inside = title == "Success Criteria" || title == "Completion Gate"
			continue
		}
		if !inside {
			continue
		}
		match := boxLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		if match[1] != " " && match[1] != "/" {
			continue
		}
		if label := boxLabel.FindStringSubmatch(match[2]); label != nil {
			open[normaliseLabel(label[1])] = true
		}
	}
	return open
}

// declaredCloses returns, for every goal the topic's `## Goals` section
// declares, the closing-item labels its entry names. A declared goal whose
// entry names none maps to an empty list — it is a member, so it is not
// "another topic's" goal, but it closes no named item.
func declaredCloses(body string) map[string][]string {
	closes := map[string][]string{}
	inside := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(line, "## ") {
			inside = strings.TrimSpace(strings.TrimPrefix(line, "## ")) == "Goals"
			continue
		}
		if strings.HasPrefix(line, "# ") {
			inside = false
			continue
		}
		if !inside {
			continue
		}
		link := goalLink.FindStringSubmatch(trimmed)
		if link == nil {
			continue
		}
		name := strings.TrimSpace(link[1])
		if name == "" {
			continue
		}
		var labels []string
		for _, match := range closesRe.FindAllStringSubmatch(trimmed, -1) {
			for _, item := range closesItem.FindAllString(match[1], -1) {
				labels = append(labels, normaliseLabel(item))
			}
		}
		if existing, seen := closes[name]; seen {
			closes[name] = append(existing, labels...)
			continue
		}
		closes[name] = labels
	}
	return closes
}

// ValidateRequest refuses a malformed request before anything is decided.
func ValidateRequest(ctx context.Context, request Request) error {
	if strings.TrimSpace(request.Topic) == "" {
		return errors.New(ctx, "topic is empty")
	}
	if request.Capacity.TopicLive == nil || request.Capacity.TopicSoft == nil ||
		request.Capacity.FleetLive == nil {
		return errors.New(ctx, "cap needs topic_live, topic_soft and fleet_live")
	}
	if *request.Capacity.TopicLive < 0 || *request.Capacity.TopicSoft < 0 ||
		*request.Capacity.FleetLive < 0 {
		return errors.New(ctx, "cap counts may not be negative")
	}
	for _, candidate := range request.Candidates {
		if strings.TrimSpace(candidate.Name) == "" {
			return errors.New(ctx, "a candidate has no name")
		}
	}
	return nil
}

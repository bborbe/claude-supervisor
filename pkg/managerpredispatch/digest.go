// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

var (
	actionableBuckets     = []string{"ready-to-start"}
	notActionableStatuses = map[string]bool{"completed": true, "aborted": true, "hold": true, "backlog": true}
	actionableStatuses    = map[string]bool{"next": true, "in_progress": true}
)

// clusterAgentAssignees is the set of `assignee` values a cluster agent claims
// (the vault's lane table, `[[Routing Work to an Agent]]`). A cluster Job writes
// its task page only at start and end, so an idle page is not evidence the row
// is stuck; a Claude-session row is any row whose assignee is not in this set
// (`bborbe`, a manager name, empty), with or without a `mode:`.
var clusterAgentAssignees = map[string]bool{
	"sentry-analyzer-agent":            true,
	"github-update-go-agent":           true,
	"trading-strategy-prototype-agent": true,
	"service-analysis-agent":           true,
	"sentry-fix-agent":                 true,
	"sentry-collector-agent":           true,
	"claude-headless":                  true,
	"claude-interactive":               true,
	"pi-headless":                      true,
	"pi-interactive":                   true,
	"pr-merge-agent":                   true,
	"pr-reviewer-agent":                true,
	"github-dark-factory-agent":        true,
	"github-releaser-agent":            true,
	"build-fix-agent":                  true,
	"trading-analysis-agent":           true,
	"trading-backtest-agent":           true,
	"trading-hypothesis-agent":         true,
	"vault-grooming-agent":             true,
	"egress-probe":                     true,
	"go-version-check-agent":           true,
	"defect-diagnoser-agent":           true,
	"vuln-fix-agent":                   true,
	"strategy-prototype-agent":         true,
	"sentry-watcher-daily-pass":        true,
}

// stuckTerm is the row's stuck term for the digest and the actionable
// signature: a cluster-agent row's stuck flag never moves the frozen-tree
// predicate.
func stuckTerm(item *task) int {
	if clusterAgentAssignees[strings.TrimSpace(item.Assignee)] {
		return 0
	}
	return boolInt(item.Stuck)
}

func livenessChangeTerm(item *task) int {
	if item.Liveness == livenessNone {
		return 1
	}
	return 0
}

// liveLivenessChangeTerm is livenessChangeTerm with finished rows pinned to 0.
// A finished task (completed or aborted) whose session reading flips between
// ABSENT and UNKNOWN would otherwise move the live digest and make --predicate
// read NOT-FROZEN although no actionable work changed. Used by liveDigestOf
// only; digestOf and actionableSignature keep livenessChangeTerm unchanged.
func liveLivenessChangeTerm(item *task) int {
	switch strings.ToLower(strings.TrimSpace(item.Status)) {
	case "completed", "aborted":
		return 0
	}
	return livenessChangeTerm(item)
}

func (e *gateEnv) parkedNames(tracked []*task) []string {
	names := []string{}
	for _, item := range tracked {
		if item.Liveness == livenessParked {
			names = append(names, item.Name)
		}
	}
	sort.Strings(names)
	return names
}

func (e *gateEnv) deferredNames(tracked []*task, now time.Time) []string {
	names := []string{}
	for _, item := range tracked {
		state, _, err := pkg.DeferState(e.ctx, item.DeferDate, now)
		if err == nil && state == pkg.DeferDeferred && item.Name != "" {
			names = append(names, item.Name)
		}
	}
	sort.Strings(names)
	return names
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (e *gateEnv) digestOf(tracked []*task) string {
	items := make([]*task, len(tracked))
	copy(items, tracked)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	h := sha256.New()
	for _, item := range items {
		line := item.Name + "|" + item.Status + "|" + item.Phase + "|" + item.Session +
			"|" + item.DeferDate + "|" + item.BlockedBy + "|" + item.Met +
			"|" + item.Flag + "|" + item.FlagSetBy + "|" + item.ApprovedAt + "|" + item.Assignee +
			"|" + strconv.Itoa(livenessChangeTerm(item)) +
			"|" + strconv.Itoa(stuckTerm(item)) +
			"|" + strconv.Itoa(boolInt(e.isHeld(item.Session))) + "\n"
		h.Write([]byte(line))
	}
	h.Write([]byte("--members--\n"))
	for _, item := range items {
		h.Write([]byte(item.Name + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (e *gateEnv) liveDigestOf(tracked []*task, now time.Time) string {
	items := make([]*task, len(tracked))
	copy(items, tracked)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	h := sha256.New()
	for _, item := range items {
		line := item.Name + "|" + strconv.Itoa(liveLivenessChangeTerm(item)) +
			"|" + strconv.Itoa(stuckTerm(item)) +
			"|" + strconv.Itoa(boolInt(e.isHeld(item.Session))) + "\n"
		h.Write([]byte(line))
	}
	h.Write([]byte("--members--\n"))
	for _, item := range items {
		h.Write([]byte(item.Name + "\n"))
	}
	for _, name := range e.parkedNames(tracked) {
		h.Write([]byte(name + "\n"))
	}
	for _, name := range e.deferredNames(tracked, now) {
		h.Write([]byte(name + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// actionableSignature mirrors Python `actionable_signature`.
func (e *gateEnv) actionableSignature(tracked []*task, now time.Time) []any {
	deferred := map[string]bool{}
	for _, name := range e.deferredNames(tracked, now) {
		deferred[name] = true
	}
	out := []any{}
	for _, item := range tracked {
		status := strings.ToLower(strings.TrimSpace(item.Status))
		if item.Name == "" || !actionableStatuses[status] {
			continue
		}
		if deferred[item.Name] {
			continue
		}
		out = append(out, []any{
			item.Name,
			status,
			item.Flag,
			item.FlagSetBy,
			item.ApprovedAt,
			item.Assignee,
			strconv.Itoa(livenessChangeTerm(item)),
			strconv.Itoa(stuckTerm(item)),
			strconv.Itoa(boolInt(e.isHeld(item.Session))),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		left, _ := out[i].([]any)
		right, _ := out[j].([]any)
		for index := 0; index < len(left) && index < len(right); index++ {
			ls, _ := left[index].(string)
			rs, _ := right[index].(string)
			if ls != rs {
				return ls < rs
			}
		}
		return len(left) < len(right)
	})
	return out
}

// actionableNames mirrors Python `actionable_names`.
func (e *gateEnv) actionableNames(bucketSets any, tracked []*task, now time.Time) []string {
	object, ok := bucketSets.(*jsonObject)
	if !ok {
		return []string{}
	}
	names := []string{}
	seen := map[string]bool{}
	for _, bucket := range actionableBuckets {
		value, ok := object.get(bucket)
		if !ok {
			continue
		}
		rows, ok := value.([]any)
		if !ok {
			continue
		}
		for _, row := range rows {
			text, ok := row.(string)
			if !ok || strings.TrimSpace(text) == "" {
				continue
			}
			if !seen[text] {
				seen[text] = true
				names = append(names, text)
			}
		}
	}
	sort.Strings(names)
	if tracked == nil {
		return names
	}
	byName := map[string]*task{}
	for _, item := range tracked {
		byName[item.Name] = item
	}
	deferred := map[string]bool{}
	for _, name := range e.deferredNames(tracked, now) {
		deferred[name] = true
	}
	live := []string{}
	for _, name := range names {
		row, ok := byName[name]
		if !ok {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(row.Status))
		if notActionableStatuses[status] {
			continue
		}
		if deferred[name] {
			continue
		}
		live = append(live, name)
	}
	return live
}

func parkedReplayReason(stored any, now []string) *string {
	if stored == nil {
		message := "record predates the parked set — this replay cannot be trusted"
		return &message
	}
	list, ok := stored.([]any)
	if !ok {
		message := "record's parked set is malformed — this replay cannot be trusted"
		return &message
	}
	values := make([]string, 0, len(list))
	for _, item := range list {
		values = append(values, pyString(item))
	}
	sort.Strings(values)
	sortedNow := append([]string(nil), now...)
	sort.Strings(sortedNow)
	if strings.Join(values, "\x00") != strings.Join(sortedNow, "\x00") {
		message := "a row's owner moved live <-> parked since the stored table"
		return &message
	}
	return nil
}

func deferReplayReason(stored any, now []string) *string {
	if stored == nil {
		message := "record predates the deferred set — this replay cannot be trusted"
		return &message
	}
	list, ok := stored.([]any)
	if !ok {
		message := "record's deferred set is malformed — this replay cannot be trusted"
		return &message
	}
	values := make([]string, 0, len(list))
	for _, item := range list {
		values = append(values, pyString(item))
	}
	sort.Strings(values)
	sortedNow := append([]string(nil), now...)
	sort.Strings(sortedNow)
	if strings.Join(values, "\x00") != strings.Join(sortedNow, "\x00") {
		message := "a row's defer came due or was set since the stored table"
		return &message
	}
	return nil
}

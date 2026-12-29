// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// The dispatch gate for the manager round's coverage step. A faithful port of
// `scripts/manager-coverage-gate.py`.
//
// Step 4b dispatched one `task-manager-agent` per closure-box owner on every tick,
// whether or not anything had moved. The sweep had already answered the question the
// coverage map exists to answer; the round then bought the same answer fifteen more
// times. This gate runs FIRST, model-free, and answers one question: given the
// sweep's own delta, which owners does this tick actually need a coverage map for?
//
// ⚠️ Fail open for a change, refuse an unreadable delta. A CHANGE carrying no names and
// a name that resolves to no owner still dispatch EVERY owner rather than none: a
// dispatch not saved wastes one subagent call, while a coverage map silently skipped on
// a tick that moved leaves the round reporting a stale table as current. An
// unrecognised delta is different: it is refused by name at
// ManagerCoverageUnrecognisedDelta (3) with nothing on stdout, because failing open
// there turns an unreadable delta into a full sweep and exit 0 would read as a
// no-change tick — the caller reports the refusal instead of guessing.
//
// ⚠️ stdout is the dispatch list and nothing else. The no-change marker goes to
// stderr, because every caller counts stdout lines to decide how many agents to
// dispatch.

const (
	// ManagerCoverageNoChange is "nothing to dispatch".
	ManagerCoverageNoChange = 0
	// ManagerCoverageChange means one owner path per stdout line.
	ManagerCoverageChange = 10
	// ManagerCoverageUsage means the tracked set could not be read; the caller falls
	// back to its own set and dispatches every owner.
	ManagerCoverageUsage = 2
	// ManagerCoverageUnrecognisedDelta means the delta named no verdict this gate
	// knows; the caller dispatches nothing and reports the refusal.
	ManagerCoverageUnrecognisedDelta = 3
)

// managerCoverageNoChangeMarker is the stderr line a no-change tick prints.
const managerCoverageNoChangeMarker = "no change since the last sweep"

// managerCoverageNoChangeSpellings and managerCoverageChangeSpellings are the verdicts
// the sweep reader renders. Anything else is refused by name rather than half-matching.
var (
	managerCoverageNoChangeSpellings = map[string]bool{
		"no-change": true, "no change": true, "unchanged": true, "nochange": true,
	}
	managerCoverageChangeSpellings = map[string]bool{"change": true, "changed": true}
)

// managerCoverageDeltaPrefix is `^delta\s*:\s*`.
var managerCoverageDeltaPrefix = regexp.MustCompile(`(?i)^delta\s*:\s*`)

// ManagerCoverageNormaliseDelta reduces the sweep reader's rendered delta to the
// verdict token it leads with.
//
// ⚠️ Only the LEADING clause is compared, and only exactly. A change description that
// happens to mention "no change" somewhere inside its prose must not read as a
// no-change verdict: a wrong NO-CHANGE skips coverage silently, and that is the one
// direction that must never be guessed.
func ManagerCoverageNormaliseDelta(raw string) string {
	text := strings.TrimSpace(raw)
	text = managerCoverageDeltaPrefix.ReplaceAllString(text, "")
	for _, separator := range []string{"\n", "—", "–", " - "} {
		if parts := strings.SplitN(text, separator, 2); len(parts) > 0 {
			text = parts[0]
		}
	}
	trimmed := strings.TrimSpace(strings.Trim(strings.TrimSpace(text), `"'`))
	return strings.ToLower(trimmed)
}

// ManagerCoverageReadOwners returns the tracked owners, one path per line, with blank
// lines and `#` comments skipped, or an error message the CLI prints.
func ManagerCoverageReadOwners(path string) ([]string, string) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Sprintf("cannot read --tracked %s: %v", path, err)
	}
	owners := []string{}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !managerCoverageContains(owners, line) {
			owners = append(owners, line)
		}
	}
	if len(owners) == 0 {
		return nil, fmt.Sprintf("--tracked %s lists no owners", path)
	}
	return owners, ""
}

// managerCoverageOwnerKey is the name a tracked owner is known by: its basename,
// without a `.md` suffix.
func managerCoverageOwnerKey(path string) string {
	base := path
	if index := strings.LastIndex(base, "/"); index >= 0 {
		base = base[index+1:]
	}
	return strings.TrimSuffix(base, ".md")
}

// managerCoverageSeparators is what may separate one owner name from the next.
// ⚠️ Never whitespace — task names contain spaces, so a whitespace split shreds every
// real name and the gate fails open on every call.
const managerCoverageSeparators = ",\n"

// managerCoverageOwnerKeys returns every string an owner is known by, longest first.
// ⚠️ Longest-first is load-bearing: a name that is a prefix of another must not win the
// match, or a set containing both dispatches the wrong one.
func managerCoverageOwnerKeys(owners []string) []string {
	keys := []string{}
	for _, owner := range owners {
		for _, key := range []string{owner, managerCoverageOwnerKey(owner)} {
			if key != "" && !managerCoverageContains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	sort.SliceStable(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	return keys
}

// ManagerCoverageSplitNames segments `--changed` into the owner names it carries.
//
// ⚠️ Resolution is against the KNOWN owner names, never against a split. Task names
// contain commas, so splitting first shatters them into fragments that match no owner
// and the gate fails open to every owner.
//
// The walk is greedy longest-match: at each position take the longest known key that
// starts there AND ends at a separator or at end-of-string, then advance past it. The
// boundary check is what makes `A, With Comma` one name and `A, B` two. Returns false
// when any part of the value cannot be placed — the caller reads that as "fail open",
// never as "dispatch the parts that did resolve".
func ManagerCoverageSplitNames(raw string, owners []string) ([]string, bool) {
	keys := managerCoverageOwnerKeys(owners)
	found := []string{}
	index, length := 0, len(raw)
	for index < length {
		for index < length && isManagerCoverageSkip(raw[index]) {
			index++
		}
		if index >= length {
			break
		}
		matched := false
		for _, key := range keys {
			if !strings.HasPrefix(raw[index:], key) {
				continue
			}
			after := index + len(key)
			for after < length && isManagerCoverageSpace(raw[after]) {
				after++
			}
			// ⚠️ Whitespace is NOT a terminator: the next non-blank character must be a
			// separator or end-of-string, so an unknown name that happens to decompose
			// into two known owners fails open whole-set rather than dispatching both.
			if after < length && !isManagerCoverageSeparator(raw[after]) {
				continue
			}
			found = append(found, key)
			index = after
			matched = true
			break
		}
		if !matched {
			return nil, false
		}
	}
	return found, true
}

// isManagerCoverageSkip reports whether a byte is leading whitespace or a separator.
func isManagerCoverageSkip(char byte) bool {
	return isManagerCoverageSpace(char) || isManagerCoverageSeparator(char)
}

// isManagerCoverageSpace reports whether a byte is horizontal whitespace.
func isManagerCoverageSpace(char byte) bool {
	return char == ' ' || char == '\t' || char == '\r'
}

// isManagerCoverageSeparator reports whether a byte separates two names.
func isManagerCoverageSeparator(char byte) bool {
	return char == ',' || char == '\n'
}

// ManagerCoverageResolve returns the owners a set of changed names selects.
//
// false is the fail-open signal, and it is deliberately whole-set rather than
// per-name: a name the tracked set cannot place means the delta and the tracked set
// disagree about what this round is looking at.
func ManagerCoverageResolve(names, owners []string) ([]string, bool) {
	matched := []string{}
	for _, name := range names {
		hits := []string{}
		for _, owner := range owners {
			if owner == name || managerCoverageOwnerKey(owner) == name {
				hits = append(hits, owner)
			}
		}
		if len(hits) == 0 {
			return nil, false
		}
		for _, hit := range hits {
			if !managerCoverageContains(matched, hit) {
				matched = append(matched, hit)
			}
		}
	}
	return matched, true
}

// ManagerCoverageGateConfig is one invocation's arguments.
type ManagerCoverageGateConfig struct {
	Tracked string
	Delta   string
	Changed string
	Subject string
}

// RunManagerCoverageGate is the CLI: 0 no-change, 10 change, 2 usage, 3 refused delta.
func RunManagerCoverageGate(config ManagerCoverageGateConfig, out, errOut io.Writer) int {
	if config.Tracked == "" {
		fmt.Fprintln(errOut, "manager-coverage-gate: --tracked is required")
		return ManagerCoverageUsage
	}
	owners, errMessage := ManagerCoverageReadOwners(config.Tracked)
	if errMessage != "" {
		fmt.Fprintf(errOut, "manager-coverage-gate: %s\n", errMessage)
		return ManagerCoverageUsage
	}

	verdict := ManagerCoverageNormaliseDelta(config.Delta)

	if managerCoverageNoChangeSpellings[verdict] {
		fmt.Fprintf(errOut, "⏸ %s — 0 coverage dispatches\n", managerCoverageNoChangeMarker)
		return managerCoverageEmit(nil, out)
	}

	if managerCoverageChangeSpellings[verdict] {
		selected := owners
		if names, ok := ManagerCoverageSplitNames(config.Changed, owners); ok && len(names) > 0 {
			if resolved, found := ManagerCoverageResolve(names, owners); found {
				selected = resolved
			}
		}
		if config.Subject != "" && !managerCoverageContains(selected, config.Subject) {
			selected = append(append([]string{}, selected...), config.Subject)
		}
		return managerCoverageEmit(selected, out)
	}

	fmt.Fprintf(errOut,
		"manager-coverage-gate: unrecognised delta %s — refused, dispatch nothing; accepted delta tokens: %s\n",
		PyRepr(config.Delta), managerCoverageAcceptedDeltaTokens())
	return ManagerCoverageUnrecognisedDelta
}

// managerCoverageAcceptedDeltaTokens lists every delta token the gate accepts, sorted,
// for the refusal line that names the contract.
func managerCoverageAcceptedDeltaTokens() string {
	tokens := make([]string, 0,
		len(managerCoverageNoChangeSpellings)+len(managerCoverageChangeSpellings))
	for token := range managerCoverageNoChangeSpellings {
		tokens = append(tokens, token)
	}
	for token := range managerCoverageChangeSpellings {
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	return strings.Join(tokens, ", ")
}

// managerCoverageContains reports whether list holds value.
func managerCoverageContains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// managerCoverageEmit prints one owner path per line and returns the verdict code.
func managerCoverageEmit(owners []string, out io.Writer) int {
	for _, owner := range owners {
		fmt.Fprintln(out, owner)
	}
	if len(owners) > 0 {
		return ManagerCoverageChange
	}
	return ManagerCoverageNoChange
}

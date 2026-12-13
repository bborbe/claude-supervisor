// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package mcpversiongap is the Go port of `scripts/mcp-version-gap.py`.
package mcpversiongap

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// releasePattern is a plain three-part release tag.
var releasePattern = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// pseudoPattern is a Go pseudo-version; the base is the release the commit sits after, which is
// what the gap is counted from.
var pseudoPattern = regexp.MustCompile(`^v(\d+\.\d+\.\d+)-.+$`)

// ParseReleases is the released tags from `gh release list`, in either its JSON or plain form.
//
// ⚠️ **Both forms are accepted so a recorded dump can be replayed**, which is what makes the
// comparison testable without a network. A JSON body that does not parse returns empty rather
// than raising — a malformed dump is a gap in the evidence, not a crash.
func ParseReleases(text string) []string {
	body := strings.TrimSpace(text)
	if body == "" {
		return nil
	}
	if body[0] == '[' || body[0] == '{' {
		var raw any
		if err := json.Unmarshal([]byte(body), &raw); err != nil {
			return nil
		}
		var entries []any
		switch v := raw.(type) {
		case []any:
			entries = v
		case map[string]any:
			entries = []any{v}
		}
		tags := make([]string, 0, len(entries))
		for _, entry := range entries {
			obj, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			tag, _ := obj["tagName"].(string)
			if tag == "" {
				tag, _ = obj["tag_name"].(string)
			}
			tags = append(tags, tag)
		}
		return tags
	}
	var tags []string
	for _, line := range strings.Split(body, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.HasPrefix(fields[0], "v") {
			tags = append(tags, fields[0])
		}
	}
	return tags
}

// ModuleRepo is the GitHub repo a module path names.
//
// ⚠️ **Only a `github.com` path resolves**, and only its first two segments: a `/vN` suffix and a
// `/cmd/…` tail are module-path noise rather than the repo.
func ModuleRepo(module string) string {
	if module == "" {
		return ""
	}
	parts := strings.Split(module, "/")
	if len(parts) >= 3 && parts[0] == "github.com" {
		return parts[1] + "/" + parts[2]
	}
	return ""
}

// Semver is the `(major, minor, patch)` triple, or nil when the tag is not a plain release.
//
// ⚠️ **The `v` prefix is required.** `1.2.3` returns nil, so a release list and a build-info
// string that spell the same version differently do not compare — normalising here would hide a
// real mismatch rather than surface it.
func Semver(tag string) []int {
	match := releasePattern.FindStringSubmatch(tag)
	if match == nil {
		return nil
	}
	out := make([]int, 3)
	for i := 1; i <= 3; i++ {
		n, err := strconv.Atoi(match[i])
		if err != nil {
			return nil
		}
		out[i-1] = n
	}
	return out
}

// ClassifyVersion is the version's kind and the base a gap is counted from.
//
// ⚠️ **A pre-release tag like `v1.2.3-rc1` is `pseudo`, not `release`.** A pre-release is not a
// shipped version, and counting one as a release would report a gap as closed.
func ClassifyVersion(version string) (kind, base string) {
	if version == "" {
		return "unknown", ""
	}
	if releasePattern.MatchString(version) {
		return "release", version
	}
	if match := pseudoPattern.FindStringSubmatch(version); match != nil {
		return "pseudo", "v" + match[1]
	}
	if version == "(devel)" || version == "devel" {
		return "devel", ""
	}
	return "unknown", ""
}

// The reading's two terminal states.
const (
	StateAgreement = "agreement"
	StateDivergent = "divergent"
	StateUnread    = "unread"
)

// LatestRelease is the highest release by SEMVER.
//
// ⚠️ **Never the list's head.** `gh release list` orders by creation date, so a backport cut on an
// older minor after a newer minor appears first — taking the head would read a binary on the
// backport as agreement while a newer release exists.
func LatestRelease(releases []string) string {
	latest := ""
	var latestKey []int
	for _, tag := range releases {
		key := Semver(tag)
		if key == nil {
			continue
		}
		if latestKey == nil || semverGreater(key, latestKey) {
			latest, latestKey = tag, key
		}
	}
	return latest
}

// semverGreater reports whether a is a higher version than b.
func semverGreater(a, b []int) bool {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// Compare is the reading: state, both versions, and the gap.
//
// ⚠️ **Agreement is exact equality of a RELEASE tag with the latest release**, never a prefix or a
// semver-ordering coincidence. A pseudo-version whose base happens to be the latest release does
// NOT agree, because it was built from a commit no tag points at — which is the defect this
// function exists to name.
func Compare(running string, releases []string) (state, latest, gap string) {
	latest = LatestRelease(releases)
	if latest == "" {
		return StateUnread, "", ""
	}
	if running == "" {
		return StateUnread, latest, ""
	}
	kind, base := ClassifyVersion(running)
	if running == latest && kind == "release" {
		return StateAgreement, latest, "0"
	}
	// ⚠️ **The gap is counted only from a base INSIDE the fetched window.** Three arms, and the
	// third is the one a careless port loses: the base is a known release → count the releases
	// strictly newer; the base is newer than every fetched release → "ahead", not "0 behind";
	// anything else → the distance is unknown and stays empty. Returning a number in the third
	// case would be a fabricated gap.
	if base != "" {
		baseKey := Semver(base)
		if baseKey != nil {
			var keys [][]int
			for _, tag := range releases {
				if key := Semver(tag); key != nil {
					keys = append(keys, key)
				}
			}
			if containsKey(keys, baseKey) {
				newer := 0
				for _, key := range keys {
					if semverGreater(key, baseKey) {
						newer++
					}
				}
				return StateDivergent, latest, strconv.Itoa(newer)
			}
			if len(keys) > 0 && semverGreater(baseKey, maxKey(keys)) {
				return StateDivergent, latest, "ahead"
			}
		}
	}
	return StateDivergent, latest, ""
}

// containsKey reports whether keys holds an equal triple.
func containsKey(keys [][]int, want []int) bool {
	for _, key := range keys {
		if key[0] == want[0] && key[1] == want[1] && key[2] == want[2] {
			return true
		}
	}
	return false
}

// maxKey is the highest triple in keys.
func maxKey(keys [][]int) []int {
	highest := keys[0]
	for _, key := range keys[1:] {
		if semverGreater(key, highest) {
			highest = key
		}
	}
	return highest
}

// ExitCodes is the state → process exit code contract.
//
// ⚠️ **The three codes are a contract, not a convenience.** A caller checking `$?` reads 1 as
// "the binary diverges from the latest release" and 2 as "the tool could not tell" — so any path
// that cannot answer must reach 2. A crash exits 1, which is why `main` must never let an error
// escape: a typo'd dump path would otherwise report a version divergence.
var ExitCodes = map[string]int{
	StateAgreement: 0,
	StateDivergent: 1,
	StateUnread:    2,
}

// ExitCode is the process exit code for a state, defaulting to 2 for anything unrecognised.
//
// ⚠️ **The default is `unread`, never `agreement`.** An unknown state is a tool that could not
// tell, and reporting that as exit 0 would be a silent all-clear.
func ExitCode(state string) int {
	if code, ok := ExitCodes[state]; ok {
		return code
	}
	return 2
}

// Reading is one comparison's full result, as the renderers read it.
type Reading struct {
	State       string
	Running     string
	RunningKind string
	Revision    string
	Released    string
	// Gap is the count as text: a number, "ahead", or empty for unknown.
	Gap   string
	Ahead bool
	Error string
	// Binary, PID and Port describe where the reading came from.
	Binary string
	PID    int
	Port   int
	// Overrides names the sides whose version was FED rather than measured.
	Overrides []string
}

// RenderLine is ONE line for a round's own render: the state, both sides, and the gap.
//
// ⚠️ **A pseudo build shows its commit and a devel build says `(devel)`** — the running side is
// otherwise just a version string that would look identical to a release it is not.
//
// ⚠️ **`ahead` and `unknown` must read differently.** "gap unknown (ahead of every fetched
// release)" and "gap unknown" are different facts, and collapsing them would hide the case where
// the binary is newer than anything fetched.
func RenderLine(r Reading) string {
	running := r.Running
	if running == "" {
		running = "unknown"
	}
	switch r.RunningKind {
	case "pseudo":
		revision := r.Revision
		if revision == "" {
			revision = "?"
		}
		if len(revision) > 12 {
			revision = revision[:12]
		}
		running += " (commit " + revision + ")"
	case "devel":
		running += " (devel)"
	}
	released := r.Released
	if released == "" {
		released = "unknown"
	}
	switch r.State {
	case StateAgreement:
		return "MCP server " + running + " · released " + released + " · agreement, gap 0"
	case StateDivergent:
		gapText := "gap unknown"
		if r.Gap != "" {
			gapText = "gap " + r.Gap
		} else if r.Ahead {
			gapText = "gap unknown (ahead of every fetched release)"
		}
		return "MCP server " + running + " · released " + released + " · DIVERGENT, " + gapText
	}
	return "MCP server " + running + " · released " + released + " · UNREAD — " + r.Error
}

// Render is the human report: a named state first, then both sides and the gap.
//
// ⚠️ **The state leads, so a reader who stops at line one still learns the verdict.** Every other
// line is evidence for it.
//
// ⚠️ **A FED side is announced.** A reading whose running or released version was supplied by a
// flag is not a measurement, and reporting it as one would make a proof-of-agreement run look
// like a live observation.
func Render(r Reading) string {
	lines := []string{"MCP SERVER VERSION: " + r.State}
	if r.Binary != "" {
		where := "port " + strconv.Itoa(r.Port)
		if r.PID != 0 {
			where = "pid " + strconv.Itoa(r.PID) + ", port " + strconv.Itoa(r.Port)
		}
		lines = append(lines, "  binary:   "+r.Binary+" ("+where+")")
	}
	running := r.Running
	if running == "" {
		running = "unknown"
	}
	switch r.RunningKind {
	case "pseudo":
		revision := r.Revision
		if revision == "" {
			revision = "?"
		}
		if len(revision) > 12 {
			revision = revision[:12]
		}
		running += " (pseudo-version, commit " + revision + ")"
	case "devel":
		running += " (built from a working tree)"
	case "release":
		running += " (released tag)"
	}
	lines = append(lines, "  running:  "+running)
	released := r.Released
	if released == "" {
		released = "unknown"
	}
	lines = append(lines, "  released: "+released)
	switch r.State {
	case StateAgreement:
		lines = append(lines, "  gap:      0")
	case StateDivergent:
		switch {
		case r.Gap != "":
			lines = append(lines, "  gap:      "+r.Gap+" release(s) behind")
		case r.Ahead:
			lines = append(lines, "  gap:      unknown — the running base is newer than every fetched release")
		default:
			lines = append(lines, "  gap:      unknown — the running base is outside the fetched window")
		}
	default:
		why := r.Error
		if why == "" {
			why = "the reading could not be taken"
		}
		lines = append(lines, "  why:      "+why)
	}
	for _, side := range r.Overrides {
		flag := "--" + side + "-version"
		if side == "released" {
			flag = "--released-tag"
		}
		lines = append(lines, "  ⚠️ "+side+" version was FED ("+flag+"), not measured")
	}
	return strings.Join(lines, "\n")
}

// DefaultRepo is the fallback when the binary's module names no GitHub repo.
const DefaultRepo = "bborbe/claude-supervisor"

// ProbeDeps are the reads one probe needs.
type ProbeDeps struct {
	// ResolvePIDs is the port lookup, skipped when a pid is named.
	ResolvePIDs func(port int) ([]int, string)
	// ResolveBinary is the pid lookup, skipped when a binary is named.
	ResolveBinary func(pid int) (string, string)
	// ReadBuildInfo reads the module, version and revision of a binary.
	ReadBuildInfo func(binary string) (BuildInfo, string)
	// ReadReleases reads a repo's released tags.
	ReadReleases func(repo string) ([]string, string)
}

// ProbeArgs are the caller's inputs.
type ProbeArgs struct {
	Port             int
	Repo             string
	PID              int
	Binary           string
	RunningOverride  string
	ReleasedOverride string
}

// Probe is the whole reading, with every side's failure named rather than folded away.
//
// ⚠️ **The repo the releases are read from follows the BINARY, not this tool's default.** The
// daemon and the plugin live in one repo but do not share a version stream: a binary built from
// `bborbe/claude-wrapper` reports v0.94.x while `bborbe/claude-supervisor` tags v0.412.x, so
// comparing the two reads as a permanent, meaningless DIVERGENT. `go version -m` already names
// the module the binary was built from; that is the repo to compare against. An explicit `--repo`
// still wins, and a module naming no GitHub repo falls back to the default.
func Probe(args ProbeArgs, deps ProbeDeps) Reading {
	reading := Reading{Port: args.Port, PID: args.PID}

	running := args.RunningOverride
	if running == "" {
		binary := args.Binary
		if binary == "" {
			pids, reason := deps.ResolvePIDs(args.Port)
			if reason != "" {
				return unread(reading, reason)
			}
			// More than one listener is not a single reading; name it rather than pick one.
			if len(pids) != 1 {
				return unread(reading, "port "+strconv.Itoa(args.Port)+" has "+
					strconv.Itoa(len(pids))+" listeners; name one with --pid")
			}
			reading.PID = pids[0]
			path, reason := deps.ResolveBinary(pids[0])
			if reason != "" {
				return unread(reading, reason)
			}
			binary = path
		}
		reading.Binary = binary
		info, reason := deps.ReadBuildInfo(binary)
		if reason != "" {
			return unread(reading, reason)
		}
		reading.Revision = info.Revision
		running = info.Version
		args.Repo = firstNonEmpty(args.Repo, ModuleRepo(info.Module))
	}

	repo := firstNonEmpty(args.Repo, DefaultRepo)

	var tags []string
	if args.ReleasedOverride != "" {
		tags = []string{args.ReleasedOverride}
		reading.Overrides = append(reading.Overrides, "released")
	} else {
		read, reason := deps.ReadReleases(repo)
		if reason != "" {
			return unread(reading, reason)
		}
		tags = read
	}
	if args.RunningOverride != "" {
		reading.Overrides = append(reading.Overrides, "running")
	}

	state, latest, gap := Compare(running, tags)
	reading.State, reading.Released, reading.Gap = state, latest, gap
	reading.Running = running
	reading.RunningKind, _ = ClassifyVersion(running)
	return reading
}

// unread is a reading that could not be taken.
func unread(reading Reading, reason string) Reading {
	reading.State = StateUnread
	reading.Error = reason
	return reading
}

// firstNonEmpty is the first non-empty argument.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

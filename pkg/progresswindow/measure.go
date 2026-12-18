// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
)

var (
	defaultWindow = 15 * time.Minute
	lookbackCap   = 60 * time.Minute
	orientation   = 20 * time.Minute
	freshWindow   = 2 * time.Minute
)

// Options are the parsed CLI arguments.
type Options struct {
	Session  string
	Anchor   string
	Since    string
	Until    string
	Coverage string
	Claim    string
	Now      string
	JSON     bool
	Clock    libtime.CurrentDateTimeGetter
	// VaultAPI answers the anchor task's `goals` list from the vault-api task
	// projection. nil answers no goals (fail-closed, never a fabricated link).
	VaultAPI pkg.VaultAPIClient
}

// Status is the registry status projection.
type Status struct {
	Status any `json:"status"`
}

// CoverageInfo is the coverage file projection.
type CoverageInfo struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Rows   int    `json:"rows"`
}

// Sources is the report's sources block.
type Sources struct {
	Transcripts  []string      `json:"transcripts"`
	Registry     *Status       `json:"registry"`
	VaultRoot    string        `json:"vault_root"`
	WrittenRoots []string      `json:"written_roots"`
	WorktreeRead bool          `json:"worktree_read"`
	Coverage     *CoverageInfo `json:"coverage"`
}

// BoxesInfo is the report's boxes block.
type BoxesInfo struct {
	Total int      `json:"total"`
	Open  []string `json:"open"`
}

// TopRepeat is the most repeated call group.
type TopRepeat struct {
	Count int    `json:"count"`
	Label string `json:"label"`
}

// Activity is the report's activity block.
type Activity struct {
	ToolCalls int        `json:"tool_calls"`
	Wrote     int        `json:"wrote"`
	Reads     int        `json:"reads"`
	TopRepeat *TopRepeat `json:"top_repeat"`
}

// Pending is the trailing call in flight.
type Pending struct {
	Name   string `json:"name"`
	Since  string `json:"since"`
	AgeS   int    `json:"age_s"`
	BoundS int    `json:"bound_s"`
}

// Report is the measured progress window report.
type Report struct {
	Session        string        `json:"session"`
	Anchor         string        `json:"anchor"`
	Since          string        `json:"since"`
	Until          string        `json:"until"`
	Now            string        `json:"now"`
	SinceSource    string        `json:"since_source"`
	Capped         bool          `json:"capped"`
	Verdict        string        `json:"verdict"`
	Subtype        *string       `json:"subtype"`
	ShortPath      bool          `json:"short_path"`
	Sources        Sources       `json:"sources"`
	Boxes          BoxesInfo     `json:"boxes"`
	Observations   []Observation `json:"observations"`
	Moved          []Observation `json:"moved"`
	Toward         []string      `json:"toward"`
	Activity       Activity      `json:"activity"`
	Pending        *Pending      `json:"pending"`
	SessionStarted *string       `json:"session_started"`
	Claim          ClaimResult   `json:"claim"`
	Wait           *Wait         `json:"wait"`
	Drift          []Observation `json:"drift"`
	Blocked        *Blocked      `json:"blocked"`
	Block          string        `json:"block"`
}

// UnknownReport is the report for an unreadable source.
type UnknownReport struct {
	Session   string  `json:"session"`
	Anchor    string  `json:"anchor"`
	Since     *string `json:"since"`
	Until     *string `json:"until"`
	Verdict   string  `json:"verdict"`
	Reason    string  `json:"reason"`
	ShortPath bool    `json:"short_path"`
}

func defaultSince(stateDir, session string, until time.Time) (time.Time, string) {
	path := filepath.Join(stateDir, "drive-"+session+".json")
	if last := lastRun(path); last != nil && last.Before(until) {
		return *last, "since last drive"
	}
	return until.Add(-defaultWindow), "default 15 min"
}

func lastRun(path string) *time.Time {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	decoded, ok := DecodeJSON(string(raw))
	if !ok {
		return nil
	}
	object, ok := decoded.(*JSONObject)
	if !ok {
		return nil
	}
	last, err := ParseTS(object.value("last_run"))
	if err != nil || last == nil {
		return nil
	}
	return last
}

func derefOr(value *string, fallback string) string {
	if value != nil && *value != "" {
		return *value
	}
	return fallback
}

type times struct {
	now, until, since time.Time
	sinceSource       string
	capped            bool
}

func resolveTimes(args Options) (times, error) {
	result := times{}
	clock := args.Clock
	if clock == nil {
		clock = libtime.NewCurrentDateTime()
	}
	result.now = clock.Now().Time().UTC()
	if args.Now != "" {
		parsed, err := ParseTS(args.Now)
		if err != nil || parsed == nil {
			return result, &UnknownError{Message: "invalid --now"}
		}
		result.now = *parsed
	}
	result.until = result.now
	if args.Until != "" {
		parsed, err := ParseTS(args.Until)
		if err != nil || parsed == nil {
			return result, &UnknownError{Message: "invalid --until"}
		}
		result.until = *parsed
	}
	if args.Since != "" {
		parsed, err := ParseTS(args.Since)
		if err != nil || parsed == nil {
			return result, &UnknownError{Message: "invalid --since"}
		}
		result.since, result.sinceSource = *parsed, "--since"
	} else {
		result.since, result.sinceSource = defaultSince(EnvDir("SUPERVISOR_STATE_DIR", "state"), args.Session, result.until)
	}
	if result.since.Before(result.until.Add(-lookbackCap)) {
		result.since = result.until.Add(-lookbackCap)
		result.capped = true
	}
	if !result.since.Before(result.until) {
		return result, &UnknownError{Message: "window empty: since " + ISO(result.since) + " is not before until " + ISO(result.until)}
	}
	return result, nil
}

type anchorState struct {
	vault, rel           string
	working              string
	mtime                time.Time
	fresh                bool
	startText, endText   *string
	startBoxes, endBoxes BoxSet
}

func loadAnchor(args Options, ts times) (anchorState, error) {
	state := anchorState{}
	anchor := ResolveAnchor(args.Anchor)
	raw, err := os.ReadFile(anchor)
	if err != nil {
		return state, &UnknownError{Message: "anchor unreadable: " + args.Anchor + " (" + pyStrerror(err) + ") — a relative anchor resolves against the cwd, so pass an absolute path when the session works outside the vault"}
	}
	state.working = string(raw)
	info, err := os.Stat(anchor)
	if err != nil {
		return state, &UnknownError{Message: "anchor unreadable: " + args.Anchor + " (" + pyStrerror(err) + ")"}
	}
	state.mtime = info.ModTime().UTC()
	vaultPtr := Toplevel(anchor)
	if vaultPtr == nil {
		return state, &UnknownError{Message: "anchor is not inside a git repository: " + args.Anchor}
	}
	state.vault = *vaultPtr
	rel, err := filepath.Rel(state.vault, anchor)
	if err != nil {
		return state, &UnknownError{Message: err.Error()}
	}
	state.rel = rel
	state.fresh = absDuration(ts.now.Sub(ts.until)) <= freshWindow
	state.startText = showAt(vaultPtr, LastRevBefore(state.vault, ts.since, rel), rel)
	state.endText = endTextAt(state.vault, rel, ts.until, state.fresh, state.working)
	state.startBoxes = Boxes(deref(state.startText))
	state.endBoxes = Boxes(deref(state.endText))
	return state, nil
}

func showAt(vault *string, rev *string, rel string) *string {
	if vault == nil || rev == nil {
		return nil
	}
	return Show(*vault, *rev, rel)
}

// anchorGoals reads the anchor task's declared goals from the vault-api task
// projection, matched by vault and vault-relative path. A nil client or a read
// error answers nil — fail-closed, never a fabricated goal link.
func anchorGoals(client pkg.VaultAPIClient, vaultPath, relPath string) []string {
	if client == nil || relPath == "" {
		return nil
	}
	ctx := context.Background()
	start := time.Now()
	rows, err := client.ListFields(ctx, "task", []string{"vault", "path", "goals"})
	if err != nil {
		// One audit line per boundary call — the failure branch.
		glog.Warningf(
			"vault-api list task rows fields=vault,path,goals rows=0 elapsed_ms=%d err=%v",
			time.Since(start).Milliseconds(),
			err,
		)
		return nil
	}
	glog.Infof(
		"vault-api list task rows fields=vault,path,goals rows=%d elapsed_ms=%d",
		len(rows),
		time.Since(start).Milliseconds(),
	)
	wantVault := filepath.Base(vaultPath)
	wantRel := filepath.ToSlash(relPath)
	for _, row := range rows {
		if filepath.ToSlash(row.Path) != wantRel {
			continue
		}
		if row.Vault != "" && wantVault != "" && row.Vault != wantVault {
			continue
		}
		return GoalNamesFromRow(row.Goals)
	}
	return nil
}

func endTextAt(vault, rel string, until time.Time, fresh bool, working string) *string {
	if fresh {
		return &working
	}
	rev := LastRevBefore(vault, until, rel)
	if rev == nil {
		return nil
	}
	return Show(vault, *rev, rel)
}

func splitCalls(calls *Calls, since, until time.Time) ([]*Call, []*Call) {
	upto, window := []*Call{}, []*Call{}
	for _, call := range calls.Values() {
		if call.TS.After(until) {
			continue
		}
		upto = append(upto, call)
		if !call.TS.Before(since) && !IsSelf(call) {
			window = append(window, call)
		}
	}
	return upto, window
}

func writtenAndRoots(upto []*Call, vault string) (map[string]bool, []string) {
	written := map[string]bool{}
	for _, call := range upto {
		if !WriteTools[call.Name] {
			continue
		}
		for _, path := range WrittenPaths(call) {
			resolved, err := filepath.Abs(expandUser(path))
			if err != nil {
				resolved = expandUser(path)
			}
			if real, realErr := filepath.EvalSymlinks(resolved); realErr == nil {
				resolved = real
			}
			written[resolved] = true
		}
	}
	rootSet := map[string]bool{}
	for path := range written {
		if root := Toplevel(path); root != nil && *root != vault {
			rootSet[*root] = true
		}
	}
	roots := make([]string, 0, len(rootSet))
	for root := range rootSet {
		roots = append(roots, root)
	}
	sort.Strings(roots)
	return written, roots
}

func loadCoverageFor(args Options, endBoxes, startBoxes BoxSet) (map[string]string, *CoverageInfo, error) {
	if args.Coverage == "" {
		return nil, nil, nil
	}
	anchorBoxes := endBoxes
	if len(endBoxes.Order) == 0 {
		anchorBoxes = startBoxes
	}
	loaded, digest, err := LoadCoverage(args.Coverage, anchorBoxes)
	if err != nil {
		return nil, nil, err
	}
	absCoverage, _ := filepath.Abs(args.Coverage)
	return loaded, &CoverageInfo{Path: absCoverage, SHA256: digest, Rows: len(loaded)}, nil
}

type observationInputs struct {
	vault, rel         string
	since, until       time.Time
	fresh              bool
	working            string
	mtime              time.Time
	startText, endText *string
	window             []*Call
	written            map[string]bool
	roots              []string
	ratings            map[string]string
}

func collectObservations(in observationInputs) ([]Observation, error) {
	repos := append([]string{in.vault}, in.roots...)
	bases := append([]string{in.vault}, in.roots...)
	obs := []Observation{}
	commits, err := CommitsBetween(in.vault, in.since, in.until, &in.rel)
	if err != nil {
		return nil, err
	}
	for _, commit := range commits {
		before := Show(in.vault, commit.SHA+"^", in.rel)
		after := Show(in.vault, commit.SHA, in.rel)
		obs = append(obs, AnchorObservations(before, after, commit.SHA, commit.When, in.ratings, repos, bases)...)
	}
	headText := Show(in.vault, "HEAD", in.rel)
	if in.fresh && in.working != deref(headText) && !in.mtime.Before(in.since) && !in.mtime.After(in.until) {
		obs = append(obs, AnchorObservations(headText, &in.working, "worktree", in.mtime, in.ratings, repos, bases)...)
	}
	for _, root := range in.roots {
		rootObs, err := codeAndWorktreeObs(in, root)
		if err != nil {
			return nil, err
		}
		obs = append(obs, rootObs...)
	}
	sort.SliceStable(obs, func(i, j int) bool { return obs[i].TS < obs[j].TS })
	return obs, nil
}

func codeAndWorktreeObs(in observationInputs, root string) ([]Observation, error) {
	codeObs, err := CodeObservations(root, in.since, in.until, in.written)
	if err != nil {
		return nil, err
	}
	obs := append([]Observation{}, codeObs...)
	if !in.fresh {
		return obs, nil
	}
	var mineTS []time.Time
	for _, call := range in.window {
		if !WriteTools[call.Name] {
			continue
		}
		for _, path := range WrittenPaths(call) {
			if top := Toplevel(path); top != nil && *top == root {
				mineTS = append(mineTS, call.TS)
				break
			}
		}
	}
	if len(mineTS) == 0 {
		return obs, nil
	}
	last := mineTS[0]
	for _, stamp := range mineTS[1:] {
		if stamp.After(last) {
			last = stamp
		}
	}
	if diff := WorktreeObservation(root, in.written, last); diff != nil {
		obs = append(obs, *diff)
	}
	return obs, nil
}

func splitMoved(obs []Observation, scopeText string) ([]Observation, []Observation) {
	ruled := ScopePaths(scopeText)
	moved, drift := []Observation{}, []Observation{}
	for _, o := range obs {
		if o.Grade != "A" && o.Grade != "B" {
			continue
		}
		if RuledOut(o.Paths, ruled) {
			drift = append(drift, o)
		} else {
			moved = append(moved, o)
		}
	}
	return moved, drift
}

type callGroups struct {
	groups map[GroupKey][]*Call
	order  []GroupKey
	topKey *GroupKey
	topLen int
}

func buildGroups(window []*Call) callGroups {
	result := callGroups{groups: map[GroupKey][]*Call{}}
	for _, call := range window {
		if call.Result == "" {
			continue
		}
		key := GroupKey{Label: Label(call), Result: call.Result}
		if _, exists := result.groups[key]; !exists {
			result.order = append(result.order, key)
		}
		result.groups[key] = append(result.groups[key], call)
	}
	for _, key := range result.order {
		if len(result.groups[key]) > result.topLen {
			k := key
			result.topKey = &k
			result.topLen = len(result.groups[key])
		}
	}
	return result
}

func buildActivity(window []*Call, groups callGroups) (Activity, []*Call) {
	wrote := []*Call{}
	for _, call := range window {
		if IsWrite(call) {
			wrote = append(wrote, call)
		}
	}
	activity := Activity{ToolCalls: len(window), Wrote: len(wrote), Reads: len(window) - len(wrote)}
	if groups.topKey != nil && groups.topLen > 1 {
		activity.TopRepeat = &TopRepeat{Count: groups.topLen, Label: truncateRunes(groups.topKey.Label, 120)}
	}
	return activity, wrote
}

func buildPending(upto []*Call, until time.Time) *Pending {
	var openCalls []*Call
	for _, call := range upto {
		if (call.ResultTS == nil || call.ResultTS.After(until)) && !IsSelf(call) {
			openCalls = append(openCalls, call)
		}
	}
	if len(openCalls) == 0 {
		return nil
	}
	last := openCalls[0]
	for _, call := range openCalls[1:] {
		if call.TS.After(last.TS) {
			last = call
		}
	}
	var done []float64
	for _, call := range upto {
		if call.Name == last.Name && call.ResultTS != nil && !call.ResultTS.After(until) {
			done = append(done, call.ResultTS.Sub(call.TS).Seconds())
		}
	}
	bound := float64(runningNoHistory)
	if len(done) > 0 {
		bound = math.Max(runningFloor, 2*median(done))
	}
	return &Pending{
		Name: last.Name, Since: ISO(last.TS),
		AgeS: int(until.Sub(last.TS).Seconds()), BoundS: int(bound),
	}
}

func resolveStarted(registry *JSONObject, first *time.Time) (*time.Time, error) {
	if registry != nil && truthyJSON(registry.value("startedAt")) {
		parsed, err := ParseTS(registry.value("startedAt"))
		if err != nil {
			return nil, &UnknownError{Message: "invalid registry startedAt"}
		}
		return parsed, nil
	}
	return first, nil
}

func openBoxes(endBoxes BoxSet) []string {
	open := []string{}
	for _, id := range endBoxes.Order {
		if !endBoxes.Boxes[id].Checked {
			open = append(open, id)
		}
	}
	return open
}

func determineVerdict(in verdictInputs) (string, string) {
	switch {
	case len(in.endBoxes.Order) > 0 && len(in.openBoxes) == 0:
		return "DONE-CANDIDATE", ""
	case len(in.moved) > 0:
		return "PROGRESSING", ""
	case in.pending != nil && in.pending.AgeS < in.pending.BoundS:
		return "TOOL-RUNNING", ""
	case in.blocked != nil:
		return "BLOCKED-OPERATOR", ""
	case in.wait != nil && in.wait.State == "WAITING-OK":
		return "WAITING-OK", ""
	case in.wait != nil:
		return "WAITING-STALE", ""
	case in.started != nil && in.started.After(in.until.Add(-orientation)):
		return "ORIENTING", ""
	case len(in.window) == 0:
		return "IDLE", ""
	}
	if len(in.drift) > 0 {
		return "BUSY-NO-MOVE", "DRIFT"
	}
	return "BUSY-NO-MOVE", ClassifyBusy(in.groups, in.window, in.wrote)
}

type verdictInputs struct {
	endBoxes     BoxSet
	openBoxes    []string
	moved, drift []Observation
	pending      *Pending
	blocked      *Blocked
	wait         *Wait
	started      *time.Time
	until        time.Time
	window       []*Call
	groups       map[GroupKey][]*Call
	wrote        []*Call
}

func computeToward(moved []Observation, goalBoxes []string) []string {
	toward := []string{}
	for _, o := range moved {
		boxes := o.Boxes
		if len(boxes) == 0 {
			boxes = []string{""}
		}
		for _, box := range boxes {
			chain := "untagged"
			if box != "" {
				parts := make([]string, 0, 1+len(goalBoxes))
				parts = append(parts, "Task "+box)
				for _, goal := range goalBoxes {
					parts = append(parts, "Goal "+goal)
				}
				chain = strings.Join(parts, " → ")
			}
			if !containsString(toward, chain) {
				toward = append(toward, chain)
			}
		}
	}
	return toward
}

// Measure computes the measured progress window.
//
//nolint:funlen // one linear pipeline; the branches live in the helpers above
func Measure(args Options) (*Report, error) {
	ts, err := resolveTimes(args)
	if err != nil {
		return nil, err
	}
	report := &Report{
		Session: args.Session, Anchor: filepath.Clean(args.Anchor), Since: ISO(ts.since), Until: ISO(ts.until),
		Now: ISO(ts.now), SinceSource: ts.sinceSource, Capped: ts.capped,
	}
	transcripts, err := FindTranscripts(EnvDir("SUPERVISOR_PROJECTS_DIR", "projects"), args.Session)
	if err != nil {
		return nil, err
	}
	registry := FindRegistry(EnvDir("SUPERVISOR_SESSIONS_DIR", "sessions"), args.Session)
	if len(transcripts) == 0 && registry == nil {
		return nil, &UnknownError{Message: "session " + args.Session + " is known to neither the registry nor any transcript"}
	}
	calls, first, err := LoadCalls(transcripts)
	if err != nil {
		return nil, err
	}
	anchor, err := loadAnchor(args, ts)
	if err != nil {
		return nil, err
	}
	report.Anchor = ResolveAnchor(args.Anchor)
	upto, window := splitCalls(calls, ts.since, ts.until)
	written, roots := writtenAndRoots(upto, anchor.vault)
	ratings, coverage, err := loadCoverageFor(args, anchor.endBoxes, anchor.startBoxes)
	if err != nil {
		return nil, err
	}
	obs, err := collectObservations(observationInputs{
		vault: anchor.vault, rel: anchor.rel, since: ts.since, until: ts.until, fresh: anchor.fresh,
		working: anchor.working, mtime: anchor.mtime, startText: anchor.startText, endText: anchor.endText,
		window: window, written: written, roots: roots, ratings: ratings,
	})
	if err != nil {
		return nil, err
	}
	moved, drift := splitMoved(obs, derefOr(anchor.endText, anchor.working))
	grouped := buildGroups(window)
	activity, wrote := buildActivity(window, grouped)
	pending := buildPending(upto, ts.until)
	started, err := resolveStarted(registry, first)
	if err != nil {
		return nil, err
	}
	open := openBoxes(anchor.endBoxes)
	wait := WaitState(args.Session, ts.now)
	blocked := BlockedState(derefOr(anchor.endText, anchor.working))
	verdict, subtype := determineVerdict(verdictInputs{
		endBoxes: anchor.endBoxes, openBoxes: open, moved: moved, drift: drift, pending: pending,
		blocked: blocked, wait: wait, started: started, until: ts.until, window: window,
		groups: grouped.groups, wrote: wrote,
	})
	var claimRaw *string
	if args.Claim != "" {
		value := args.Claim
		claimRaw = &value
	}
	known := map[string]bool{}
	for _, id := range anchor.startBoxes.Order {
		known[id] = true
	}
	for _, id := range anchor.endBoxes.Order {
		known[id] = true
	}
	claim := EvaluateClaim(claimRaw, obs, anchor.startBoxes, known, ratings, roots, anchor.vault, ts.since,
		ProgressLines(deref(anchor.startText)))
	base := filepath.Base(report.Anchor)
	taskName := strings.TrimSuffix(base, filepath.Ext(base))
	toward := computeToward(moved, GoalLinks(anchor.vault, taskName, anchorGoals(args.VaultAPI, anchor.vault, anchor.rel)))
	var subtypePtr *string
	if subtype != "" {
		subtypePtr = &subtype
	}
	var sessionStarted *string
	if started != nil {
		formatted := ISO(*started)
		sessionStarted = &formatted
	}
	var registryStatus *Status
	if registry != nil {
		registryStatus = &Status{Status: registry.value("status")}
	}
	report.Subtype = subtypePtr
	report.Verdict = verdict
	report.ShortPath = verdict == "PROGRESSING" && claim.Result == "backed" && claim.Grade != nil && *claim.Grade == "A"
	report.Sources = Sources{
		Transcripts: transcripts, Registry: registryStatus, VaultRoot: anchor.vault,
		WrittenRoots: roots, WorktreeRead: anchor.fresh, Coverage: coverage,
	}
	report.Boxes = BoxesInfo{Total: len(anchor.endBoxes.Order), Open: open}
	report.Observations = obs
	report.Moved = moved
	report.Toward = toward
	report.Activity = activity
	report.Pending = pending
	report.SessionStarted = sessionStarted
	report.Claim = claim
	report.Wait = wait
	report.Drift = drift
	report.Blocked = blocked
	report.Block = Render(report)
	return report, nil
}

func absDuration(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}

func median(values []float64) float64 {
	sorted := append([]float64{}, values...)
	sort.Float64s(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// Render renders the report's text block.
func Render(report *Report) string {
	head := "⏱ Window " + LocalHM(report.Since) + "–" + LocalHM(report.Until) +
		" (" + report.SinceSource + ", measured): "
	verdict := report.Verdict
	if report.Subtype != nil && *report.Subtype != "" {
		verdict += "/" + *report.Subtype
	}
	lines := []string{head + verdict}
	lines = append(lines, renderMoved(report.Moved)...)
	toward := "none"
	if len(report.Toward) > 0 {
		toward = strings.Join(report.Toward, " · ")
	}
	lines = append(lines, "  Toward:    "+toward)
	lines = append(lines, renderSubject(report))
	for _, o := range report.Drift {
		lines = append(lines, "  Drift:     "+o.Grade+"  "+truncateRunes(firstLine(o.Text), 80)+" (out of scope)")
	}
	if report.Blocked != nil {
		lines = append(lines, "  Blocked:   class "+report.Blocked.Class+" — "+report.Blocked.Reason)
	}
	lines = append(lines, "  Activity:  "+renderActivity(report.Activity))
	if report.Wait != nil {
		lines = append(lines, "  Waiting:   "+renderWait(report.Wait))
	}
	lines = append(lines, "  Claim:     "+renderClaim(report.Claim))
	return strings.Join(lines, "\n")
}

func renderMoved(moved []Observation) []string {
	if len(moved) == 0 {
		return []string{"  Moved:     none"}
	}
	lines := []string{}
	for i, o := range moved {
		tag := "             "
		if i == 0 {
			tag = "  Moved:     "
		}
		ref := ""
		if o.Kind != "commit" && o.Kind != "diff" {
			if o.Ref == "worktree" {
				ref = " (uncommitted)"
			} else {
				ref = " (commit " + shaShort(o.Ref) + ")"
			}
		}
		lines = append(lines, tag+o.Grade+"  "+truncateRunes(firstLine(o.Text), 100)+ref)
	}
	return lines
}

func renderSubject(report *Report) string {
	var movedBoxes []string
	for _, o := range report.Moved {
		movedBoxes = append(movedBoxes, o.Boxes...)
	}
	movedBoxes = uniqueSorted(movedBoxes)
	subject := "  Subject:   " + itoa(len(movedBoxes)) + " of " + itoa(report.Boxes.Total) + " boxes moved"
	if len(movedBoxes) > 0 {
		subject += " (" + strings.Join(movedBoxes, ", ") + ")"
	}
	return subject + " · " + itoa(len(report.Boxes.Open)) + " open"
}

func renderActivity(activity Activity) string {
	text := itoa(activity.ToolCalls) + " tool calls · " + itoa(activity.Wrote) + " wrote"
	if activity.TopRepeat != nil {
		text += " · " + itoa(activity.TopRepeat.Count) + " identical repeats (`" +
			truncateRunes(activity.TopRepeat.Label, 60) + "`)"
	}
	return text
}

func renderWait(wait *Wait) string {
	eta := ""
	if wait.ExpectedS != nil {
		minutes := *wait.ExpectedS / 60
		if minutes < 1 {
			minutes = 1
		}
		eta = " · expected ~" + itoa(minutes) + " min"
	}
	ends := "no trigger"
	if value, ok := wait.Ends.(string); ok && value != "" {
		ends = value
	}
	return wait.State + " — " + truncateRunes(ends, 80) + eta
}

func renderClaim(claim ClaimResult) string {
	if claim.Input == nil {
		return "none filed"
	}
	shown := ""
	if text, ok := claim.Input.(string); ok {
		shown = text
	} else {
		shown = PyJSON(claim.Input, false, false)
	}
	return shown + " — " + claim.Result
}

func firstLine(text string) string {
	if idx := strings.Index(text, "\n"); idx >= 0 {
		return text[:idx]
	}
	return text
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package driveretained is the Go port of `scripts/drive-retained.py` — re-probe
// the drive ledger's retained rows, so a parked row is never dropped.
//
// `agents/fleet-drive.md` step 1 rebuilds its candidates from the digest every
// round, and the sweep classes a session `parked` only while it is idle with open
// boxes. A row that lands `blocked` or `unverifiable` and then leaves that class
// stops being a candidate, while its ledger entry survives as the only record that
// it was ever parked. This package re-probes those rows from their task files.
//
// ⚠️ **The change-signal gate (`EvaluateRetained`).** A row whose task-file
// mtime, status/phase, open-box count and digest bucket are unchanged since the
// last probe is carried forward with its last verdict and round tag — no
// liveness probe and no re-probe. A row unchanged for longer than
// AgeThresholdSeconds (24 h) is still surfaced in the AGED block with its age
// and last verdict, so a stuck row that never changes is never silently dropped.
//
// ⚠️ The probe seam is `Probe` — a stub that copies the ledger's stored probe string
// probes nothing; the Go tests count probe invocations to distinguish the two.
//
// ⚠️ Storage and the merge belong to `claude-wrapper drive-ledger` — this reads
// through it and writes nothing. The `REPROBED` block belongs to `pkg/waitreprobe`
// and is called, never re-implemented.
//
// Subcommands: reprobe | render
package driveretained

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/driveshare"
	"github.com/bborbe/claude-supervisor/pkg/livenessoracle"
	"github.com/bborbe/claude-supervisor/pkg/observablereprobe"
	"github.com/bborbe/claude-supervisor/pkg/waitreprobe"
)

// Refused is the exit code for a ledger that could not be read. Distinct from 1
// (a crash) so the caller can tell "refused" from "broke".
const Refused = 2

// NeedsStep4 is a row that survived every disk probe and needs step 4's live probes.
const NeedsStep4 = "needs-step-4"

// ProbeCommand is the command a RETAINED line names as the probe that produced
// its result. A constant, not the invoking argv: the rendered line must stay
// stable when the command is called by absolute path, so the payload records the
// same command every round and a reader can re-run it verbatim. Repointed from
// the deleted `scripts/drive-retained.py` to the Go subcommand.
const ProbeCommand = "claude-wrapper drive-retained reprobe"

// AgeThresholdSeconds is the unchanged age at which a carried-forward retained
// row is surfaced in the AGED block (24 h, pinned). A row whose inputs have not
// changed for longer than this is still reported, never silently dropped.
const AgeThresholdSeconds int64 = 24 * 60 * 60

const (
	programName        = "drive-retained.py"
	defaultWrapperPath = "/opt/homebrew/bin/claude-wrapper"
	readTimeout        = 180 * time.Second
)

// retainedVerdicts are the verdicts that mean "not actionable this round, but not
// terminal either".
var retainedVerdicts = map[string]bool{"blocked": true, "unverifiable": true}

// gatingSections are the sections whose open boxes gate completion: Success
// Criteria and Definition of Done for a task or goal, plus Completion Gate for a
// topic. An open row under `# Tasks` or `# Progress` is tracking, never a
// completion box.
var gatingSections = map[string]bool{
	"# Success Criteria":   true,
	"# Definition of Done": true,
	"# Completion Gate":    true,
}

// openBoxRe is the vault's own open-box convention, anchored the way the Go
// `openBoxRe` matches it (`^\s*-\s*\[[ /]\]`): `- [ ]` unchecked, `- [/]` in
// progress. An unanchored substring test would count a ticked row that merely
// quotes `[ ]`.
var openBoxRe = regexp.MustCompile(`^\s*-\s*\[[ /]\]`)

// Entry is one drive-ledger entry.
type Entry struct {
	SessionID      string `json:"session_id"`
	Name           string `json:"name"`
	Verdict        string `json:"verdict"`
	TaskFile       string `json:"task_file"`
	ReprobeVerdict string `json:"reprobe_verdict"`
	ReprobeProbe   string `json:"reprobe_probe"`
	// ProbeInputs is the change-signal fingerprint (mtime, status, phase,
	// open-box count, digest bucket) the last probe saw. A row whose current
	// inputs match it is carried forward, not re-probed.
	ProbeInputs string `json:"probe_inputs"`
	// ProbeRound is the round tag of the last probe, shown on a carried-forward
	// row's line so a reader sees how stale the evidence is.
	ProbeRound string `json:"probe_round"`
	// UnchangedSince is when the current inputs were first seen unchanged
	// (epoch seconds); its age past AgeThresholdSeconds surfaces the row in AGED.
	UnchangedSince int64 `json:"unchanged_since"`
}

// Ledger is the body `claude-wrapper drive-ledger read` prints.
type Ledger struct {
	Round   *string `json:"round"`
	Entries []Entry `json:"entries"`
}

// Row is one retained row's disposition, as rendered and as written to the merge
// payload. Field order is alphabetical to match Python's `sort_keys=True` output.
type Row struct {
	// Carried is true when the row's inputs matched the stored fingerprint and
	// the row was carried forward without a probe.
	Carried bool `json:"carried"`
	// Name is the session's display name from the ledger entry.
	Name string `json:"name"`
	// PriorVerdict is the entry's stored verdict before this round.
	PriorVerdict string `json:"prior_verdict"`
	// Probe is the probe result string, unchanged for a carried row.
	Probe string `json:"probe"`
	// ProbeInputs is the change-signal fingerprint this round saw, written back
	// to the ledger as `probe_inputs`.
	ProbeInputs string `json:"probe_inputs"`
	// ProbeRound is the round tag of the last probe; carried forward unchanged
	// on a carried row and written back as `probe_round`.
	ProbeRound string `json:"probe_round"`
	// ReprobeProbe is the dedup-key observation probe string for the next round.
	ReprobeProbe string `json:"reprobe_probe"`
	// ReprobeVerdict is the dedup-key observation verdict for the next round.
	ReprobeVerdict string `json:"reprobe_verdict"`
	// SessionID is the session's id (or 8-char display handle in the ledger).
	SessionID string `json:"session_id"`
	// Suppression is "signalled" when the observation changed this round,
	// "already signalled" otherwise.
	Suppression string `json:"suppression"`
	// TaskFile is the task page path the entry re-reads.
	TaskFile string `json:"task_file"`
	// UnchangedSince is when the current inputs were first seen unchanged
	// (epoch seconds), written back as `unchanged_since`.
	UnchangedSince int64 `json:"unchanged_since"`
	// Verdict is this round's observed verdict (or the last one when carried).
	Verdict string `json:"verdict"`
	// AgeSeconds is the unchanged age this round computed; display only, never
	// written back to the ledger.
	AgeSeconds int64 `json:"-"`
}

// Inputs are the row inputs the change-signal gate compares: a row whose inputs
// are unchanged since the last probe is carried forward with its last verdict.
type Inputs struct {
	// TaskMTime is the task file's modification time in epoch seconds (0 when
	// the file cannot be stat'ed).
	TaskMTime int64
	// Status is the task file's `status:` frontmatter value.
	Status string
	// Phase is the task file's `phase:` frontmatter value.
	Phase string
	// OpenBoxes is the task file's gating-section open-box count.
	OpenBoxes int
	// DigestBucket is the digest's CLASSIFICATION class for the session, or
	// "none" / "absent" / "unreadable" when not supplied, not listed or the
	// digest could not be read.
	DigestBucket string
}

// Fingerprint is the canonical string stored in `probe_inputs` and compared on
// the next round. It is also rendered on the probe line, so a re-probed row's
// line always differs from the previous round's (its inputs changed).
func (in Inputs) Fingerprint() string {
	return fmt.Sprintf(
		"mtime=%d status=%s phase=%s open_boxes=%d bucket=%s",
		in.TaskMTime, in.Status, in.Phase, in.OpenBoxes, in.DigestBucket,
	)
}

// ProbeResult is one probe's verdict and its evidence string.
type ProbeResult struct {
	Verdict string `json:"verdict"`
	Probe   string `json:"probe"`
}

// ReadTaskFunc reads (status, phase, open_boxes) from a task file.
type ReadTaskFunc func(path string) (status, phase string, boxes int, err error)

// AliveFunc returns true LIVE, false ABSENT, or nil when liveness could not be
// established (UNKNOWN, AMBIGUOUS or MALFORMED).
type AliveFunc func(sessionID string) *bool

// ProbeFunc is the probe seam the tests stub.
type ProbeFunc func(entry Entry) ProbeResult

// Deps are the injectable seams. A nil field uses the production default.
type Deps struct {
	// ReadLedger reads the drive ledger. nil runs `claude-wrapper drive-ledger read`.
	ReadLedger func(script string) (*Ledger, string)
	// ReadTask reads a task file. nil reads the file from disk.
	ReadTask ReadTaskFunc
	// Alive returns session liveness. nil uses pkg/livenessoracle.
	Alive AliveFunc
	// TaskMTime returns the task file's modification time in epoch seconds and
	// whether it could be read. nil stats the file.
	TaskMTime func(path string) (int64, bool)
	// ReadDigest maps a session's [<sid>] handle to its digest CLASSIFICATION
	// class. nil parses the digest at the --digest path.
	ReadDigest func(path string) (map[string]string, error)
	// Now is the clock the unchanged age is measured against. nil uses time.Now.
	Now func() time.Time
	// WaitsRunner runs `claude-wrapper declared-wait --detail-json`. nil runs the
	// installed wrapper.
	WaitsRunner func(argv []string) ([]byte, error)
	// Probe reads a PR's state for the REPROBED block. nil uses observablereprobe.ProbePR.
	Probe observablereprobe.ProbeFunc
}

// wrapperBinary resolves the installed claude-wrapper, honouring CLAUDE_WRAPPER_BIN.
func wrapperBinary() string {
	if binary := os.Getenv("CLAUDE_WRAPPER_BIN"); binary != "" {
		return binary
	}
	return defaultWrapperPath
}

// ReadLedger reads the drive ledger through `claude-wrapper drive-ledger read`
// (or the `--ledger-script` override). It returns (ledger, "") or (nil, reason):
// a refusal is never treated as an empty ledger.
func ReadLedger(script string) (*Ledger, string) {
	var command []string
	if script != "" {
		command = []string{script, "read"}
	} else {
		command = []string{wrapperBinary(), "drive-ledger", "read"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	//nolint:gosec // command[0] is the configured wrapper or a caller-supplied test override.
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var execErr *exec.Error
		if stderrors.As(err, &execErr) {
			// A missing binary is a refusal, not a crash: the caller must report the
			// row as unverifiable rather than die with a traceback.
			return nil, fmt.Sprintf("drive-ledger read could not run: %s", execErr)
		}
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = "drive-ledger read refused"
		}
		return nil, message
	}
	var ledger Ledger
	if err := json.Unmarshal(stdout.Bytes(), &ledger); err != nil {
		return nil, fmt.Sprintf("drive-ledger read emitted unparseable JSON: %s", err.Error())
	}
	return &ledger, ""
}

// ReadTask reads (status, phase, open_boxes) from a task file. It returns an
// error when the file is absent.
//
// Deliberately line-based and order-independent: the frontmatter keys are read
// before the body's checkboxes, and an ISO date inside a quoted scalar cannot be
// mistaken for either. Open boxes count only under the gating sections, so an
// open `# Tasks` or `# Progress` row never reads as an open completion box.
func ReadTask(path string) (string, string, int, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", "", 0, err
	}
	defer file.Close()
	status := ""
	phase := ""
	boxes := 0
	allBoxes := 0
	section := ""
	gatingSeen := false
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "# "):
			section = strings.TrimRight(line, " \t\r\n")
			if gatingSections[section] {
				gatingSeen = true
			}
		case status == "" && strings.HasPrefix(line, "status:"):
			status = strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
		case phase == "" && strings.HasPrefix(line, "phase:"):
			phase = strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
		case openBoxRe.MatchString(line):
			allBoxes++
			if gatingSections[section] {
				boxes++
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", "", 0, err
	}
	// A page with none of the gating headings cannot be read as zero open boxes:
	// fall back to the whole-file count so a malformed or legacy page is never
	// classified finished by a vacuous zero.
	if !gatingSeen {
		boxes = allBoxes
	}
	return status, phase, boxes, nil
}

// defaultAlive asks the plugin's one liveness instrument — the in-process
// `pkg/livenessoracle` — for the session's verdict. Exit codes map 0 LIVE ->
// true and 1 ABSENT -> false; 2 UNKNOWN, 3 AMBIGUOUS and 4 MALFORMED all map to
// nil, because none of them licenses calling a session dead.
func defaultAlive(sessionID string) *bool {
	code := livenessoracle.Run(
		context.Background(),
		[]string{"--check", sessionID},
		io.Discard,
		io.Discard,
	)
	switch code {
	case livenessoracle.ExitLive:
		live := true
		return &live
	case livenessoracle.ExitAbsent:
		absent := false
		return &absent
	default:
		return nil
	}
}

// Probe is one retained row's disposition. This is the seam the test stubs.
//
// `probe` is the evidence string, written back to the ledger and compared next
// round — so a static copy of the previous round's string is what `already
// signalled` means, and a re-probe that never ran cannot fake it.
func Probe(entry Entry, readTaskFn ReadTaskFunc, aliveFn AliveFunc) ProbeResult {
	if readTaskFn == nil {
		readTaskFn = ReadTask
	}
	if aliveFn == nil {
		aliveFn = defaultAlive
	}
	taskFile := strings.TrimSpace(entry.TaskFile)
	sid := entry.SessionID
	if taskFile == "" {
		return ProbeResult{Verdict: "unverifiable", Probe: "no task file recorded"}
	}
	status, phase, boxes, err := readTaskFn(taskFile)
	if err != nil {
		alive := aliveFn(sid)
		detail := "task file missing"
		if alive != nil && *alive {
			detail += ", session live"
		} else if alive == nil {
			detail += ", registry unreadable"
		}
		return ProbeResult{Verdict: "unverifiable", Probe: detail}
	}
	if status == "completed" || status == "aborted" || phase == "done" || boxes == 0 {
		return ProbeResult{
			Verdict: "finished",
			Probe:   fmt.Sprintf("status=%s phase=%s open_boxes=%d", status, phase, boxes),
		}
	}
	alive := aliveFn(sid)
	if alive != nil && !*alive {
		return ProbeResult{
			Verdict: "blocked",
			Probe:   "orphan: task in_progress with open boxes, session absent from registry",
		}
	}
	return ProbeResult{
		Verdict: NeedsStep4,
		Probe:   fmt.Sprintf("status=%s phase=%s open_boxes=%d, session live", status, phase, boxes),
	}
}

// TaskMTime returns the task file's modification time in epoch seconds. ok is
// false when the path is empty or the file cannot be stat'ed (the fingerprint
// then carries mtime=0).
func TaskMTime(path string) (int64, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return 0, false
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return info.ModTime().Unix(), true
}

// ReadInputs reads the row's change-signal inputs: task-file mtime, status,
// phase, open-box count and the digest bucket supplied by the caller.
func ReadInputs(
	taskFile string,
	bucket string,
	readTaskFn ReadTaskFunc,
	mtimeFn func(path string) (int64, bool),
) Inputs {
	if readTaskFn == nil {
		readTaskFn = ReadTask
	}
	if mtimeFn == nil {
		mtimeFn = TaskMTime
	}
	mtime, _ := mtimeFn(taskFile)
	status, phase, boxes, err := readTaskFn(taskFile)
	if err != nil {
		status, phase, boxes = "", "", 0
	}
	return Inputs{
		TaskMTime:    mtime,
		Status:       status,
		Phase:        phase,
		OpenBoxes:    boxes,
		DigestBucket: bucket,
	}
}

// defaultReadDigest parses the digest's CLASSIFICATION section into a
// sid-handle → class map. A digest without the section is an error, never an
// empty map: a malformed digest must not read as "every row absent".
func defaultReadDigest(path string) (map[string]string, error) {
	if !driveshare.ClassificationPresent(path) {
		return nil, fmt.Errorf("digest %s carries no CLASSIFICATION section", path)
	}
	rows, _, ok := driveshare.DigestRows(path)
	if !ok {
		return nil, fmt.Errorf("digest %s could not be read", path)
	}
	buckets := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.Sid != "" {
			buckets[row.Sid] = row.Class
		}
	}
	return buckets, nil
}

// bucketLookup resolves a session's current digest bucket. With no digest path
// the bucket is the constant "none" (the input is not part of the signal); with
// a digest that could not be read it is "unreadable" (changed, so the row is
// re-probed rather than silently carried); a session absent from the digest is
// "absent".
func bucketLookup(digestPath string, buckets map[string]string, digestErr bool) func(sessionID string) string {
	return func(sessionID string) string {
		if digestPath == "" {
			return "none"
		}
		if digestErr {
			return "unreadable"
		}
		sid8 := firstRunes(sessionID, 8)
		if class, ok := buckets[sid8]; ok && class != "" {
			return class
		}
		if class, ok := buckets[sessionID]; ok && class != "" {
			return class
		}
		return "absent"
	}
}

// memoAlive caches one liveness answer for a row so the changed path's
// prefilter and Probe do not probe the oracle twice.
func memoAlive(aliveFn AliveFunc) AliveFunc {
	var answered bool
	var result *bool
	return func(sessionID string) *bool {
		if !answered {
			answered = true
			result = aliveFn(sessionID)
		}
		return result
	}
}

// EvaluateRetained produces the retained rows for one round under the
// change-signal gate:
//
//   - A row whose stored `probe_inputs` matches this round's inputs is carried
//     forward with its last verdict and round tag — its probe is not rewritten.
//     Its unchanged age is computed for the AGED block.
//   - Every retained row still gets one liveness check, carried or not, so a
//     dead session surfaces the `orphan` verdict even when its task file and
//     digest bucket never change (a headless or no-digest row).
//   - A row whose digest bucket is `unreadable` is never carried: a persistent
//     unreadable digest must not become a stable fingerprint that hides the
//     row from probing.
//   - Any other row is re-probed (a first observation, a legacy entry without
//     inputs, or a changed input). Only an explicit LIVE session is admitted on
//     the changed path, as RetainedEntries does.
func EvaluateRetained(
	ledger *Ledger,
	roundTag string,
	now time.Time,
	bucketFor func(sessionID string) string,
	deps Deps,
) []Row {
	readTask := deps.ReadTask
	if readTask == nil {
		readTask = ReadTask
	}
	mtimeFn := deps.TaskMTime
	if mtimeFn == nil {
		mtimeFn = TaskMTime
	}
	aliveFn := deps.Alive
	if aliveFn == nil {
		aliveFn = defaultAlive
	}
	nowUnix := now.Unix()
	rows := make([]Row, 0)
	if ledger == nil {
		return rows
	}
	for _, entry := range ledger.Entries {
		if !retainedVerdicts[entry.Verdict] {
			continue
		}
		if strings.TrimSpace(entry.TaskFile) == "" {
			continue
		}
		bucket := "none"
		if bucketFor != nil {
			bucket = bucketFor(entry.SessionID)
		}
		inputs := ReadInputs(entry.TaskFile, bucket, readTask, mtimeFn)
		fingerprint := inputs.Fingerprint()
		alive := memoAlive(aliveFn)
		liveness := alive(entry.SessionID)
		unchangedInputs := entry.ProbeInputs != "" &&
			entry.ProbeInputs == fingerprint &&
			entry.UnchangedSince > 0
		if unchangedInputs && bucket != "unreadable" {
			if liveness == nil || *liveness {
				rows = append(rows, carriedRow(entry, fingerprint, roundTag, nowUnix, entry.ReprobeVerdict, entry.ReprobeProbe))
				continue
			}
			// A dead session is still re-evaluated so an open task surfaces the
			// orphan verdict and a terminal task still reaches finished. When the
			// observation is unchanged, the row is carried rather than re-signalled.
			result := Probe(entry, readTask, alive)
			if result.Verdict == entry.ReprobeVerdict && result.Probe == entry.ReprobeProbe {
				rows = append(rows, carriedRow(entry, fingerprint, roundTag, nowUnix, result.Verdict, result.Probe))
				continue
			}
			rows = append(rows, changedRow(entry, fingerprint, roundTag, entry.UnchangedSince, result))
			continue
		}
		if liveness == nil || !*liveness {
			continue
		}
		result := Probe(entry, readTask, alive)
		rows = append(rows, changedRow(entry, fingerprint, roundTag, nowUnix, result))
	}
	return rows
}

// carriedRow renders an unchanged retained row with its last verdict and round
// tag, keeping its unchanged age for the AGED block.
func carriedRow(entry Entry, fingerprint, roundTag string, nowUnix int64, verdict, probe string) Row {
	if verdict == "" {
		verdict = entry.Verdict
	}
	probeRound := entry.ProbeRound
	if probeRound == "" {
		probeRound = roundTag
	}
	age := nowUnix - entry.UnchangedSince
	if age < 0 {
		age = 0
	}
	return Row{
		Carried:        true,
		Name:           entry.Name,
		PriorVerdict:   entry.Verdict,
		Probe:          probe,
		ProbeInputs:    fingerprint,
		ProbeRound:     probeRound,
		ReprobeProbe:   probe,
		ReprobeVerdict: verdict,
		SessionID:      entry.SessionID,
		Suppression:    "already signalled",
		TaskFile:       entry.TaskFile,
		UnchangedSince: entry.UnchangedSince,
		Verdict:        verdict,
		AgeSeconds:     age,
	}
}

// changedRow records a re-probed row with this round's fingerprint and round
// tag.
func changedRow(entry Entry, fingerprint, roundTag string, unchangedSince int64, result ProbeResult) Row {
	suppression := "already signalled"
	if result.Verdict != entry.ReprobeVerdict || result.Probe != entry.ReprobeProbe {
		suppression = "signalled"
	}
	return Row{
		Carried:        false,
		Name:           entry.Name,
		PriorVerdict:   entry.Verdict,
		Probe:          result.Probe,
		ProbeInputs:    fingerprint,
		ProbeRound:     roundTag,
		ReprobeProbe:   result.Probe,
		ReprobeVerdict: result.Verdict,
		SessionID:      entry.SessionID,
		Suppression:    suppression,
		TaskFile:       entry.TaskFile,
		UnchangedSince: unchangedSince,
		Verdict:        result.Verdict,
	}
}

// Disposition is the entry as this round saw it, with the dedup key already
// resolved.
//
// `signalled` is emitted once per change; `already signalled` suppresses the
// repeat. Both the verdict and the evidence string are compared, so a row that
// stays `blocked` for a *different* reason still signals.
//
// The comparison is against `reprobe_verdict`/`reprobe_probe` — THIS round's
// observation as the previous round recorded it — and never against the entry's
// `verdict`/`probe`, which are the agent's own conclusions. The two are different
// vocabularies by construction: `Probe` emits `needs-step-4` for a live row, a
// disposition the ledger deliberately does not store, because the agent resolves
// it to revive|blocked|unverifiable in step 4. Comparing across the two could
// never match, so every live row re-signalled on every round.
//
// `prior_verdict` stays the entry's `verdict` because that is what the RETAINED
// render shows; it is display only and never the dedup key.
func Disposition(entry Entry, probeFn ProbeFunc) Row {
	if probeFn == nil {
		probeFn = func(e Entry) ProbeResult { return Probe(e, nil, nil) }
	}
	priorReprobeVerdict := entry.ReprobeVerdict
	priorReprobeProbe := entry.ReprobeProbe
	result := probeFn(entry)
	changed := result.Verdict != priorReprobeVerdict || result.Probe != priorReprobeProbe
	suppression := "already signalled"
	if changed {
		suppression = "signalled"
	}
	return Row{
		Name:           entry.Name,
		PriorVerdict:   entry.Verdict,
		Probe:          result.Probe,
		ReprobeProbe:   result.Probe,
		ReprobeVerdict: result.Verdict,
		SessionID:      entry.SessionID,
		Suppression:    suppression,
		TaskFile:       entry.TaskFile,
		Verdict:        result.Verdict,
	}
}

// RetainedEntries are the retained rows this leg can still act on: a task file
// AND a live session.
//
// A row with no `task_file` cannot be probed — `Probe` returns "no task file
// recorded" every round — and a row whose session is not live has nobody to
// nudge. Both stay in the ledger (`claude-wrapper drive-ledger` owns the store)
// but neither is this leg's to carry. Only an explicit LIVE admits a row: ABSENT
// and UNKNOWN both drop, because neither licenses a nudge.
func RetainedEntries(ledger *Ledger, aliveFn AliveFunc) []Entry {
	if aliveFn == nil {
		aliveFn = defaultAlive
	}
	rows := make([]Entry, 0)
	if ledger == nil {
		return rows
	}
	for _, entry := range ledger.Entries {
		if !retainedVerdicts[entry.Verdict] {
			continue
		}
		if strings.TrimSpace(entry.TaskFile) == "" {
			continue
		}
		alive := aliveFn(entry.SessionID)
		if alive == nil || !*alive {
			continue
		}
		rows = append(rows, entry)
	}
	return rows
}

// RenderRetained renders the `RETAINED` block: one line per row, however long the
// list.
//
// Each re-probed row carries the round tag, the command run that round, and that
// round's result; its probe line also carries the input fingerprint, so a
// re-probed row's line always differs from the previous round's. A row carried
// forward because its inputs are unchanged renders a `carried:` line with its
// unchanged age and its last round tag instead of a probe line. A row with no
// `task_file` renders `dropped: task file missing`, because that is what step 0
// could do with it — the honest evidence, not a blank.
func RenderRetained(rows []Row, roundTag string) string {
	lines := []string{"RETAINED — re-probed from the ledger, not the digest"}
	for _, row := range rows {
		taskFile := strings.TrimSpace(row.TaskFile)
		name := row.Name
		if name == "" {
			name = "?"
		}
		prior := row.PriorVerdict
		if prior == "" {
			prior = "none"
		}
		verdict := row.Verdict
		if verdict == "" {
			verdict = "?"
		}
		displayTaskFile := taskFile
		if displayTaskFile == "" {
			displayTaskFile = "no task file"
		}
		rowRound := row.ProbeRound
		if rowRound == "" {
			rowRound = roundTag
		}
		lines = append(lines, fmt.Sprintf(
			"  %s [%s] · round %s · %s · %s → %s",
			name, firstRunes(row.SessionID, 8), rowRound, displayTaskFile, prior, verdict,
		))
		if row.Carried {
			lines = append(lines, fmt.Sprintf(
				"      carried: inputs unchanged for %s — not re-probed",
				formatAge(row.AgeSeconds),
			))
		} else {
			probeLine := fmt.Sprintf("      probe: %s → %s", ProbeCommand, row.Probe)
			if row.ProbeInputs != "" {
				probeLine += " · inputs: " + row.ProbeInputs
				if rowRound != "" {
					probeLine += " · round " + rowRound
				}
			}
			lines = append(lines, probeLine)
		}
		ledgerLine := "excluded"
		if taskFile == "" {
			ledgerLine = "dropped: task file missing"
		}
		lines = append(lines, "      ledger: "+ledgerLine)
	}
	if len(rows) == 0 {
		lines = append(lines, "  (none)")
	}
	return strings.Join(lines, "\n")
}

// RenderAged renders the `AGED` block: retained rows carried forward with inputs
// unchanged for longer than AgeThresholdSeconds (24 h), so a row that never
// changes is still surfaced by age with its last verdict rather than silently
// dropped.
func RenderAged(rows []Row) string {
	lines := []string{fmt.Sprintf(
		"AGED — retained rows unchanged for %s",
		formatAge(AgeThresholdSeconds),
	)}
	aged := 0
	for _, row := range rows {
		if !row.Carried || row.AgeSeconds <= AgeThresholdSeconds {
			continue
		}
		aged++
		name := row.Name
		if name == "" {
			name = "?"
		}
		verdict := row.Verdict
		if verdict == "" {
			verdict = "?"
		}
		lastVerdict := verdict
		if row.PriorVerdict != "" && row.PriorVerdict != verdict {
			lastVerdict = row.PriorVerdict + " → " + verdict
		}
		lines = append(lines, fmt.Sprintf(
			"  %s [%s] · unchanged %s · last verdict %s · %s",
			name, firstRunes(row.SessionID, 8), formatAge(row.AgeSeconds), lastVerdict, row.TaskFile,
		))
	}
	if aged == 0 {
		lines = append(lines, "  (none)")
	}
	return strings.Join(lines, "\n")
}

// formatAge renders a duration in seconds as a compact age: 45s, 12m, 25h or
// 25h30m.
func formatAge(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm", seconds/60)
	}
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	if minutes == 0 {
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dh%dm", hours, minutes)
}

// RenderParked renders the `PARKED` block: only the rows whose probe changed this
// round.
//
// The dedup key is `Disposition`'s, computed against the stored `reprobe_*` pair —
// so an unchanged row is silent here and still present in `RETAINED`. Emitting
// `(none)` rather than dropping the section keeps a quiet round distinguishable
// from a round that never rendered it.
func RenderParked(rows []Row) string {
	changed := make([]Row, 0, len(rows))
	for _, row := range rows {
		if row.Suppression == "signalled" {
			changed = append(changed, row)
		}
	}
	lines := []string{"PARKED — one line per row whose parking verdict or probe changed this round"}
	for _, row := range changed {
		name := row.Name
		if name == "" {
			name = "?"
		}
		verdict := row.Verdict
		if verdict == "" {
			verdict = "?"
		}
		lines = append(lines, fmt.Sprintf(
			"  %s [%s] · %s · %s",
			name, firstRunes(row.SessionID, 8), verdict, row.Probe,
		))
	}
	if len(changed) == 0 {
		lines = append(lines, "  (none)")
	}
	return strings.Join(lines, "\n")
}

// RenderReprobed renders the `REPROBED` block, from the join that owns it
// (`pkg/waitreprobe`). A refused join renders `UNKNOWN` with the refusal rather
// than nothing or `(none)`: a round that silently dropped the section would be
// indistinguishable from a round that never rendered it, and a failed read must
// never read as a clean empty one.
func RenderReprobed(waitsRunner func(argv []string) ([]byte, error), probe observablereprobe.ProbeFunc) string {
	records, err := waitreprobe.ReadWaits(waitsRunner)
	if err != nil {
		return "REPROBED — declared waits whose observable was probed\n  UNKNOWN (wait-reprobe refused: " + err.Error() + ")"
	}
	rows, dropped := waitreprobe.ReprobeWithDropped(records, probe)
	return waitreprobe.RenderBlockWithDropped(rows, dropped)
}

func firstRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

// payload is the merge payload written by `render --json-out` and `reprobe`.
// Field order matches Python's `sort_keys=True` output (`retained` before `round`).
type payload struct {
	Retained []Row   `json:"retained"`
	Round    *string `json:"round"`
}

func writePayload(writer io.Writer, ledger *Ledger, rows []Row) error {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload{Retained: rows, Round: ledger.Round}); err != nil {
		return errors.Wrap(context.Background(), err, "encode payload")
	}
	return nil
}

type args struct {
	command      string
	ledgerScript string
	jsonOut      string
	round        string
	digest       string
}

// Run is the CLI entry point: `drive-retained reprobe | render`.
func Run(argv []string, stdout, stderr io.Writer, deps Deps) int {
	if len(argv) == 0 {
		_, _ = io.WriteString(stderr, topHelp())
		return Refused
	}
	switch argv[0] {
	case "-h", "--help":
		_, _ = io.WriteString(stdout, topHelp())
		return 0
	case "reprobe", "render":
		parsed, code, handled := parseSubcommand(argv[0], argv[1:], stdout, stderr)
		if handled {
			return code
		}
		return runCommand(parsed, stdout, stderr, deps)
	}
	if strings.HasPrefix(argv[0], "-") {
		fmt.Fprintf(stderr, "usage: %s [-h] {reprobe,render} ...\n", programName)
		fmt.Fprintf(stderr, "%s: error: unrecognized arguments: %s\n", programName, argv[0])
		return Refused
	}
	fmt.Fprintf(stderr, "usage: %s [-h] {reprobe,render} ...\n", programName)
	fmt.Fprintf(stderr, "%s: error: argument command: invalid choice: '%s' (choose from 'reprobe', 'render')\n", programName, argv[0])
	return Refused
}

// parseSubcommand reads the subcommand's flags with argparse's contract. The
// returned handled flag means a help or usage error was already printed.
func parseSubcommand(command string, rest []string, stdout, stderr io.Writer) (args, int, bool) {
	parsed := args{command: command}
	unrecognized := make([]string, 0)
	missingValue := func(flag string) (args, int, bool) {
		_, _ = io.WriteString(stderr, subcommandUsage(command))
		fmt.Fprintf(stderr, "%s %s: error: argument %s: expected one argument\n", programName, command, flag)
		return parsed, Refused, true
	}
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		switch {
		case arg == "-h" || arg == "--help":
			_, _ = io.WriteString(stdout, subcommandHelp(command))
			return parsed, 0, true
		case arg == "--ledger-script" || strings.HasPrefix(arg, "--ledger-script="):
			if value, ok := strings.CutPrefix(arg, "--ledger-script="); ok {
				parsed.ledgerScript = value
				continue
			}
			if i+1 >= len(rest) {
				return missingValue("--ledger-script")
			}
			i++
			parsed.ledgerScript = rest[i]
		case command == "render" && (arg == "--json-out" || strings.HasPrefix(arg, "--json-out=")):
			if value, ok := strings.CutPrefix(arg, "--json-out="); ok {
				parsed.jsonOut = value
				continue
			}
			if i+1 >= len(rest) {
				return missingValue("--json-out")
			}
			i++
			parsed.jsonOut = rest[i]
		case arg == "--round" || strings.HasPrefix(arg, "--round="):
			if value, ok := strings.CutPrefix(arg, "--round="); ok {
				parsed.round = value
				continue
			}
			if i+1 >= len(rest) {
				return missingValue("--round")
			}
			i++
			parsed.round = rest[i]
		case arg == "--digest" || strings.HasPrefix(arg, "--digest="):
			if value, ok := strings.CutPrefix(arg, "--digest="); ok {
				parsed.digest = value
				continue
			}
			if i+1 >= len(rest) {
				return missingValue("--digest")
			}
			i++
			parsed.digest = rest[i]
		default:
			unrecognized = append(unrecognized, arg)
		}
	}
	if len(unrecognized) > 0 {
		fmt.Fprintf(stderr, "usage: %s [-h] {reprobe,render} ...\n", programName)
		fmt.Fprintf(stderr, "%s: error: unrecognized arguments: %s\n", programName, strings.Join(unrecognized, " "))
		return parsed, Refused, true
	}
	return parsed, 0, false
}

func runCommand(parsed args, stdout, stderr io.Writer, deps Deps) int {
	readLedger := deps.ReadLedger
	if readLedger == nil {
		readLedger = ReadLedger
	}
	ledger, reason := readLedger(parsed.ledgerScript)
	if reason != "" {
		fmt.Fprintf(stderr, "drive-retained: %s\n", reason)
		return Refused
	}
	bucketFor := bucketLookup("", nil, false)
	if parsed.digest != "" {
		readDigest := deps.ReadDigest
		if readDigest == nil {
			readDigest = defaultReadDigest
		}
		buckets, err := readDigest(parsed.digest)
		if err != nil {
			fmt.Fprintf(stderr, "drive-retained: digest unreadable: %s\n", err.Error())
			bucketFor = bucketLookup(parsed.digest, nil, true)
		} else {
			bucketFor = bucketLookup(parsed.digest, buckets, false)
		}
	}
	roundTag := "unknown round"
	if parsed.round != "" {
		roundTag = parsed.round
	} else if ledger.Round != nil && *ledger.Round != "" {
		roundTag = *ledger.Round
	}
	now := time.Now()
	if deps.Now != nil {
		now = deps.Now()
	}
	rows := EvaluateRetained(ledger, roundTag, now, bucketFor, deps)
	if parsed.command == "reprobe" {
		if err := writePayload(stdout, ledger, rows); err != nil {
			fmt.Fprintf(stderr, "drive-retained: %s\n", err.Error())
			return 1
		}
		return 0
	}
	if parsed.jsonOut != "" {
		file, err := os.Create(parsed.jsonOut)
		if err != nil {
			fmt.Fprintf(stderr, "drive-retained: %s\n", err.Error())
			return 1
		}
		if err := writePayload(file, ledger, rows); err != nil {
			_ = file.Close()
			fmt.Fprintf(stderr, "drive-retained: %s\n", err.Error())
			return 1
		}
		if err := file.Close(); err != nil {
			fmt.Fprintf(stderr, "drive-retained: %s\n", err.Error())
			return 1
		}
	}
	fmt.Fprintln(stdout, RenderRetained(rows, roundTag))
	fmt.Fprintln(stdout, RenderParked(rows))
	fmt.Fprintln(stdout, RenderAged(rows))
	fmt.Fprintln(stdout, RenderReprobed(deps.WaitsRunner, deps.Probe))
	return 0
}

func topHelp() string {
	return "usage: " + programName + " [-h] {reprobe,render} ...\n" +
		"\n" +
		"positional arguments:\n" +
		"  {reprobe,render}\n" +
		"    reprobe         disposition every blocked/unverifiable ledger row\n" +
		"    render          print the payload's RETAINED, PARKED, AGED and REPROBED\n" +
		"                    blocks, one line per row\n" +
		"\n" +
		"options:\n" +
		"  -h, --help        show this help message and exit\n"
}

func subcommandUsage(command string) string {
	if command == "reprobe" {
		return "usage: " + programName + " reprobe [-h] [--ledger-script LEDGER_SCRIPT]\n" +
			"                               [--round ROUND] [--digest DIGEST]\n"
	}
	return "usage: " + programName + " render [-h] [--ledger-script LEDGER_SCRIPT]\n" +
		"                                [--json-out JSON_OUT] [--round ROUND]\n" +
		"                                [--digest DIGEST]\n"
}

func subcommandHelp(command string) string {
	if command == "reprobe" {
		return subcommandUsage("reprobe") +
			"\n" +
			"options:\n" +
			"  -h, --help            show this help message and exit\n" +
			"  --ledger-script LEDGER_SCRIPT\n" +
			"                        path to a Python drive-ledger (test override); default\n" +
			"                        runs claude-wrapper drive-ledger read\n" +
			"  --round ROUND         the round tag to record on rows probed this round;\n" +
			"                        default uses the ledger's round\n" +
			"  --digest DIGEST       the round's digest render; its CLASSIFICATION bucket is\n" +
			"                        part of the change-signal inputs\n"
	}
	return subcommandUsage("render") +
		"\n" +
		"options:\n" +
		"  -h, --help            show this help message and exit\n" +
		"  --ledger-script LEDGER_SCRIPT\n" +
		"                        path to a Python drive-ledger (test override); default\n" +
		"                        runs claude-wrapper drive-ledger read\n" +
		"  --json-out JSON_OUT   also write the merge payload here, from the same probe\n" +
		"                        pass\n" +
		"  --round ROUND         the round tag to record on rows probed this round;\n" +
		"                        default uses the ledger's round\n" +
		"  --digest DIGEST       the round's digest render; its CLASSIFICATION bucket is\n" +
		"                        part of the change-signal inputs\n"
}

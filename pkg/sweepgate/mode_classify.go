// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// classifyTask is the per-task record the classifier snapshots.
//
// It is deliberately narrower than Task: the comparison only reads the fields an
// actionable transition can move, so a change to any other field stays
// progress-only.
type classifyTask struct {
	Status       string `json:"status"`
	Phase        string `json:"phase"`
	Session      string `json:"session"`
	Liveness     string `json:"liveness"`
	Stuck        bool   `json:"stuck"`
	ProgressHash string `json:"progress_hash"`
	Met          string `json:"met"`
	// Deferred is IsDeferred(now, t) at the tick's instant. It is a classifier
	// input, not just a digest bit: a row crossing from deferred to due is the
	// sixth actionable transition (`defer due`), so a due defer_date wakes the
	// manager instead of landing progress-only.
	Deferred bool `json:"deferred"`
	// Bucket is the sweep reader's per-task bucket KEY (`progressing`,
	// `orphaned`, `waiting`, …), copied verbatim from the prior snapshot so the
	// gate's rewrite does not erase the manager's last recorded bucket.
	//
	// ⚠️ Never read by ClassifyEvents and never recomputed here: the manager's
	// `--save` is what advances the baseline, and a gate tick that recomputed
	// the bucket would swallow a bucket move before the next `--bucket-delta`
	// could report it. Empty when the prior snapshot carried none — the delta
	// then reads uncomputable, never a false `no change`.
	Bucket string `json:"bucket,omitempty"`
}

// classifySnapshot is one tick's recorded state, replayable from its diff.
type classifySnapshot struct {
	RecordedAt string `json:"recorded_at"`
	// Writer names the implementation and build that wrote this line, e.g.
	// `claude-wrapper v0.441.0`.
	//
	// It sits at the payload's top level, never inside Tasks, so the state
	// comparison between implementations stays byte-identical: both wrote the
	// same `.history.jsonl`, and only this field tells a Go tick from the retired
	// Python one.
	Writer   string                  `json:"writer"`
	FailOpen *string                 `json:"fail_open"`
	Events   []string                `json:"events"`
	Tasks    map[string]classifyTask `json:"tasks"`
}

// Classify reports the actionable events between two snapshots.
//
// A member present only in cur is progress-only: its later transitions count,
// its arrival does not. The five transitions are the reference's (a)–(e); (f) is
// handled by the caller because it depends on the gate's verdict, not the diff.
func ClassifyEvents(prev, cur map[string]classifyTask) []string {
	names := make([]string, 0, len(cur))
	for name := range cur {
		names = append(names, name)
	}
	sort.Strings(names)

	events := make([]string, 0, len(names))
	for _, name := range names {
		c := cur[name]
		p, ok := prev[name]
		if !ok {
			continue
		}
		if c.Status != p.Status && (c.Status == "completed" || c.Status == "aborted") {
			events = append(events, fmt.Sprintf("%s: %s", c.Status, name))
		}
		if c.Phase != p.Phase && c.Phase == "human_review" {
			events = append(events, fmt.Sprintf("human_review: %s", name))
		}
		if c.Liveness != p.Liveness && c.Liveness == LivenessParked {
			events = append(events, fmt.Sprintf("gate raised: %s", name))
		}
		if c.Stuck && !p.Stuck {
			events = append(events, fmt.Sprintf("stuck: %s", name))
		}
		if (p.Liveness == LivenessLive || p.Liveness == LivenessParked) &&
			c.Liveness == LivenessNone && c.Status == "in_progress" {
			events = append(events, fmt.Sprintf("worker gone: %s", name))
		}
		// The sixth transition: a row whose defer_date came due. Without it the
		// deferred bit moves the digest and the tick lands progress-only, so a
		// gate-only manager never wakes for a due defer_date.
		if p.Deferred && !c.Deferred {
			events = append(events, fmt.Sprintf("defer due: %s", name))
		}
	}
	return events
}

// FailOpenReason extracts the reason from a gate verdict line carrying
// `fail-open`, or the empty string when the gate resolved cleanly.
func FailOpenReason(verdict string) string {
	_, after, ok := strings.Cut(verdict, "fail-open")
	if !ok {
		return ""
	}
	return strings.Trim(after, " :)")
}

// classifyWriter is the `writer` marker's value: the daemon's name plus its
// build version, so a history line names which implementation wrote it.
func classifyWriter(v string) string {
	if v == "" {
		v = "dev"
	}
	return "claude-wrapper " + v
}

// RunClassify is the classify mode: it diffs this tick's tracked state against
// the previous tick's snapshot and prints one line per actionable event.
//
// Exit 0 means nothing actionable and stdout is empty; exit 10 means at least one
// event, or a fail-open line. An unreadable subject must never read as "nothing
// to tell", so every failure path exits 10 with a line.
func RunClassify(ctx context.Context, cfg Config, stdout, stderr io.Writer) int {
	path, err := classifySnapshotPath(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stdout, "fail-open: subject unreadable/unparseable: %v\n", err)
		return ExitChange
	}
	prev := loadClassifySnapshot(ctx, path)
	writer := classifyWriter(cfg.Version)

	var (
		events []string
		tasks  map[string]classifyTask
	)
	var saveErr error
	if reason := FailOpenReason(cfg.GateVerdict); reason != "" {
		// (f): once per distinct reason; the task state is unreadable, keep the old one.
		tasks = map[string]classifyTask{}
		if prev != nil {
			tasks = prev.Tasks
			if prev.FailOpen == nil || *prev.FailOpen != reason {
				events = []string{"fail-open: " + reason}
			}
		} else {
			events = []string{"fail-open: " + reason}
		}
		saveErr = saveClassifySnapshot(ctx, path, writer, tasks, &reason, events)
	} else if prepared, prepErr := Prepare(ctx, cfg); prepErr != nil {
		reason := "subject unreadable/unparseable: " + prepErr.Error()
		tasks = map[string]classifyTask{}
		if prev != nil {
			tasks = prev.Tasks
		}
		events = []string{"fail-open: " + reason}
		saveErr = saveClassifySnapshot(ctx, path, writer, tasks, &reason, events)
	} else {
		var prevTasks map[string]classifyTask
		if prev != nil {
			prevTasks = prev.Tasks
		}
		tasks = classifyState(prepared.Tasks, prevTasks)
		if prev != nil {
			events = ClassifyEvents(prev.Tasks, tasks)
		}
		saveErr = saveClassifySnapshot(ctx, path, writer, tasks, nil, events)
	}
	if saveErr != nil {
		// A snapshot that could not be written leaves the next tick diffing against a
		// stale baseline, so this tick must not report a verdict it cannot replay.
		fmt.Fprintf(stdout, "fail-open: snapshot write failed: %v\n", saveErr)
		return ExitChange
	}

	// A clean run clears a recorded crash, so a recurrence notifies again.
	_ = os.Remove(filepath.Join(cfg.outputDir(), "classifier-error.txt"))

	for _, event := range events {
		fmt.Fprintln(stdout, event)
	}
	if len(events) > 0 {
		return ExitChange
	}
	return ExitNoChange
}

// classifyState reduces the enriched task set to the compared fields.
//
// prev is the previous snapshot's task map (nil on a first run); each row's
// bucket key is copied from it verbatim, never recomputed — the manager's
// `--save` advances the bucket baseline, and a gate recompute would swallow a
// move before the next `--bucket-delta` could report it.
func classifyState(tasks []Task, prev map[string]classifyTask) map[string]classifyTask {
	out := make(map[string]classifyTask, len(tasks))
	for _, t := range tasks {
		liveness := t.Liveness
		if liveness == "" {
			liveness = LivenessNone
		}
		var bucket string
		if previous, ok := prev[t.Name]; ok {
			bucket = previous.Bucket
		}
		out[t.Name] = classifyTask{
			Status:       t.Status,
			Phase:        t.Phase,
			Session:      t.Session,
			Liveness:     liveness,
			Stuck:        t.Stuck,
			ProgressHash: t.ProgressHash,
			Met:          t.Met,
			Deferred:     t.Deferred,
			Bucket:       bucket,
		}
	}
	return out
}

// classifySnapshotPath resolves `<outputDir>/<slug>.snapshot.json`.
func classifySnapshotPath(ctx context.Context, cfg Config) (string, error) {
	slug, err := Slug(ctx, cfg.Subject)
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg.outputDir(), slug+".snapshot.json"), nil
}

// loadClassifySnapshot returns the recorded snapshot, or nil when it is missing
// or unusable. A first run records a baseline; nothing is compared to nothing.
func loadClassifySnapshot(ctx context.Context, path string) *classifySnapshot {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var snap classifySnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil
	}
	if snap.Tasks == nil {
		return nil
	}
	return &snap
}

// saveClassifySnapshot writes the snapshot atomically and appends the replay
// history line.
//
// The error is returned rather than swallowed: the reference raised on a failed
// write, which the job reads as a failed classifier and fails open on. Silently
// returning would leave the next tick diffing against a stale snapshot while this
// one still reported a verdict, so a full disk would look like a quiet pass.
func saveClassifySnapshot(
	ctx context.Context,
	path string,
	writer string,
	tasks map[string]classifyTask,
	failOpen *string,
	events []string,
) error {
	payload := classifySnapshot{
		RecordedAt: time.Now().Format(time.RFC3339),
		Writer:     writer,
		FailOpen:   failOpen,
		Events:     events,
		Tasks:      tasks,
	}
	raw, err := json.MarshalIndent(payload, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	historyPath := strings.TrimSuffix(path, ".json") + ".history.jsonl"
	history, err := os.OpenFile(historyPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = history.Close() }()
	line, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = history.Write(append(line, '\n'))
	return err
}

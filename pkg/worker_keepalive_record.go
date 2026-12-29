// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// This is the record-resume half of the worker keep-alive, ported to Go.
//
// ⚠️ **The on-disk shape is the Python's, byte for byte** — `{"resumes": [...],
// "progress": {open_boxes, progress_hash, head_sha, recorded_at}}` — because the
// verdict half reads it (`pkg/worker_keepalive_decider.go`). A state file this
// writer produces must be one the Python `load_state` reads and `made_progress`
// compares against.
//
// ⚠️ **The cap counts close→resume cycles since the last PROGRESS, not a time
// window.** Progress is an open box ticked, a new `# Progress` entry, or a new
// commit on the task's `repo:` branch. A resume that made progress RESETS the
// count; one that did not APPENDS.
//
// ⚠️ **A session that does not read LIVE is an error, not a quiet tick.** The
// Python script refused to record a session the liveness instrument does not
// read LIVE, because a refusal means the resume it is recording did not take —
// reporting that as success would arm a cap for a resume that never happened.
// The writer re-probes the same way `NewTopicKeepaliveRecordResume` does.

// workerResumePath is where the worker-tier resume ledger lives — the same path
// `topic-keepalive.py`'s `state_path(vault, task, "worker")` derives, which
// `TopicKeepaliveStore` already reproduces.
func workerResumePath(vaultPath, task string) string {
	return NewTopicKeepaliveStore(vaultPath, task, "worker").ResumePath()
}

// workerResumeReadPath resolves the worker resume ledger for reading, falling
// back to the pre-move root when the moved file is absent.
func workerResumeReadPath(vaultPath, task string) string {
	store := NewTopicKeepaliveStore(vaultPath, task, "worker")
	primary := store.ResumePath()
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	if legacy := store.legacyResumePath(); legacy != "" {
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return primary
}

// workerOpenBoxes counts unchecked `- [ ]` / `- [/]` boxes.
func workerOpenBoxes(text string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- [ ]") || strings.HasPrefix(trimmed, "- [/]") {
			n++
		}
	}
	return n
}

// workerProgressSection is the body of the `# Progress` section, or "".
func workerProgressSection(text string) string {
	var out []string
	inside := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "# ") {
			inside = strings.EqualFold(strings.TrimSpace(line), "# progress")
			continue
		}
		if inside {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// workerProgressSignature is (open boxes, sha256 of the `# Progress` body).
func workerProgressSignature(text string) (int, string) {
	sum := sha256.Sum256([]byte(workerProgressSection(text)))
	return workerOpenBoxes(text), hex.EncodeToString(sum[:])
}

// workerTaskProgressSignature is workerProgressSignature over a task that may
// have a log file: the open-box tally still comes from the page, and the hash is
// the log's dated entry body when a log exists, falling back to the page's
// `# Progress` section when none does.
func workerTaskProgressSignature(pageText, logContent string) (int, string) {
	if sweepgate.LogEntryBody(logContent) != "" {
		return workerOpenBoxes(pageText), sweepgate.LogProgressHash(logContent)
	}
	return workerProgressSignature(pageText)
}

// workerState is the resume ledger as the Python writes it.
type workerState struct {
	Resumes  []float64              `json:"resumes"`
	Progress map[string]interface{} `json:"progress"`
}

// loadWorkerState reads the ledger, treating a missing/corrupt file as empty and
// a legacy `{"resumes": [...]}`-only file as `progress: nil`.
func loadWorkerState(path string) workerState {
	state := workerState{Resumes: []float64{}, Progress: nil}
	raw, err := os.ReadFile(path)
	if err != nil {
		return state
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return state
	}
	if resumes, ok := doc["resumes"].([]interface{}); ok {
		for _, item := range resumes {
			if f, ok := item.(float64); ok {
				state.Resumes = append(state.Resumes, f)
			}
		}
	}
	if progress, ok := doc["progress"].(map[string]interface{}); ok {
		state.Progress = progress
	}
	return state
}

// saveWorkerState writes the ledger atomically.
func saveWorkerState(path string, state workerState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// workerRepoHead is HEAD of the task's `repo:` checkout, or "" when it names none
// or cannot be read. The commit signal requires a local checkout path.
func workerRepoHead(repo string) string {
	if repo == "" {
		return ""
	}
	out, err := exec.Command("git", "-C", expandedDir(repo), "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// workerMadeProgress reports whether the task advanced since the last record.
// A first record (no prev) is NOT progress — it only sets the baseline.
func workerMadeProgress(prev map[string]interface{}, openBoxes int, progressHash, head string) bool {
	if prev == nil {
		return false
	}
	if prevBoxes, ok := prev["open_boxes"].(float64); ok && float64(openBoxes) < prevBoxes {
		return true
	}
	if prevHash, ok := prev["progress_hash"].(string); ok && prevHash != progressHash {
		return true
	}
	if prevHead, ok := prev["head_sha"].(string); ok && head != "" && head != prevHead {
		return true
	}
	return false
}

// RecordWorkerResume is the native record-resume: it arms
// the worker cap for a resume that landed, resetting the count on progress and
// appending when there was none.
//
// `vaultPath` is the vault ROOT path (the script resolves it as a directory).
// `probe` answers whether `sessionID` reads LIVE. `page` reads the task page's
// typed vault-api row and body — the same probe the decider reads; nil reads as
// "no page to measure progress against".
func RecordWorkerResume(
	ctx context.Context,
	vaultPath, task, sessionID string,
	probe SessionLivenessProbe,
	page WorkerKeepalivePageProbe,
	now time.Time,
) error {
	if probe == nil {
		return errors.New(ctx, "worker record-resume has no liveness probe")
	}
	if vaultPath == "" || task == "" || sessionID == "" {
		return errors.New(ctx, "worker record-resume needs a vault, a task and a session id")
	}
	verdict, err := probe(ctx, sessionID)
	if err != nil {
		return errors.Wrapf(ctx, err, "worker record-resume %s could not probe", sessionID)
	}
	if verdict != SessionVerdictLive {
		return errors.Errorf(
			ctx,
			"worker record-resume %s reads %s, not LIVE — the resume did not take, so the cap must not arm",
			sessionID, verdict,
		)
	}
	path := workerResumePath(vaultPath, task)
	state := loadWorkerState(workerResumeReadPath(vaultPath, task))
	stamp := float64(now.UnixNano()) / float64(time.Second)

	var text, logText, repo string
	found := false
	if page != nil {
		got, ok, pageErr := page(ctx)
		if pageErr != nil {
			// A vault-api outage is not "no page": folding it into the absent-page
			// branch would record a resume with no progress signal and hide the fault.
			return errors.Wrapf(ctx, pageErr, "worker record-resume %s could not read the task page", task)
		}
		if ok {
			text, logText, repo, found = got.Body, got.Log, got.Row.Repo, true
		}
	}
	if !found {
		// No page to measure progress against: count the resume, no progress signal.
		state.Resumes = append(state.Resumes, stamp)
		if err := saveWorkerState(path, state); err != nil {
			return errors.Wrapf(ctx, err, "save worker ledger %s failed", path)
		}
		return nil
	}

	openBoxes, progressHash := workerTaskProgressSignature(text, logText)
	head := workerRepoHead(repo)
	if workerMadeProgress(state.Progress, openBoxes, progressHash, head) {
		state.Resumes = []float64{stamp}
	} else {
		state.Resumes = append(state.Resumes, stamp)
	}
	state.Progress = map[string]interface{}{
		"open_boxes":    openBoxes,
		"progress_hash": progressHash,
		"head_sha":      head,
		"recorded_at":   stamp,
	}
	if err := saveWorkerState(path, state); err != nil {
		return errors.Wrapf(ctx, err, "save worker ledger %s failed", path)
	}
	return nil
}

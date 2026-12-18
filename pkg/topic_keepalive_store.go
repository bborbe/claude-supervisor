// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// The topic tier's three on-disk stores, ported from `topic-keepalive.py`.
//
// They are one type because they share one seam: the resume ledger and the
// claim file are derived from the same `state_path`, and the flagged marker is
// the same key shape under a second root. Splitting them would let a test
// redirect one and not the other, which is the class of drift the Python file
// already documents.
const (
	// TopicResumeCap is how many resumes one subject may take inside
	// TopicResumeWindow before the verdict becomes `crash-loop`.
	TopicResumeCap = 3
	// TopicResumeWindow is the cap's rolling window (30 minutes).
	TopicResumeWindow = 30 * time.Minute
	// TopicClaimTTL is how long a resume claim outlives its attempt. A claim
	// that never landed must not block its own retry.
	TopicClaimTTL = TopicResumeWindow
)

// defaultManagerResumesDir is the ledger root unless overridden. It sits under this
// service's own state root — outside `~/.claude/state`, which belongs to the
// claude-wrapper daemon — and honours `XDG_STATE_HOME` as the Python side does.
func defaultManagerResumesDir() string {
	root := defaultStateRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "manager-resumes")
}

// defaultManagerFlaggedDir is the stand-down marker root unless overridden.
func defaultManagerFlaggedDir() string {
	root := defaultStateRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "manager-flagged")
}

// legacyManagerResumesDir is the pre-move resume ledger root.
func legacyManagerResumesDir() string {
	home, err := userHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "manager-resumes")
}

// legacyManagerFlaggedDir is the pre-move flagged marker root.
func legacyManagerFlaggedDir() string {
	home, err := userHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "manager-flagged")
}

// claimTokenPattern is the safe filename set for a session id used as a path
// component. Anything outside it is hashed — a `claude_session_id` is page
// content, so `../../settings` would otherwise escape the state directory.
var claimTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// TopicKeepaliveStore is the resume ledger, the resume claim and the flagged
// marker for one subject, with the source's path derivation.
type TopicKeepaliveStore struct {
	// VaultPath is the vault ROOT path (not its name).
	VaultPath string
	// Subject is the goal or topic page name.
	Subject string
	// Branch is the tier (`goal` / `topic`), which names the record.
	Branch string
	// ResumesDir overrides the ledger root. Empty means
	// `$MANAGER_RESUMES_STATE_DIR` then defaultManagerResumesDir.
	ResumesDir string
	// FlaggedDir overrides the marker root. Empty means
	// `$MANAGER_FLAGGED_STATE_DIR` then defaultManagerFlaggedDir.
	FlaggedDir string
	// Now supplies the clock. Nil means the process clock.
	Now func() time.Time
}

// NewTopicKeepaliveStore builds the store for one subject.
func NewTopicKeepaliveStore(vaultPath, subject, branch string) *TopicKeepaliveStore {
	return &TopicKeepaliveStore{VaultPath: vaultPath, Subject: subject, Branch: branch}
}

// ResumePath is where the subject's resume stamps live. Pure — creates nothing.
//
// `manager-receipt` reads this path to prove an executed resume outcome, so it
// must be the same path the Python wrote; the env override relocates it for
// tests.
func (s *TopicKeepaliveStore) ResumePath() string {
	return filepath.Join(s.resumesRoot(), vaultStoreName(s.VaultPath),
		s.Branch+"--"+baseSlug(s.Subject)+".json")
}

// ResumeDocument returns the subject's recorded ledger.
//
// It is the read `manager-receipt` proves an `executed` resume outcome with,
// exposed so that proof can be made through `claude-wrapper keepalive-resumes`
// instead of importing the Python module. An absent or malformed ledger reads as
// empty — the same tolerance the decision path applies, so a hand-edited or
// briefly unreadable file does not fail every resume.
func (s *TopicKeepaliveStore) ResumeDocument() TopicResumeDoc {
	return s.readDoc(s.resumeReadPath())
}

// resumeReadPath resolves the ledger for reading, falling back to the pre-move
// root only when the moved file is missing and no explicit override is set.
func (s *TopicKeepaliveStore) resumeReadPath() string {
	primary := s.ResumePath()
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	if legacy := s.legacyResumePath(); legacy != "" {
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return primary
}

// legacyResumePath is the pre-move ledger path, or "" when an override is set.
func (s *TopicKeepaliveStore) legacyResumePath() string {
	if s.ResumesDir != "" || os.Getenv("MANAGER_RESUMES_STATE_DIR") != "" {
		return ""
	}
	root := expandedDir(legacyManagerResumesDir())
	if root == "" || root == "." {
		return ""
	}
	return filepath.Join(root, vaultStoreName(s.VaultPath),
		s.Branch+"--"+baseSlug(s.Subject)+".json")
}

// legacyFlaggedPath is the pre-move flagged marker path, or "" when overridden.
func (s *TopicKeepaliveStore) legacyFlaggedPath() string {
	if s.FlaggedDir != "" || os.Getenv("MANAGER_FLAGGED_STATE_DIR") != "" {
		return ""
	}
	root := expandedDir(legacyManagerFlaggedDir())
	if root == "" || root == "." {
		return ""
	}
	return filepath.Join(root, vaultStoreName(s.VaultPath),
		s.Branch+"--"+baseSlug(s.Subject)+".flagged")
}

// ClaimPath is where one session's resume claim lives — beside the ledger, so one
// seam redirects both.
func (s *TopicKeepaliveStore) ClaimPath(sessionID string) string {
	return s.statePath() + "." + claimToken(sessionID) + ".claim"
}

// ClaimState reports whether a FRESH claim is held for this session, as the
// reason, or "" when none is.
//
// ⚠️ Never writes. A stale claim reports as absent and is left for TakeClaim to
// clear: a deciding probe must not mutate state, or a probe could block the
// resume it was merely inspecting.
func (s *TopicKeepaliveStore) ClaimState(sessionID string) string {
	info, err := os.Stat(s.ClaimPath(sessionID))
	if err != nil {
		return ""
	}
	age := s.now().Sub(info.ModTime())
	if age >= TopicClaimTTL {
		return ""
	}
	return claimAgeReason(age)
}

// TakeClaim claims the right to resume sessionID. "" means this writer won;
// otherwise the reason it was refused.
//
// `O_EXCL` is the whole guard: of two writers racing on one
// `claude_session_id`, exactly one wins.
func (s *TopicKeepaliveStore) TakeClaim(sessionID string) string {
	path := s.ClaimPath(sessionID)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		_ = file.Close()
		return ""
	}
	if !os.IsExist(err) {
		return "a claim cannot be created: " + err.Error()
	}
	info, statErr := os.Stat(path)
	if statErr != nil {
		return "a claim exists and its age cannot be read"
	}
	now := s.now()
	age := now.Sub(info.ModTime())
	if age < TopicClaimTTL {
		return claimAgeReason(age)
	}
	// Expired. ⚠️ `rename`, not `remove`: rename is atomic and exactly one writer
	// can take the stale slot. Removing would let two writers both clear it — the
	// second deleting the claim the first had just created — and then both resume.
	stale := fmt.Sprintf("%s.stale.%d.%d", path, os.Getpid(), now.Unix())
	if renameErr := os.Rename(path, stale); renameErr != nil {
		return "a concurrent writer reclaimed the expired claim"
	}
	_ = os.Remove(stale)
	file, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return "a concurrent writer re-claimed it"
		}
		return "a claim cannot be created: " + err.Error()
	}
	_ = file.Close()
	return ""
}

// ReleaseClaim drops the claim for a session that now reads LIVE — the resume it
// guarded landed.
func (s *TopicKeepaliveStore) ReleaseClaim(sessionID string) {
	_ = os.Remove(s.ClaimPath(sessionID))
}

// RecentResumes is how many resumes the subject took inside the window.
func (s *TopicKeepaliveStore) RecentResumes() int {
	now := float64(s.now().UnixNano()) / float64(time.Second)
	return len(recentStamps(s.loadResumes(s.resumeReadPath()), now))
}

// RecordResume arms the cap for a resume that the liveness instrument confirmed
// LIVE, and releases the claim that guarded it.
//
// ⚠️ The cap counts only resumes that TOOK: a resume that never landed must not
// arm the cap against its own retry.
func (s *TopicKeepaliveStore) RecordResume(ctx context.Context, sessionID string) error {
	path := s.ResumePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create resume ledger dir for %s failed", path)
	}
	now := float64(s.now().UnixNano()) / float64(time.Second)
	readPath := s.resumeReadPath()
	keep := append(recentStamps(s.loadResumes(readPath), now), now)
	sessions := make([][]any, 0)
	for _, row := range s.loadSessions(readPath) {
		if now-row.stamp < TopicResumeWindow.Seconds() {
			sessions = append(sessions, []any{row.stamp, row.sessionID})
		}
	}
	if sessionID != "" {
		sessions = append(sessions, []any{now, sessionID})
	}
	document := map[string]any{"resumes": keep, "sessions": sessions}
	encoded, err := json.Marshal(document)
	if err != nil {
		return errors.Wrap(ctx, err, "marshal resume ledger failed")
	}
	tmp := path + ".tmp"
	if writeErr := os.WriteFile(tmp, encoded, 0o600); writeErr != nil {
		return errors.Wrapf(ctx, writeErr, "write resume ledger %s failed", tmp)
	}
	if renameErr := os.Rename(tmp, path); renameErr != nil {
		return errors.Wrapf(ctx, renameErr, "replace resume ledger %s failed", path)
	}
	s.ReleaseClaim(sessionID)
	return nil
}

// FlaggedPath is where the "flagged while running" marker lives. Pure.
func (s *TopicKeepaliveStore) FlaggedPath() string {
	return filepath.Join(s.flaggedRoot(), vaultStoreName(s.VaultPath),
		s.Branch+"--"+baseSlug(s.Subject)+".flagged")
}

// RememberFlagged records that the subject was flagged while running.
//
// ⚠️ The marker is NOT consumed by the decision: the tick only prints the
// stand-down command and the round runs it. Consuming on print would lose the
// signal for good if that run were skipped.
func (s *TopicKeepaliveStore) RememberFlagged(ctx context.Context) error {
	marker := s.FlaggedPath()
	if err := os.MkdirAll(filepath.Dir(marker), 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create flagged dir for %s failed", marker)
	}
	line := s.now().Format("2006-01-02T15:04:05-0700") + "\n"
	if err := os.WriteFile(marker, []byte(line), 0o600); err != nil {
		return errors.Wrapf(ctx, err, "write flagged marker %s failed", marker)
	}
	return nil
}

// FlaggedMarkerExists reports whether the subject has ever been flagged while
// running.
func (s *TopicKeepaliveStore) FlaggedMarkerExists() bool {
	if _, err := os.Stat(s.FlaggedPath()); err == nil {
		return true
	}
	if legacy := s.legacyFlaggedPath(); legacy != "" {
		_, err := os.Stat(legacy)
		return err == nil
	}
	return false
}

// statePath is the ledger path with its directory created — the seam a test
// redirects so a claim written during a test can never reach the real store.
func (s *TopicKeepaliveStore) statePath() string {
	path := s.ResumePath()
	_ = os.MkdirAll(filepath.Dir(path), 0o750)
	return path
}

// resumesRoot resolves the ledger root.
func (s *TopicKeepaliveStore) resumesRoot() string {
	if s.ResumesDir != "" {
		return expandedDir(s.ResumesDir)
	}
	if fromEnv := os.Getenv("MANAGER_RESUMES_STATE_DIR"); fromEnv != "" {
		return expandedDir(fromEnv)
	}
	return expandedDir(defaultManagerResumesDir())
}

// flaggedRoot resolves the marker root.
func (s *TopicKeepaliveStore) flaggedRoot() string {
	if s.FlaggedDir != "" {
		return expandedDir(s.FlaggedDir)
	}
	if fromEnv := os.Getenv("MANAGER_FLAGGED_STATE_DIR"); fromEnv != "" {
		return expandedDir(fromEnv)
	}
	return expandedDir(defaultManagerFlaggedDir())
}

// now returns the store's clock.
func (s *TopicKeepaliveStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// claimAgeReason words a fresh claim's age the way the script does.
func claimAgeReason(age time.Duration) string {
	return fmt.Sprintf("another writer claimed it %ds ago", int(math.Max(age.Seconds(), 0)))
}

// claimToken is the session id as a filename component, never as a path.
func claimToken(sessionID string) string {
	if claimTokenPattern.MatchString(sessionID) {
		return sessionID
	}
	sum := sha256.Sum256([]byte(sessionID))
	return "sha256-" + hex.EncodeToString(sum[:])[:16]
}

// vaultStoreName is the vault's directory name under a store root.
//
// ⚠️ `realpath`, so one vault is one store: a vault reachable both through a
// symlink and by its real path has two spellings, and keyed on the spelling a
// probe and a record given the two names would read different files.
func vaultStoreName(vaultPath string) string {
	expanded := expandedDir(vaultPath)
	real := expanded
	if absolute, err := filepath.Abs(expanded); err == nil {
		real = absolute
	}
	if resolved, err := filepath.EvalSymlinks(real); err == nil {
		real = resolved
	}
	trimmed := strings.TrimRight(real, string(os.PathSeparator))
	name := filepath.Base(trimmed)
	if trimmed == "" || name == "." || name == string(os.PathSeparator) {
		return "vault"
	}
	return name
}

// TopicResumeDoc is the ledger's shape: `{"resumes": [...], "sessions": [[t, sid]]}`.
//
// `Sessions` is `[][]any` on purpose: the Python writes a two-element list, and a
// struct would be a second format for the same file that `manager-receipt`
// also reads.
type TopicResumeDoc struct {
	Resumes  []float64 `json:"resumes"`
	Sessions [][]any   `json:"sessions"`
}

// topicResumeStamp is one recorded resume as this package reads it back.
type topicResumeStamp struct {
	stamp     float64
	sessionID string
}

// loadResumes returns the recorded stamps, tolerating an absent or malformed
// ledger as empty.
func (s *TopicKeepaliveStore) loadResumes(path string) []float64 {
	doc := s.readDoc(path)
	out := make([]float64, 0, len(doc.Resumes))
	out = append(out, doc.Resumes...)
	return out
}

// loadSessions returns `(stamp, session id)` for every recorded resume that
// carries an id.
func (s *TopicKeepaliveStore) loadSessions(path string) []topicResumeStamp {
	doc := s.readDoc(path)
	out := make([]topicResumeStamp, 0, len(doc.Sessions))
	for _, row := range doc.Sessions {
		if len(row) != 2 {
			continue
		}
		stamp, ok := row[0].(float64)
		if !ok {
			continue
		}
		sessionID, ok := row[1].(string)
		if !ok {
			continue
		}
		out = append(out, topicResumeStamp{stamp: stamp, sessionID: sessionID})
	}
	return out
}

// readDoc reads the ledger, treating an absent, unreadable or malformed file as
// empty — the source's own rule, so a hand-edited or briefly unreadable file does
// not stop every resume.
func (s *TopicKeepaliveStore) readDoc(path string) TopicResumeDoc {
	empty := TopicResumeDoc{Resumes: []float64{}, Sessions: [][]any{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var doc TopicResumeDoc
	if unmarshalErr := json.Unmarshal(raw, &doc); unmarshalErr != nil {
		return empty
	}
	return doc
}

// recentStamps keeps the stamps inside the window.
func recentStamps(stamps []float64, now float64) []float64 {
	out := make([]float64, 0, len(stamps))
	for _, stamp := range stamps {
		if now-stamp < TopicResumeWindow.Seconds() {
			out = append(out, stamp)
		}
	}
	return out
}

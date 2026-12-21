// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalstall

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
)

// Entry is one goal round's recorded outcome measurement.
type Entry struct {
	Round        string         `json:"round"`
	RecordedAt   string         `json:"recorded_at"`
	Digest       string         `json:"digest"`
	Unchanged    int            `json:"unchanged"`
	Criteria     []Criterion    `json:"criteria"`
	ProbeInvalid []ProbeInvalid `json:"probe_invalid,omitempty"`
}

// State is one goal's durable per-round history.
type State struct {
	Subject string  `json:"subject"`
	Rounds  []Entry `json:"rounds"`
}

// LoadState reads a goal's state file: absent is empty, unreadable is an error.
func LoadState(path string) (*State, error) {
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &State{}, nil
	}
	if err != nil {
		return nil, err
	}
	var state State
	if err := json.Unmarshal(body, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// LockState takes the state file's sidecar lock so a round's load-modify-save
// is serialised; the returned function unlocks and closes the lock file.
func LockState(path string) (func(), error) {
	lockPath := path + ".lock"
	if dir := filepath.Dir(lockPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}

// SaveState writes the state atomically through a per-writer temp file, so a
// reader never sees a half-written state and two writers cannot collide.
func SaveState(path string, state *State) error {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := temporary.Name()
	if _, err := temporary.Write(append(body, '\n')); err != nil {
		_ = temporary.Close()
		_ = os.Remove(name)
		return err
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// Upsert appends the entry, or replaces the entry with the same round id.
func (s *State) Upsert(entry Entry) {
	for i := range s.Rounds {
		if s.Rounds[i].Round == entry.Round {
			s.Rounds[i] = entry
			return
		}
	}
	s.Rounds = append(s.Rounds, entry)
}

// IndexOf returns the position of the entry for one round id, or -1.
func (s *State) IndexOf(round string) int {
	for i := range s.Rounds {
		if s.Rounds[i].Round == round {
			return i
		}
	}
	return -1
}

// UnchangedAt counts consecutive entries ending at index with the same digest.
func (s *State) UnchangedAt(index int) int {
	if index < 0 || index >= len(s.Rounds) {
		return 0
	}
	entry := s.Rounds[index]
	if entry.Digest == "" || len(entry.Criteria) == 0 {
		return 0
	}
	count := 0
	for i := index; i >= 0; i-- {
		if s.Rounds[i].Digest != entry.Digest {
			break
		}
		count++
	}
	return count
}

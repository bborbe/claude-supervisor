// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalstall

import (
	"encoding/json"
	"os"
	"path/filepath"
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

// LoadState reads a goal's state file. An absent file is an empty history; an
// unreadable file is an error, never a silent reset.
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

// SaveState writes the state atomically so a reader never sees a half-written
// file.
func SaveState(path string, state *State) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, append(body, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// Upsert appends the entry, or replaces the existing entry with the same round
// id — one entry per round, keyed by round id.
func (s *State) Upsert(entry Entry) {
	for i := range s.Rounds {
		if s.Rounds[i].Round == entry.Round {
			s.Rounds[i] = entry
			return
		}
	}
	s.Rounds = append(s.Rounds, entry)
}

// Last returns the newest entry, or nil on an empty history.
func (s *State) Last() *Entry {
	if len(s.Rounds) == 0 {
		return nil
	}
	return &s.Rounds[len(s.Rounds)-1]
}

// UnchangedRounds counts the trailing entries whose digest equals the last
// entry's. An empty reading never counts.
func (s *State) UnchangedRounds() int {
	last := s.Last()
	if last == nil || last.Digest == "" || len(last.Criteria) == 0 {
		return 0
	}
	count := 0
	for i := len(s.Rounds) - 1; i >= 0; i-- {
		if s.Rounds[i].Digest != last.Digest {
			break
		}
		count++
	}
	return count
}

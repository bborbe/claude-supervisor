// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerrule

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// TopicSubdirs and GoalSubdirs are the vault page directories, both generations.
var (
	TopicSubdirs = []string{"23 Topics"}
	GoalSubdirs  = []string{"24 Goals", "23 Goals"}
	TaskSubdirs  = []string{"25 Tasks", "24 Tasks"}
)

func obsidianRoot() string {
	if value := os.Getenv("OBSIDIAN_DIR"); value != "" {
		return expandHome(value)
	}
	return expandHome("~/Documents/Obsidian")
}

func vaultDirs() []string {
	root := obsidianRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		full := filepath.Join(root, entry.Name())
		info, err := os.Stat(full)
		if err != nil || !info.IsDir() {
			continue
		}
		out = append(out, full)
	}
	sort.Strings(out)
	return out
}

func pageTitles(subdirs []string) map[string]string {
	titles := map[string]string{}
	for _, vault := range vaultDirs() {
		for _, sub := range subdirs {
			dir := filepath.Join(vault, sub)
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				continue
			}
			paths, _ := filepath.Glob(filepath.Join(dir, "*.md"))
			for _, path := range paths {
				title := strings.TrimSuffix(filepath.Base(path), ".md")
				titles[strings.ToLower(title)] = title
			}
		}
	}
	return titles
}

// VaultPageNames returns lowercased topic and goal page titles over every vault.
func VaultPageNames() (topics, goals map[string]string) {
	return pageTitles(TopicSubdirs), pageTitles(GoalSubdirs)
}

// TaskPageTitles returns every vault's task page titles, lowercased -> title.
func TaskPageTitles() map[string]string {
	return pageTitles(TaskSubdirs)
}

// RegistryEntry returns the registry record for sessionID, or nil.
func RegistryEntry(sessionID string) map[string]any {
	if sessionID == "" {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(SessionsDir(), "*.json"))
	sort.Strings(paths)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal(data, &entry); err != nil {
			continue
		}
		if strOf(entry["sessionId"]) == sessionID {
			return entry
		}
	}
	return nil
}

// ManagerSubjectPages returns the subject a manager name covers over page-title maps.
func ManagerSubjectPages(name string, topics, goals map[string]string) (kind, title string, ok bool) {
	for _, candidate := range []string{name, fleetboard.NormSessionName(name)} {
		for _, form := range fleetboard.NameCandidates(candidate) {
			key := strings.ToLower(strings.TrimSpace(form))
			if key == "" {
				continue
			}
			if t, found := topics[key]; found {
				return "topic", t, true
			}
			if t, found := goals[key]; found {
				return "goal", t, true
			}
		}
	}
	return "", "", false
}

// ManagerArmWithPages returns which arm made this session a manager over page maps.
func ManagerArmWithPages(entry map[string]any, topics, goals map[string]string) Arm {
	name := strings.TrimSpace(strOf(entry["name"]))
	if name != "" && name == RootName {
		return ArmRoot
	}
	if _, _, ok := ManagerSubjectPages(name, topics, goals); ok {
		return ArmName
	}
	path := TranscriptPath(entry)
	if path != "" {
		if colour, ok := BoundedLastColour(path, 262144, 8388608); ok {
			if strings.ToLower(strings.TrimSpace(colour)) == ManagerColour {
				return ArmColour
			}
		}
	}
	return ""
}

// BoundedLastColour returns the last agent-color record in path, reading at most
// cap bytes backwards in window-sized chunks.
func BoundedLastColour(path string, window, cap int) (string, bool) {
	if window <= 0 || cap <= 0 {
		return "", false
	}
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", false
	}
	size := info.Size()
	if size == 0 {
		return "", false
	}
	end := size
	var read int64
	var carry []byte
	for end > 0 && read < int64(cap) {
		start := end - int64(window)
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, end-start)
		if _, err := file.ReadAt(chunk, start); err != nil && err != io.EOF {
			return "", false
		}
		read += end - start
		if len(carry) > 0 {
			chunk = append(chunk, carry...)
		}
		lines := bytes.Split(chunk, []byte("\n"))
		if start > 0 && len(lines) > 0 {
			carry = append([]byte(nil), lines[0]...)
			lines = lines[1:]
		} else {
			carry = nil
		}
		colour := ""
		for _, line := range lines {
			if !bytes.Contains(line, []byte(`"agent-color"`)) {
				continue
			}
			var record map[string]any
			if err := json.Unmarshal(line, &record); err != nil {
				continue
			}
			if found, ok := record["agentColor"].(string); ok && found != "" {
				colour = found
			}
		}
		if colour != "" {
			return colour, true
		}
		end = start
	}
	return "", false
}

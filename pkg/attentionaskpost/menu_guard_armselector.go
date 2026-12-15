// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Arm values — the Python's `ARM_ROOT` / `ARM_NAME` / `ARM_COLOUR`.
const (
	ArmRoot   = "root"
	ArmName   = "name"
	ArmColour = "colour"

	// RootName and ManagerColour are the Python's `ROOT_NAME` / `MANAGER_COLOUR`.
	RootName      = "Fleet Manager"
	ManagerColour = "orange"
)

var (
	managerSuffixRE         = regexp.MustCompile(`(?i)\s+manager$`)
	tierManagerSuffixRE     = regexp.MustCompile(`(?i)\s+(goal|topic)\s+manager$`)
	normLeadingDecorationRE = regexp.MustCompile(`^[^\w(]+`)
	whitespaceRE            = regexp.MustCompile(`\s+`)
)

// ManagerNameForms returns the name plus every subject title it may reduce to.
func ManagerNameForms(name string) []string {
	out := []string{name}
	for _, form := range []string{
		managerSuffixRE.ReplaceAllString(name, ""),
		tierManagerSuffixRE.ReplaceAllString(name, ""),
	} {
		if form != name && !contains(out, form) {
			out = append(out, form)
		}
	}
	return out
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// NormSessionName mirrors `fleet-board.py`'s `_norm_session_name`: NFKC → strip a
// leading decoration run → collapse whitespace → casefold.
func NormSessionName(name string) string {
	text := strings.TrimSpace(norm.NFKC.String(name))
	text = normLeadingDecorationRE.ReplaceAllString(text, "")
	return strings.ToLower(strings.TrimSpace(whitespaceRE.ReplaceAllString(text, " ")))
}

// ManagerSubject returns ("topic"|"goal", title) when name names a page, else "".
func ManagerSubject(name string, topics, goals map[string]string) (string, string) {
	for _, candidate := range []string{name, NormSessionName(name)} {
		for _, form := range ManagerNameForms(candidate) {
			key := strings.ToLower(strings.TrimSpace(form))
			if key == "" {
				continue
			}
			if title, ok := topics[key]; ok {
				return "topic", title
			}
			if title, ok := goals[key]; ok {
				return "goal", title
			}
		}
	}
	return "", ""
}

// projectsDir is the transcripts root — the Python's `projects_dir`.
func projectsDir() string {
	if value := os.Getenv("CLAUDE_PROJECTS_DIR"); value != "" {
		return expandHome(value)
	}
	return expandHome("~/.claude/projects")
}

// transcriptPath is the session's transcript, from its own `cwd` first and a glob as
// the fallback.
func transcriptPath(entry map[string]any) string {
	sessionID, _ := entry["sessionId"].(string)
	if sessionID == "" {
		return ""
	}
	if cwd, _ := entry["cwd"].(string); cwd != "" {
		escaped := strings.ReplaceAll(strings.ReplaceAll(cwd, "/", "-"), ".", "-")
		path := filepath.Join(projectsDir(), escaped, sessionID+".jsonl")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	hits, err := filepath.Glob(filepath.Join(projectsDir(), "*", sessionID+".jsonl"))
	if err == nil && len(hits) > 0 {
		return hits[0]
	}
	return ""
}

// The colour read's bounds — the Python's `COLOUR_WINDOW` / `COLOUR_CAP`.
const (
	colourWindow = 262144
	colourCap    = 8388608
)

// lastColour is the last `agent-color` record in path, or "".
//
// Mirrors the Python's bounded backward read: scan `colourWindow`-byte chunks from the
// end, capped at `colourCap` bytes read, returning the last record in the first chunk
// that carries one.
func lastColour(path string) string {
	if path == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	end := info.Size()
	read := int64(0)
	for end > 0 && read < colourCap {
		start := end - colourWindow
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, end-start)
		if _, err := file.ReadAt(chunk, start); err != nil {
			return ""
		}
		read += int64(len(chunk))
		colour := ""
		for _, line := range strings.Split(string(chunk), "\n") {
			if !strings.Contains(line, `"agent-color"`) {
				continue
			}
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				continue
			}
			if value, ok := record["agentColor"].(string); ok && value != "" {
				colour = value
			}
		}
		if colour != "" {
			return colour
		}
		end = start
	}
	return ""
}

// ManagerArm returns which arm of rule 1 made this session a manager — "root",
// "name", "colour", or "" for none.
func ManagerArm(entry map[string]any, topics, goals map[string]string) string {
	name, _ := entry["name"].(string)
	name = strings.TrimSpace(name)
	if name != "" && name == RootName {
		return ArmRoot
	}
	if kind, _ := ManagerSubject(name, topics, goals); kind != "" {
		return ArmName
	}
	if strings.ToLower(strings.TrimSpace(lastColour(transcriptPath(entry)))) == ManagerColour {
		return ArmColour
	}
	return ""
}

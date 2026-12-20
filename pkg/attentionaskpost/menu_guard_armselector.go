// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/bborbe/claude-supervisor/pkg/managerrule"
)

// Arm is which manager rule made a session a manager.
type Arm string

// Arm values — the Python's `ARM_ROOT` / `ARM_NAME` / `ARM_COLOUR`.
const (
	ArmRoot   Arm = "root"
	ArmName   Arm = "name"
	ArmColour Arm = "colour"

	// RootName and ManagerColour are the Python's `ROOT_NAME` / `MANAGER_COLOUR`.
	// ManagerColour is a goal/fleet manager's accent; a topic manager is pink and
	// managerrule.IsManagerColour accepts both.
	RootName      = "Fleet Manager"
	ManagerColour = "orange"
)

// unicodeSpace matches Python's Unicode `\s` — Go's `\s` is ASCII-only.
const unicodeSpace = `[\s\p{Zs}\x{0085}\x{2028}\x{2029}]`

var (
	managerSuffixRE     = regexp.MustCompile(`(?i)` + unicodeSpace + `+manager$`)
	tierManagerSuffixRE = regexp.MustCompile(`(?i)` + unicodeSpace + `+(goal|topic)` + unicodeSpace + `+manager$`)
	// ⚠️ Python's `\w` is Unicode — `[^\w(]+` must not strip a leading non-ASCII
	// letter as if it were decoration.
	normLeadingDecorationRE = regexp.MustCompile(`^[^(\p{L}\p{N}_]+`)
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
	// strings.Fields splits on Unicode whitespace, matching Python's `\s+`.
	return cases.Fold().String(strings.Join(strings.Fields(text), " "))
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
// Delegates to `managerrule.BoundedLastColour`, which carries a record straddling a
// read-window boundary across chunks.
func lastColour(path string) string {
	if path == "" {
		return ""
	}
	colour, _ := managerrule.BoundedLastColour(path, colourWindow, colourCap)
	return colour
}

// ManagerArm returns which arm of rule 1 made this session a manager — "root",
// "name", "colour", or "" for none.
func ManagerArm(entry map[string]any, topics, goals map[string]string) Arm {
	name, _ := entry["name"].(string)
	name = strings.TrimSpace(name)
	if name != "" && name == RootName {
		return ArmRoot
	}
	if kind, _ := ManagerSubject(name, topics, goals); kind != "" {
		return ArmName
	}
	if managerrule.IsManagerColour(lastColour(transcriptPath(entry))) {
		return ArmColour
	}
	return ""
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerrule holds the manager-classification rule shared by the menu-footer
// instrument and (later) the manager-menu guard.
package managerrule

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetcolours"
)

// Arm is which manager rule made a session a manager.
type Arm string

// The manager arms.
const (
	// ArmRoot is the exact fleet-manager label.
	ArmRoot Arm = "root"
	// ArmName is a name resolving to a topic or goal page.
	ArmName Arm = "name"
	// ArmColour is the transcript's agent-colour marker.
	ArmColour Arm = "colour"
)

// RootName is the fleet manager's registry label, matched exactly.
const RootName = "Fleet Manager"

// ManagerColour is the operator's manager signal for goal and fleet managers.
const ManagerColour = "orange"

// IsManagerColour reports whether colour is a manager accent: orange for goal
// and fleet managers, pink for topic managers.
func IsManagerColour(colour string) bool {
	return fleetboard.IsManagerColour(colour)
}

// SessionsDir is the session registry directory.
func SessionsDir() string {
	if value := os.Getenv("CLAUDE_SESSIONS_DIR"); value != "" {
		return value
	}
	return expandHome("~/.claude/sessions")
}

// ProjectsDir is the transcripts root.
func ProjectsDir() string {
	if value := os.Getenv("CLAUDE_PROJECTS_DIR"); value != "" {
		return value
	}
	return expandHome("~/.claude/projects")
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			if path == "~" {
				return home
			}
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// ManagerSubject returns the subject a manager name covers, or ok=false.
func ManagerSubject(name string, index *fleetboard.VaultIndex) (kind, title string, ok bool) {
	for _, candidate := range []string{name, fleetboard.NormSessionName(name)} {
		for _, form := range fleetboard.NameCandidates(candidate) {
			key := strings.TrimSpace(form)
			if key == "" {
				continue
			}
			if k, t, found := index.Subject(key); found {
				return k, t, true
			}
		}
	}
	return "", "", false
}

// TranscriptPath returns the session transcript path, cwd-derived first.
func TranscriptPath(entry map[string]any) string {
	sessionID := strOf(entry["sessionId"])
	if sessionID == "" {
		return ""
	}
	cwd := strOf(entry["cwd"])
	if cwd != "" {
		escaped := strings.ReplaceAll(strings.ReplaceAll(cwd, "/", "-"), ".", "-")
		path := filepath.Join(ProjectsDir(), escaped, sessionID+".jsonl")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	matches, _ := filepath.Glob(filepath.Join(ProjectsDir(), "*", sessionID+".jsonl"))
	sort.Strings(matches)
	if len(matches) > 0 {
		return matches[0]
	}
	return ""
}

// ManagerArm returns which arm made this session a manager: root, name, colour, or "".
func ManagerArm(entry map[string]any, index *fleetboard.VaultIndex) Arm {
	name := strings.TrimSpace(strOf(entry["name"]))
	if name != "" && name == RootName {
		return ArmRoot
	}
	if index != nil {
		if _, _, ok := ManagerSubject(name, index); ok {
			return ArmName
		}
	}
	path := TranscriptPath(entry)
	if path != "" {
		if colour, ok := fleetcolours.LastColour(path); ok {
			if IsManagerColour(colour) {
				return ArmColour
			}
		}
	}
	return ""
}

func strOf(value any) string {
	text, _ := value.(string)
	return text
}

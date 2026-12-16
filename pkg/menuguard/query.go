// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package menuguard

import (
	"strings"

	"golang.org/x/text/cases"

	"github.com/bborbe/claude-supervisor/pkg/managerrule"
)

// VaultPageNames returns the topic and goal page-title maps.
func VaultPageNames() map[string]any {
	topics, goals := managerrule.VaultPageNames()
	return map[string]any{"topics": topics, "goals": goals}
}

// TaskTitleIndex builds a head matcher over lowercased task page titles.
func TaskTitleIndex(titles map[string]string) func(string) bool {
	index := map[string][]string{}
	for lowered := range titles {
		fields := strings.Fields(lowered)
		first := ""
		if len(fields) > 0 {
			first = fields[0]
		}
		index[first] = append(index[first], lowered)
	}
	return func(head string) bool {
		if head == "" {
			return false
		}
		lowered := cases.Fold().String(head)
		fields := strings.Fields(lowered)
		if len(fields) == 0 {
			return false
		}
		for _, title := range index[fields[0]] {
			if strings.HasPrefix(lowered, title) {
				return true
			}
		}
		return false
	}
}

// VaultPageTitles returns every topic and goal page title.
func VaultPageTitles() []string {
	topics, goals := managerrule.VaultPageNames()
	out := make([]string, 0, len(topics)+len(goals))
	for _, title := range topics {
		out = append(out, title)
	}
	for _, title := range goals {
		out = append(out, title)
	}
	return out
}

// LazyTaskTitleMatcher builds the task-title matcher on first use.
func LazyTaskTitleMatcher(load func() map[string]string) func(string) bool {
	var matcher func(string) bool
	return func(head string) bool {
		if matcher == nil {
			matcher = TaskTitleIndex(load())
		}
		return matcher(head)
	}
}

// CheckLabels returns the manager-owned verb for each label, or nil.
func CheckLabels(labels []string, pageTitles []string) []any {
	taskAtHead := LazyTaskTitleMatcher(managerrule.TaskPageTitles)
	out := make([]any, len(labels))
	for i, label := range labels {
		if verb, ok := NamesManagerOwnedAction(label, pageTitles, taskAtHead); ok {
			out[i] = verb
		}
	}
	return out
}

// ManagerArmForEntry returns the manager arm for one registry entry, or nil.
func ManagerArmForEntry(entry map[string]any) any {
	topics, goals := managerrule.VaultPageNames()
	arm := managerrule.ManagerArmWithPages(entry, topics, goals)
	if arm == "" {
		return nil
	}
	return string(arm)
}

// IsManager reports whether sessionID is in the registry and whether it is a manager.
func IsManager(sessionID string) map[string]any {
	entry := managerrule.RegistryEntry(sessionID)
	out := map[string]any{
		"entry_found": entry != nil,
		"manager":     false,
		"arm":         nil,
	}
	if entry == nil {
		return out
	}
	topics, goals := managerrule.VaultPageNames()
	arm := managerrule.ManagerArmWithPages(entry, topics, goals)
	out["manager"] = arm != ""
	if arm != "" {
		out["arm"] = string(arm)
	}
	return out
}

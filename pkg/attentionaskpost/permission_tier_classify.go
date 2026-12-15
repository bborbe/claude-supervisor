// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
)

// path regexes — the Python's `_PROD_PATH`, `_SETTINGS` and the first half of
// `_SECRET_PATH`.
var (
	prodPathRE = regexp.MustCompile(`(^|[/~])[\w.-]*-prod(/|$)`)
	settingsRE = regexp.MustCompile(`(^|/)\.claude/(settings(\.local)?\.json$|hooks/|plugins/)|(^|/)\.claude\.json$`)
	secretPathRE = regexp.MustCompile(
		`(^|[/~\s=])(\.ssh(/|$)|\.netrc\b|\.aws(/|$)|\.config/gh(/|\b|$)|\.kube(/|$)|\.env[\w.-]*$|\.env\b|` +
			`id_[A-Za-z0-9_-]+(\.pub)?$|\.npmrc\b|\.git-credentials\b|\.pgpass\b|\.pypirc\b|\.docker/config\.json\b|\.gnupg(/|$)|` +
			`\.vault-token\b|application_default_credentials\.json|\.(bash|zsh|sh)_history\b|^/proc/|/proc/\d+/environ|` +
			`\.credentials\.json\b|\.teamvault\.json\b|Library/Keychains(/|\b|$)|\.claude\.json\b)`)
	pemKeyRE       = regexp.MustCompile(`[\w-]\.(pem|key)\b`)
	pemKeyRejectRE = regexp.MustCompile(`^[.\w-]*/`)

	shellMetaRE   = regexp.MustCompile(`[;&|` + "`" + `<>` + "\n" + `(){}*?\[\]$'"\\]`)
	nonShellWSRE  = regexp.MustCompile(`[^\S \t]`)
	envPrefixRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// isSecretPath reports whether s is a credential path. The Python's `_SECRET_PATH`
// has a negative lookahead for the pem/key branch, which RE2 cannot express — so the
// match is checked against the trailing path shape instead.
func isSecretPath(s string) bool {
	if secretPathRE.MatchString(s) {
		return true
	}
	if loc := pemKeyRE.FindStringIndex(s); loc != nil {
		return !pemKeyRejectRE.MatchString(s[loc[1]:])
	}
	return false
}

// ClassifyTool returns the operator form for a non-Bash tool call, or "".
func ClassifyTool(tool string, input map[string]any) string {
	inp := input
	if inp == nil {
		inp = map[string]any{}
	}
	switch tool {
	case "Write", "Edit", "MultiEdit", "NotebookEdit", "Read":
		path := stringValue(inp["file_path"])
		if path == "" {
			path = stringValue(inp["notebook_path"])
		}
		if isSecretPath(path) {
			return "secret"
		}
		if tool != "Read" && settingsRE.MatchString(path) {
			return "permission-grant"
		}
		if tool != "Read" && prodPathRE.MatchString(path) {
			return "prod"
		}
		return ""
	case "Skill":
		name := stringValue(inp["skill"])
		args := stringValue(inp["args"])
		last := name
		if idx := strings.LastIndex(name, ":"); idx >= 0 {
			last = name[idx+1:]
		}
		if (last == "nuke-deploy" || last == "make-buca") && regexp.MustCompile(`\bprod\b`).MatchString(args) {
			return "prod"
		}
		if last == "github-release" {
			return "publish"
		}
		return ""
	}
	if strings.HasPrefix(tool, "mcp__") {
		low := strings.ToLower(tool)
		if strings.Contains(low, "trading-prod") &&
			regexp.MustCompile(`(update|trigger|create|close|replay)`).MatchString(low) {
			return "live-trade"
		}
		if regexp.MustCompile(
			`(send|post|reply|publish|merge|push|delete|transition|addcomment|create(issue|page|comment))`,
		).MatchString(low) {
			return "publish"
		}
		for _, v := range inp {
			s := stringValue(v)
			if s == "" {
				continue
			}
			if settingsRE.MatchString(s) {
				return "permission-grant"
			}
			if isSecretPath(s) {
				return "secret"
			}
		}
	}
	return ""
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return ""
}

// CommandTokens splits a command into tokens, or returns nil when it carries shell
// metacharacters, non-plain whitespace, or an env assignment first.
func CommandTokens(cmd string) []string {
	if shellMetaRE.MatchString(cmd) || nonShellWSRE.MatchString(cmd) {
		return nil
	}
	fields := strings.FieldsFunc(cmd, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(fields) == 0 {
		return nil
	}
	if envPrefixRE.MatchString(fields[0]) {
		return nil
	}
	return fields
}

// AllowlistEntry is one entry of the manager allowlist.
type AllowlistEntry struct {
	Tool    string `json:"tool"`
	Prefix  string `json:"prefix"`
	Exact   bool   `json:"exact"`
	Confine string `json:"confine"`
}

// MatchAllowlist returns the matching entry, or nil.
func MatchAllowlist(entries []AllowlistEntry, tool, cmd string, context map[string]any) *AllowlistEntry {
	toks := CommandTokens(cmd)
	if len(entries) == 0 || toks == nil {
		return nil
	}
	sorted := make([]AllowlistEntry, len(entries))
	copy(sorted, entries)
	sort.SliceStable(sorted, func(i, j int) bool {
		return len(strings.Fields(sorted[i].Prefix)) > len(strings.Fields(sorted[j].Prefix))
	})
	for i := range sorted {
		e := sorted[i]
		if e.Tool != "*" && e.Tool != tool {
			continue
		}
		prefix := strings.Fields(e.Prefix)
		if len(prefix) == 0 || len(prefix) > len(toks) {
			continue
		}
		if e.Exact && len(toks) != len(prefix) {
			continue
		}
		match := true
		for j := range prefix {
			if toks[j] != prefix[j] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if e.Confine != "" && (e.Confine != "clean-runner-config" || context["runnerConfigClean"] != true) {
			continue
		}
		entry := e
		return &entry
	}
	return nil
}

// LoadAllowlist reads the manager allowlist, failing closed to an empty list.
func LoadAllowlist(path string) []AllowlistEntry {
	if path == "" {
		return nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Entries []AllowlistEntry `json:"entries"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil
	}
	return doc.Entries
}

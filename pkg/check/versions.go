// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// versionsTopHeading matches the first `## ` heading in CHANGELOG.md.
var versionsTopHeading = regexp.MustCompile(`(?m)^## (.+)$`)

// versionsReleased matches a released version heading body.
var versionsReleased = regexp.MustCompile(`^v(\d+\.\d+\.\d+)$`)

// versionsPair is one labelled version value, kept ordered so the failure message
// reproduces the Python dict's insertion order.
type versionsPair struct {
	label string
	value string
}

// runVersions ports check-versions.py: the four version strings — plugin.json,
// marketplace metadata.version, marketplace plugins[0].version and the CHANGELOG's
// top released heading — must agree.
func runVersions(root string, _ []string, stdout, stderr io.Writer) int {
	changelog, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		fmt.Fprintf(stderr, "VERSION MISMATCH: %v\n", err)
		return 1
	}
	plugin, err := readPluginVersion(filepath.Join(root, ".claude-plugin", "plugin.json"))
	if err != nil {
		fmt.Fprintf(stderr, "VERSION MISMATCH: %v\n", err)
		return 1
	}
	marketVersion, marketPluginVersion, err := readMarketplaceVersions(
		filepath.Join(root, ".claude-plugin", "marketplace.json"))
	if err != nil {
		fmt.Fprintf(stderr, "VERSION MISMATCH: %v\n", err)
		return 1
	}

	released, hasReleased := releasedFromChangelog(string(changelog))

	values := []versionsPair{
		{"plugin.json", plugin},
		{"marketplace metadata.version", marketVersion},
		{"marketplace plugins[0].version", marketPluginVersion},
	}
	if hasReleased {
		values = append(values, versionsPair{"CHANGELOG.md", released})
	}

	var bad []versionsPair
	for _, v := range values {
		if v.value != plugin {
			bad = append(bad, v)
		}
	}
	if len(bad) > 0 {
		fmt.Fprintf(stderr, "VERSION MISMATCH: %s\n", pythonDictRepr(values))
		return 1
	}

	suffix := ""
	if !hasReleased {
		suffix = "  (top heading is not a released version — no bump yet)"
	}
	fmt.Fprintf(stdout, "  versions aligned: %s%s\n", plugin, suffix)
	return 0
}

// releasedFromChangelog returns the version of the CHANGELOG's top heading when
// that heading is a released `vX.Y.Z`, and whether one was found. The top heading
// is the FIRST `## ` heading, never the first version-shaped one — a released
// entry routinely cites an older version in its own prose.
func releasedFromChangelog(text string) (string, bool) {
	top := versionsTopHeading.FindStringSubmatch(text)
	if top == nil {
		return "", false
	}
	match := versionsReleased.FindStringSubmatch(strings.TrimSpace(top[1]))
	if match == nil {
		return "", false
	}
	return match[1], true
}

// readPluginVersion reads plugin.json's version.
func readPluginVersion(path string) (string, error) {
	var doc struct {
		Version string `json:"version"`
	}
	if err := readJSON(path, &doc); err != nil {
		return "", err
	}
	return doc.Version, nil
}

// readMarketplaceVersions reads marketplace.json's metadata.version and
// plugins[0].version.
func readMarketplaceVersions(path string) (string, string, error) {
	var doc struct {
		Metadata struct {
			Version string `json:"version"`
		} `json:"metadata"`
		Plugins []struct {
			Version string `json:"version"`
		} `json:"plugins"`
	}
	if err := readJSON(path, &doc); err != nil {
		return "", "", err
	}
	pluginVersion := ""
	if len(doc.Plugins) > 0 {
		pluginVersion = doc.Plugins[0].Version
	}
	return doc.Metadata.Version, pluginVersion, nil
}

// readJSON decodes path into target.
func readJSON(path string, target interface{}) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

// pythonDictRepr renders the version pairs the way Python's dict repr does — the
// exact text the Python check prints on a mismatch.
func pythonDictRepr(values []versionsPair) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = fmt.Sprintf("'%s': '%s'", v.label, v.value)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

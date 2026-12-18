// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	bucketDeclarationMarker = "Step 4 — Classify into the full bucket set"
	dispositionMarker       = "Non-bucket dispositions"
)

var runbookRelativePaths = []string{
	filepath.Join("65 Runbooks", "Manager Session.md"),
	filepath.Join("70 Runbooks", "Manager Session.md"),
}

var (
	parenRe    = regexp.MustCompile(`\(([^()]*)\)`)
	backtickRe = regexp.MustCompile("`([^`]+)`")
)

func stripEmphasis(token string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(token), "*_`"))
}

func runbookPath(vault, override string) string {
	if override != "" {
		return override
	}
	for _, rel := range runbookRelativePaths {
		candidate := filepath.Join(vault, rel)
		if pathExists(candidate) {
			return candidate
		}
	}
	return ""
}

func declaredBucketNames(ctx context.Context, path string) (map[string]bool, string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "could not read the bucket declaration at " + pyRepr(path) + ": " + err.Error()
	}
	lines := splitLines(string(data))
	buckets := map[string]bool{}
	for _, line := range lines {
		if !strings.Contains(line, bucketDeclarationMarker) {
			continue
		}
		if match := parenRe.FindStringSubmatch(line); match != nil {
			for _, token := range strings.Split(match[1], "/") {
				if name := stripEmphasis(token); name != "" {
					buckets[name] = true
				}
			}
		}
		break
	}
	if len(buckets) == 0 {
		return nil, "could not parse the bucket set from " + pyRepr(path) +
			" — expected a parenthesised, `/`-separated run on the " +
			pyRepr(bucketDeclarationMarker) + " line"
	}
	dispositions := map[string]bool{}
	for _, line := range lines {
		if !strings.Contains(line, dispositionMarker) {
			continue
		}
		head := line
		if index := strings.Index(head, ".**"); index >= 0 {
			head = head[:index]
		}
		for _, match := range backtickRe.FindAllStringSubmatch(head, -1) {
			if name := stripEmphasis(match[1]); name != "" {
				dispositions[name] = true
			}
		}
		break
	}
	if len(dispositions) == 0 {
		return nil, "could not parse the non-bucket dispositions from " + pyRepr(path) +
			" — expected a backticked run on the " + pyRepr(dispositionMarker) + " line"
	}
	for name := range dispositions {
		buckets[name] = true
	}
	return buckets, ""
}

func declaredBucketNamesFor(ctx context.Context, vault, override string) (map[string]bool, string) {
	path := runbookPath(vault, override)
	if path == "" {
		quoted := make([]string, 0, len(runbookRelativePaths))
		for _, rel := range runbookRelativePaths {
			quoted = append(quoted, pyRepr(rel))
		}
		return nil, "no bucket declaration found under " + pyRepr(vault) +
			" — expected one of " + strings.Join(quoted, ", ") + "; pass --runbook <path>"
	}
	return declaredBucketNames(ctx, path)
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}

func bucketShapeError(parsed any, declared map[string]bool) string {
	object, ok := parsed.(*jsonObject)
	if !ok || object.len() == 0 {
		return "bucket sets must be a non-empty JSON object"
	}
	allEmpty := true
	for _, bucket := range object.keys {
		names, ok := object.vals[bucket].([]any)
		if !ok {
			return "bucket " + pyRepr(bucket) + " must map to a list of names"
		}
		for _, name := range names {
			text, isString := name.(string)
			if !isString || strings.TrimSpace(text) == "" {
				return "bucket " + pyRepr(bucket) + " must map to a list of names"
			}
		}
		if len(names) > 0 {
			allEmpty = false
		}
	}
	if allEmpty {
		return "bucket set maps every bucket to an empty list — a non-empty tracked set " +
			"always populates at least one bucket, so this is the shape a broken parse " +
			"produces rather than a quiet tick"
	}
	if declared != nil {
		undeclared := make([]string, 0)
		for _, bucket := range object.keys {
			if !declared[bucket] {
				undeclared = append(undeclared, bucket)
			}
		}
		sort.Strings(undeclared)
		if len(undeclared) > 0 {
			listed := make([]string, 0, len(undeclared))
			for _, bucket := range undeclared {
				listed = append(listed, pyRepr(bucket))
			}
			declaredList := sortedSet(declared)
			return "bucket set carries keys the runbook does not declare: " +
				strings.Join(listed, ", ") + " — declared: " + strings.Join(declaredList, ", ")
		}
		missing := make([]string, 0)
		for name := range declared {
			if !object.has(name) {
				missing = append(missing, name)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			listed := make([]string, 0, len(missing))
			for _, name := range missing {
				listed = append(listed, pyRepr(name))
			}
			return "bucket set omits buckets the runbook declares: " +
				strings.Join(listed, ", ") + " — every declared bucket must appear, " +
				"mapped to its names or to an empty list"
		}
	}
	return ""
}

func sortedSet(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

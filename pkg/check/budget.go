// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// budgetBaseline is the recorded per-file maxima.
	budgetBaseline = "scripts/budget-baseline.json"

	// budgetBodyMax is the body budget every command, agent and skill body must respect.
	budgetBodyMax = 30 * 1024

	// budgetTickMax is the strict cap on a wakeup target: it is re-injected on every tick.
	budgetTickMax = 10278
)

// budgetScanDirs are the trees whose bodies the ratchet covers.
var budgetScanDirs = []string{"commands", "agents", "skills"}

// budgetWakeupTargets are wakeup targets that carry no `-tick` suffix, so the glob cannot
// find them. A target missing here is a body the strict cap silently stops covering.
var budgetWakeupTargets = []string{
	"commands/topic-drive.md",
	"commands/goal-drive.md",
	"commands/fleet-drive.md",
}

// budgetBaselineDoc is the baseline file's shape. The file keys are held in their original
// order so a `--tighten` moves only the entries that changed.
type budgetBaselineDoc struct {
	BudgetBytes int64
	Note        string
	// NoteRaw is the `_note` value exactly as the file carries it. A tighten re-emits these
	// bytes rather than re-encoding the string: Python writes it with ensure_ascii=True, and
	// Go's json.Marshal does not reproduce that escaping, so re-encoding would rewrite a
	// line the tighten promises to leave untouched.
	NoteRaw json.RawMessage
	Files   map[string]int64
	Order   []string
}

// budgetLoadBaseline reads the baseline. A missing file is a failure, not an empty ratchet.
func budgetLoadBaseline(root string) (*budgetBaselineDoc, error) {
	path := filepath.Join(root, budgetBaseline)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s does not exist", budgetBaseline)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	doc := &budgetBaselineDoc{}
	if v, ok := raw["_budget_bytes"]; ok {
		var n int64
		if err := json.Unmarshal(v, &n); err != nil {
			return nil, err
		}
		doc.BudgetBytes = n
	}
	if v, ok := raw["_note"]; ok {
		doc.NoteRaw = v
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			doc.Note = s
		}
	}
	if v, ok := raw["files"]; ok {
		if err := json.Unmarshal(v, &doc.Files); err != nil {
			return nil, err
		}
	}
	// Preserve the file's own key order so a tighten diff touches only changed entries.
	doc.Order = budgetKeyOrder(data)
	return doc, nil
}

// budgetKeyOrder returns the `files` object's keys in the order the document lists them.
func budgetKeyOrder(data []byte) []string {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil
	}
	filesRaw, ok := top["files"]
	if !ok {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(filesRaw)))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil
	}
	var order []string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return order
		}
		key, ok := keyTok.(string)
		if !ok {
			return order
		}
		order = append(order, key)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return order
		}
	}
	return order
}

// budgetWriteBaseline rewrites the baseline with only the changed entries moved.
func budgetWriteBaseline(root string, doc *budgetBaselineDoc) error {
	var buf strings.Builder
	buf.WriteString("{\n")
	fmt.Fprintf(&buf, "  \"_budget_bytes\": %d,\n", doc.BudgetBytes)
	noteJSON := doc.NoteRaw
	if len(noteJSON) == 0 {
		encoded, err := json.Marshal(doc.Note)
		if err != nil {
			return err
		}
		noteJSON = encoded
	}
	fmt.Fprintf(&buf, "  \"_note\": %s,\n", noteJSON)
	buf.WriteString("  \"files\": {\n")

	order := doc.Order
	if len(order) == 0 {
		for key := range doc.Files {
			order = append(order, key)
		}
		sort.Strings(order)
	}
	written := 0
	for _, key := range order {
		value, ok := doc.Files[key]
		if !ok {
			continue
		}
		keyJSON, err := json.Marshal(key)
		if err != nil {
			return err
		}
		if written > 0 {
			buf.WriteString(",\n")
		}
		fmt.Fprintf(&buf, "    %s: %d", keyJSON, value)
		written++
	}
	buf.WriteString("\n  }\n}\n")

	return os.WriteFile(filepath.Join(root, budgetBaseline), []byte(buf.String()), 0o644)
}

// budgetSizeOf returns the file's size, or -1 when it does not exist.
func budgetSizeOf(root, rel string) int64 {
	info, err := os.Stat(filepath.Join(root, rel))
	if err != nil {
		return -1
	}
	return info.Size()
}

// runBudget is the context-budget ratchet: command, agent and skill bodies may not grow
// back. It refuses both directions of drift, because a silent shrink is given back on the
// next edit.
func runBudget(root string, args []string, stdout, stderr io.Writer) int {
	tighten := false
	for _, a := range args {
		if a == "--tighten" {
			tighten = true
		}
	}

	doc, err := budgetLoadBaseline(root)
	if err != nil {
		fmt.Fprintf(stderr, "budget FAILED: %v\n", err)
		return 1
	}

	var failures []string
	lowered := map[string]int64{}
	var dropped []string

	keys := make([]string, 0, len(doc.Files))
	for rel := range doc.Files {
		keys = append(keys, rel)
	}
	sort.Strings(keys)

	for _, rel := range keys {
		recorded := doc.Files[rel]
		current := budgetSizeOf(root, rel)
		if current < 0 {
			if tighten {
				dropped = append(dropped, rel)
				continue
			}
			failures = append(failures, fmt.Sprintf(
				"%s: baselined at %d but the file is gone (run --tighten)", rel, recorded))
			continue
		}
		if current > recorded {
			failures = append(failures, fmt.Sprintf(
				"%s: %d exceeds its recorded max %d — it grew. Shrink it, or if the growth "+
					"is deliberate raise the entry by hand (--tighten cannot, by design).",
				rel, current, recorded))
		} else if current < recorded {
			if tighten {
				lowered[rel] = current
			} else {
				failures = append(failures, fmt.Sprintf(
					"%s: %d is UNDER its recorded max %d — the baseline is stale and would "+
						"let the file regrow to %d. Run `claude-wrapper check budget --tighten` "+
						"and commit the result.", rel, current, recorded, recorded))
			}
		}
	}

	// A file that is over budget and absent from the baseline is a new oversized body.
	for _, dir := range budgetScanDirs {
		base := filepath.Join(root, dir)
		if info, err := os.Stat(base); err != nil || !info.IsDir() {
			continue
		}
		walkErr := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if _, baselined := doc.Files[rel]; baselined {
				return nil
			}
			info, statErr := d.Info()
			if statErr != nil {
				return nil
			}
			if info.Size() > budgetBodyMax {
				failures = append(failures, fmt.Sprintf(
					"%s: %d is over the %d body budget and is not baselined — new oversized "+
						"bodies are refused outright, not ratcheted.", rel, info.Size(), budgetBodyMax))
			}
			return nil
		})
		if walkErr != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", dir, walkErr))
		}
	}

	// The wakeup target is the one class with a strict cap: it is what a wakeup injects.
	tickDir := filepath.Join(root, "commands")
	if info, err := os.Stat(tickDir); err == nil && info.IsDir() {
		ticks, _ := filepath.Glob(filepath.Join(tickDir, "*-tick.md"))
		sort.Strings(ticks)
		for _, p := range ticks {
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				continue
			}
			info, statErr := os.Stat(p)
			if statErr != nil {
				continue
			}
			if info.Size() > budgetTickMax {
				failures = append(failures, fmt.Sprintf(
					"%s: %d exceeds the %d tick budget. A tick is re-injected on every "+
						"wakeup, so this cap is strict.", filepath.ToSlash(rel), info.Size(), budgetTickMax))
			}
		}
	}

	// The wakeup targets that carry no `-tick` suffix, so the glob above cannot reach them.
	// A target named here but gone is a failure rather than a skip: a cap pointed at a file
	// that no longer exists reports green against a tree it never measured.
	for _, rel := range budgetWakeupTargets {
		size := budgetSizeOf(root, rel)
		if size < 0 {
			failures = append(failures, fmt.Sprintf(
				"%s: named as a wakeup target but the file is gone — the strict tick cap "+
					"would otherwise report green against nothing", rel))
			continue
		}
		if size > budgetTickMax {
			failures = append(failures, fmt.Sprintf(
				"%s: %d exceeds the %d tick budget. It is the manager loop's wakeup target, "+
					"re-injected on every wakeup, so this cap is strict.", rel, size, budgetTickMax))
		}
	}

	if len(lowered) > 0 || len(dropped) > 0 {
		for rel, n := range lowered {
			doc.Files[rel] = n
		}
		for _, rel := range dropped {
			delete(doc.Files, rel)
		}
		if err := budgetWriteBaseline(root, doc); err != nil {
			fmt.Fprintf(stderr, "budget FAILED: cannot write %s: %v\n", budgetBaseline, err)
			return 1
		}
		loweredKeys := make([]string, 0, len(lowered))
		for rel := range lowered {
			loweredKeys = append(loweredKeys, rel)
		}
		sort.Strings(loweredKeys)
		for _, rel := range loweredKeys {
			fmt.Fprintf(stdout, "budget tightened: %s -> %d\n", rel, lowered[rel])
		}
		sort.Strings(dropped)
		for _, rel := range dropped {
			fmt.Fprintf(stdout, "budget dropped: %s (file gone)\n", rel)
		}
	}

	if len(failures) > 0 {
		fmt.Fprintf(stderr, "budget FAILED: %d problem(s)\n", len(failures))
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	fmt.Fprintf(stdout,
		"budget ok: %d baselined file(s) at or under their recorded max; no new oversized body\n",
		len(doc.Files))
	return 0
}

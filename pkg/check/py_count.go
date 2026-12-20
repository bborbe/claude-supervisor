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
	"slices"
	"sort"
	"strings"
)

const (
	// pyCountBaseline is the committed baseline of the production .py files.
	pyCountBaseline = "scripts/py-count-baseline.json"

	// pyCountTestdataSegment is the one excluded directory segment — the SC7 probe's
	// `grep -v '\(^\|/\)testdata/'`. Fixture generators and inputs under testdata/ are not
	// production scripts.
	pyCountTestdataSegment = "testdata"

	// pyCountBaselineNote documents the file in place.
	pyCountBaselineNote = "Production .py files in the tree this baseline was cut from. " +
		"`make precommit` fails when the production .py count rises above `count` " +
		"(counted over the checked-out tree, excluding any path with a `testdata/` segment). " +
		"After a landed deletion run `make update-py-baseline` to tighten; never edit by hand."
)

// pyCountBaselineDoc is the baseline file's shape. Count is the ratchet's gate; Files is the
// set the count was cut from, so an over-baseline failure can name the new file(s).
type pyCountBaselineDoc struct {
	Note  string   `json:"_note"`
	Count int      `json:"count"`
	Files []string `json:"files"`
}

// pyCountLoadBaseline reads the baseline. A missing file is a failure, not an empty ratchet.
func pyCountLoadBaseline(root string) (*pyCountBaselineDoc, error) {
	data, err := os.ReadFile(filepath.Join(root, pyCountBaseline))
	if err != nil {
		return nil, fmt.Errorf("%s does not exist — run `make update-py-baseline`", pyCountBaseline)
	}
	var doc pyCountBaselineDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", pyCountBaseline, err)
	}
	return &doc, nil
}

// pyCountWriteBaseline rewrites the baseline from the checked-out tree.
func pyCountWriteBaseline(root string, files []string) error {
	doc := pyCountBaselineDoc{
		Note:  pyCountBaselineNote,
		Count: len(files),
		Files: files,
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, pyCountBaseline), append(data, '\n'), 0o644)
}

// pyCountExcluded reports whether a repo-relative .py path carries a `testdata/` segment,
// matching the SC7 probe's `(^|/)testdata/` anchor: `testdata/x.py`,
// `pkg/check/testdata/probe.py` and `scripts/tests/testdata/x.py` are excluded,
// `mytestdata/x.py` is not.
func pyCountExcluded(rel string) bool {
	segments := strings.Split(rel, "/")
	return slices.Contains(segments[:len(segments)-1], pyCountTestdataSegment)
}

// pyCountProductionFiles walks the checked-out tree and returns the sorted repo-relative
// production .py paths. It reads the working tree, never origin/master, because a CI
// pull-request checkout may have neither a fetched nor a current origin/master.
func pyCountProductionFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			// `.git` is not source; `node_modules` is installed by CI's `npm install` before
			// `make precommit` and is not repository content.
			if name := d.Name(); name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".py") {
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if pyCountExcluded(rel) {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// runPyCount is the production .py count ratchet: the count may not grow back while the
// SC7 checklist drains to 0. `--update` rewrites the baseline from the checked-out tree.
func runPyCount(root string, args []string, stdout, stderr io.Writer) int {
	update := false
	for _, a := range args {
		if a == "--update" {
			update = true
		}
	}

	files, err := pyCountProductionFiles(root)
	if err != nil {
		fmt.Fprintf(stderr, "py-count FAILED: %v\n", err)
		return 1
	}

	if update {
		if writeErr := pyCountWriteBaseline(root, files); writeErr != nil {
			fmt.Fprintf(stderr, "py-count FAILED: cannot write %s: %v\n", pyCountBaseline, writeErr)
			return 1
		}
		fmt.Fprintf(stdout, "py-count baseline updated: %d production .py file(s)\n", len(files))
		return 0
	}

	doc, err := pyCountLoadBaseline(root)
	if err != nil {
		fmt.Fprintf(stderr, "py-count FAILED: %v\n", err)
		return 1
	}
	if doc.Count != len(doc.Files) {
		fmt.Fprintf(stderr,
			"py-count FAILED: %s is inconsistent — count %d but %d file(s); "+
				"run `make update-py-baseline`\n",
			pyCountBaseline, doc.Count, len(doc.Files))
		return 1
	}

	if len(files) > doc.Count {
		return pyCountFailOver(doc, files, stderr)
	}
	if len(files) < doc.Count {
		fmt.Fprintf(stdout,
			"py-count ok: %d production .py file(s), below the baseline of %d — the baseline is "+
				"stale; run `make update-py-baseline` to tighten it\n",
			len(files), doc.Count)
		return 0
	}
	fmt.Fprintf(stdout, "py-count ok: %d production .py file(s) at the baseline\n", len(files))
	return 0
}

// pyCountFailOver reports each production .py file that is not in the baseline set, naming
// the file so the author knows which one to port or delete.
func pyCountFailOver(doc *pyCountBaselineDoc, files []string, stderr io.Writer) int {
	baselined := make(map[string]bool, len(doc.Files))
	for _, f := range doc.Files {
		baselined[f] = true
	}
	var added []string
	for _, f := range files {
		if !baselined[f] {
			added = append(added, f)
		}
	}
	if len(added) == 0 {
		// The count exceeds the baseline but every current file is baselined: the baseline
		// list is out of step with its own count. Fail naming the whole production set.
		added = files
	}
	fmt.Fprintf(stderr,
		"py-count FAILED: %d problem(s) — the production .py count is %d, baseline is %d\n",
		len(added), len(files), doc.Count)
	for _, f := range added {
		fmt.Fprintf(stderr,
			"  - %s: new production .py file. Port it to Go or delete it; if the growth is "+
				"deliberate, run `make update-py-baseline` and commit the result.\n", f)
	}
	return 1
}

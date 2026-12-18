// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Rolling archive constants. Both live here and only here; --check is the guard wired
// into make precommit.
const (
	// archiveWatcherLimitBytes is the watcher's read cap -- hard, not advisory.
	archiveWatcherLimitBytes = 1024 * 1024
	// archiveTargetBytes archives down to this much: well under the cap.
	archiveTargetBytes = 384 * 1024
	// archiveMaxBytes fails above this -- 75% of the cap, leaving runway.
	archiveMaxBytes = 768 * 1024
	// archiveMinKeptReleases never archives below this many released sections.
	archiveMinKeptReleases = 20

	changelogArchiveFile = "CHANGELOG-archive.md"

	// archiveHeader is the archive's fixed header.
	archiveHeader = `# Changelog Archive

Released sections rotated out of [CHANGELOG.md](CHANGELOG.md) so that file stays under
the release watcher's 1 MiB read cap. Frozen history — newest first, verbatim, never
edited. The newest releases live in [CHANGELOG.md](CHANGELOG.md).

`
)

var (
	archiveReleased = regexp.MustCompile(`^## v\d+\.\d+\.\d+$`)
	archivePointer  = regexp.MustCompile(`^_Releases older than .*archived in \[CHANGELOG-archive\.md\]\(CHANGELOG-archive\.md\)\._$`)
	archiveHeading  = regexp.MustCompile(`(?m)^## .*$`)
	archiveSection  = regexp.MustCompile(`(?m)^## v\d+\.\d+\.\d+$`)
)

// archiveHead is one `## ` heading and its byte offset.
type archiveHead struct {
	heading string
	offset  int
}

// archiveHeadings returns [(heading, offset)] for every `## ` heading, in file order.
func archiveHeadings(text string) []archiveHead {
	idx := archiveHeading.FindAllStringIndex(text, -1)
	out := make([]archiveHead, 0, len(idx))
	for _, m := range idx {
		out = append(out, archiveHead{heading: text[m[0]:m[1]], offset: m[0]})
	}
	return out
}

// archiveWithoutPointer is the file with a previously written pointer line removed.
func archiveWithoutPointer(text string) string {
	lines := []string{}
	for _, l := range strings.Split(text, "\n") {
		if !archivePointer.MatchString(l) {
			lines = append(lines, l)
		}
	}
	for len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n") + "\n"
}

// archiveBody is the released sections of an existing archive, from its first `## v`
// heading.
func archiveBody(text string) string {
	loc := archiveSection.FindStringIndex(text)
	if loc == nil {
		return ""
	}
	return text[loc[0]:]
}

// archiveMerge keeps newly archived sections first, then the prior archive's -- newest
// first, no duplicates.
func archiveMerge(existing, archived string) string {
	seen := map[string]bool{}
	for _, line := range strings.Split(archived, "\n") {
		if archiveReleased.MatchString(line) {
			seen[line] = true
		}
	}
	body := archiveBody(existing)
	starts := archiveSection.FindAllStringIndex(body, -1)
	kept := []string{}
	for i, m := range starts {
		end := len(body)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		block := body[m[0]:end]
		head := block
		if nl := strings.Index(block, "\n"); nl >= 0 {
			head = block[:nl]
		}
		if archiveReleased.MatchString(head) && !seen[head] {
			kept = append(kept, block)
			seen[head] = true
		}
	}
	if len(kept) == 0 {
		return archived
	}
	return strings.TrimRight(archived, "\n") + "\n\n" + strings.TrimLeft(strings.Join(kept, ""), "\n")
}

// runChangelogArchive ports scripts/changelog-archive.py: the rolling archive for
// CHANGELOG.md, plus the --check size guard.
func runChangelogArchive(root string, args []string, stdout, stderr io.Writer) int {
	path := filepath.Join(root, changelogFile)
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "CHANGELOG.md cannot be read: %v\n", err)
		return 1
	}
	text := string(data)
	// Python's read_text() decodes with universal newlines, so CRLF input arrives as LF.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	size := len(text)

	checkMode := false
	for _, a := range args {
		if a == "--check" {
			checkMode = true
		}
	}
	if checkMode {
		if size > archiveMaxBytes {
			fmt.Fprintf(stderr,
				"CHANGELOG.md is %d bytes, over the %d-byte guard. The release "+
					"watcher drops the whole repo at %d bytes, so no release can "+
					"be cut. Run `make changelog-archive`.\n",
				size, archiveMaxBytes, archiveWatcherLimitBytes)
			return 1
		}
		fmt.Fprintf(stdout,
			"  changelog size ok: %d bytes (guard %d, watcher cap %d)\n",
			size, archiveMaxBytes, archiveWatcherLimitBytes)
		return 0
	}

	text = archiveWithoutPointer(text)
	heads := archiveHeadings(text)
	if len(heads) == 0 {
		fmt.Fprintln(stderr, "CHANGELOG.md has no `## ` heading — nothing to archive")
		return 1
	}

	keptReleases := 0
	total := len(text[:heads[0].offset])
	cut := len(text)
	for i, h := range heads {
		if h.heading == "## Unreleased" {
			continue
		}
		if !archiveReleased.MatchString(h.heading) {
			fmt.Fprintf(stderr, "refusing: unrecognised section heading '%s'\n", h.heading)
			return 1
		}
		end := len(text)
		if i+1 < len(heads) {
			end = heads[i+1].offset
		}
		section := len(text[h.offset:end])
		if keptReleases >= archiveMinKeptReleases && total+section > archiveTargetBytes {
			cut = h.offset
			break
		}
		total += section
		keptReleases++
	}

	if cut == len(text) {
		fmt.Fprintf(stdout,
			"  changelog archive: nothing to archive (%d released section(s), %d bytes)\n",
			keptReleases, size)
		return 0
	}

	kept := strings.TrimRight(text[:cut], "\n")
	archived := text[cut:]
	keptHeads := archiveHeadings(kept)
	oldestKept := strings.TrimPrefix(keptHeads[len(keptHeads)-1].heading, "## ")
	archivedHeads := []string{}
	for _, h := range archiveHeadings(archived) {
		archivedHeads = append(archivedHeads, strings.TrimPrefix(h.heading, "## "))
	}
	pointer := fmt.Sprintf(
		"\n_Releases older than %s (%s … %s) are archived in [CHANGELOG-archive.md](%s)._\n",
		archivedHeads[0], archivedHeads[len(archivedHeads)-1], archivedHeads[0], changelogArchiveFile)

	archivePath := filepath.Join(root, changelogArchiveFile)
	prior := ""
	if b, err := os.ReadFile(archivePath); err == nil {
		prior = strings.ReplaceAll(string(b), "\r\n", "\n")
		prior = strings.ReplaceAll(prior, "\r", "\n")
	}
	// The archive is written FIRST: a crash can duplicate a section, but the freshly cut
	// ones are never absent from both files.
	if err := os.WriteFile(archivePath, []byte(archiveHeader+archiveMerge(prior, archived)), 0o644); err != nil {
		fmt.Fprintf(stderr, "CHANGELOG-archive.md cannot be written: %v\n", err)
		return 1
	}
	if err := os.WriteFile(path, []byte(kept+"\n"+pointer), 0o644); err != nil {
		fmt.Fprintf(stderr, "CHANGELOG.md cannot be written: %v\n", err)
		return 1
	}

	newSize := len(kept) + len("\n") + len(pointer)
	fmt.Fprintf(stdout,
		"  changelog archive: CHANGELOG.md %d → %d bytes; kept %d "+
			"released section(s) down to %s; moved %d "+
			"(%s … %s) to %s\n",
		size, newSize, keptReleases, oldestKept, len(archivedHeads),
		archivedHeads[len(archivedHeads)-1], archivedHeads[0], changelogArchiveFile)
	return 0
}

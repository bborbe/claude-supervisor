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

// provStart and provEnd bound the provenance paragraph this guard compares.
const provStart = "**Both halves come from the store, which is their single producer**"

const provEnd = "(single home: `docs/fleet-surface.md` § Session end)."

// provOldProducer matches the two ways a carrier states the old producer.
var provOldProducer = regexp.MustCompile("`recorded_at` from the snapshot|snapshot provenance:")

// provParagraphCarriers hold the paragraph verbatim; a byte comparison is
// meaningful only across these.
var provParagraphCarriers = []string{"commands/steps/goal-drive.md"}

// provAllCarriers is every file that states the contract; the negative assertion
// runs over all of them.
var provAllCarriers = []string{
	"commands/steps/goal-drive.md",
	"agents/goal-drive.md",
	"commands/goal-status.md",
	"docs/fleet-surface.md",
}

// runProvenanceSentence ports check-provenance-sentence.py: the drive-leg
// provenance paragraph must be stated once per carrier, byte-identical across
// carriers, and no carrier may name the sweep-gate snapshot as the source.
func runProvenanceSentence(root string, _ []string, stdout, stderr io.Writer) int {
	type carried struct {
		name string
		text string
	}
	found := make([]carried, 0, len(provParagraphCarriers))
	for _, rel := range provParagraphCarriers {
		text, err := provParagraph(root, rel)
		if err != nil {
			fmt.Fprintf(stderr, "provenance-sentence FAILED: %v\n", err)
			return 1
		}
		found = append(found, carried{name: rel, text: text})
	}
	ref := found[0]
	for _, other := range found[1:] {
		if other.text != ref.text {
			fmt.Fprintf(stderr,
				"provenance-sentence FAILED: %s and %s disagree — the paragraph is carried at "+
					"more than one site and must be byte-identical in all of them\n",
				other.name, ref.name)
			return 1
		}
	}

	for _, rel := range provAllCarriers {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			fmt.Fprintf(stderr, "provenance-sentence FAILED: %s does not exist\n", rel)
			return 1
		}
		for i, line := range strings.Split(string(data), "\n") {
			if provOldProducer.MatchString(line) {
				fmt.Fprintf(stderr,
					"provenance-sentence FAILED: %s:%d still names the snapshot as the drive "+
						"leg's provenance — the leg's `recorded_at` comes from the "+
						"manager-predispatch store\n", rel, i+1)
				return 1
			}
		}
	}

	fmt.Fprintf(stdout,
		"provenance-sentence ok: %d verbatim carrier(s) of the paragraph; %d carrier(s) "+
			"checked for the old provenance\n",
		len(provParagraphCarriers), len(provAllCarriers))
	return 0
}

// provParagraph returns the normalized shared span from rel, or why it is not
// single and bounded.
func provParagraph(root, rel string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return "", fmt.Errorf("%s does not exist", rel)
	}
	text := string(data)
	starts := strings.Count(text, provStart)
	if starts != 1 {
		return "", fmt.Errorf("%s carries the paragraph %d times, want 1", rel, starts)
	}
	begin := strings.Index(text, provStart)
	end := strings.Index(text[begin:], provEnd)
	if end == -1 {
		return "", fmt.Errorf("%s carries the paragraph's opening but not its closing %s",
			rel, pyRepr(provEnd))
	}
	span := text[begin : begin+end+len(provEnd)]
	return strings.Join(strings.Fields(span), " "), nil
}

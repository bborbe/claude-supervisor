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

// inFlightLimbDrive is the one file the in-flight drop-line rule lives in.
const inFlightLimbDrive = "agents/goal-drive.md"

// inFlightLimbRuleAnchor is the mandate sentence, present exactly once, in the
// drop-line bullet. Anchored on the words, never a line number: four in-repo
// sites once drifted a citation of this file by two lines.
const inFlightLimbRuleAnchor = "An `in flight:` drop names the LIMB that answered"

// inFlightLimbExemplarAnchor is the worked exemplar's distinguishing prefix. It
// deliberately carries no limb token, so the LIMB assertion below cannot match
// by construction on the anchor itself.
const inFlightLimbExemplarAnchor = "<task> — in flight: "

// inFlightLimbLabel matches a limb label. The rule names all three; the exemplar
// must carry one.
var inFlightLimbLabel = regexp.MustCompile(`limb [123] \(`)

// runInflightLimb ports check-inflight-limb.py: the in-flight drop-line rule and
// its worked exemplar must both keep naming the limb that answered.
func runInflightLimb(root string, _ []string, stdout, stderr io.Writer) int {
	path := filepath.Join(root, inFlightLimbDrive)
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "FAIL %s does not exist\n", inFlightLimbDrive)
		return 1
	}
	lines := strings.Split(string(data), "\n")

	rule := linesContaining(lines, inFlightLimbRuleAnchor)
	if len(rule) != 1 {
		fmt.Fprintf(stderr,
			"FAIL %s: expected exactly 1 line carrying the drop-line rule ('%s'), found %d\n",
			inFlightLimbDrive, inFlightLimbRuleAnchor, len(rule))
		return 1
	}
	if !inFlightLimbLabel.MatchString(rule[0]) {
		fmt.Fprintf(stderr,
			"FAIL %s: the drop-line rule no longer names a limb label "+
				"(`limb 1 (`, `limb 2 (`, `limb 3 (`). That naming is this repo's only "+
				"detector for the marker's writer dying again, and nothing else checks it\n",
			inFlightLimbDrive)
		return 1
	}

	exemplar := linesContaining(lines, inFlightLimbExemplarAnchor)
	if len(exemplar) != 1 {
		fmt.Fprintf(stderr,
			"FAIL %s: expected exactly 1 worked exemplar carrying '%s', found %d\n",
			inFlightLimbDrive, inFlightLimbExemplarAnchor, len(exemplar))
		return 1
	}
	if !inFlightLimbLabel.MatchString(exemplar[0]) {
		fmt.Fprintf(stderr,
			"FAIL %s: the worked exemplar no longer names a limb, so it no longer "+
				"exemplifies the rule it sits under\n",
			inFlightLimbDrive)
		return 1
	}

	fmt.Fprintln(stdout, "  in-flight drop line names its limb (rule + worked exemplar)")
	return 0
}

// linesContaining returns every line that contains substr, in file order.
func linesContaining(lines []string, substr string) []string {
	var hits []string
	for _, line := range lines {
		if strings.Contains(line, substr) {
			hits = append(hits, line)
		}
	}
	return hits
}

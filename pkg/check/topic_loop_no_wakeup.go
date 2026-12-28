// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// topicLoopNoWakeupFiles are the topic-tier loop files that must arm no model
// wakeup: the detached sweep gate is the topic tier's sole wake source. The
// round's own steps (round-quiet, round-tail) are included because the topic
// round reads them — a residual arm instruction there was the hole a review
// found.
var topicLoopNoWakeupFiles = []string{
	"commands/topic-loop.md",
	"commands/topic-drive.md",
	"commands/steps/round-quiet.md",
	"commands/steps/round-tail.md",
}

// topicLoopNoWakeupTokens are the wakeup-arm tokens that must not appear in
// either file — a ScheduleWakeup call or a CronCreate fallback is the model
// cadence the sweep gate replaced.
var topicLoopNoWakeupTokens = []string{
	"ScheduleWakeup",
	"CronCreate",
}

// topicLoopNoWakeupRequired is the rule sentence each loop file must carry, so
// deleting the rule cannot satisfy the guard.
var topicLoopNoWakeupRequired = "sole wake source"

// runTopicLoopNoWakeup guards the topic tier's wake source: neither
// commands/topic-loop.md nor commands/topic-drive.md may arm a model wakeup,
// and each must state that the detached sweep gate is the sole wake source.
func runTopicLoopNoWakeup(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string
	for _, rel := range topicLoopNoWakeupFiles {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			failures = append(failures, fmt.Sprintf(
				"%s: does not exist — the topic loop surface must stay readable", rel))
			continue
		}
		text := string(data)
		for _, token := range topicLoopNoWakeupTokens {
			if strings.Contains(text, token) {
				failures = append(failures, fmt.Sprintf(
					"%s: arms a model wakeup (%q) — the detached sweep gate is the topic tier's sole wake source",
					rel, token))
			}
		}
		// The rule sentence may wrap across lines, so compare on collapsed
		// whitespace rather than on the raw bytes.
		if !strings.Contains(strings.Join(strings.Fields(text), " "), topicLoopNoWakeupRequired) {
			failures = append(failures, fmt.Sprintf(
				"%s: does not state the sweep gate is the %s", rel, topicLoopNoWakeupRequired))
		}
	}
	if len(failures) > 0 {
		for _, failure := range failures {
			fmt.Fprintln(stderr, failure)
		}
		return 1
	}
	fmt.Fprintf(stdout, "topic-loop-no-wakeup ok: %d files arm no wakeup and name the sweep gate\n",
		len(topicLoopNoWakeupFiles))
	return 0
}

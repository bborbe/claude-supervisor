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

// headlessReapClose files and thresholds.
const (
	headlessScript        = "close-worker"
	headlessCloseSource   = "cmd/close-worker/main.go"
	headlessDrive         = "agents/fleet-drive.md"
	headlessDriveStep     = "commands/steps/drive.md"
	headlessGoalDrive     = "agents/goal-drive.md"
	headlessDriveCmd      = "commands/fleet-drive.md"
	headlessReap          = "commands/steps/reap.md"
	headlessRetiredRule   = "Close via `/supervisor:close` only."
	headlessCallerMention = 2
	headlessGoalMention   = 2
)

// runHeadlessReapClose ports check-headless-reap-close.py: a finished headless worker is
// closed by the fleet round, not merely messaged.
func runHeadlessReapClose(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string

	if _, err := os.Stat(filepath.Join(root, headlessCloseSource)); err != nil {
		failures = append(failures, fmt.Sprintf(
			"%s does not exist — every leg below names a command the round would run "+
				"and fail to find", headlessCloseSource))
	}

	step, ok := headlessRead(root, headlessDriveStep)
	if !ok {
		failures = append(failures, fmt.Sprintf("%s does not exist — the caller that holds python3 has no body", headlessDriveStep))
	} else {
		mentions := headlessMentions(step, headlessScript)
		if mentions < headlessCallerMention {
			failures = append(failures, fmt.Sprintf(
				"%s names `%s` %d time(s), fewer than the %d a tier read and a real close need "+
					"— a finished headless row is being messaged, not closed",
				headlessDriveStep, headlessScript, mentions, headlessCallerMention))
		}
		if !strings.Contains(step, "sdk-cli") {
			failures = append(failures, fmt.Sprintf(
				"%s never names `sdk-cli` — the caller cannot distinguish a headless row from a tab one",
				headlessDriveStep))
		}
	}

	if drive, ok := headlessRead(root, headlessDrive); !ok {
		failures = append(failures, fmt.Sprintf("%s does not exist — the fleet reap leg has no body", headlessDrive))
	} else {
		if headlessMentions(drive, headlessScript) == 0 {
			failures = append(failures, fmt.Sprintf(
				"%s never names `%s` — the leg does not say how a finished headless row is closed",
				headlessDrive, headlessScript))
		}
		if !strings.Contains(drive, headlessDriveStep) {
			failures = append(failures, fmt.Sprintf(
				"%s never names `%s` — the leg must point at the caller that runs the tier read, "+
					"since it holds no `python3`", headlessDrive, headlessDriveStep))
		}
		if !strings.Contains(drive, "sdk-cli") {
			failures = append(failures, fmt.Sprintf(
				"%s never names `sdk-cli` — the caller cannot know which close to run", headlessDrive))
		}
	}

	goal, goalOK := headlessRead(root, headlessGoalDrive)
	if !goalOK {
		failures = append(failures, fmt.Sprintf("%s does not exist — the goal reap leg has no body", headlessGoalDrive))
	} else {
		mentions := headlessMentions(goal, headlessScript)
		if mentions < headlessGoalMention {
			failures = append(failures, fmt.Sprintf(
				"%s names `%s` %d time(s), fewer than the %d a tier read and a real close need "+
					"— a goal manager's finished headless workers keep their slot forever",
				headlessGoalDrive, headlessScript, mentions, headlessGoalMention))
		}
		if !strings.Contains(goal, "sdk-cli") {
			failures = append(failures, fmt.Sprintf(
				"%s never names `sdk-cli` — the tier read cannot be applied there", headlessGoalDrive))
		}
	}

	if cmd, ok := headlessRead(root, headlessDriveCmd); !ok {
		failures = append(failures, fmt.Sprintf("%s does not exist", headlessDriveCmd))
	} else {
		if headlessMentions(cmd, headlessScript) == 0 {
			failures = append(failures, fmt.Sprintf(
				"%s never names `%s` — the round's close rule still points only at `\\/supervisor:close`",
				headlessDriveCmd, headlessScript))
		}
		if strings.Contains(cmd, headlessRetiredRule) {
			failures = append(failures, fmt.Sprintf(
				"%s still carries the retired rule %s — it reads as forbidding the close the "+
					"round now runs", headlessDriveCmd, pyRepr(headlessRetiredRule)))
		}
	}

	if reap, ok := headlessRead(root, headlessReap); !ok {
		failures = append(failures, fmt.Sprintf("%s does not exist", headlessReap))
	} else if headlessMentions(reap, headlessScript) == 0 {
		failures = append(failures, fmt.Sprintf(
			"%s never names `%s` — the reap contract still says the close is never a kill, "+
				"contradicting the leg that closes a headless row", headlessReap, headlessScript))
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-headless-reap-close: FAIL")
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"headless-reap-close ok: %s exists, %s names `%s` %d time(s) and `sdk-cli`, "+
			"%s points at the caller, %s names `%s` %d time(s) and `sdk-cli`, %s carries the rule "+
			"without the retired literal, and %s carries the carve-out\n",
		headlessCloseSource, headlessDriveStep, headlessScript, headlessMentions(step, headlessScript), headlessDrive,
		headlessGoalDrive, headlessScript, headlessMentions(goal, headlessScript), headlessDriveCmd, headlessReap)
	return 0
}

// headlessMentions counts token occurrences in text, excluding the `.py` form so the
// repointed check cannot pass on a stale `close-worker.py` mention.
func headlessMentions(text, token string) int {
	count := 0
	for i := 0; i+len(token) <= len(text); {
		j := strings.Index(text[i:], token)
		if j < 0 {
			break
		}
		end := i + j + len(token)
		if strings.HasPrefix(text[end:], ".py") {
			i = end
			continue
		}
		count++
		i = end
	}
	return count
}

// headlessRead reads rel, reporting whether it exists.
func headlessRead(root, rel string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return "", false
	}
	return string(data), true
}

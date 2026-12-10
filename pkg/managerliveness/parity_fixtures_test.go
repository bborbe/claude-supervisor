// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"fmt"
	"strings"
	"time"
)

const (
	goalSlug  = "goal--my-goal"
	topicSlug = "topic--my-goal"
)

// stampAt renders a stand-down marker body for a stop `age` seconds before baseNow.
func stampAt(age float64, layout string) string {
	zone, _ := time.LoadLocation("Europe/Berlin")
	return time.Unix(int64(baseNow-age), 0).In(zone).Format(layout) + "\n"
}

const markerLayout = "2006-01-02T15:04:05-0700"

// isoAt renders an instant `offset` seconds after baseNow as RFC 3339 UTC.
func isoAt(offset float64) string {
	return time.Unix(int64(baseNow+offset), 0).UTC().Format("2006-01-02T15:04:05Z")
}

// healthyGoal seeds a goal record that reads OK: five heads 900 s apart, declared 900,
// last armed `age` ago.
func healthyGoal(slug string, age float64) func(*world) {
	return all(
		file(slug+".cadence", "900\n", age),
		arms(slug, 900, 3600, 2700, 1800, 900, 0),
	)
}

func goalPage(name, body string) func(*world) {
	return page("24 Goals/"+name+".md", body)
}

var (
	argsArm   = []string{"--arm", "--subject", "My Goal", "--branch", "goal", "--interval", "900"}
	argsState = []string{"--state", "--subject", "My Goal", "--branch", "goal"}
)

func withArgs(base []string, extra ...string) []string {
	return append(append([]string{}, base...), extra...)
}

// vaultArgs adds --vault, which resolves to the world's own vault at run time
// through the "{vault}" token.
func vaultArgs(base []string, extra ...string) []string {
	return append(withArgs(base, extra...), "--vault", "{vault}")
}

func armFixtures() []fixture {
	armed := "armed goal--my-goal interval=900s"
	return []fixture{
		{name: "arm-first", steps: []step{ok(argsArm...).out(armed)}},
		{
			name:  "arm-repeat",
			setup: healthyGoal(goalSlug, 100),
			steps: []step{ok(argsArm...).atSecs(60).out(armed)},
		},
		{
			name: "arm-ring-over-12",
			setup: all(
				file(goalSlug+".cadence", "900\n", 100),
				arms(goalSlug, 900, 11000, 10000, 9000, 8000, 7000, 6000, 5000, 4000, 3000, 2000, 1500, 1000, 500, 100),
			),
			steps: []step{ok(argsArm...).atSecs(60).out(armed)},
		},
		{
			name: "arm-reset-consumed",
			setup: all(
				file(goalSlug+".cadence", "900\n", 5000),
				arms(goalSlug, 900, 5000, 4000, 3000),
				file(goalSlug+".reset", "1759990000\n", 4500),
			),
			steps: []step{ok(argsArm...).out(armed), ok(argsArm...).atSecs(900).out(armed)},
		},
		{
			name:  "arm-resume-clears-stopped",
			setup: file(goalSlug+".stopped", stampAt(500, markerLayout), 500),
			steps: []step{ok(withArgs(argsArm, "--resume")...).out(armed + " resumed")},
		},
		{
			name:  "arm-plain-keeps-stopped",
			setup: file(goalSlug+".stopped", stampAt(500, markerLayout), 500),
			steps: []step{ok(argsArm...).out(armed), ok(argsState...).out("STOPPED")},
		},
		{
			name:  "arm-clears-sleeping",
			setup: file(goalSlug+".sleeping", isoAt(7200)+"\n", 100),
			steps: []step{ok(argsArm...).out(armed), ok(argsState...).out("OK")},
		},
		{
			name:  "arm-interval-zero",
			steps: []step{ok("--arm", "--subject", "My Goal", "--branch", "goal", "--interval", "0").exit(2)},
		},
		{
			name:  "arm-interval-missing",
			steps: []step{ok("--arm", "--subject", "My Goal", "--branch", "goal").exit(2)},
		},
		{
			name:  "arm-interval-negative",
			steps: []step{ok("--arm", "--subject", "My Goal", "--branch", "goal", "--interval", "-5").exit(2)},
		},
		{
			name:  "arm-tail-beat",
			setup: healthyGoal(goalSlug, 100),
			steps: []step{
				ok(withArgs(argsArm, "--beat", "tail")...).atSecs(30).out(armed),
				ok(argsArm...).atSecs(900).out(armed),
			},
		},
		{
			name: "arm-legacy-column-tail-ring",
			setup: all(
				file(goalSlug+".cadence", "900\n", 100),
				file(goalSlug+".arms", fmt.Sprintf("%d 900\n%d 900 tail\n%d 900\n", baseNow-1800, baseNow-1700, baseNow-900), 0),
			),
			steps: []step{ok(argsArm...).atSecs(10).out(armed)},
		},
		{
			name: "arm-migrates-legacy-record",
			setup: all(
				file("my-goal.cadence", "900\n", 3000),
				file("my-goal.arms", "1759990000\n", 3000),
				file("my-goal.reset", "1759990000\n", 3000),
			),
			steps: []step{ok(argsArm...).out(armed), ok(argsState...).out("OK")},
		},
		{
			name:  "arm-migrates-legacy-stopped",
			setup: file("my-goal.stopped", stampAt(900, markerLayout), 900),
			steps: []step{ok(argsArm...).out(armed), ok(argsState...).out("STOPPED")},
		},
		{
			name: "arm-with-session",
			steps: []step{
				ok(argsArm...).withEnv("CLAUDE_CODE_SESSION_ID", "abcd-1234").out(armed),
				ok(argsState...).atSecs(10).out("OK"),
			},
		},
		{
			name: "arm-fleet-registers",
			steps: []step{
				ok("--arm", "--subject", "Fleet Manager", "--branch", "fleet", "--interval", "900", "--vault", "{vault}").
					withEnv("CLAUDE_CODE_SESSION_ID", "fleet-sess-1").out("armed fleet--fleet-manager"),
			},
		},
		{
			name: "arm-fleet-bad-session-id",
			steps: []step{
				ok("--arm", "--subject", "Fleet Manager", "--branch", "fleet", "--interval", "900", "--vault", "{vault}").
					withEnv("CLAUDE_CODE_SESSION_ID", "a/b").out("armed fleet--fleet-manager"),
			},
		},
		{
			name:  "arm-topic-alias-deprecated",
			steps: []step{ok("--arm", "--topic", "My Goal", "--branch", "goal", "--interval", "900").out(armed)},
		},
		{
			name:  "arm-topic-subject-disagree",
			steps: []step{ok("--arm", "--topic", "A", "--subject", "B", "--branch", "goal", "--interval", "900").exit(2)},
		},
		{
			name:  "arm-detect-branch-goal-page",
			setup: goalPage("My Goal", "---\n---\n"),
			steps: []step{ok(vaultArgs([]string{"--arm", "--subject", "My Goal", "--interval", "900"})...).out(armed)},
		},
		{
			name:  "arm-detect-branch-topic-page",
			setup: page("23 Topics/My Goal.md", "---\n---\n"),
			steps: []step{ok(vaultArgs([]string{"--arm", "--subject", "My Goal", "--interval", "900"})...).
				out("armed topic--my-goal")},
		},
		{
			name:  "arm-detect-branch-task-page",
			setup: page("25 Tasks/My Goal.md", "---\n---\n"),
			steps: []step{ok(vaultArgs([]string{"--arm", "--subject", "My Goal", "--interval", "900"})...).
				out("armed task--my-goal")},
		},
		{
			name:  "arm-detect-branch-defaults-goal",
			steps: []step{ok(vaultArgs([]string{"--arm", "--subject", "Nothing Here", "--interval", "900"})...).out("armed goal--nothing-here")},
		},
		{
			name:  "arm-detect-branch-existing-record",
			setup: file("topic--my-goal.cadence", "900\n", 100),
			steps: []step{ok(vaultArgs([]string{"--arm", "--subject", "My Goal", "--interval", "900"})...).out("armed topic--my-goal")},
		},
		{
			name:  "arm-slug-punctuation",
			steps: []step{ok("--arm", "--subject", "  Café — Q4 / Plan!! ", "--branch", "topic", "--interval", "600").out("armed topic--caf-q4-plan")},
		},
	}
}

func stopFixtures() []fixture {
	stopArgs := []string{"--stop", "--subject", "My Goal", "--branch", "goal"}
	return []fixture{
		{name: "stop-no-session", steps: []step{ok(stopArgs...).out("stopped goal--my-goal")}},
		{
			name: "stop-twice-rewrites-marker",
			steps: []step{
				ok(stopArgs...).out("stopped goal--my-goal"),
				ok(stopArgs...).atSecs(300).out("stopped goal--my-goal"),
			},
		},
		{
			name:  "stop-then-arm-consumes-reset-keeps-stopped",
			setup: healthyGoal(goalSlug, 100),
			steps: []step{
				ok(stopArgs...).out("stopped"),
				ok(argsArm...).atSecs(600).out("armed"),
				ok(argsState...).atSecs(601).out("STOPPED"),
				ok(argsArm...).atSecs(1500).out("armed"),
			},
		},
		{
			name:  "stop-with-resume-refused",
			steps: []step{ok(withArgs(stopArgs, "--resume")...).exit(2)},
		},
		{
			name:  "stop-migrates-legacy",
			setup: all(file("my-goal.cadence", "900\n", 100), file("my-goal.stopped", "x\n", 100)),
			steps: []step{ok(stopArgs...).out("stopped")},
		},
		{
			name:  "stop-topic-branch",
			steps: []step{ok("--stop", "--subject", "My Goal", "--branch", "topic").out("stopped topic--my-goal")},
		},
		{
			name:  "stop-topic-alias",
			steps: []step{ok("--stop", "--topic", "My Goal", "--branch", "goal").out("stopped goal--my-goal")},
		},
		{
			name:  "stop-missing-subject",
			steps: []step{ok("--stop", "--branch", "goal").exit(2)},
		},
	}
}

func clearFixtures() []fixture {
	clearArgs := []string{"--clear-standdown", "--subject", "My Goal", "--branch", "goal"}
	return []fixture{
		{
			name:  "clear-present",
			setup: file(goalSlug+".stopped", stampAt(100, markerLayout), 100),
			steps: []step{ok(clearArgs...).out("cleared goal--my-goal")},
		},
		{name: "clear-absent", steps: []step{ok(clearArgs...).out("not stopped goal--my-goal")}},
		{
			name:  "clear-legacy-twin",
			setup: file("my-goal.stopped", stampAt(100, markerLayout), 100),
			steps: []step{ok(clearArgs...).out("cleared goal--my-goal")},
		},
		{
			name: "clear-both-twins-arms-nothing",
			setup: all(
				file(goalSlug+".stopped", stampAt(100, markerLayout), 100),
				file("my-goal.stopped", stampAt(100, markerLayout), 100),
				file(goalSlug+".reset", "1759990000\n", 100),
			),
			steps: []step{ok(clearArgs...).out("cleared"), ok(clearArgs...).out("not stopped")},
		},
	}
}

func sleepFixtures() []fixture {
	sleepArgs := []string{"--sleep", "--subject", "My Goal", "--branch", "goal"}
	return []fixture{
		{
			name:  "sleep-valid-offset",
			steps: []step{ok(withArgs(sleepArgs, "--until", "2026-12-24T18:00:00+01:00")...).out("sleeping goal--my-goal until 2026-12-24T18:00:00+01:00")},
		},
		{
			name:  "sleep-valid-z",
			steps: []step{ok(withArgs(sleepArgs, "--until", "2026-12-24T18:00:00Z")...).out("sleeping")},
		},
		{
			name:  "sleep-valid-date-only",
			steps: []step{ok(withArgs(sleepArgs, "--until", "2026-12-24")...).out("sleeping")},
		},
		{
			name:  "sleep-invalid-exit-2",
			steps: []step{ok(withArgs(sleepArgs, "--until", "next tuesday")...).exit(2)},
		},
		{
			name:  "sleep-until-missing",
			steps: []step{ok(sleepArgs...).exit(2)},
		},
		{
			name:  "sleep-with-resume-refused",
			steps: []step{ok(withArgs(sleepArgs, "--until", "2026-12-24", "--resume")...).exit(2)},
		},
		{
			name:  "sleep-migrates-legacy",
			setup: all(file("my-goal.cadence", "900\n", 100), file("my-goal.stopped", "x\n", 100)),
			steps: []step{ok(withArgs(sleepArgs, "--until", "2026-12-24")...).out("sleeping")},
		},
	}
}

func stateFixtures() []fixture {
	session := file(goalSlug+".session", "sess-1\n", 0)
	return []fixture{
		{
			name:  "state-unarmed-with-page",
			setup: goalPage("My Goal", "---\n---\n"),
			steps: []step{ok(vaultArgs(argsState)...).out("UNARMED")},
		},
		{
			name:  "state-unarmed-fleet-no-page",
			steps: []step{ok("--state", "--subject", "Fleet Manager", "--branch", "fleet", "--vault", "{vault}").out("UNARMED")},
		},
		{
			name:  "state-wrong-branch",
			setup: all(file(topicSlug+".cadence", "900\n", 100)),
			steps: []step{ok(vaultArgs(argsState)...).out("WRONG-BRANCH")},
		},
		{
			name:  "state-wrong-branch-also",
			setup: all(file(topicSlug+".cadence", "900\n", 100), file("task--my-goal.stopped", "x\n", 100)),
			steps: []step{ok(vaultArgs(argsState)...).out("WRONG-BRANCH")},
		},
		{
			name:  "state-wrong-branch-page-on-probed-branch-settles",
			setup: all(file(topicSlug+".cadence", "900\n", 100), goalPage("My Goal", "---\n---\n")),
			steps: []step{ok(vaultArgs(argsState)...).out("UNARMED")},
		},
		{
			name:  "state-wrong-branch-by-other-page",
			setup: page("23 Topics/My Goal.md", "---\n---\n"),
			steps: []step{ok(vaultArgs(argsState)...).out("UNARMED")},
		},
		{
			name:  "state-exit-3-refusal",
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "Abbrev", "--branch", "goal"})...).exit(3)},
		},
		{
			name:  "state-invalid-cadence",
			setup: file(goalSlug+".cadence", "abc\n", 100),
			steps: []step{ok(vaultArgs(argsState)...).out("INVALID")},
		},
		{
			name:  "state-invalid-empty-cadence",
			setup: file(goalSlug+".cadence", "", 100),
			steps: []step{ok(vaultArgs(argsState)...).out("INVALID")},
		},
		{
			name:  "state-invalid-cadence-is-directory",
			setup: func(w *world) { w.put("state/"+goalSlug+".cadence/x", "", 0) },
			steps: []step{ok(vaultArgs(argsState)...).out("INVALID")},
		},
		{name: "state-ok", setup: healthyGoal(goalSlug, 100), steps: []step{ok(vaultArgs(argsState)...).out("OK")}},
		{
			name:  "state-ok-reported-no-arms",
			setup: file(goalSlug+".cadence", "900\n", 100),
			steps: []step{ok(vaultArgs(argsState)...).out("OK")},
		},
		{
			name:  "state-ok-legacy-record",
			setup: file("my-goal.cadence", "900\n", 100),
			steps: []step{ok(vaultArgs(argsState)...).out("OK")},
		},
		{
			name:  "state-stale",
			setup: file(goalSlug+".cadence", "900\n", 5000),
			steps: []step{ok(vaultArgs(argsState)...).out("STALE")},
		},
		{
			name:  "state-stale-topic-branch-no-gate-fallback",
			setup: file(topicSlug+".cadence", "900\n", 5000),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("STALE")},
		},
		{
			name:  "state-working",
			setup: all(healthyGoal(goalSlug, 1500), session, transcript("sess-1", 100)),
			steps: []step{ok(vaultArgs(argsState)...).out("WORKING")},
		},
		{
			name:  "state-lapsed",
			setup: all(healthyGoal(goalSlug, 3000), session, transcript("sess-1", 100)),
			steps: []step{ok(vaultArgs(argsState)...).out("LAPSED")},
		},
		{
			name:  "state-boundary-age-equals-limit-is-ok",
			setup: all(healthyGoal(goalSlug, 1080), session, transcript("sess-1", 20)),
			steps: []step{ok(vaultArgs(argsState)...).out("OK")},
		},
		{
			name:  "state-boundary-age-past-limit-is-working",
			setup: all(healthyGoal(goalSlug, 1081), session, transcript("sess-1", 20)),
			steps: []step{ok(vaultArgs(argsState)...).out("WORKING")},
		},
		{
			name:  "state-boundary-age-equals-bound-is-working",
			setup: all(healthyGoal(goalSlug, 1800), session, transcript("sess-1", 20)),
			steps: []step{ok(vaultArgs(argsState)...).out("WORKING")},
		},
		{
			name:  "state-boundary-age-past-bound-is-lapsed",
			setup: all(healthyGoal(goalSlug, 1801), session, transcript("sess-1", 20)),
			steps: []step{ok(vaultArgs(argsState)...).out("LAPSED")},
		},
		{
			name:  "state-boundary-work-equals-limit-is-working",
			setup: all(healthyGoal(goalSlug, 1500), session, transcript("sess-1", 1080)),
			steps: []step{ok(vaultArgs(argsState)...).out("WORKING")},
		},
		{
			name:  "state-boundary-work-past-limit-is-stale",
			setup: all(healthyGoal(goalSlug, 1500), session, transcript("sess-1", 1081)),
			steps: []step{ok(vaultArgs(argsState)...).out("STALE")},
		},
		{
			name: "state-idle-gate-driven",
			setup: all(
				healthyGoal(goalSlug, 5000), heartbeat("v", "my-goal", 60), heartbeat("v", "other", 30),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("IDLE")},
		},
		{
			name:  "state-idle-gate-down",
			setup: all(healthyGoal(goalSlug, 5000), heartbeat("v", "my-goal", 3000)),
			steps: []step{ok(vaultArgs(argsState)...).out("IDLE")},
		},
		{
			name:  "state-stale-gate-subject-not-ticked",
			setup: all(healthyGoal(goalSlug, 5000), heartbeat("v", "my-goal", 9000), heartbeat("v", "other", 30)),
			steps: []step{ok(vaultArgs(argsState)...).out("STALE")},
		},
		{
			name:  "state-stale-expired-sleep-marker-beats-gate",
			setup: all(healthyGoal(goalSlug, 5000), heartbeat("v", "my-goal", 60), file(goalSlug+".sleeping", isoAt(-100)+"\n", 5000)),
			steps: []step{ok(vaultArgs(argsState)...).out("STALE")},
		},
		{
			name:  "state-working-work-fresh-but-session-unreadable-shape",
			setup: all(healthyGoal(goalSlug, 1500), file(goalSlug+".session", "../evil\n", 0), transcript("sess-1", 100)),
			steps: []step{ok(vaultArgs(argsState)...).out("STALE")},
		},
		{
			name:  "state-sleeping-marker",
			setup: all(healthyGoal(goalSlug, 9000), file(goalSlug+".sleeping", isoAt(7200)+"\n", 9000)),
			steps: []step{ok(vaultArgs(argsState)...).out("SLEEPING")},
		},
		{
			name:  "state-sleeping-marker-naive-local",
			setup: all(healthyGoal(goalSlug, 9000), file(goalSlug+".sleeping", "2030-01-01T00:00:00\n", 9000)),
			steps: []step{ok(vaultArgs(argsState)...).out("SLEEPING")},
		},
		{
			name:  "state-sleeping-marker-corrupt-is-absent",
			setup: all(healthyGoal(goalSlug, 9000), file(goalSlug+".sleeping", "garbage\n", 9000)),
			steps: []step{ok(vaultArgs(argsState)...).out("STALE")},
		},
		{
			name: "state-sleeping-defer-date",
			setup: all(
				healthyGoal(goalSlug, 9000),
				goalPage("My Goal", "---\nstatus: in_progress\ndefer_date: \"2030-06-01\"\n---\n"),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("SLEEPING")},
		},
		{
			name: "state-sleeping-defer-date-timed",
			setup: all(
				healthyGoal(goalSlug, 9000),
				goalPage("My Goal", "---\ndefer_date: 2030-06-01T10:00:00+02:00\n---\n"),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("SLEEPING")},
		},
		{
			name: "state-sleeping-defer-date-midnight-utc-rewrite",
			setup: all(
				healthyGoal(goalSlug, 9000),
				goalPage("My Goal", "---\ndefer_date: 2030-06-01T00:00:00Z\n---\n"),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("SLEEPING")},
		},
		{
			name: "state-defer-date-passed-releases-stand-down",
			setup: all(
				healthyGoal(goalSlug, 9000),
				file(goalSlug+".stopped", stampAt(9000, markerLayout), 9000),
				goalPage("My Goal", "---\ndefer_date: 2020-01-01\n---\n"),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("STALE")},
		},
		{
			name: "state-defer-date-unparseable-keeps-stand-down",
			setup: all(
				file(goalSlug+".stopped", stampAt(500, markerLayout), 500),
				goalPage("My Goal", "---\ndefer_date: soonish\n---\n"),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("STOPPED")},
		},
		{
			name: "state-defer-date-invalid-calendar-date",
			setup: all(
				file(goalSlug+".stopped", stampAt(500, markerLayout), 500),
				goalPage("My Goal", "---\ndefer_date: 2026-13-45\n---\n"),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("STOPPED")},
		},
		{
			name: "state-defer-date-invalid-feb-30",
			setup: all(
				file(goalSlug+".stopped", stampAt(500, markerLayout), 500),
				goalPage("My Goal", "---\ndefer_date: 2026-02-30\n---\n"),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("STOPPED")},
		},
		{
			name: "state-defer-date-other-tier-page-ignored",
			setup: all(
				file(goalSlug+".stopped", stampAt(500, markerLayout), 500),
				page("23 Topics/My Goal.md", "---\ndefer_date: 2030-01-01\n---\n"),
			),
			steps: []step{ok(vaultArgs(argsState)...).out("STOPPED")},
		},
		{
			name:  "state-stopped",
			setup: file(goalSlug+".stopped", stampAt(500, markerLayout), 500),
			steps: []step{ok(vaultArgs(argsState)...).out("STOPPED\tgoal--my-goal\tmarker present")},
		},
		{
			name:  "state-stopped-legacy",
			setup: file("my-goal.stopped", stampAt(500, markerLayout), 500),
			steps: []step{ok(vaultArgs(argsState)...).out("STOPPED\tgoal--my-goal\tmarker present (legacy record)")},
		},
		{
			name:  "state-detect-branch-from-record",
			setup: healthyGoal(topicSlug, 100),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal"})...).out("OK\ttopic--my-goal")},
		},
		{
			name:  "state-requires-subject",
			steps: []step{ok("--state").exit(2)},
		},
		{
			name:  "state-exited",
			setup: all(healthyGoal(topicSlug, 100), file(topicSlug+".session", "sess-1\n", 0), transcript("sess-1", 5000)),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("EXITED")},
		},
		{
			name:     "state-exited-registry-unreadable-is-ok",
			registry: "nil",
			setup:    all(healthyGoal(topicSlug, 100), file(topicSlug+".session", "sess-1\n", 0), transcript("sess-1", 5000)),
			steps:    []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("OK")},
		},
		{
			name:  "state-exited-never-for-gate-held-goal",
			setup: all(healthyGoal(goalSlug, 100), session, transcript("sess-1", 5000), heartbeat("v", "my-goal", 60)),
			steps: []step{ok(vaultArgs(argsState)...).out("OK")},
		},
		{
			name:  "state-work-fresh-within-limit-is-ok",
			setup: all(healthyGoal(goalSlug, 100), session, transcript("sess-1", 20)),
			steps: []step{ok(vaultArgs(argsState)...).out("OK")},
		},
	}
}

func periodFixtures() []fixture {
	cadence := func(slug string, interval string, age float64) func(*world) {
		return file(slug+".cadence", interval+"\n", age)
	}
	return []fixture{
		{
			name: "period-goal-observed-bound",
			setup: all(cadence(goalSlug, "900", 1500),
				arms(goalSlug, 900, 5400, 4500, 3600, 2700, 1800, 900, 0)),
			steps: []step{ok(vaultArgs(argsState)...).out("STALE")},
		},
		{
			name: "period-topic-bounded-by-declared",
			setup: all(cadence(topicSlug, "300", 2000),
				arms(topicSlug, 300, 20000, 15000, 10000, 5000, 0)),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("STALE")},
		},
		{
			name: "period-floor-after-lengthening",
			setup: all(cadence(topicSlug, "3600", 3000),
				arms(topicSlug, 900, 5400, 4500, 3600, 2700, 1800, 900)),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("OK")},
		},
		{
			name: "period-floor-disproof-keeps-short-limit",
			setup: all(cadence(topicSlug, "3600", 3000),
				func(w *world) {
					w.put("state/"+topicSlug+".arms",
						fmt.Sprintf("%d 3600\n%d 3600\n%d 3600\n%d 3600\n%d 3600\n", baseNow-3900, baseNow-3000, baseNow-2100, baseNow-1200, baseNow-300), 0)
				}),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("STALE")},
		},
		{
			name: "period-idle-gap-cut",
			setup: all(cadence(topicSlug, "900", 2500),
				arms(topicSlug, 900, 70000, 69000, 68000, 6000, 5100, 4200, 3300, 2400)),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("STALE")},
		},
		{
			name: "period-idle-gap-short-tail-keeps-capped-reading",
			setup: all(cadence(topicSlug, "900", 3000),
				arms(topicSlug, 900, 70000, 69000, 68000, 67000, 3000, 2000)),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("STALE")},
		},
		{
			name: "period-tail-beats-excluded",
			setup: all(cadence(topicSlug, "900", 500),
				arms(topicSlug, 900, 3600, 3500, 2700, 2600, 1800, 1700, 900, 800, 0),
				file(topicSlug+".tail", fmt.Sprintf("%d\n%d\n%d\n%d\n", baseNow-3500, baseNow-2600, baseNow-1700, baseNow-800), 0)),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("OK")},
		},
		{
			name: "period-fleet-high-water-mark-written",
			setup: all(cadence("fleet--fleet-manager", "900", 1300),
				arms("fleet--fleet-manager", 900, 5200, 4300, 3400, 2500, 1600, 0)),
			steps: []step{
				ok("--state", "--subject", "Fleet Manager", "--branch", "fleet", "--vault", "{vault}").out("OK"),
				ok("--state", "--subject", "Fleet Manager", "--branch", "fleet", "--vault", "{vault}").atSecs(600).out(""),
			},
		},
		{
			name: "period-fleet-persisted-mark-survives-ring-roll",
			setup: all(cadence("fleet--fleet-manager", "900", 1300),
				arms("fleet--fleet-manager", 900, 3600, 2700, 1800, 900, 0),
				file("fleet--fleet-manager.hwm", "1355\n", 99999)),
			steps: []step{ok("--state", "--subject", "Fleet Manager", "--branch", "fleet", "--vault", "{vault}").out("OK")},
		},
		{
			name: "period-fleet-corrupt-mark-ignored",
			setup: all(cadence("fleet--fleet-manager", "900", 1300),
				arms("fleet--fleet-manager", 900, 3600, 2700, 1800, 900, 0),
				file("fleet--fleet-manager.hwm", "nan\n", 99999)),
			steps: []step{ok("--state", "--subject", "Fleet Manager", "--branch", "fleet", "--vault", "{vault}").out("")},
		},
		{
			name: "period-ring-with-legacy-single-column",
			setup: all(cadence(topicSlug, "900", 500),
				arms(topicSlug, 0, 3600, 2700, 1800, 900, 0)),
			steps: []step{ok(vaultArgs([]string{"--state", "--subject", "My Goal", "--branch", "topic"})...).out("OK")},
		},
	}
}

func checkFixtures() []fixture {
	staleOne := "goal--stale-one"
	checkStale := func() []step {
		return []step{
			ok("--check").exit(10).out("STALE goal--stale-one").atSecs(0),
		}
	}
	return []fixture{
		{name: "check-empty-state-dir", steps: []step{ok("--check").exit(0).out("")}},
		{
			name:  "check-sequence-stale-retry-delivered-silence",
			setup: file(staleOne+".cadence", "900\n", 5000),
			steps: append(checkStale(),
				ok("--check").exit(10).atSecs(60).out("STALE goal--stale-one"),
				ok("--delivered", staleOne).atSecs(90).out("delivered goal--stale-one"),
				ok("--check").exit(0).atSecs(120).out(""),
				ok("--delivered", staleOne).atSecs(130).out("not-pending goal--stale-one"),
			),
		},
		{
			name:  "check-sequence-failed-keeps-owed",
			setup: file(staleOne+".cadence", "900\n", 5000),
			steps: append(checkStale(),
				ok("--failed", staleOne, "--error", "502 bad gateway — ünïcode ☃ 😀", "--pid", "4242", "--row-ts", "2026-12-10T08:00:00Z").
					atSecs(10).out("failed goal--stale-one attempts=1"),
				ok("--failed", staleOne, "--error", "second").atSecs(20).out("failed goal--stale-one attempts=2"),
				ok("--check").exit(10).atSecs(60).out("STALE goal--stale-one"),
				ok("--delivered", staleOne).atSecs(90).out("delivered"),
			),
		},
		{
			name:  "check-failed-not-pending",
			steps: []step{ok("--failed", "goal--nobody", "--error", "x").out("not-pending goal--nobody")},
		},
		{
			name:  "check-failed-needs-error",
			steps: []step{ok("--failed", "goal--nobody").exit(2)},
		},
		{
			name:  "check-failed-error-truncated-500",
			setup: file(staleOne+".cadence", "900\n", 5000),
			steps: append(checkStale(),
				ok("--failed", staleOne, "--error", strings.Repeat("e", 600)).atSecs(5).out("failed")),
		},
		{
			name:  "check-sequence-recovered-pending-then-recovered",
			setup: file(staleOne+".cadence", "900\n", 5000),
			steps: append(checkStale(),
				ok("--arm", "--subject", "Stale One", "--branch", "goal", "--interval", "900").atSecs(100).out("armed"),
				ok("--check").exit(10).atSecs(150).out("RECOVERED-PENDING goal--stale-one"),
				ok("--check").exit(10).atSecs(160).out("RECOVERED-PENDING goal--stale-one"),
				ok("--delivered", staleOne).atSecs(170).out("delivered"),
				ok("--check").exit(0).atSecs(180).out("RECOVERED goal--stale-one OK"),
				ok("--check").exit(0).atSecs(190).out(""),
			),
		},
		{
			name:  "check-rearm-supersedes-older-pending",
			setup: file(staleOne+".cadence", "900\n", 5000),
			steps: append(checkStale(),
				ok("--arm", "--subject", "Stale One", "--branch", "goal", "--interval", "60").atSecs(100).out("armed"),
				ok("--check").exit(10).atSecs(1500).out("STALE goal--stale-one"),
			),
		},
		{
			name:  "check-invalid-cadence-reported",
			setup: file("goal--broken.cadence", "abc\n", 100),
			steps: []step{ok("--check").exit(10).out("INVALID goal--broken"), ok("--check").exit(10).atSecs(60).out("INVALID goal--broken")},
		},
		{
			name:  "check-ok-subject-silent",
			setup: healthyGoal(goalSlug, 100),
			steps: []step{ok("--check").exit(0).out("")},
		},
		{
			name:  "check-skips-legacy-twin-of-prefixed",
			setup: all(file("my-goal.cadence", "900\n", 9000), healthyGoal(goalSlug, 100)),
			steps: []step{ok("--check").exit(0).out("")},
		},
		{
			name:  "check-reports-legacy-record-without-twin",
			setup: file("lonely.cadence", "900\n", 9000),
			steps: []step{ok("--check").exit(10).out("STALE lonely")},
		},
		{
			name:  "check-stopped-below-threshold-silent",
			setup: all(healthyGoal(goalSlug, 5000), file(goalSlug+".stopped", stampAt(1000, markerLayout), 1000)),
			steps: []step{ok("--check").exit(0).out("")},
		},
		{
			name:  "check-stopped-above-threshold-reported",
			setup: all(healthyGoal(goalSlug, 5000), file(goalSlug+".stopped", stampAt(2000, markerLayout), 2000)),
			steps: []step{
				ok("--check").exit(10).out("STOPPED goal--my-goal marker present age=2000s threshold=1800s"),
				ok("--check").exit(10).atSecs(60).out("STOPPED goal--my-goal marker present age=2060s threshold=1800s"),
				ok("--delivered", goalSlug).atSecs(70).out("delivered"),
				ok("--check").exit(0).atSecs(80).out(""),
			},
		},
		{
			name:  "check-stopped-uses-declared-without-history",
			setup: all(file(goalSlug+".cadence", "600\n", 5000), file(goalSlug+".stopped", stampAt(1300, markerLayout), 1300)),
			steps: []step{ok("--check").exit(10).out("STOPPED goal--my-goal marker present age=1300s threshold=1200s")},
		},
		{
			name:  "check-stopped-resume-drops-episode-silently",
			setup: all(healthyGoal(goalSlug, 5000), file(goalSlug+".stopped", stampAt(2000, markerLayout), 2000)),
			steps: []step{
				ok("--check").exit(10).out("STOPPED"),
				ok(withArgs(argsArm, "--resume")...).atSecs(100).out("armed goal--my-goal interval=900s resumed"),
				ok("--check").exit(0).atSecs(150).out(""),
			},
		},
		{
			name:  "check-stopped-after-lapse-normalises-to-stopped-episode",
			setup: all(healthyGoal(goalSlug, 5000)),
			steps: []step{
				ok("--check").exit(10).out("STALE goal--my-goal"),
				ok("--stop", "--subject", "My Goal", "--branch", "goal").atSecs(10).out("stopped"),
				ok("--check").exit(0).atSecs(20).out(""),
				ok("--check").exit(10).atSecs(4000).out("STOPPED goal--my-goal"),
			},
		},
		{
			name:  "check-sleeping-subject-silent",
			setup: all(healthyGoal(goalSlug, 9000), file(goalSlug+".sleeping", isoAt(7200)+"\n", 9000)),
			steps: []step{ok("--check").exit(0).out("")},
		},
		{
			name: "check-working-and-idle-not-reported",
			setup: all(healthyGoal(goalSlug, 1500), file(goalSlug+".session", "sess-1\n", 0), transcript("sess-1", 100),
				healthyGoal("goal--idle-one", 5000), heartbeat("v", "idle-one", 60)),
			steps: []step{ok("--check").exit(0).out("")},
		},
		{
			name: "check-multiple-sorted",
			setup: all(
				file("goal--b-stale.cadence", "900\n", 5000),
				file("goal--a-stale.cadence", "900\n", 5000),
				file("topic--c-stale.cadence", "900\n", 5000),
			),
			steps: []step{ok("--check").exit(10).out("STALE goal--a-stale")},
		},
		{
			name:  "check-legacy-notified-list-loads-at-mtime",
			setup: all(file(staleOne+".cadence", "900\n", 5000), file("liveness-notified.json", `["goal--stale-one"]`+"\n", 100)),
			steps: []step{ok("--check").exit(0).out(""), ok("--check").exit(0).atSecs(30).out("")},
		},
		{
			name:  "check-corrupt-pending-file-reads-empty",
			setup: all(file(staleOne+".cadence", "900\n", 5000), file("liveness-pending.json", "{not json", 100)),
			steps: []step{ok("--check").exit(10).out("STALE goal--stale-one")},
		},
		{
			name: "check-hand-written-pending-entry-normalised",
			setup: all(file(staleOne+".cadence", "900\n", 5000),
				file("liveness-pending.json", `{"goal--stale-one": {"detected_at": "1759990000", "detail": 5, "attempts": "2", "pid": 77}, "x": 3}`+"\n", 100)),
			steps: []step{ok("--check").exit(10).out("STALE goal--stale-one")},
		},
	}
}

func standDownPastFixtures() []fixture {
	return []fixture{
		{
			name: "stood-down-past-ordering-oldest-first",
			setup: all(
				file("goal--young.stopped", stampAt(700, markerLayout), 700),
				file("goal--old.stopped", stampAt(9000, markerLayout), 9000),
				file("topic--mid.stopped", stampAt(3000, markerLayout), 3000),
				file("goal--sleeper.sleeping", isoAt(9000)+"\n", 100),
			),
			steps: []step{ok("--stood-down-past", "10").out("9000\tgoal--old\n3000\ttopic--mid")},
		},
		{
			name: "stood-down-past-ties-sort-by-slug-descending",
			setup: all(
				file("goal--a.stopped", stampAt(5000, markerLayout), 5000),
				file("goal--b.stopped", stampAt(5000, markerLayout), 5000),
			),
			steps: []step{ok("--stood-down-past", "1").out("5000\tgoal--b\n5000\tgoal--a")},
		},
		{
			name: "stood-down-past-unreadable-marker",
			setup: all(
				file("goal--bad.stopped", "not a timestamp\n", 9000),
				file("goal--good.stopped", stampAt(9000, markerLayout), 9000),
			),
			steps: []step{ok("--stood-down-past", "10").out("9000\tgoal--good")},
		},
		{
			name: "stood-down-past-colon-offset-and-z-layouts",
			setup: all(
				file("goal--colon.stopped", stampAt(9000, "2006-01-02T15:04:05-07:00"), 9000),
				file("goal--zulu.stopped", time.Unix(baseNow-8000, 0).UTC().Format("2006-01-02T15:04:05Z")+"\n", 8000),
			),
			steps: []step{ok("--stood-down-past", "10").out("9000\tgoal--colon\n8000\tgoal--zulu")},
		},
		{
			name:  "stood-down-past-none-older",
			setup: file("goal--young.stopped", stampAt(100, markerLayout), 100),
			steps: []step{ok("--stood-down-past", "10").out("")},
		},
		{
			name:  "stood-down-past-fractional-minutes",
			setup: file("goal--x.stopped", stampAt(100, markerLayout), 100),
			steps: []step{ok("--stood-down-past", "1.5").out("100\tgoal--x")},
		},
		{
			name:  "stood-down-past-state-dir-unreadable-exit-2",
			steps: []step{ok("--stood-down-past", "10").exit(2)},
		},
		{name: "stood-down-past-zero-refused", steps: []step{ok("--stood-down-past", "0").exit(2)}},
		{name: "stood-down-past-negative-refused", steps: []step{ok("--stood-down-past=-3").exit(2)}},
		{name: "stood-down-past-not-a-number", steps: []step{ok("--stood-down-past", "soon").exit(2)}},
	}
}

func argvFixtures() []fixture {
	return []fixture{
		{name: "argv-no-mode", steps: []step{ok().exit(2)}},
		{name: "argv-two-modes", steps: []step{ok("--check", "--arm").exit(2)}},
		{name: "argv-value-mode-after-mode", steps: []step{ok("--arm", "--delivered", "x").exit(2)}},
		{name: "argv-bad-branch", steps: []step{ok("--stop", "--subject", "x", "--branch", "nope").exit(2)}},
		{name: "argv-bad-beat", steps: []step{ok("--arm", "--subject", "x", "--beat", "middle").exit(2)}},
		{name: "argv-bad-interval", steps: []step{ok("--arm", "--subject", "x", "--interval", "fast").exit(2)}},
		{name: "argv-unrecognized", steps: []step{ok("--check", "--bogus").exit(2)}},
		{name: "argv-subject-required", steps: []step{ok("--sleep", "--until", "2030-01-01").exit(2)}},
		{
			name:  "argv-equals-form",
			steps: []step{ok("--arm", "--subject=My Goal", "--branch=goal", "--interval=900").out("armed goal--my-goal")},
		},
	}
}

func allFixtures() []fixture {
	var all []fixture
	for _, group := range [][]fixture{
		armFixtures(), stopFixtures(), clearFixtures(), sleepFixtures(), stateFixtures(),
		periodFixtures(), checkFixtures(), standDownPastFixtures(), argvFixtures(),
	} {
		all = append(all, group...)
	}
	return all
}

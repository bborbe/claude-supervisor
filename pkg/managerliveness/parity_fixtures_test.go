// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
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

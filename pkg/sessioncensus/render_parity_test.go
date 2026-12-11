// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// expoSample is one parsed exposition sample: its label block (without the
// braces) and its value.
type expoSample struct {
	labels string
	value  string
}

// readFixture returns the captured payload, the parity oracle.
func readFixture() string {
	data, err := os.ReadFile("testdata/census-payload.prom")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(data)
}

// parseExposition parses exposition text into family -> sorted (labels, value)
// samples. HELP and TYPE lines are skipped.
func parseExposition(text string) map[string][]expoSample {
	families := map[string][]expoSample{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cut := strings.IndexAny(line, "{ ")
		if cut < 0 {
			continue
		}
		family := line[:cut]
		rest := line[cut:]
		sample := expoSample{}
		if rest[0] == '{' {
			end := strings.Index(rest, "}")
			sample.labels = rest[1:end]
			sample.value = strings.TrimSpace(rest[end+1:])
		} else {
			sample.value = strings.TrimSpace(rest[1:])
		}
		families[family] = append(families[family], sample)
	}
	for _, samples := range families {
		sort.Slice(samples, func(i, j int) bool {
			if samples[i].labels != samples[j].labels {
				return samples[i].labels < samples[j].labels
			}
			return samples[i].value < samples[j].value
		})
	}
	return families
}

// parseLabels turns a label block into a key -> value map.
func parseLabels(labels string) map[string]string {
	parsed := map[string]string{}
	for _, pair := range strings.Split(labels, ",") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		parsed[key] = strings.Trim(value, `"`)
	}
	return parsed
}

// parityCensus builds the synthetic session set that reproduces the captured
// payload value by value. The token lines are the 36 sessions; the fixture's
// claude_sessions_total is 36, so every session has an id and a token value.
func parityCensus() Census {
	samples := parseExposition(readFixture())
	var managers, agents, unknowns []expoSample
	for _, sample := range samples["claude_session_output_tokens"] {
		switch parseLabels(sample.labels)["census_role"] {
		case RoleManager:
			managers = append(managers, sample)
		case RoleAgent:
			agents = append(agents, sample)
		case RoleUnknown:
			unknowns = append(unknowns, sample)
		}
	}
	subjects := map[string]bool{}
	sessions := make([]Session, 0, len(managers)+len(agents)+len(unknowns))
	for i, sample := range managers {
		name := fmt.Sprintf("Subject %d Goal Manager", i)
		subjects[fmt.Sprintf("subject %d", i)] = true
		sessions = append(sessions, tokenSession(sample, Input{Name: name, Entrypoint: "cli"}, subjects))
	}
	for i, sample := range agents {
		entrypoint := "sdk-cli"
		if i == 0 {
			entrypoint = "cli"
		}
		sessions = append(sessions, tokenSession(sample, Input{
			Entrypoint: entrypoint,
			Anchor:     &Anchor{PageType: "task", Role: RoleAgent, Mode: "headless"},
		}, subjects))
	}
	for i, sample := range unknowns {
		input := Input{Entrypoint: "sdk-cli"}
		if i == len(unknowns)-1 {
			input.Entrypoint = "cli"
			input.Anchor = &Anchor{PageType: "task", Role: "operator", Mode: ""}
		}
		sessions = append(sessions, tokenSession(sample, input, subjects))
	}
	kills := 0
	return Census{
		Sessions: sessions,
		Now:      time.Unix(1796838630, 0),
		Fleet: &Fleet{
			Counts: map[string]map[string]map[string]int{
				"goal":  {"manager": {"live": 12, "absent": 5, "unknown": 3, "parked": 0, "held": 0}},
				"task":  {"worker": {"live": 5, "absent": 16, "unknown": 1, "parked": 4, "held": 0}},
				"topic": {"manager": {"live": 3, "absent": 0, "unknown": 0, "parked": 0, "held": 0}},
			},
			Ages: map[string][]float64{
				"manager": {109624, 109624, 109624, 415055, 415055},
				"worker":  {100, 200, 300, 400, 59606, 60000, 70000, 80000, 242819, 300000},
			},
		},
		FleetUntimed: 6,
		Kills:        &kills,
		Partial:      false,
	}
}

// tokenSession classifies one fixture token line into a Session.
func tokenSession(sample expoSample, input Input, subjects map[string]bool) Session {
	labels := parseLabels(sample.labels)
	input.SessionID = labels["session_id"]
	tokens, err := strconv.Atoi(sample.value)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	input.OutputTokens = tokens
	return Classify(input, subjects)
}

var _ = ginkgo.Describe("parity: renders the captured payload value by value", func() {
	ctx := context.Background()

	ginkgo.It("reproduces every family of the fixture", func() {
		text, err := Render(ctx, parityCensus())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		rendered := parseExposition(text)
		fixture := parseExposition(readFixture())
		for name, samples := range fixture {
			got, ok := rendered[name]
			equal := ok && reflect.DeepEqual(samples, got)
			ginkgo.GinkgoWriter.Printf("family=%s samples=%d equal=%v\n", name, len(samples), equal)
			gomega.Expect(ok).To(gomega.BeTrue(), "family %s missing", name)
			gomega.Expect(got).To(gomega.Equal(samples), "family %s", name)
		}
		// The only family the fixture does not carry is the partial marker.
		for name := range rendered {
			if _, inFixture := fixture[name]; !inFixture {
				gomega.Expect(name).To(gomega.Equal("claude_session_census_partial"))
			}
		}
		gomega.Expect(rendered["claude_session_census_partial"]).
			To(gomega.Equal([]expoSample{{labels: "", value: "0"}}))
	})

	ginkgo.It("produces a different payload for a different registry", func() {
		baseText, err := Render(ctx, parityCensus())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		changed := parityCensus()
		mutated := 0
		for i := range changed.Sessions {
			if changed.Sessions[i].Kind != KindManager {
				continue
			}
			changed.Sessions[i].Kind = KindWorker
			changed.Sessions[i].Role = RoleUnknown
			changed.Sessions[i].TaskMode = TaskModeUnknown
			mutated++
			if mutated == 3 {
				break
			}
		}
		changedText, err := Render(ctx, changed)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		base := parseExposition(baseText)["claude_sessions"]
		different := parseExposition(changedText)["claude_sessions"]
		gomega.Expect(different).NotTo(gomega.Equal(base))
	})

	ginkgo.It("routes manager detection through ManagerNameResolves", func() {
		input := Input{Name: "Widget Goal Manager", Entrypoint: "cli"}
		manager := Classify(input, map[string]bool{"widget": true})
		gomega.Expect(manager.Kind).To(gomega.Equal(KindManager))
		gomega.Expect(manager.ManagerNamed).To(gomega.BeTrue())
		worker := Classify(input, map[string]bool{})
		gomega.Expect(worker.Kind).To(gomega.Equal(KindWorker))
		gomega.Expect(worker.Role).To(gomega.Equal(RoleUnknown))
	})
})

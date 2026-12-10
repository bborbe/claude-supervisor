// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestRoundReadings(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "roundreadings suite")
}

// asJSON re-encodes a value so it can be compared with the fixture's own
// decoding — a []Item and a []interface{} holding the same content are different
// Go values, and gomega.Equal would refuse them.
func asJSON(value interface{}) interface{} {
	encoded, err := json.Marshal(value)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var decoded interface{}
	gomega.Expect(json.Unmarshal(encoded, &decoded)).To(gomega.Succeed())
	return decoded
}

// waitCase is one session-log set and the external-wait answer the Python gave.
type waitCase struct {
	Name       string                              `json:"name"`
	SessionIDs []string                            `json:"session_ids"`
	Logs       map[string][]map[string]interface{} `json:"logs"`
	Expect     string                              `json:"expect"`
}

func loadWaitCases() []waitCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_wait.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []waitCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// flightCase is one registry/marker/transcript set and the verdict the Python gave.
type flightCase struct {
	Name       string                              `json:"name"`
	SessionIDs []string                            `json:"session_ids"`
	Registry   map[string]map[string]interface{}   `json:"registry"`
	Markers    map[string]map[string]interface{}   `json:"markers"`
	Ages       map[string]interface{}              `json:"ages"`
	Ends       map[string][]map[string]interface{} `json:"ends"`
	Expect     []string                            `json:"expect"`
}

func loadFlightCases() []flightCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_inflight.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []flightCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// flightNow is the `now` every captured in-flight case ran against.
const flightNow = 1_000_000.0

// livenessCase is one id set, the probe's per-id exit codes, and the verdict.
type livenessCase struct {
	Name       string                 `json:"name"`
	SessionIDs []string               `json:"session_ids"`
	Codes      map[string]interface{} `json:"codes"`
	Expect     string                 `json:"expect"`
}

func loadLivenessCases() []livenessCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_liveness.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []livenessCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// errProbeExploded stands in for a probe that raised, which the Python caught and
// read as exit 2.
var errProbeExploded = errors.New("probe exploded")

// feedResponse is one scripted read: a payload and the message naming its failure.
type feedResponse struct {
	Payload map[string]interface{} `json:"payload"`
	Error   string                 `json:"error"`
}

type feedPanesCase struct {
	Name      string                 `json:"name"`
	Responses []feedResponse         `json:"responses"`
	Expect    map[string]interface{} `json:"expect"`
}

func loadFeedPanesCases() []feedPanesCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_feedpanes.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []feedPanesCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

type feedPayloadCase struct {
	Name   string      `json:"name"`
	Body   interface{} `json:"body"`
	Status interface{} `json:"status"`
	Expect struct {
		OK    bool `json:"ok"`
		Items int  `json:"items"`
	} `json:"expect"`
}

func loadFeedPayloadCases() []feedPayloadCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_feedpayload.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []feedPayloadCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// gatedFixture is the verdict and join cases, captured from the Python.
type gatedFixture struct {
	Verdict []verdictCase `json:"verdict"`
	Gated   []gatedCase   `json:"gated"`
}

type verdictCase struct {
	Name       string   `json:"name"`
	SessionIDs []string `json:"session_ids"`
	Gated      []string `json:"gated"`
	State      string   `json:"state"`
	Expect     string   `json:"expect"`
}

type gatedCase struct {
	Name string `json:"name"`
	Feed struct {
		Panes        []string          `json:"panes"`
		Owners       map[string]string `json:"owners"`
		OrphanOwners []string          `json:"orphan_owners"`
		State        string            `json:"state"`
	} `json:"feed"`
	Logs   map[string][]map[string]interface{} `json:"logs"`
	Store  interface{}                         `json:"store"`
	Expect struct {
		Sessions []string `json:"sessions"`
		State    string   `json:"state"`
		Error    string   `json:"error"`
	} `json:"expect"`
}

func loadGatedCases() gatedFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_gated.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture gatedFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Verdict).NotTo(gomega.BeEmpty())
	gomega.Expect(fixture.Gated).NotTo(gomega.BeEmpty())
	return fixture
}

var _ = ginkgo.Describe("round-readings verdicts", func() {
	ginkgo.It("answers external-wait like the Python did, newest Stop wins", func() {
		for _, test := range loadWaitCases() {
			directory := ginkgo.GinkgoT().TempDir()
			for sessionID, records := range test.Logs {
				lines := make([]string, 0, len(records))
				for _, record := range records {
					encoded, err := json.Marshal(record)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					lines = append(lines, string(encoded))
				}
				body := ""
				for _, line := range lines {
					body += line + "\n"
				}
				// Written even when empty: an ABSENT log is `unread`, an empty one
				// is a readable log that declares nothing.
				gomega.Expect(os.WriteFile(
					filepath.Join(directory, sessionID+".events.jsonl"),
					[]byte(body), 0o600)).To(gomega.Succeed())
			}
			gomega.Expect(ExternalWait(test.SessionIDs, directory)).To(
				gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("answers the drive leg's three limbs like the Python did", func() {
		for _, test := range loadFlightCases() {
			directory := ginkgo.GinkgoT().TempDir()
			for sessionID, marker := range test.Markers {
				body, err := json.Marshal(marker)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(os.WriteFile(
					filepath.Join(directory, sessionID+".tool.json"),
					body, 0o600)).To(gomega.Succeed())
			}
			for sessionID, records := range test.Ends {
				body := ""
				for _, record := range records {
					encoded, err := json.Marshal(record)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					body += string(encoded) + "\n"
				}
				gomega.Expect(os.WriteFile(
					filepath.Join(directory, sessionID+".events.jsonl"),
					[]byte(body), 0o600)).To(gomega.Succeed())
			}
			ages := func(sessionID string) float64 {
				recorded, ok := test.Ages[sessionID]
				if !ok {
					return math.Inf(1)
				}
				if recorded == "<UNREADABLE>" {
					return math.Inf(1)
				}
				value, ok := recorded.(float64)
				if !ok {
					return math.Inf(1)
				}
				return value
			}
			verdict, limb := InFlight(test.SessionIDs, test.Registry, directory, flightNow, ages)
			gomega.Expect([]string{verdict, limb}).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("maps the probe's exit code to a verdict like the Python did", func() {
		for _, test := range loadLivenessCases() {
			probe := func(sessionID string) (int, error) {
				recorded, ok := test.Codes[sessionID]
				if !ok {
					return 2, nil
				}
				if recorded == "raise" {
					return 0, errProbeExploded
				}
				value, ok := recorded.(float64)
				if !ok {
					return 2, nil
				}
				return int(value), nil
			}
			gomega.Expect(Liveness(test.SessionIDs, probe)).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("retries the feed once, and names the failure after that", func() {
		for _, test := range loadFeedPanesCases() {
			queue := make([]feedResponse, len(test.Responses))
			copy(queue, test.Responses)
			read := func() (map[string]interface{}, string) {
				if len(queue) == 0 {
					return nil, "exhausted"
				}
				next := queue[0]
				queue = queue[1:]
				return next.Payload, next.Error
			}
			feed := FeedPanes(read)
			actual := map[string]interface{}{
				"panes":         feed.Panes,
				"owners":        feed.Owners,
				"orphan_owners": feed.OrphanOwners,
				"state":         feed.State,
			}
			if feed.Error == "" {
				actual["error"] = nil
			} else {
				actual["error"] = feed.Error
			}
			gomega.Expect(asJSON(actual)).To(gomega.Equal(asJSON(test.Expect)), test.Name)
		}
	})
	ginkgo.It("reads one feed payload and names a body it cannot use", func() {
		for _, test := range loadFeedPayloadCases() {
			endpoint := "http://127.0.0.1:1"
			var server *httptest.Server
			if test.Body != nil {
				body, err := json.Marshal(test.Body)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				server = httptest.NewServer(http.HandlerFunc(
					func(writer http.ResponseWriter, _ *http.Request) {
						writer.Header().Set("Content-Type", "application/json")
						_, _ = writer.Write(body)
					}))
				defer server.Close()
				endpoint = server.URL
			}
			payload, message := ReadFeedPayload(context.Background(), endpoint,
				FeedPayloadTimeout, nil)
			if test.Expect.OK {
				gomega.Expect(message).To(gomega.BeEmpty(), test.Name)
				gomega.Expect(len(asRows(payload["items"]))).To(
					gomega.Equal(test.Expect.Items), test.Name)
				continue
			}
			gomega.Expect(message).NotTo(gomega.BeEmpty(), test.Name)
		}
	})
	ginkgo.It("answers gated before clear, and clear only from a read that ran", func() {
		for _, test := range loadGatedCases().Verdict {
			gated := map[string]bool{}
			for _, sessionID := range test.Gated {
				gated[sessionID] = true
			}
			gomega.Expect(FeedVerdict(test.SessionIDs, gated, test.State)).To(
				gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("joins the feed's panes to sessions like the Python did", func() {
		for _, test := range loadGatedCases().Gated {
			directory := ginkgo.GinkgoT().TempDir()
			for sessionID, records := range test.Logs {
				body := ""
				for _, record := range records {
					encoded, err := json.Marshal(record)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					body += string(encoded) + "\n"
				}
				gomega.Expect(os.WriteFile(
					filepath.Join(directory, sessionID+".events.jsonl"),
					[]byte(body), 0o600)).To(gomega.Succeed())
			}
			endpoint := "http://127.0.0.1:1"
			var server *httptest.Server
			if test.Store != nil {
				body, err := json.Marshal(test.Store)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				server = httptest.NewServer(http.HandlerFunc(
					func(writer http.ResponseWriter, _ *http.Request) {
						writer.Header().Set("Content-Type", "application/json")
						_, _ = writer.Write(body)
					}))
				defer server.Close()
				endpoint = server.URL
			}
			feed := Feed{
				Panes:        test.Feed.Panes,
				Owners:       test.Feed.Owners,
				OrphanOwners: test.Feed.OrphanOwners,
				State:        test.Feed.State,
			}
			sessions, state, message := GatedSessionsFromPanes(
				context.Background(), feed, directory, endpoint)
			ids := make([]string, 0, len(sessions))
			for sessionID := range sessions {
				ids = append(ids, sessionID)
			}
			sort.Strings(ids)
			gomega.Expect(ids).To(gomega.Equal(test.Expect.Sessions), test.Name)
			gomega.Expect(state).To(gomega.Equal(test.Expect.State), test.Name)
			if test.Expect.Error == "" {
				gomega.Expect(message).To(gomega.BeEmpty(), test.Name)
			} else {
				gomega.Expect(message).To(gomega.Equal(test.Expect.Error), test.Name)
			}
		}
	})
})

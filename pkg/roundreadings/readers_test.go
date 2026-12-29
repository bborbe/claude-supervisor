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
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestRoundReadings(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "roundreadings suite")
}

// Parity for the three `gate-owner-filter.py` readers, asserted against the
// fixture captured from the Python before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that
// would make the comparison self-referential.
type readerCase struct {
	Name     string                   `json:"name"`
	Call     string                   `json:"call"`
	Files    map[string]string        `json:"files"`
	Pane     string                   `json:"pane"`
	Items    []map[string]interface{} `json:"items"`
	Keys     []string                 `json:"keys"`
	Store    interface{}              `json:"store"`
	Endpoint string                   `json:"endpoint"`
	Expect   interface{}              `json:"expect"`
}

func loadReaderCases() []readerCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_readers.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []readerCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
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

// maskTS replaces each record's `ts` with the fixture's placeholder. The store
// reader stamps the wall clock, which no fixture can pin; every other field and
// the record count are still compared.
func maskTS(value interface{}) interface{} {
	records, ok := value.([]interface{})
	if !ok {
		return value
	}
	masked := make([]interface{}, 0, len(records))
	for _, record := range records {
		fields, ok := record.(map[string]interface{})
		if !ok {
			masked = append(masked, record)
			continue
		}
		copied := make(map[string]interface{}, len(fields))
		for key, field := range fields {
			copied[key] = field
		}
		copied["ts"] = "<NOW>"
		masked = append(masked, copied)
	}
	return masked
}

func toItems(rows []map[string]interface{}) []Item {
	items := make([]Item, 0, len(rows))
	for _, row := range rows {
		items = append(items, Item(row))
	}
	return items
}

// headlessResult runs one store case and returns `[records, errorOrNull]` in the
// fixture's own shape. The Python's message text is platform-specific and is not
// compared; what the fixture pins is that a failure was NAMED rather than read
// as an empty result.
func headlessResult(test readerCase) []interface{} {
	endpoint := test.Endpoint
	if test.Store != nil {
		body, err := json.Marshal(test.Store)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		server := httptest.NewServer(http.HandlerFunc(
			func(writer http.ResponseWriter, _ *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write(body)
			}))
		defer server.Close()
		endpoint = server.URL
	}
	records, message := HeadlessItemsChecked(context.Background(), test.Keys, endpoint, nil)
	masked := maskTS(asJSON(records))
	if message == "" {
		return []interface{}{masked, nil}
	}
	// Two shapes, because two kinds of failure: a wording BOTH sides share (the
	// non-list body) is compared verbatim, while a transport failure carries the
	// platform's own error text and the fixture pins only that one was named.
	expected, _ := test.Expect.([]interface{})
	if len(expected) == 2 {
		if _, verbatim := expected[1].(string); verbatim {
			return []interface{}{masked, message}
		}
	}
	return []interface{}{masked, true}
}

func loadFeedCases() []feedCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_feed.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []feedCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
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

func loadFeedPanesCases() []feedPanesCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_feedpanes.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []feedPanesCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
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

func loadDenialCases() denialFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_denial.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture denialFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Markers).NotTo(gomega.BeEmpty())
	gomega.Expect(fixture.Timestamps).NotTo(gomega.BeEmpty())
	return fixture
}

func loadTrackedCases() trackedFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_tracked.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture trackedFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Slug).NotTo(gomega.BeEmpty())
	return fixture
}

func loadTranscriptCases() transcriptFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_transcript.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture transcriptFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Success).NotTo(gomega.BeEmpty())
	return fixture
}

func loadChannelCases() channelFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_channel.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture channelFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Aborts).NotTo(gomega.BeEmpty())
	gomega.Expect(fixture.Channel).NotTo(gomega.BeEmpty())
	return fixture
}

// fakeReader is a Reader over a fixed row set and body map, so the reading's rules
// are tested without a vault-api.
type fakeReader struct {
	rows   []SourceRow
	bodies map[string]string
	err    error
}

func (f *fakeReader) ListRows(context.Context) ([]SourceRow, error) {
	return f.rows, f.err
}

func (f *fakeReader) Body(_ context.Context, name string) (string, error) {
	return f.bodies[name], nil
}

// mtimeReader is a Reader that stats on demand: it records which paths MTime was
// asked for, so the spec can assert only the admitted rows were stat-ed.
type mtimeReader struct {
	fakeReader
	statPaths []string
}

func (m *mtimeReader) MTime(path string) float64 {
	m.statPaths = append(m.statPaths, path)
	return 42.5
}

// stubGoalNames is the test's stand-in for goals-declaration.py's reader.
//
// ⚠️ It reads ONLY the `goals:` key's list items — the real reader's contract. A scan
// over every `[[...]]` line in the frontmatter would admit `blocked_by`'s entries as
// goals, which is the silent over-admission this stub must not reproduce.
func stubGoalNames(frontmatter string) []string {
	lines := strings.Split(frontmatter, "\n")
	names := make([]string, 0, 4)
	inGoals := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(line, "goals:") {
			inGoals = true
			continue
		}
		if !inGoals {
			continue
		}
		if trimmed != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			break
		}
		if !strings.Contains(line, "[[") {
			continue
		}
		parts := strings.SplitN(line, "[[", 2)
		if len(parts) != 2 {
			continue
		}
		names = append(names, strings.SplitN(parts[1], "]]", 2)[0])
	}
	return names
}

func loadStuckCases() []stuckCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_stuck.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []stuckCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

func loadComputeCases() []computeCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_compute.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []computeCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// computeNow is the clock every captured assembly case ran against.
const computeNow = 100_000.0

func loadVerifyCases() []verifyCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_verify.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []verifyCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

func loadTaskCases() taskFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_task.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture taskFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Tasks).NotTo(gomega.BeEmpty())
	gomega.Expect(fixture.Resolve).NotTo(gomega.BeEmpty())
	return fixture
}

// feedCase is one who-needs-me payload and the reduction the Python produced.
type feedCase struct {
	Name    string                 `json:"name"`
	Payload map[string]interface{} `json:"payload"`
	Expect  map[string]interface{} `json:"expect"`
}

// waitCase is one session-log set and the external-wait answer the Python gave.
type waitCase struct {
	Name       string                              `json:"name"`
	SessionIDs []string                            `json:"session_ids"`
	Logs       map[string][]map[string]interface{} `json:"logs"`
	Expect     string                              `json:"expect"`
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

// livenessCase is one id set, the probe's per-id exit codes, and the verdict.
type livenessCase struct {
	Name       string                 `json:"name"`
	SessionIDs []string               `json:"session_ids"`
	Codes      map[string]interface{} `json:"codes"`
	Expect     string                 `json:"expect"`
}

type feedPanesCase struct {
	Name      string                 `json:"name"`
	Responses []feedResponse         `json:"responses"`
	Expect    map[string]interface{} `json:"expect"`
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

// gatedFixture is the verdict and join cases, captured from the Python.
type gatedFixture struct {
	Verdict []verdictCase `json:"verdict"`
	Gated   []gatedCase   `json:"gated"`
}

// denialFixture is the marker and timestamp case pair, written to one file.
type denialFixture struct {
	Markers    []denialCase   `json:"markers"`
	Timestamps []markerTSCase `json:"timestamps"`
}

// trackedFixture is the five helper families' captured cases.
type trackedFixture struct {
	Slug    []slugCase    `json:"slug"`
	Path    []pathCase    `json:"path"`
	Tracked []trackedCase `json:"tracked"`
	State   []stateCase   `json:"state"`
	Under   []underCase   `json:"under"`
}

// transcriptFixture is the four transcript-reader families' captured cases.
type transcriptFixture struct {
	Success []successCase `json:"success"`
	Epoch   []epochCase   `json:"epoch"`
	Still   []stillCase   `json:"still"`
	Fresh   []freshCase   `json:"fresh"`
}

// channelFixture is the abort-count and channel-carrier cases.
type channelFixture struct {
	Aborts  []abortCase   `json:"aborts"`
	Channel []channelCase `json:"channel"`
}

// stuckCase is one ladder input and the verdict the Python produced.
type stuckCase struct {
	Name     string                            `json:"name"`
	Live     string                            `json:"live"`
	Feed     string                            `json:"feed"`
	InFlight string                            `json:"in_flight"`
	MTime    interface{}                       `json:"mtime"`
	Denials  map[string]map[string]interface{} `json:"denials"`
	Channel  map[string][]string               `json:"channel"`
	Ages     map[string]interface{}            `json:"ages"`
	IDs      []string                          `json:"ids"`
	Interval float64                           `json:"interval"`
	Now      float64                           `json:"now"`
	Expect   []string                          `json:"expect"`
}

// computeCase is one assembly input and the document the Python produced.
type computeCase struct {
	Name        string   `json:"name"`
	Members     []string `json:"members"`
	Matched     []string `json:"matched"`
	TrackedRows []struct {
		Name     string      `json:"name"`
		Sessions []string    `json:"sessions"`
		MTime    interface{} `json:"mtime"`
	} `json:"tracked_rows"`
	Feed struct {
		Panes        []string          `json:"panes"`
		Owners       map[string]string `json:"owners"`
		OrphanOwners []string          `json:"orphan_owners"`
		State        string            `json:"state"`
		Error        string            `json:"error"`
	} `json:"feed"`
	Registry map[string]map[string]interface{} `json:"registry"`
	Ages     map[string]interface{}            `json:"ages"`
	Vault    string                            `json:"vault"`
	MCP      map[string]interface{}            `json:"mcp"`
	Expect   struct {
		FeedState  string                 `json:"feed_state"`
		FeedCounts map[string]int         `json:"feed_counts"`
		Resolution Resolution             `json:"resolution"`
		Probes     []Probe                `json:"probes"`
		MCPServer  map[string]interface{} `json:"mcp_server"`
		Rows       map[string]Row         `json:"rows"`
	} `json:"expect"`
}

// verifyCase is one readings file and the refusal the Python produced.
type verifyCase struct {
	Name     string      `json:"name"`
	Doc      interface{} `json:"doc"`
	Receipt  interface{} `json:"receipt"`
	WriteDoc bool        `json:"write_doc"`
	Raw      interface{} `json:"raw"`
	Now      float64     `json:"now"`
	Interval float64     `json:"interval"`
	Expect   struct {
		Code           int      `json:"code"`
		Message        string   `json:"message"`
		RoundStartedAt *float64 `json:"round_started_at"`
	} `json:"expect"`
}

// taskFixture is the read_task and resolve cases.
type taskFixture struct {
	Tasks   []taskCase    `json:"tasks"`
	Resolve []resolveCase `json:"resolve"`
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

type denialCase struct {
	Name       string                 `json:"name"`
	SessionIDs []string               `json:"session_ids"`
	Markers    map[string]interface{} `json:"markers"`
	Expect     [][]interface{}        `json:"expect"`
}

type markerTSCase struct {
	Name     string                 `json:"name"`
	Record   map[string]interface{} `json:"record"`
	ExpectTS interface{}            `json:"expect_ts"`
	ExpectOK bool                   `json:"expect_ok"`
}

type slugCase struct {
	Name   string `json:"name"`
	Input  string `json:"input"`
	Expect string `json:"expect"`
}

type pathCase struct {
	Name    string `json:"name"`
	Subject string `json:"subject"`
	Expect  string `json:"expect"`
}

type trackedCase struct {
	Name   string   `json:"name"`
	Text   string   `json:"text"`
	Write  bool     `json:"write"`
	Expect []string `json:"expect"`
}

type stateCase struct {
	Name   string   `json:"name"`
	States []string `json:"states"`
	Expect string   `json:"expect"`
}

type underCase struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Root   string `json:"root"`
	Expect bool   `json:"expect"`
}

type successCase struct {
	Name    string                   `json:"name"`
	SID     string                   `json:"sid"`
	Tool    string                   `json:"tool"`
	SinceTS float64                  `json:"since_ts"`
	Records []map[string]interface{} `json:"records"`
	Write   bool                     `json:"write"`
	Expect  interface{}              `json:"expect"`
}

type epochCase struct {
	Name   string      `json:"name"`
	Value  interface{} `json:"value"`
	Expect interface{} `json:"expect"`
}

type stillCase struct {
	Name    string                   `json:"name"`
	SID     string                   `json:"sid"`
	Record  map[string]interface{}   `json:"rec"`
	Now     float64                  `json:"now"`
	Records []map[string]interface{} `json:"records"`
	Expect  bool                     `json:"expect"`
}

type freshCase struct {
	Name       string                 `json:"name"`
	IDs        []string               `json:"ids"`
	Ages       map[string]interface{} `json:"ages"`
	NoCallback bool                   `json:"no_callback"`
	Expect     interface{}            `json:"expect"`
}

type abortCase struct {
	Name   string `json:"name"`
	Tail   string `json:"tail"`
	Expect int    `json:"expect"`
}

type channelCase struct {
	Name      string   `json:"name"`
	SID       string   `json:"sid"`
	Records   []string `json:"records"`
	NowOffset float64  `json:"now_offset"`
	Expect    bool     `json:"expect"`
}

type taskCase struct {
	Name     string                 `json:"name"`
	Text     string                 `json:"text"`
	Filename string                 `json:"filename"`
	Expect   map[string]interface{} `json:"expect"`
}

type resolveCase struct {
	Name    string            `json:"name"`
	Files   map[string]string `json:"files"`
	Members []string          `json:"members"`
	Expect  struct {
		Tracked []string `json:"tracked"`
		Matched []string `json:"matched"`
	} `json:"expect"`
}

var _ = ginkgo.Describe("round-readings", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadReaderCases() {
			switch test.Call {
			case "log_items":
				directory := ginkgo.GinkgoT().TempDir()
				for name, text := range test.Files {
					gomega.Expect(os.WriteFile(filepath.Join(directory, name),
						[]byte(text), 0o600)).To(gomega.Succeed())
				}
				gomega.Expect(asJSON(LogItems(directory))).To(
					gomega.Equal(asJSON(test.Expect)), test.Name)

			case "newest_item_for_pane":
				record, found := NewestItemForPane(test.Pane, toItems(test.Items))
				if test.Expect == nil {
					gomega.Expect(found).To(gomega.BeFalse(), test.Name)
					continue
				}
				gomega.Expect(found).To(gomega.BeTrue(), test.Name)
				gomega.Expect(asJSON(record)).To(gomega.Equal(asJSON(test.Expect)), test.Name)

			case "session_for_pane":
				sessionID, found := SessionForPane(test.Pane, toItems(test.Items))
				if test.Expect == nil {
					gomega.Expect(found).To(gomega.BeFalse(), test.Name)
					continue
				}
				gomega.Expect(found).To(gomega.BeTrue(), test.Name)
				gomega.Expect(sessionID).To(gomega.Equal(test.Expect), test.Name)

			case "headless_items_checked":
				gomega.Expect(asJSON(headlessResult(test))).To(
					gomega.Equal(asJSON(test.Expect)), test.Name)

			default:
				ginkgo.Fail("unknown call in fixture: " + test.Call)
			}
		}
	})
	ginkgo.It("touches no store when no key is headless", func() {
		// A round whose rows are all pane-keyed must not read the store at all.
		records, message := HeadlessItemsChecked(
			context.Background(), []string{"1908"}, "http://127.0.0.1:1", nil)
		gomega.Expect(records).To(gomega.BeEmpty())
		gomega.Expect(message).To(gomega.BeEmpty())
	})
	ginkgo.It("reduces the who-needs-me payload like the Python did", func() {
		for _, test := range loadFeedCases() {
			feed := FeedFromPayload(test.Payload)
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
	ginkgo.It("reads denial markers in id order and skips the unreadable", func() {
		for _, test := range loadDenialCases().Markers {
			directory := ginkgo.GinkgoT().TempDir()
			for sessionID, payload := range test.Markers {
				// A string payload is the fixture's already-broken JSON; anything
				// else is a record the test has to encode itself.
				text, isString := payload.(string)
				if !isString {
					encoded, err := json.Marshal(payload)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					text = string(encoded)
				}
				gomega.Expect(os.WriteFile(
					filepath.Join(directory, sessionID+".denial.json"),
					[]byte(text), 0o600)).To(gomega.Succeed())
			}
			found := DenialMarkers(test.SessionIDs, directory)
			actual := make([][]interface{}, 0, len(found))
			for _, marker := range found {
				actual = append(actual, []interface{}{marker.SessionID, marker.Record})
			}
			gomega.Expect(asJSON(actual)).To(gomega.Equal(asJSON(test.Expect)), test.Name)
		}
	})
	ginkgo.It("falls back to the marker's mtime when ts is not a number", func() {
		for _, test := range loadDenialCases().Timestamps {
			directory := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(directory, "cccccccc-cccc-4ccc-8ccc-cccccccccccc.denial.json")
			body, err := json.Marshal(test.Record)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(os.WriteFile(path, body, 0o600)).To(gomega.Succeed())

			got, ok := MarkerTS(test.Record,
				directory, "cccccccc-cccc-4ccc-8ccc-cccccccccccc")
			gomega.Expect(ok).To(gomega.Equal(test.ExpectOK), test.Name)
			if test.ExpectTS == "<MTIME>" {
				// The mtime is a wall-clock value no fixture can pin, so the case
				// pins WHICH source answered, and the value must be that file's own.
				info, err := os.Stat(path)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(got).To(gomega.BeNumerically("~",
					float64(info.ModTime().UnixNano())/1e9, 1e-6), test.Name)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(test.ExpectTS), test.Name)
		}
	})
	ginkgo.It("refuses a session id that would escape the attention directory", func() {
		// The id is task-file state, not a directory entry, so it is caller-supplied.
		// A marker planted one level up is readable only by an id carrying `..`.
		parent := ginkgo.GinkgoT().TempDir()
		directory := filepath.Join(parent, "attention")
		gomega.Expect(os.MkdirAll(directory, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(parent, "victim.denial.json"),
			[]byte(`{"ts":1}`), 0o600)).To(gomega.Succeed())

		gomega.Expect(DenialMarkers([]string{"../victim"}, directory)).To(gomega.BeEmpty())
		_, ok := MarkerTS(map[string]interface{}{}, directory, "../victim")
		gomega.Expect(ok).To(gomega.BeFalse())
	})
	ginkgo.It("keeps a record that straddles a chunk boundary intact", func() {
		// ReadRecentTail walks the file in 400 KB chunks and concatenates them. A
		// separator at the join splits this record in two, both halves fail to
		// parse, and the abort inside it is dropped — the undercount that reads a
		// dead channel as healthy.
		filler := `{"timestamp":"2026-12-10T10:00:00Z"}` + "\n"
		abortLine := `{"timestamp":"2026-12-10T10:00:00Z","message":{"content":[` +
			`{"type":"tool_result","is_error":true,` +
			`"content":"permission request failed: Stream closed"}]}}` + "\n"

		prefix := strings.Repeat(filler, 2000/len(filler))
		suffixLen := 400000 - len(abortLine) + 100
		suffix := strings.Repeat(filler, suffixLen/len(filler))
		suffix += strings.Repeat(" ", suffixLen-len(suffix))

		// The chunk boundary lands inside abortLine: it starts at len(prefix) and
		// the boundary sits 100 bytes into it.
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "transcript.jsonl")
		gomega.Expect(os.WriteFile(path,
			[]byte(prefix+abortLine+suffix), 0o600)).To(gomega.Succeed())

		tail, ok := ReadRecentTail(path, float64(PermChannelWindowS))
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(ChannelAborts(tail, float64(PermChannelWindowS))).To(gomega.Equal(1))
	})
	ginkgo.It("reduces a subject to a slug and a readings path like the Python did", func() {
		fixture := loadTrackedCases()
		for _, test := range fixture.Slug {
			gomega.Expect(Slug(test.Input)).To(gomega.Equal(test.Expect), test.Name)
		}
		for _, test := range fixture.Path {
			actual := strings.Replace(ReadingsPath(test.Subject), ReceiptsDir(), "<STATE>", 1)
			gomega.Expect(actual).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("expands a tilde in the receipts override like expanduser", func() {
		home, err := os.UserHomeDir()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", "~/custom-receipts")
		gomega.Expect(ReceiptsDir()).To(gomega.Equal(filepath.Join(home, "custom-receipts")))
	})
	ginkgo.It("reads the tracked set, a missing file being empty", func() {
		for _, test := range loadTrackedCases().Tracked {
			directory := ginkgo.GinkgoT().TempDir()
			target := filepath.Join(directory, "tracked.txt")
			if test.Write {
				gomega.Expect(os.WriteFile(target, []byte(test.Text), 0o600)).To(gomega.Succeed())
			}
			gomega.Expect(ReadTracked(target)).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("takes the worse state and keeps the first on a tie", func() {
		for _, test := range loadTrackedCases().State {
			gomega.Expect(WorstState(test.States...)).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("reads a prefix under a root only on a separator boundary", func() {
		for _, test := range loadTrackedCases().Under {
			gomega.Expect(Under(test.Path, test.Root)).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("reads a later tool success from the transcript, three-valued", func() {
		for _, test := range loadTranscriptCases().Success {
			directory := ginkgo.GinkgoT().TempDir()
			if test.Write {
				project := filepath.Join(directory, "proj")
				gomega.Expect(os.MkdirAll(project, 0o755)).To(gomega.Succeed())
				body := ""
				for _, record := range test.Records {
					encoded, err := json.Marshal(record)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					body += string(encoded) + "\n"
				}
				gomega.Expect(os.WriteFile(
					filepath.Join(project, test.SID+".jsonl"),
					[]byte(body), 0o600)).To(gomega.Succeed())
			}
			value, known := LaterSuccess(test.SID, test.Tool, test.SinceTS, directory)
			if test.Expect == nil {
				gomega.Expect(known).To(gomega.BeFalse(), test.Name)
				continue
			}
			gomega.Expect(known).To(gomega.BeTrue(), test.Name)
			gomega.Expect(value).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("parses only an ISO-8601 timestamp", func() {
		for _, test := range loadTranscriptCases().Epoch {
			value, ok := ISOTimestamp(test.Value)
			if test.Expect == nil {
				gomega.Expect(ok).To(gomega.BeFalse(), test.Name)
				continue
			}
			gomega.Expect(ok).To(gomega.BeTrue(), test.Name)
			gomega.Expect(value).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("keeps a denial in force unless the same tool succeeded or the TTL passed", func() {
		for _, test := range loadTranscriptCases().Still {
			directory := ginkgo.GinkgoT().TempDir()
			project := filepath.Join(directory, "proj")
			gomega.Expect(os.MkdirAll(project, 0o755)).To(gomega.Succeed())
			body := ""
			for _, record := range test.Records {
				encoded, err := json.Marshal(record)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				body += string(encoded) + "\n"
			}
			gomega.Expect(os.WriteFile(filepath.Join(project, test.SID+".jsonl"),
				[]byte(body), 0o600)).To(gomega.Succeed())
			marker, err := json.Marshal(test.Record)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(os.WriteFile(filepath.Join(directory, test.SID+".denial.json"),
				marker, 0o600)).To(gomega.Succeed())

			gomega.Expect(DenialStillBlocks(test.SID, test.Record, directory,
				test.Now, directory)).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("takes the freshest readable transcript age", func() {
		for _, test := range loadTranscriptCases().Fresh {
			var callback func(string) float64
			if !test.NoCallback {
				ages := test.Ages
				callback = func(sessionID string) float64 {
					recorded, ok := ages[sessionID]
					if !ok || recorded == "<UNREADABLE>" {
						return math.Inf(1)
					}
					value, ok := recorded.(float64)
					if !ok {
						return math.Inf(1)
					}
					return value
				}
			}
			value, found := FreshestTranscriptAge(test.IDs, callback)
			if test.Expect == nil {
				gomega.Expect(found).To(gomega.BeFalse(), test.Name)
				continue
			}
			gomega.Expect(found).To(gomega.BeTrue(), test.Name)
			gomega.Expect(value).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("counts channel aborts against the tail's LAST record, not its last abort", func() {
		for _, test := range loadChannelCases().Aborts {
			gomega.Expect(ChannelAborts(test.Tail, PermChannelWindowS)).To(
				gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("fires the channel carrier only on a fresh transcript with enough aborts", func() {
		for _, test := range loadChannelCases().Channel {
			directory := ginkgo.GinkgoT().TempDir()
			project := filepath.Join(directory, "proj")
			gomega.Expect(os.MkdirAll(project, 0o755)).To(gomega.Succeed())
			path := filepath.Join(project, test.SID+".jsonl")
			body := ""
			for _, line := range test.Records {
				body += line + "\n"
			}
			gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
			info, err := os.Stat(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			now := float64(info.ModTime().Unix()) + test.NowOffset
			_, found := PermissionChannelSid([]string{test.SID}, directory, now)
			gomega.Expect(found).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	ginkgo.It("composes the stuck carriers in the Python's order", func() {
		for _, test := range loadStuckCases() {
			directory := ginkgo.GinkgoT().TempDir()
			for sessionID, record := range test.Denials {
				body, err := json.Marshal(record)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(os.WriteFile(
					filepath.Join(directory, sessionID+".denial.json"),
					body, 0o600)).To(gomega.Succeed())
			}
			project := filepath.Join(directory, "proj")
			gomega.Expect(os.MkdirAll(project, 0o755)).To(gomega.Succeed())
			for sessionID, records := range test.Channel {
				body := ""
				for _, line := range records {
					body += line + "\n"
				}
				gomega.Expect(os.WriteFile(
					filepath.Join(project, sessionID+".jsonl"),
					[]byte(body), 0o600)).To(gomega.Succeed())
			}
			ages := test.Ages
			transcriptAge := func(sessionID string) float64 {
				recorded, ok := ages[sessionID]
				if !ok || recorded == "<UNREADABLE>" {
					return math.Inf(1)
				}
				value, ok := recorded.(float64)
				if !ok {
					return math.Inf(1)
				}
				return value
			}
			row := map[string]interface{}{}
			if test.MTime != nil {
				row["mtime"] = test.MTime
			}
			verdict, reason := StuckVerdict(StuckInput{
				Row:             row,
				SessionIDs:      test.IDs,
				Live:            test.Live,
				Feed:            test.Feed,
				Interval:        test.Interval,
				Now:             test.Now,
				AttentionDir:    directory,
				ProjectsDir:     directory,
				InFlightVerdict: test.InFlight,
				TranscriptAge:   transcriptAge,
			})
			gomega.Expect([]string{verdict, reason}).To(gomega.Equal(test.Expect), test.Name)
		}
	})
	// The frozen verdict fires at the round's park threshold (2 x the interval), not
	// at the bare interval: a live row working inside the park window must not read
	// `stuck: frozen`, and a row past the park threshold must. Measured 2026-11-02,
	// round 18: a row classified `stuck` at 22 min against a 30-min park threshold.
	ginkgo.DescribeTable("fires the frozen verdict at the park threshold (2 x the interval)",
		func(interval, taskFileAge, transcriptAge float64, expectVerdict, expectReason string) {
			now := 100000.0
			directory := ginkgo.GinkgoT().TempDir()
			verdict, reason := StuckVerdict(StuckInput{
				Row:          map[string]interface{}{"mtime": now - taskFileAge},
				SessionIDs:   []string{"55555555-5555-4555-8555-555555555555"},
				Live:         LivenessLive,
				Feed:         VerdictClear,
				Interval:     interval,
				Now:          now,
				AttentionDir: directory,
				ProjectsDir:  directory,
				TranscriptAge: func(string) float64 {
					return transcriptAge
				},
			})
			gomega.Expect(verdict).To(gomega.Equal(expectVerdict))
			gomega.Expect(reason).To(gomega.Equal(expectReason))
		},
		ginkgo.Entry("20 min old at a 900 s interval is under the 30 min park threshold",
			900.0, 1200.0, 1200.0, StuckNone, ""),
		ginkgo.Entry("30 min old at a 900 s interval is the park threshold",
			900.0, 1800.0, 1800.0, StuckFrozen, "task file frozen 30m (>= 30m) while live"),
		ginkgo.Entry("31 min old at a 900 s interval is past the park threshold",
			900.0, 1860.0, 1860.0, StuckFrozen, "task file frozen 31m (>= 30m) while live"),
		ginkgo.Entry("60 min old at a 3600 s interval is under the 120 min park threshold",
			3600.0, 3600.0, 3600.0, StuckNone, ""),
		ginkgo.Entry("7201 s old at a 3600 s interval is past the 120 min park threshold",
			3600.0, 7201.0, 7201.0, StuckFrozen, "task file frozen 120m (>= 120m) while live"),
	)
	ginkgo.It("records the frozen threshold as the document's park_threshold_seconds", func() {
		doc := Compute(context.Background(), ComputeInput{
			Subject:      "subject",
			Members:      []string{"Task A"},
			Tracked:      []TrackedRow{{Name: "Task A", Sessions: []string{"s1"}}},
			AttentionDir: ginkgo.GinkgoT().TempDir(),
			ProjectsDir:  ginkgo.GinkgoT().TempDir(),
			Interval:     900,
			Now:          100000,
			Liveness:     func([]string, string) string { return LivenessUnknown },
			TranscriptAge: func(string) float64 {
				return math.Inf(1)
			},
		})
		gomega.Expect(doc.ParkThresholdSeconds).To(gomega.Equal(FrozenThreshold(900)))
		gomega.Expect(doc.ParkThresholdSeconds).To(gomega.Equal(1800.0))
	})
	ginkgo.It("assembles the readings document like the Python did", func() {
		for _, test := range loadComputeCases() {
			registry := map[string]map[string]interface{}{}
			for sessionID, record := range test.Registry {
				registry[sessionID] = record
			}
			tracked := make([]TrackedRow, 0, len(test.TrackedRows))
			for _, row := range test.TrackedRows {
				var mtime *float64
				if value, ok := row.MTime.(float64); ok {
					mtime = &value
				}
				tracked = append(tracked, TrackedRow{
					Name: row.Name, Sessions: row.Sessions, MTime: mtime,
				})
			}
			ages := test.Ages
			transcriptAge := func(sessionID string) float64 {
				recorded, ok := ages[sessionID]
				if !ok || recorded == "<UNREADABLE>" {
					return math.Inf(1)
				}
				value, ok := recorded.(float64)
				if !ok {
					return math.Inf(1)
				}
				return value
			}
			feed := Feed{
				Panes:        test.Feed.Panes,
				Owners:       test.Feed.Owners,
				OrphanOwners: test.Feed.OrphanOwners,
				State:        test.Feed.State,
				Error:        test.Feed.Error,
			}
			doc := Compute(context.Background(), ComputeInput{
				Subject:        "subject",
				Members:        test.Members,
				Tracked:        tracked,
				MatchedMembers: test.Matched,
				Registry:       registry,
				Feed:           feed,
				AttentionDir:   ginkgo.GinkgoT().TempDir(),
				ProjectsDir:    ginkgo.GinkgoT().TempDir(),
				VaultRoot:      test.Vault,
				Interval:       900,
				Now:            computeNow,
				RoundStartedAt: 0,
				MCPProbe:       test.MCP,
				Liveness:       func([]string, string) string { return LivenessUnknown },
				TranscriptAge:  transcriptAge,
			})

			gomega.Expect(doc.FeedState).To(gomega.Equal(test.Expect.FeedState), test.Name)
			gomega.Expect(asJSON(doc.FeedCounts)).To(
				gomega.Equal(asJSON(test.Expect.FeedCounts)), test.Name)
			gomega.Expect(asJSON(doc.Resolution)).To(
				gomega.Equal(asJSON(test.Expect.Resolution)), test.Name)
			gomega.Expect(asJSON(doc.Probes)).To(
				gomega.Equal(asJSON(test.Expect.Probes)), test.Name)
			gomega.Expect(asJSON(doc.MCPServer)).To(
				gomega.Equal(asJSON(test.Expect.MCPServer)), test.Name)
			gomega.Expect(asJSON(doc.Rows)).To(
				gomega.Equal(asJSON(test.Expect.Rows)), test.Name)
		}
	})
	ginkgo.It("reads a row and its body", func() {
		row := SourceRow{
			Name: "Task A", Status: "in_progress", Phase: "execution",
			Session: "s1", Sessions: []string{"s1", "s2"},
			Goals: []string{"Goal A"}, BlockedBy: []string{"[[Blocker]]"},
		}
		task := ReadTask(row, "# Progress\n\n- did a thing\n\n# Tasks\n\n- [x] one\n- [ ] two\n", 12.5)
		gomega.Expect(task.Name).To(gomega.Equal("Task A"))
		gomega.Expect(task.Sessions).To(gomega.Equal([]string{"s1", "s2"}))
		gomega.Expect(task.BlockedBy).To(gomega.Equal("[[Blocker]]"))
		gomega.Expect(task.Met).To(gomega.Equal("1/2"))
		gomega.Expect(task.MTime).To(gomega.Equal(12.5))
		gomega.Expect(task.ProgressHash).NotTo(gomega.BeEmpty())
	})
	ginkgo.It("resolves tracked members by goal name and by task name", func() {
		reader := &fakeReader{rows: []SourceRow{
			{Name: "Goal Task", Goals: []string{"Goal A"}},
			{Name: "Member Task"},
			{Name: "Unrelated", Goals: []string{"Goal B"}},
		}}
		tracked, matched := ResolveTrackedByMember(
			context.Background(), reader, []string{"Goal A", "Member Task"})
		names := make([]string, 0, len(tracked))
		for _, task := range tracked {
			names = append(names, task.Name)
		}
		gomega.Expect(names).To(gomega.Equal([]string{"Goal Task", "Member Task"}))
		gomega.Expect(matched).To(gomega.Equal([]string{"Goal A", "Member Task"}))
	})
	ginkgo.It("stats only the admitted rows when the reader stats on demand", func() {
		reader := &mtimeReader{fakeReader: fakeReader{rows: []SourceRow{
			{Name: "Goal Task", Goals: []string{"Goal A"}, Path: "25 Tasks/Goal Task.md"},
			{Name: "Unrelated", Goals: []string{"Goal B"}, Path: "25 Tasks/Unrelated.md"},
		}}}
		tracked, _ := ResolveTrackedByMember(
			context.Background(), reader, []string{"Goal A"})
		gomega.Expect(tracked).To(gomega.HaveLen(1))
		gomega.Expect(tracked[0].MTime).To(gomega.Equal(42.5))
		gomega.Expect(reader.statPaths).To(gomega.Equal([]string{"25 Tasks/Goal Task.md"}))
	})
	ginkgo.It("refuses a readings file this tick cannot be read from", func() {
		for _, test := range loadVerifyCases() {
			directory := ginkgo.GinkgoT().TempDir()
			ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", directory)
			target := filepath.Join(directory, "sub.readings")
			if test.Raw != nil {
				text, ok := test.Raw.(string)
				gomega.Expect(ok).To(gomega.BeTrue(), test.Name)
				gomega.Expect(os.WriteFile(target, []byte(text), 0o600)).To(gomega.Succeed())
			} else if test.WriteDoc {
				body, err := json.Marshal(test.Doc)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(os.WriteFile(target, body, 0o600)).To(gomega.Succeed())
			}
			if test.Receipt != nil {
				body, err := json.Marshal(test.Receipt)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(os.WriteFile(filepath.Join(directory, "sub.json"),
					body, 0o600)).To(gomega.Succeed())
			}

			code, message := Verify("sub", target, test.Interval, test.Now)
			gomega.Expect(code).To(gomega.Equal(test.Expect.Code), test.Name)
			// The missing-file refusal names the path, which the fixture captured
			// under its own temp directory.
			if strings.Contains(test.Expect.Message, "<DETAIL>") {
				gomega.Expect(message).To(gomega.HavePrefix(
					"REFUSED: readings for sub are unreadable — "), test.Name)
			} else if strings.Contains(test.Expect.Message, "does not exist") {
				gomega.Expect(message).To(gomega.HavePrefix("REFUSED: no readings for sub"),
					test.Name)
				gomega.Expect(message).To(gomega.HaveSuffix("does not exist"), test.Name)
			} else {
				gomega.Expect(message).To(gomega.Equal(test.Expect.Message), test.Name)
			}

			started, found := RoundStartedAt("sub")
			if test.Expect.RoundStartedAt == nil {
				gomega.Expect(found).To(gomega.BeFalse(), test.Name)
				continue
			}
			gomega.Expect(found).To(gomega.BeTrue(), test.Name)
			gomega.Expect(started).To(gomega.Equal(*test.Expect.RoundStartedAt), test.Name)
		}
	})
	// The floor: `round_started_at` is fractional (`UnixNano()/1e9`) while `recorded_at`
	// is a whole second (`float64(time.Now().Unix())`), so readings stamped inside the
	// round's own opening second read fractionally below `started`. Flooring the start to
	// `int(started)` accepts them; a record from the previous second still predates the
	// round.
	ginkgo.It("accepts readings stamped inside the round's opening second", func() {
		directory := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", directory)
		target := filepath.Join(directory, "sub.readings")
		body, err := json.Marshal(map[string]interface{}{"recorded_at": 100000.0})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(target, body, 0o600)).To(gomega.Succeed())
		receipt, err := json.Marshal(map[string]interface{}{"round_started_at": 100000.7})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(directory, "sub.json"), receipt, 0o600)).
			To(gomega.Succeed())

		code, message := Verify("sub", target, 900, 100100.0)
		gomega.Expect(code).To(gomega.Equal(0), message)
	})

	ginkgo.It("still refuses readings recorded before the round's opening second", func() {
		directory := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", directory)
		target := filepath.Join(directory, "sub.readings")
		body, err := json.Marshal(map[string]interface{}{"recorded_at": 99999.9})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(target, body, 0o600)).To(gomega.Succeed())
		receipt, err := json.Marshal(map[string]interface{}{"round_started_at": 100000.7})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(directory, "sub.json"), receipt, 0o600)).
			To(gomega.Succeed())

		code, message := Verify("sub", target, 900, 100100.0)
		gomega.Expect(code).To(gomega.Equal(ExitRefused), message)
		gomega.Expect(message).To(gomega.ContainSubstring("predate this round's start"))
	})

	ginkgo.It("writes the document atomically", func() {
		directory := ginkgo.GinkgoT().TempDir()
		target := filepath.Join(directory, "nested", "sub.readings")
		written, err := Write(target, Document{Subject: "sub", RecordedAt: 100})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(written).To(gomega.Equal(target))
		body, err := os.ReadFile(target)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(json.Valid(body)).To(gomega.BeTrue(), "the receipt is valid JSON")
		gomega.Expect(string(body)).To(gomega.ContainSubstring(`"subject": "sub"`))
		// The temporary file must not survive the rename.
		_, err = os.Stat(target + ".tmp")
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue(), "no .tmp left behind")
	})
})

var _ = ginkgo.Describe("finished-row liveness status threading", func() {
	ginkgo.It("classifies only completed and aborted as finished", func() {
		for _, status := range []string{"completed", "aborted", " Completed ", "ABORTED"} {
			gomega.Expect(IsFinishedStatus(status)).To(gomega.BeTrue(), status)
		}
		for _, status := range []string{
			"", "in_progress", "next", "todo", "hold", "backlog", "done", "weird",
		} {
			gomega.Expect(IsFinishedStatus(status)).To(gomega.BeFalse(), status)
		}
	})

	// The seam receives each row's own status: a finished row's seam call carries
	// `completed` / `aborted` (so it skips the per-id probe), and an open row — or
	// one carrying no status — carries its status unchanged (so its lookups run).
	ginkgo.It("threads the task status into the liveness seam", func() {
		type seamCall struct {
			ids    []string
			status string
		}
		calls := make([]seamCall, 0, 4)
		doc := Compute(context.Background(), ComputeInput{
			Subject:        "subject",
			Members:        []string{"Goal A"},
			MatchedMembers: []string{"Goal A"},
			AttentionDir:   ginkgo.GinkgoT().TempDir(),
			ProjectsDir:    ginkgo.GinkgoT().TempDir(),
			Interval:       900,
			Now:            computeNow,
			Tracked: []TrackedRow{
				{Name: "Finished Task", Status: "completed", Sessions: []string{"sid-finished"}},
				{Name: "Aborted Task", Status: "aborted", Sessions: []string{"sid-aborted"}},
				{Name: "Open Task", Status: "in_progress", Sessions: []string{"sid-open"}},
				{Name: "No Status Task", Sessions: []string{"sid-nostatus"}},
			},
			Liveness: func(sessionIDs []string, status string) string {
				calls = append(calls, seamCall{ids: sessionIDs, status: status})
				if IsFinishedStatus(status) {
					return LivenessAbsent
				}
				return LivenessLive
			},
		})
		gomega.Expect(doc.Rows["Finished Task"].Liveness).To(gomega.Equal(LivenessAbsent))
		gomega.Expect(doc.Rows["Aborted Task"].Liveness).To(gomega.Equal(LivenessAbsent))
		gomega.Expect(doc.Rows["Open Task"].Liveness).To(gomega.Equal(LivenessLive))
		gomega.Expect(doc.Rows["No Status Task"].Liveness).To(gomega.Equal(LivenessLive))
		statusByID := map[string]string{}
		for _, call := range calls {
			gomega.Expect(call.ids).To(gomega.HaveLen(1))
			statusByID[call.ids[0]] = call.status
		}
		gomega.Expect(statusByID["sid-finished"]).To(gomega.Equal("completed"))
		gomega.Expect(statusByID["sid-aborted"]).To(gomega.Equal("aborted"))
		gomega.Expect(statusByID["sid-open"]).To(gomega.Equal("in_progress"))
		gomega.Expect(statusByID["sid-nostatus"]).To(gomega.Equal(""))
	})

	ginkgo.It("carries the row's status through ReadTask and ResolveTrackedByMember", func() {
		task := ReadTask(SourceRow{Name: "Done Task", Status: "completed"}, "", 1.0)
		gomega.Expect(task.Status).To(gomega.Equal("completed"))
		reader := &fakeReader{rows: []SourceRow{
			{Name: "Done Task", Status: "completed", Goals: []string{"Goal A"}},
			{Name: "Open Task", Status: "in_progress", Goals: []string{"Goal A"}},
		}}
		tracked, _ := ResolveTrackedByMember(context.Background(), reader, []string{"Goal A"})
		gomega.Expect(tracked).To(gomega.HaveLen(2))
		gomega.Expect(tracked[0].Name).To(gomega.Equal("Done Task"))
		gomega.Expect(tracked[0].Status).To(gomega.Equal("completed"))
		gomega.Expect(tracked[1].Name).To(gomega.Equal("Open Task"))
		gomega.Expect(tracked[1].Status).To(gomega.Equal("in_progress"))
	})
})

var _ = ginkgo.Describe("RoundHeadOpen", func() {
	writeReceipt := func(directory, subject, body string) {
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", directory)
		gomega.Expect(os.WriteFile(filepath.Join(directory, Slug(subject)+".json"),
			[]byte(body), 0o600)).To(gomega.Succeed())
	}

	// The defect this guard had: `fields` is where every SUBSEQUENT step records itself,
	// so a round that records `needs-you` before the readings leg is dispatched carries a
	// non-empty `fields` while its head HAS run. The round id (`round_started_at`) is the
	// discriminator, not `fields`.
	ginkgo.It("accepts a receipt whose round already recorded a step before the readings leg", func() {
		directory := ginkgo.GinkgoT().TempDir()
		writeReceipt(directory, "sub",
			`{"round_started_at": 1797104722.43, "fields": {"needs-you": "/tmp/x.needs-you"}}`)
		started, open := RoundHeadOpen("sub")
		gomega.Expect(open).To(gomega.BeTrue())
		gomega.Expect(started).To(gomega.Equal(1797104722.43))
	})

	ginkgo.It("refuses a receipt carrying no round_started_at", func() {
		directory := ginkgo.GinkgoT().TempDir()
		writeReceipt(directory, "sub", `{"fields": {"needs-you": "/tmp/x.needs-you"}}`)
		_, open := RoundHeadOpen("sub")
		gomega.Expect(open).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a receipt with a non-positive round_started_at", func() {
		directory := ginkgo.GinkgoT().TempDir()
		writeReceipt(directory, "sub", `{"round_started_at": 0}`)
		_, open := RoundHeadOpen("sub")
		gomega.Expect(open).To(gomega.BeFalse())
	})

	ginkgo.It("refuses when no receipt exists", func() {
		directory := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", directory)
		_, open := RoundHeadOpen("sub")
		gomega.Expect(open).To(gomega.BeFalse())
	})
})

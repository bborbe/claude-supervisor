// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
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

// denialFixture is the marker and timestamp case pair, written to one file.
type denialFixture struct {
	Markers    []denialCase   `json:"markers"`
	Timestamps []markerTSCase `json:"timestamps"`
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

// trackedFixture is the five helper families' captured cases.
type trackedFixture struct {
	Slug    []slugCase    `json:"slug"`
	Path    []pathCase    `json:"path"`
	Tracked []trackedCase `json:"tracked"`
	State   []stateCase   `json:"state"`
	Under   []underCase   `json:"under"`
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

func loadTrackedCases() trackedFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_tracked.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture trackedFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Slug).NotTo(gomega.BeEmpty())
	return fixture
}

// transcriptFixture is the four transcript-reader families' captured cases.
type transcriptFixture struct {
	Success []successCase `json:"success"`
	Epoch   []epochCase   `json:"epoch"`
	Still   []stillCase   `json:"still"`
	Fresh   []freshCase   `json:"fresh"`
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

func loadTranscriptCases() transcriptFixture {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_transcript.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture transcriptFixture
	gomega.Expect(json.Unmarshal(body, &fixture)).To(gomega.Succeed())
	gomega.Expect(fixture.Success).NotTo(gomega.BeEmpty())
	return fixture
}

// channelFixture is the abort-count and channel-carrier cases.
type channelFixture struct {
	Aborts  []abortCase   `json:"aborts"`
	Channel []channelCase `json:"channel"`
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

var _ = ginkgo.Describe("round-readings readers", func() {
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
})

var _ = ginkgo.Describe("round-readings transcript readers", func() {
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
})

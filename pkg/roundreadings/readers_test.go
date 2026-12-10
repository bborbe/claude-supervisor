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

func loadStuckCases() []stuckCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_stuck.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []stuckCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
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

func loadVerifyCases() []verifyCase {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers",
		"round_readings_verify.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []verifyCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// taskFixture is the read_task and resolve cases.
type taskFixture struct {
	Tasks   []taskCase    `json:"tasks"`
	Resolve []resolveCase `json:"resolve"`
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

var _ = ginkgo.Describe("round-readings assembler", func() {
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
			doc := Compute(ComputeInput{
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
				Liveness:       func([]string) string { return LivenessUnknown },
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
	ginkgo.It("reads a task file like the Python did", func() {
		for _, test := range loadTaskCases().Tasks {
			directory := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(directory, test.Filename)
			gomega.Expect(os.WriteFile(path, []byte(test.Text), 0o600)).To(gomega.Succeed())
			task, ok := ReadTask(path, stubGoalNames)
			if test.Expect == nil {
				gomega.Expect(ok).To(gomega.BeFalse(), test.Name)
				continue
			}
			gomega.Expect(ok).To(gomega.BeTrue(), test.Name)
			actual := map[string]interface{}{
				"name":          task.Name,
				"status":        task.Status,
				"phase":         task.Phase,
				"session":       task.Session,
				"sessions":      task.Sessions,
				"goals":         task.Goals,
				"progress_hash": task.ProgressHash,
				"blocked_by":    task.BlockedBy,
				"met":           task.Met,
			}
			gomega.Expect(asJSON(actual)).To(gomega.Equal(asJSON(test.Expect)), test.Name)
		}
	})
	ginkgo.It("resolves tracked members by goal name and by task name", func() {
		for _, test := range loadTaskCases().Resolve {
			directory := ginkgo.GinkgoT().TempDir()
			tasksDir := filepath.Join(directory, TasksDirname)
			gomega.Expect(os.MkdirAll(tasksDir, 0o755)).To(gomega.Succeed())
			for filename, text := range test.Files {
				gomega.Expect(os.WriteFile(filepath.Join(tasksDir, filename),
					[]byte(text), 0o600)).To(gomega.Succeed())
			}
			tracked, matched := ResolveTrackedByMember(directory, test.Members, stubGoalNames)
			names := make([]string, 0, len(tracked))
			for _, task := range tracked {
				names = append(names, task.Name)
			}
			gomega.Expect(names).To(gomega.Equal(test.Expect.Tracked), test.Name)
			gomega.Expect(matched).To(gomega.Equal(test.Expect.Matched), test.Name)
		}
	})
})

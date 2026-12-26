// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/roundreadings"
)

// These specs pin the finished-row heartbeat skip end to end: a round-readings
// run makes zero per-id `GET /api/1.0/session-heartbeat/<id>` requests for ids
// that belong only to completed/aborted rows, every open row's liveness verdict
// is identical before and after, and a row with no (or an unreadable) status
// keeps today's per-id lookups.
var _ = ginkgo.Describe("round-readings finished-row heartbeat skip", func() {
	// The fixture task ids are real UUIDs so the oracle's IsSessionID accepts them.
	const (
		sidOpenLive      = "11111111-1111-4111-8111-111111111111"
		sidOpenAbsent    = "22222222-2222-4222-8222-222222222222"
		sidOpenUnknown   = "33333333-3333-4333-8333-333333333333"
		sidNoStatus      = "44444444-4444-4444-8444-444444444444"
		sidCompleted     = "55555555-5555-4555-8555-555555555555"
		sidAborted       = "66666666-6666-4666-8666-666666666666"
		sidCompletedLive = "77777777-7777-4777-8777-777777777777"
		sidShared        = "88888888-8888-4888-8888-888888888888"
	)

	// heartbeatServer answers the heartbeat list and counts every per-id GET by
	// session id. Any per-id GET answers 404 — the store holds no row for it.
	heartbeatServer := func(liveIDs []string) (*httptest.Server, func(string) int) {
		var mu sync.Mutex
		perID := map[string]int{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/api/1.0/who-needs-me":
				_, _ = w.Write([]byte(`{"items": []}`))
			case r.URL.Path == "/api/1.0/session-heartbeat":
				rows := make([]map[string]interface{}, 0, len(liveIDs))
				for _, id := range liveIDs {
					rows = append(rows, map[string]interface{}{
						"session_id": id, "location": "local", "state": "idle",
						"source": "mcp-timer", "live": true,
					})
				}
				_ = json.NewEncoder(w).Encode(rows)
			case strings.HasPrefix(r.URL.Path, "/api/1.0/session-heartbeat/"):
				id := strings.TrimPrefix(r.URL.Path, "/api/1.0/session-heartbeat/")
				mu.Lock()
				perID[id]++
				mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"not found"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		return server, func(id string) int {
			mu.Lock()
			defer mu.Unlock()
			return perID[id]
		}
	}

	newClient := func(root string) pkg.VaultScopedTaskLister {
		return &finishedTaskClient{root: root}
	}

	// writeTask writes one fixture task page.
	writeTask := func(root, name, status, sessionID string, metrics []string) {
		body := "---\n"
		if status != "" {
			body += "status: " + status + "\n"
		}
		if sessionID != "" {
			body += "claude_session_id: " + sessionID + "\n"
		}
		if len(metrics) > 0 {
			body += "metrics_sessions:\n"
			for _, id := range metrics {
				body += "    - session_id: " + id + "\n"
			}
		}
		body += "goals:\n    - '[[Goal A]]'\n---\n\nbody\n"
		gomega.Expect(os.WriteFile(
			filepath.Join(root, "25 Tasks", name+".md"), []byte(body), 0o600)).
			To(gomega.Succeed())
	}

	// writeTranscript writes an old transcript so the oracle's transcript licence
	// counts it as long idle.
	writeTranscript := func(projectsDir, sessionID string) {
		dir := filepath.Join(projectsDir, "proj")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		path := filepath.Join(dir, sessionID+".jsonl")
		gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(gomega.Succeed())
		old := time.Now().Add(-2 * time.Hour)
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())
	}

	// isolate points every liveness source at scratch directories, so the spec
	// never reads the machine's own registry, transcripts, cluster heartbeats or
	// state.
	isolate := func(root string) string {
		ginkgo.GinkgoT().Setenv("HOME", root)
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", filepath.Join(root, "receipts"))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_STATE_DIR", filepath.Join(root, "attention"))
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", filepath.Join(root, "sessions"))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_DIR", filepath.Join(root, "live"))
		projectsDir := filepath.Join(root, "projects")
		ginkgo.GinkgoT().Setenv("CLAUDE_CONFIG_DIR", root)
		ginkgo.GinkgoT().Setenv("PROJECTS_DIR", projectsDir)
		gomega.Expect(os.MkdirAll(filepath.Join(root, "sessions"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Join(root, "live"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(projectsDir, 0o755)).To(gomega.Succeed())
		return projectsDir
	}

	buildFixture := func() (string, string) {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(root, "25 Tasks"), 0o755)).To(gomega.Succeed())
		projectsDir := isolate(root)

		writeTask(root, "Open Live", "in_progress", sidOpenLive, nil)
		writeTask(root, "Open Absent", "in_progress", sidOpenAbsent, nil)
		writeTask(root, "Open Unknown", "in_progress", sidOpenUnknown, nil)
		writeTask(root, "No Status", "", sidNoStatus, nil)
		writeTask(root, "Completed Dead", "completed", sidCompleted, nil)
		writeTask(root, "Aborted Dead", "aborted", sidAborted, nil)
		writeTask(root, "Completed Live", "completed", sidCompletedLive, nil)
		writeTask(root, "Shared Finished", "completed", sidShared, nil)
		writeTask(root, "Shared Open", "in_progress", "", []string{sidShared})

		writeTranscript(projectsDir, sidOpenAbsent)
		writeTranscript(projectsDir, sidNoStatus)
		writeTranscript(projectsDir, sidCompleted)
		writeTranscript(projectsDir, sidAborted)
		writeTranscript(projectsDir, sidShared)

		tracked := filepath.Join(root, "tracked.txt")
		gomega.Expect(os.WriteFile(tracked, []byte("Goal A\n"), 0o600)).To(gomega.Succeed())
		return root, tracked
	}

	// openRowVerdicts computes the verdict the pre-change seam gives each open
	// row over the same sources — the "before" side of the comparison.
	openRowVerdicts := func(endpoint string, rows map[string][]string) map[string]string {
		sources := pkg.CachedOracleProbeSources(
			pkg.DefaultOracleProbeSources(endpoint, libtime.NewCurrentDateTime()))
		probe := pkg.NewInProcessSessionLivenessProbe(sources)
		out := map[string]string{}
		for name, ids := range rows {
			live, absent := false, true
			for _, id := range ids {
				verdict, _ := probe(context.Background(), id)
				switch verdict {
				case pkg.SessionVerdictLive:
					live, absent = true, false
				case pkg.SessionVerdictAbsent:
				default:
					absent = false
				}
			}
			switch {
			case live:
				out[name] = roundreadings.LivenessLive
			case absent:
				out[name] = roundreadings.LivenessAbsent
			default:
				out[name] = roundreadings.LivenessUnknown
			}
		}
		return out
	}

	ginkgo.It("makes zero per-id heartbeat GETs for finished rows and keeps open verdicts identical", func() {
		root, tracked := buildFixture()
		previous := roundReadingsVaultLister
		roundReadingsVaultLister = func(root string) (pkg.VaultScopedTaskLister, pkg.VaultLister) {
			return newClient(root), fixtureVaultLister{root: root}
		}
		defer func() { roundReadingsVaultLister = previous }()

		server, perID := heartbeatServer([]string{sidOpenLive, sidCompletedLive})
		defer server.Close()

		openRows := map[string][]string{
			"Open Live":    {sidOpenLive},
			"Open Absent":  {sidOpenAbsent},
			"Open Unknown": {sidOpenUnknown},
			"No Status":    {sidNoStatus},
			"Shared Open":  {sidShared},
		}
		before := openRowVerdicts(server.URL, openRows)
		// The before pass's own per-id calls are not this run's; reset by
		// counting only what the CLI invocation adds below.
		beforeCounts := map[string]int{}
		for _, id := range []string{
			sidOpenLive, sidOpenAbsent, sidOpenUnknown, sidNoStatus,
			sidCompleted, sidAborted, sidCompletedLive, sidShared,
		} {
			beforeCounts[id] = perID(id)
		}

		outPath := filepath.Join(root, "out.readings")
		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "finished-skip-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--endpoint", server.URL,
		}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())

		body, err := os.ReadFile(outPath)
		gomega.Expect(err).To(gomega.BeNil())
		var document roundreadings.Document
		gomega.Expect(json.Unmarshal(body, &document)).To(gomega.Succeed())

		perIDDuringRun := func(id string) int { return perID(id) - beforeCounts[id] }
		// SC1: zero per-id GETs for ids that belong only to finished rows.
		for _, id := range []string{sidCompleted, sidAborted, sidCompletedLive} {
			gomega.Expect(perIDDuringRun(id)).To(gomega.Equal(0),
				"finished-only id %s must make zero per-id heartbeat GETs", id)
		}
		// SC2: every open row's verdict is identical before and after.
		for name, ids := range openRows {
			gomega.Expect(document.Rows[name].Liveness).To(gomega.Equal(before[name]),
				"open row %s verdict changed (ids %v)", name, ids)
		}
		// SC3: a row carrying no status keeps today's per-id lookup.
		gomega.Expect(perIDDuringRun(sidNoStatus)).To(gomega.Equal(1),
			"a row with no status must keep its per-id heartbeat lookup")
		// A shared id belongs to an open row too, so its lookup still runs once.
		gomega.Expect(perIDDuringRun(sidShared)).To(gomega.Equal(1),
			"an id shared with an open row must still be looked up")
		// Finished rows keep their verdicts from the batched list read: a live
		// session stays LIVE, a dead one stays ABSENT.
		gomega.Expect(document.Rows["Completed Live"].Liveness).To(gomega.Equal(roundreadings.LivenessLive))
		gomega.Expect(document.Rows["Completed Dead"].Liveness).To(gomega.Equal(roundreadings.LivenessAbsent))
		gomega.Expect(document.Rows["Aborted Dead"].Liveness).To(gomega.Equal(roundreadings.LivenessAbsent))
		gomega.Expect(document.Rows["Shared Finished"].Liveness).To(gomega.Equal(roundreadings.LivenessAbsent))
	})

	ginkgo.It("keeps per-id lookups for a row whose status is unreadable", func() {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(root, "25 Tasks"), 0o755)).To(gomega.Succeed())
		projectsDir := isolate(root)
		writeTask(root, "Unreadable Status", "", sidNoStatus, nil)
		writeTranscript(projectsDir, sidNoStatus)
		tracked := filepath.Join(root, "tracked.txt")
		gomega.Expect(os.WriteFile(tracked, []byte("Goal A\n"), 0o600)).To(gomega.Succeed())

		previous := roundReadingsVaultLister
		roundReadingsVaultLister = func(root string) (pkg.VaultScopedTaskLister, pkg.VaultLister) {
			return newClient(root), fixtureVaultLister{root: root}
		}
		defer func() { roundReadingsVaultLister = previous }()

		server, perID := heartbeatServer(nil)
		defer server.Close()

		outPath := filepath.Join(root, "out.readings")
		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "unreadable-status-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--endpoint", server.URL,
		}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(perID(sidNoStatus)).To(gomega.Equal(1),
			"a row with no readable status must keep its per-id heartbeat lookup")
	})
})

// finishedTaskClient serves the finished-skip fixture's rows and bodies off disk,
// reading status and session ids from the page frontmatter.
type finishedTaskClient struct{ root string }

func (c *finishedTaskClient) ListVault(
	_ context.Context, _, _ string,
) ([]pkg.VaultAPIRow, error) {
	tasksDir := filepath.Join(c.root, "25 Tasks")
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, err
	}
	rows := make([]pkg.VaultAPIRow, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		body, readErr := os.ReadFile(filepath.Join(tasksDir, entry.Name()))
		if readErr != nil {
			continue
		}
		rows = append(rows, pkg.VaultAPIRow{
			ID:              entry.Name(),
			Path:            "25 Tasks/" + entry.Name(),
			Status:          finishedFrontmatterValue(string(body), "status"),
			SessionID:       finishedFrontmatterValue(string(body), "claude_session_id"),
			MetricsSessions: finishedFrontmatterList(string(body), "metrics_sessions"),
			Goals:           fixtureGoals(string(body)),
		})
	}
	return rows, nil
}

func (c *finishedTaskClient) Page(
	_ context.Context, _, id, _ string,
) (pkg.VaultAPIPage, error) {
	body, err := os.ReadFile(filepath.Join(c.root, "25 Tasks", id))
	if err != nil {
		return pkg.VaultAPIPage{}, err
	}
	return pkg.VaultAPIPage{Body: string(body)}, nil
}

// finishedFrontmatterValue reads one scalar `key: value` frontmatter line.
func finishedFrontmatterValue(body, key string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, key+":") {
			return strings.TrimSpace(strings.TrimPrefix(line, key+":"))
		}
	}
	return ""
}

// finishedFrontmatterList reads a `key:` block list of `- session_id: <id>` or
// `- <id>` items.
func finishedFrontmatterList(body, key string) []string {
	out := []string{}
	in := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, key+":") {
			in = true
			continue
		}
		if !in {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "-") {
			break
		}
		value := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
		if strings.HasPrefix(value, "session_id:") {
			value = strings.TrimSpace(strings.TrimPrefix(value, "session_id:"))
		}
		value = strings.Trim(value, `'"`)
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

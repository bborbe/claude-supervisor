// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
	"github.com/bborbe/claude-supervisor/pkg/sweepgatetest"
)

// managersNow is the pinned clock, so the REST body and the tool text can be
// compared byte for byte.
var managersNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// fixedRows is a VaultTaskRows over a fixed per-kind row set: the census reads a
// subject's fields from the index now, so a fixture must serve the row it wrote.
type fixedRows struct {
	byKind map[string][]pkg.VaultAPIRow
}

func (r fixedRows) ListVault(
	_ context.Context,
	kind, _ string,
) ([]pkg.VaultAPIRow, error) {
	return r.byKind[kind], nil
}

// Page answers an empty record: the census reads a subject's fields from the row,
// so no spec here needs a page body.
func (r fixedRows) Page(_ context.Context, _, _, _ string) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

// newManagersCensus builds a real census over a temp machine holding one live
// goal manager with one runnable task. It returns the census and the session
// registry directory, so a spec can take the registry away.
//
// The bucket rules are covered in pkg/managerfleet; what is asserted here is this
// handler's own logic — the method, the shape, the error path and the parity
// with the MCP tool.
func newManagersCensus() (*managerfleet.Census, string) {
	root := GinkgoT().TempDir()
	sessions := filepath.Join(root, "sessions")
	workerManager := filepath.Join(root, "worker-manager")
	vault := filepath.Join(root, "vault")
	for _, dir := range []string{
		sessions, workerManager,
		filepath.Join(vault, "24 Goals"), filepath.Join(vault, "25 Tasks"),
	} {
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
	}
	const session = "11111111-1111-4111-8111-111111111111"
	Expect(os.WriteFile(filepath.Join(sessions, "live.json"),
		fmt.Appendf(nil, `{"sessionId":%q,"pid":%d,"name":"Ship It Goal Manager"}`,
			session, os.Getpid()), 0o600)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(workerManager, session+".json"),
		[]byte(`{"subject":"Ship It","branch":"goal","vault":"v1"}`), 0o600)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(vault, "24 Goals", "Ship It.md"),
		[]byte("---\nstatus: in_progress\n---\n"), 0o600)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(vault, "25 Tasks", "Build It.md"),
		[]byte("---\nstatus: next\nphase: planning\ngoals:\n  - \"[[Ship It]]\"\n---\n"),
		0o600)).To(Succeed())

	census := managerfleet.NewCensus(
		pkg.NewSessionRegistry(sessions),
		&openFakeVaults{vaults: []pkg.Vault{{Name: "v1", Path: vault}}},
		fixedRows{byKind: map[string][]pkg.VaultAPIRow{
			"goal": {{Title: "Ship It", Vault: "v1", Status: "in_progress"}},
		}},
		sweepgatetest.WithDiskSources(sweepgate.Config{
			StateDir:         filepath.Join(root, "sweep-gate"),
			SettledDir:       filepath.Join(root, "settled"),
			FeedDir:          filepath.Join(root, "attention"),
			HoldsPath:        filepath.Join(root, "session-holds.json"),
			PredispatchDir:   filepath.Join(root, "predispatch"),
			WorkerManagerDir: workerManager,
			RegistryDir:      sessions,
			HeartbeatDir:     filepath.Join(root, "live"),
			ToolMarkerDir:    filepath.Join(root, "attention"),
			TranscriptDir:    filepath.Join(root, "projects"),
			StoreURL:         "http://127.0.0.1:1",
		}),
		libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(managersNow)
		}),
	)
	return census, sessions
}

// serveManagers runs one request through the handler and returns the recorder.
func serveManagers(method string, census pkg.ManagerCensus) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/managers", nil)
	rec := httptest.NewRecorder()
	handler.Managers(census).ServeHTTP(rec, req)
	return rec
}

// managersError is the `{error: {code, message}}` shape every refusal carries.
type managersError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

var _ = Describe("Managers", func() {
	It("answers 405 for a method other than GET", func() {
		census, _ := newManagersCensus()

		rec := serveManagers(http.MethodPost, census)

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		var body managersError
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Error.Code).To(Equal("Method Not Allowed"))
		Expect(body.Error.Message).To(ContainSubstring("POST"))
	})

	It("serves every live manager with its bucket, reason and counts", func() {
		census, _ := newManagersCensus()

		rec := serveManagers(http.MethodGet, census)

		key := managerfleet.StateKey(managerfleet.BucketWorking, []managerfleet.TaskFacts{
			{Name: "Build It", Status: "next", Phase: "planning"},
		})
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal("application/json"))
		Expect(rec.Body.Bytes()).To(MatchJSON(`{
			"generated_at": "2026-11-29T12:00:00Z",
			"managers": [{
				"session_id": "11111111-1111-4111-8111-111111111111",
				"name": "Ship It Goal Manager",
				"kind": "goal",
				"subject": "Ship It",
				"vault": "v1",
				"bucket": "WORKING",
				"reason": "1 runnable task",
				"counts": {"runnable": 1, "operator": 0, "external": 0, "terminal": 0, "live_workers": 0, "parked_workers": 0},
				"state_key": "` + key + `",
				"driven": false,
				"wake": "",
				"park_count": 0,
				"subject_defer_date": ""
			}],
			"counts": {"working": 1, "wait_operator": 0, "wait_external": 0, "ready_close": 0, "unresolved": 0}
		}`))
	})

	// An empty list would read as "no managers". A registry that cannot be read is
	// a failed census, and it says so.
	It("answers 500 with the error shape when the registry cannot be read", func() {
		census, sessions := newManagersCensus()
		Expect(os.RemoveAll(sessions)).To(Succeed())

		rec := serveManagers(http.MethodGet, census)

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		var body managersError
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Error.Code).To(Equal("Internal Server Error"))
		Expect(body.Error.Message).To(ContainSubstring("read registry dir"))
	})

	It("answers 500 when no census is wired", func() {
		rec := serveManagers(http.MethodGet, nil)

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(rec.Body.String()).To(ContainSubstring("not wired"))
	})

	// One census, two faces: the tool's text is the REST body.
	It("returns the same JSON as the manager_census tool", func() {
		census, _ := newManagersCensus()
		rest := serveManagers(http.MethodGet, census)
		Expect(rest.Code).To(Equal(http.StatusOK))

		req := httptest.NewRequest(http.MethodPost, "/supervisor/mcp", strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"manager_census","arguments":{}}}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		server := &pkg.RosterToolServer{Roster: openFakeRoster{}, Census: census}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)

		Expect(rec.Code).To(Equal(http.StatusOK))
		var reply openMCPResult
		Expect(json.Unmarshal(rec.Body.Bytes(), &reply)).To(Succeed())
		Expect(reply.Result.IsError).To(BeFalse())
		Expect(reply.Result.Content).To(HaveLen(1))
		Expect(reply.Result.Content[0].Text).To(Equal(rest.Body.String()))
	})
})

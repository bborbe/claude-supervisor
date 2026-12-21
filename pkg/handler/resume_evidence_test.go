// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

const evidenceID = "11111111-1111-1111-1111-111111111111"

type fakePsReader struct {
	table pkg.PsTable
	err   error
	calls int
}

func (f *fakePsReader) Table(context.Context) (pkg.PsTable, error) {
	f.calls++
	return f.table, f.err
}

// countingTranscriptLister counts the project-directory listings the resume
// evidence scan issues, so a spec can show the scan is shared across requests.
type countingTranscriptLister struct {
	inner pkg.TranscriptLister
	dirs  int
}

func (c *countingTranscriptLister) Dirs(
	ctx context.Context, projectsDir string,
) ([]pkg.TranscriptDir, error) {
	c.dirs++
	return c.inner.Dirs(ctx, projectsDir)
}

func (c *countingTranscriptLister) Files(
	ctx context.Context, dir string,
) ([]pkg.TranscriptFile, error) {
	return c.inner.Files(ctx, dir)
}

// fakeBatchLaunchStateSupervisor implements both launch-state interfaces and
// counts which one a request used.
type fakeBatchLaunchStateSupervisor struct {
	*fakeSupervisor
	states     map[string]pkg.LaunchState
	batchCalls int
	perIDCalls int
}

func (f *fakeBatchLaunchStateSupervisor) LaunchState(
	_ context.Context, id string,
) pkg.LaunchState {
	f.perIDCalls++
	return f.states[id]
}

func (f *fakeBatchLaunchStateSupervisor) LaunchStates(
	_ context.Context, ids []string,
) map[string]pkg.LaunchState {
	f.batchCalls++
	out := make(map[string]pkg.LaunchState, len(ids))
	for _, id := range ids {
		out[id] = f.states[id]
	}
	return out
}

type fakeLedgerLookup struct {
	rows map[string]*pkg.LedgerRow
	err  error
}

func (f *fakeLedgerLookup) Lookup(_ context.Context, id string) (*pkg.LedgerRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[id], nil
}

type fakeLaunchStateSupervisor struct {
	*fakeSupervisor
	states map[string]pkg.LaunchState
}

func (f *fakeLaunchStateSupervisor) LaunchState(_ context.Context, id string) pkg.LaunchState {
	return f.states[id]
}

var _ = Describe("ActivityBatch resume evidence", func() {
	type evidenceRow struct {
		SessionID string `json:"session_id"`
		Resume    *struct {
			Transcript struct {
				Status string     `json:"status"`
				Mtime  *time.Time `json:"mtime"`
			} `json:"transcript"`
			LocalProcess string `json:"local_process"`
			Origin       string `json:"origin"`
		} `json:"resume"`
	}

	post := func(extras handler.SessionExtras, body string) (int, []evidenceRow) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/1.0/activity", strings.NewReader(body))
		handler.ActivityBatch(extras).ServeHTTP(rec, req)
		var decoded struct {
			Activities []evidenceRow `json:"activities"`
		}
		if rec.Code == http.StatusOK {
			Expect(json.Unmarshal(rec.Body.Bytes(), &decoded)).To(Succeed())
		}
		return rec.Code, decoded.Activities
	}

	// base extras: no registry entries, no children, a readable empty process
	// table, no ledger, and a projects directory with no transcripts.
	base := func(projects string) handler.SessionExtras {
		return handler.SessionExtras{
			Registry:    &fakeSessionRegistry{},
			Transcripts: &fakeTranscripts{},
			PS:          &fakePsReader{table: pkg.PsTable{}},
			ProjectsDir: projects,
		}
	}

	writeTranscript := func(projects, dir, id string, mtime time.Time) {
		Expect(os.MkdirAll(filepath.Join(projects, dir), 0o750)).To(Succeed())
		path := filepath.Join(projects, dir, id+".jsonl")
		Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(Succeed())
		Expect(os.Chtimes(path, mtime, mtime)).To(Succeed())
	}

	It("omits resume evidence when the request does not opt in", func() {
		extras := base(GinkgoT().TempDir())

		code, rows := post(extras, `{"sessions":["s1"]}`)
		Expect(code).To(Equal(http.StatusOK))
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].Resume).To(BeNil())

		rec := httptest.NewRecorder()
		handler.ActivityBatch(extras).ServeHTTP(
			rec, httptest.NewRequest(http.MethodGet, "/api/1.0/activity?session=s1", nil),
		)
		Expect(rec.Body.String()).NotTo(ContainSubstring(`"resume"`))
	})

	It("answers a found transcript with its mtime", func() {
		projects := GinkgoT().TempDir()
		mtime := time.Now().Add(-time.Hour).Truncate(time.Second)
		writeTranscript(projects, "-vault", evidenceID, mtime)

		code, rows := post(base(projects),
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(code).To(Equal(http.StatusOK))
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].Resume).NotTo(BeNil())
		Expect(rows[0].Resume.Transcript.Status).To(Equal("found"))
		Expect(rows[0].Resume.Transcript.Mtime).NotTo(BeNil())
		Expect(rows[0].Resume.Transcript.Mtime.Equal(mtime)).To(BeTrue())
	})

	It("answers missing only when the scan completed with no match", func() {
		projects := GinkgoT().TempDir()
		Expect(os.MkdirAll(filepath.Join(projects, "-vault"), 0o750)).To(Succeed())

		code, rows := post(base(projects),
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(code).To(Equal(http.StatusOK))
		Expect(rows[0].Resume.Transcript.Status).To(Equal("missing"))
		Expect(rows[0].Resume.Transcript.Mtime).To(BeNil())
	})

	It("answers ambiguous when two project directories hold the id", func() {
		projects := GinkgoT().TempDir()
		now := time.Now().Truncate(time.Second)
		writeTranscript(projects, "-one", evidenceID, now)
		writeTranscript(projects, "-two", evidenceID, now)

		_, rows := post(base(projects),
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.Transcript.Status).To(Equal("ambiguous"))
	})

	It("answers unknown when the projects directory cannot be read", func() {
		missing := filepath.Join(GinkgoT().TempDir(), "does-not-exist")

		_, rows := post(base(missing),
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.Transcript.Status).To(Equal("unknown"))
	})

	It("answers local_process live for a live registry entry", func() {
		extras := base(GinkgoT().TempDir())
		extras.Registry = &fakeSessionRegistry{
			entries: []pkg.RegistryEntry{{SessionID: evidenceID, PID: 42}},
		}

		_, rows := post(extras,
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.LocalProcess).To(Equal("live"))
	})

	It("answers local_process live for a process-table holder", func() {
		extras := base(GinkgoT().TempDir())
		extras.PS = &fakePsReader{table: pkg.PsTable{
			{"123", "claude --resume " + evidenceID},
		}}

		_, rows := post(extras,
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.LocalProcess).To(Equal("live"))
	})

	It("answers local_process starting when a resume is in flight or held", func() {
		for _, state := range []pkg.LaunchState{pkg.LaunchStateStarting, pkg.LaunchStateHeld} {
			extras := base(GinkgoT().TempDir())
			extras.Supervisor = &fakeLaunchStateSupervisor{
				fakeSupervisor: &fakeSupervisor{},
				states:         map[string]pkg.LaunchState{evidenceID: state},
			}

			_, rows := post(extras,
				`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
			Expect(rows[0].Resume.LocalProcess).To(Equal("starting"))
		}
	})

	It("answers local_process absent when every source answered and none reports the session", func() {
		_, rows := post(base(GinkgoT().TempDir()),
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.LocalProcess).To(Equal("absent"))
	})

	It("answers local_process unknown when the process table cannot be read", func() {
		extras := base(GinkgoT().TempDir())
		extras.PS = &fakePsReader{err: errors.New("ps failed")}

		_, rows := post(extras,
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.LocalProcess).To(Equal("unknown"))
	})

	It("answers local_process live over unknown when a live source proves the session alive", func() {
		extras := base(GinkgoT().TempDir())
		extras.PS = &fakePsReader{err: errors.New("ps failed")}
		extras.Registry = &fakeSessionRegistry{
			entries: []pkg.RegistryEntry{{SessionID: evidenceID, PID: 42}},
		}

		_, rows := post(extras,
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.LocalProcess).To(Equal("live"))
	})

	It("answers origin from the spawn ledger location", func() {
		extras := base(GinkgoT().TempDir())
		extras.Ledger = &fakeLedgerLookup{rows: map[string]*pkg.LedgerRow{
			evidenceID: {SessionID: evidenceID, Location: "pod"},
		}}

		_, rows := post(extras,
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.Origin).To(Equal("pod"))

		extras.Ledger = &fakeLedgerLookup{rows: map[string]*pkg.LedgerRow{
			evidenceID: {SessionID: evidenceID, Location: "local"},
		}}
		_, rows = post(extras,
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.Origin).To(Equal("local"))
	})

	It("answers origin local from this host's own record when the ledger has no row", func() {
		extras := base(GinkgoT().TempDir())
		extras.Registry = &fakeSessionRegistry{
			entries: []pkg.RegistryEntry{{SessionID: evidenceID, PID: 42}},
		}

		_, rows := post(extras,
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.Origin).To(Equal("local"))
	})

	It("answers origin unknown when neither the ledger nor a local record names the session", func() {
		extras := base(GinkgoT().TempDir())
		extras.Ledger = &fakeLedgerLookup{rows: map[string]*pkg.LedgerRow{}}

		_, rows := post(extras,
			`{"sessions":["`+evidenceID+`"],"include_resume_evidence":true}`)
		Expect(rows[0].Resume.Origin).To(Equal("unknown"))
	})

	It("shares one transcript scan and one process-table read across requests", func() {
		projects := GinkgoT().TempDir()
		Expect(os.MkdirAll(filepath.Join(projects, "-vault"), 0o750)).To(Succeed())
		lister := &countingTranscriptLister{inner: pkg.NewTranscriptLister()}
		ps := &fakePsReader{table: pkg.PsTable{}}
		extras := base(projects)
		extras.TranscriptLister = lister
		extras.PS = ps
		handler := handler.ActivityBatch(extras)

		for _, id := range []string{"11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(
				http.MethodPost, "/api/1.0/activity",
				strings.NewReader(`{"sessions":["`+id+`"],"include_resume_evidence":true}`),
			))
			Expect(rec.Code).To(Equal(http.StatusOK))
		}

		Expect(lister.dirs).To(Equal(1), "one transcript scan answers both single-id requests")
		Expect(ps.calls).To(Equal(1), "one ps read answers both single-id requests")
	})

	It("uses the batched launch-state inspector once per request", func() {
		extras := base(GinkgoT().TempDir())
		supervisor := &fakeBatchLaunchStateSupervisor{
			fakeSupervisor: &fakeSupervisor{},
			states: map[string]pkg.LaunchState{
				evidenceID:      pkg.LaunchStateStarting,
				"other-session": pkg.LaunchStateHeld,
			},
		}
		extras.Supervisor = supervisor

		_, rows := post(extras,
			`{"sessions":["`+evidenceID+`","other-session"],"include_resume_evidence":true}`)
		Expect(rows).To(HaveLen(2))
		Expect(rows[0].Resume.LocalProcess).To(Equal("starting"))
		Expect(rows[1].Resume.LocalProcess).To(Equal("starting"))
		Expect(supervisor.batchCalls).To(Equal(1))
		Expect(supervisor.perIDCalls).To(Equal(0))
	})
})

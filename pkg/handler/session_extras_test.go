// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

// fakeSessionRegistry is the read half of a registry, plus the optional
// location half the activity route type-asserts.
type fakeSessionRegistry struct {
	entries  []pkg.RegistryEntry
	cwd      *string
	location string
	err      error
}

func (f *fakeSessionRegistry) Status(context.Context, string) (*string, error) { return nil, f.err }

func (f *fakeSessionRegistry) Cwd(context.Context, string) (*string, error) { return f.cwd, f.err }

func (f *fakeSessionRegistry) Live(context.Context) ([]pkg.RegistryEntry, error) {
	return f.entries, f.err
}

func (f *fakeSessionRegistry) Entries(context.Context) ([]pkg.RegistryEntry, error) {
	return f.entries, f.err
}

func (f *fakeSessionRegistry) Named(context.Context, string) ([]string, error) {
	return nil, f.err
}

func (f *fakeSessionRegistry) NamesForSession(context.Context, string) ([]string, error) {
	return nil, f.err
}

func (f *fakeSessionRegistry) Location(context.Context, string) (string, error) {
	return f.location, f.err
}

// fakeTranscripts is the transcript reader plus the optional mtime half.
type fakeTranscripts struct {
	mtime *time.Time
	err   error
}

func (f *fakeTranscripts) State(context.Context, string, *string) (*pkg.TranscriptState, error) {
	return nil, f.err
}

func (f *fakeTranscripts) Mtime(context.Context, string, *string) (*time.Time, error) {
	return f.mtime, f.err
}

func (f *fakeTranscripts) Answered(context.Context, string, *string, string) (bool, error) {
	return false, f.err
}

// fakeChildTable is the child table with a cwd, used to prove the activity
// route falls back to it when the registry does not list the session.
type fakeChildTable struct {
	*fakeSupervisor
	cwd string
}

func (f *fakeChildTable) Get(_ context.Context, id string) (*pkg.Session, error) {
	return &pkg.Session{ID: id, Cwd: f.cwd}, nil
}

// fakeJoiner resolves a pid to a pane.
type fakeJoiner struct {
	panes map[int]string
	err   error
}

func (f *fakeJoiner) PanesForPIDs(context.Context, []int) (map[int]string, error) {
	return f.panes, f.err
}

// fakeTabs records the panes a jump activated.
type fakeTabs struct {
	activated []string
	err       error
}

func (f *fakeTabs) Spawn(context.Context, pkg.TabSpawnOptions) (string, error) { return "", nil }

func (f *fakeTabs) Activate(_ context.Context, paneID string) error {
	f.activated = append(f.activated, paneID)
	return f.err
}

func (f *fakeTabs) SendText(context.Context, string, string) error { return nil }

func (f *fakeTabs) Text(context.Context, string) (string, error) { return "", nil }

// fakeOtherTerminal answers a focus outside WezTerm and counts the asks.
type fakeOtherTerminal struct {
	focused *pkg.OtherTerminalFocus
	err     error
	pids    []int
}

func (f *fakeOtherTerminal) Focus(_ context.Context, pid int) (*pkg.OtherTerminalFocus, error) {
	f.pids = append(f.pids, pid)
	return f.focused, f.err
}

var _ = Describe("session extras routes", func() {
	const sessionID = "sess-1"

	serve := func(
		extras handler.SessionExtras,
		method string,
		path string,
	) *httptest.ResponseRecorder {
		srv := handler.Session(nil, nil, pkg.NewSessionLocks(), extras)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/1.0/sessions/"+sessionID+"/"+path, nil)
		srv.ServeHTTP(rec, req)
		return rec
	}

	Describe("activity", func() {
		It("reports the transcript mtime and registry location", func() {
			dir := GinkgoT().TempDir()
			regPath := filepath.Join(dir, "1.json")
			Expect(os.WriteFile(regPath, []byte("{}"), 0o600)).To(Succeed())
			regInfo, err := os.Stat(regPath)
			Expect(err).NotTo(HaveOccurred())

			mtime := time.Now().Add(time.Minute).Truncate(time.Second)
			rec := serve(handler.SessionExtras{
				Registry: &fakeSessionRegistry{
					entries:  []pkg.RegistryEntry{{PID: 1, SessionID: sessionID}},
					location: regPath,
				},
				Transcripts: &fakeTranscripts{mtime: &mtime},
			}, http.MethodGet, "activity")

			Expect(rec.Code).To(Equal(http.StatusOK))
			var body struct {
				SessionID        string     `json:"session_id"`
				TranscriptMtime  *time.Time `json:"transcript_mtime"`
				RegistryLocation string     `json:"registry_location"`
				LastActivity     *time.Time `json:"last_activity"`
			}
			Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
			Expect(body.SessionID).To(Equal(sessionID))
			Expect(body.RegistryLocation).To(Equal(regPath))
			Expect(body.TranscriptMtime).NotTo(BeNil())
			Expect(body.TranscriptMtime.Equal(mtime)).To(BeTrue())
			// last_activity is the later of the transcript and the registry file.
			Expect(body.LastActivity).NotTo(BeNil())
			Expect(body.LastActivity.Equal(mtime)).To(BeTrue(),
				"transcript mtime (%s) should be later than the registry file (%s)",
				mtime, regInfo.ModTime())
		})

		It("falls back to the child table cwd when the registry does not list it", func() {
			rec := serve(handler.SessionExtras{
				Registry:    &fakeSessionRegistry{},
				Supervisor:  &fakeChildTable{fakeSupervisor: &fakeSupervisor{}, cwd: "/tmp/work"},
				Transcripts: &fakeTranscripts{},
			}, http.MethodGet, "activity")
			Expect(rec.Code).To(Equal(http.StatusOK))
		})

		It("returns 404 for an unknown session", func() {
			rec := serve(handler.SessionExtras{
				Registry:    &fakeSessionRegistry{},
				Transcripts: &fakeTranscripts{},
			}, http.MethodGet, "activity")
			Expect(rec.Code).To(Equal(http.StatusNotFound))
		})
	})

	Describe("pane", func() {
		It("returns the pane id for a live session", func() {
			rec := serve(handler.SessionExtras{
				Registry: &fakeSessionRegistry{
					entries: []pkg.RegistryEntry{{PID: 42, SessionID: sessionID, Name: "tab"}},
				},
				Joiner: &fakeJoiner{panes: map[int]string{42: "99"}},
			}, http.MethodGet, "pane")

			Expect(rec.Code).To(Equal(http.StatusOK))
			var body struct {
				PaneID  string `json:"pane_id"`
				TabName string `json:"tab_name"`
			}
			Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
			Expect(body.PaneID).To(Equal("99"))
			Expect(body.TabName).To(Equal("tab"))
		})

		It("returns 404 when the session has no pane", func() {
			rec := serve(handler.SessionExtras{
				Registry: &fakeSessionRegistry{
					entries: []pkg.RegistryEntry{{PID: 42, SessionID: sessionID}},
				},
				Joiner: &fakeJoiner{panes: map[int]string{}},
			}, http.MethodGet, "pane")
			Expect(rec.Code).To(Equal(http.StatusNotFound))
			Expect(rec.Body.String()).To(ContainSubstring("no-pane"))
		})
	})

	Describe("jump", func() {
		It("activates the resolved pane", func() {
			tabs := &fakeTabs{}
			rec := serve(handler.SessionExtras{
				Registry: &fakeSessionRegistry{
					entries: []pkg.RegistryEntry{{PID: 42, SessionID: sessionID}},
				},
				Joiner: &fakeJoiner{panes: map[int]string{42: "99"}},
				Tabs:   tabs,
			}, http.MethodPost, "jump")

			Expect(rec.Code).To(Equal(http.StatusOK))
			var body struct {
				Activated bool `json:"activated"`
			}
			Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
			Expect(body.Activated).To(BeTrue())
			Expect(tabs.activated).To(Equal([]string{"99"}))
		})

		It("rejects a non-POST", func() {
			rec := serve(handler.SessionExtras{
				Registry: &fakeSessionRegistry{},
				Joiner:   &fakeJoiner{},
				Tabs:     &fakeTabs{},
			}, http.MethodGet, "jump")
			Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		})

		It("returns 502 when activation fails", func() {
			rec := serve(handler.SessionExtras{
				Registry: &fakeSessionRegistry{
					entries: []pkg.RegistryEntry{{PID: 42, SessionID: sessionID}},
				},
				Joiner: &fakeJoiner{panes: map[int]string{42: "99"}},
				Tabs:   &fakeTabs{err: os.ErrPermission},
			}, http.MethodPost, "jump")
			Expect(rec.Code).To(Equal(http.StatusBadGateway))
			Expect(rec.Body.String()).To(ContainSubstring("jump-failed"))
		})

		jumpOther := func(panes map[int]string, other *fakeOtherTerminal) *httptest.ResponseRecorder {
			return serve(handler.SessionExtras{
				Registry: &fakeSessionRegistry{
					entries: []pkg.RegistryEntry{{PID: 42, SessionID: sessionID}},
				},
				Joiner:        &fakeJoiner{panes: panes},
				Tabs:          &fakeTabs{},
				OtherTerminal: other,
			}, http.MethodPost, "jump")
		}

		It("focuses another terminal when no WezTerm pane shows the session", func() {
			other := &fakeOtherTerminal{
				focused: &pkg.OtherTerminalFocus{Terminal: "ghostty", TTY: "/dev/ttys007"},
			}
			rec := jumpOther(nil, other)
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(rec.Body.String()).To(MatchJSON(`{"session_id":"sess-1","pane_id":"",` +
				`"activated":true,"terminal":"ghostty","tty":"/dev/ttys007"}`))
			Expect(other.pids).To(Equal([]int{42}))
		})

		It("never asks another terminal when a WezTerm pane shows the session", func() {
			other := &fakeOtherTerminal{}
			Expect(jumpOther(map[int]string{42: "99"}, other).Code).To(Equal(http.StatusOK))
			Expect(other.pids).To(BeEmpty())
		})

		It("keeps the no-pane answer when no terminal shows the session", func() {
			rec := jumpOther(nil, &fakeOtherTerminal{})
			Expect(rec.Code).To(Equal(http.StatusNotFound))
			Expect(rec.Body.String()).To(ContainSubstring("no-pane"))
		})

		It("returns 502 when the other terminal could not be asked", func() {
			rec := jumpOther(nil, &fakeOtherTerminal{err: os.ErrPermission})
			Expect(rec.Code).To(Equal(http.StatusBadGateway))
			Expect(rec.Body.String()).To(ContainSubstring("jump-failed"))
		})
	})
})

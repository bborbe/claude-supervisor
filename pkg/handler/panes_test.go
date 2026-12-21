// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/bborbe/errors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

// stubPaneDriver records the calls the pane routes make and returns fixed results.
type stubPaneDriver struct {
	panes       []pkg.PaneRecord
	listErr     error
	activate    error
	activateTab error
	kill        error
	typeText    error
	readText    string
	readErr     error

	activatedID    int
	activatedTabID int
	killedID       int
	typedID        int
	typedText      string
	readEscapes    bool
	readScrollback int
	listCalls      int

	dtachSocket   string
	dtachText     string
	dtachSendErr  error
	dtachReadText string
	dtachReadErr  error
}

func (s *stubPaneDriver) List(context.Context) ([]pkg.PaneRecord, error) {
	s.listCalls++
	return s.panes, s.listErr
}

func (s *stubPaneDriver) Activate(_ context.Context, paneID int) error {
	s.activatedID = paneID
	return s.activate
}

func (s *stubPaneDriver) ActivateTab(_ context.Context, tabID int) error {
	s.activatedTabID = tabID
	return s.activateTab
}

func (s *stubPaneDriver) Kill(_ context.Context, paneID int) error {
	s.killedID = paneID
	return s.kill
}

func (s *stubPaneDriver) TypeText(_ context.Context, paneID int, text string) error {
	s.typedID = paneID
	s.typedText = text
	return s.typeText
}

func (s *stubPaneDriver) ReadText(_ context.Context, _ int, escapes bool, scrollback int) (string, error) {
	s.readEscapes = escapes
	s.readScrollback = scrollback
	return s.readText, s.readErr
}

func (s *stubPaneDriver) DtachSend(_ context.Context, socket, text string) error {
	s.dtachSocket = socket
	s.dtachText = text
	return s.dtachSendErr
}

func (s *stubPaneDriver) DtachReadText(_ context.Context, socket string) (string, error) {
	s.dtachSocket = socket
	return s.dtachReadText, s.dtachReadErr
}

func servePanes(driver pkg.PaneDriver, method, target string, body string) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	rec := httptest.NewRecorder()
	handler.Panes(driver).ServeHTTP(rec, req)
	return rec
}

func servePane(driver pkg.PaneDriver, method, target string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.Pane(driver).ServeHTTP(rec, req)
	return rec
}

func serveTab(driver pkg.PaneDriver, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(""))
	rec := httptest.NewRecorder()
	handler.Tab(driver).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("Panes", func() {
	It("lists the panes", func() {
		driver := &stubPaneDriver{panes: []pkg.PaneRecord{
			{WindowID: 3, TabID: 7, IsActive: true, PaneID: 11, Title: "t", TTYName: "/dev/ttys008"},
		}}
		rec := servePanes(driver, http.MethodGet, "/api/1.0/panes", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"pane_id":11`))
		Expect(rec.Body.String()).To(ContainSubstring(`"window_id":3`))
		Expect(rec.Body.String()).To(ContainSubstring(`"tab_id":7`))
	})

	It("returns an empty list, not null, when there are no panes", func() {
		driver := &stubPaneDriver{panes: nil}
		rec := servePanes(driver, http.MethodGet, "/api/1.0/panes", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"panes":[]`))
	})

	It("reuses one listing for a burst of requests", func() {
		driver := &stubPaneDriver{panes: []pkg.PaneRecord{{PaneID: 11, TTYName: "/dev/ttys008"}}}
		panesHandler := handler.Panes(driver)
		for range 3 {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/1.0/panes", nil)
			panesHandler.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusOK))
		}
		Expect(driver.listCalls).To(Equal(1))
	})

	It("reports a failed listing as 500, never as an empty fleet", func() {
		driver := &stubPaneDriver{listErr: errors.New(context.Background(), "mux wedged")}
		rec := servePanes(driver, http.MethodGet, "/api/1.0/panes", "")
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})

	It("refuses a non-GET on the collection", func() {
		rec := servePanes(&stubPaneDriver{}, http.MethodPost, "/api/1.0/panes", "")
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})
})

var _ = Describe("Pane", func() {
	It("activates the named pane", func() {
		driver := &stubPaneDriver{}
		rec := servePane(driver, http.MethodPost, "/api/1.0/panes/5/activate", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(driver.activatedID).To(Equal(5))
	})

	It("maps a stale pane id to 404", func() {
		driver := &stubPaneDriver{activate: errors.Wrapf(
			context.Background(), pkg.ErrPaneNotFound, "pane 9 is not live")}
		rec := servePane(driver, http.MethodPost, "/api/1.0/panes/9/activate", "")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})

	It("kills the named pane", func() {
		driver := &stubPaneDriver{}
		rec := servePane(driver, http.MethodPost, "/api/1.0/panes/5/kill", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(driver.killedID).To(Equal(5))
		Expect(rec.Body.String()).To(ContainSubstring(`"status":"killed"`))
	})

	It("maps a kill of a stale pane id to 404", func() {
		driver := &stubPaneDriver{kill: errors.Wrapf(
			context.Background(), pkg.ErrPaneNotFound, "pane 9 is not live")}
		rec := servePane(driver, http.MethodPost, "/api/1.0/panes/9/kill", "")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})

	It("refuses a non-POST on kill", func() {
		rec := servePane(&stubPaneDriver{}, http.MethodGet, "/api/1.0/panes/5/kill", "")
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	It("reads pane text and forwards the escapes flag", func() {
		driver := &stubPaneDriver{readText: "hello"}
		rec := servePane(driver, http.MethodGet, "/api/1.0/panes/5/text?escapes=1", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(driver.readEscapes).To(BeTrue())
		Expect(driver.readScrollback).To(Equal(0))
		Expect(rec.Body.String()).To(ContainSubstring(`"text":"hello"`))
	})

	It("forwards the scrollback parameter to the driver", func() {
		driver := &stubPaneDriver{readText: "scrollback text"}
		rec := servePane(driver, http.MethodGet, "/api/1.0/panes/5/text?scrollback=200", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(driver.readScrollback).To(Equal(200))
		Expect(rec.Body.String()).To(ContainSubstring(`"text":"scrollback text"`))
	})

	It("refuses a non-integer or negative scrollback", func() {
		for _, raw := range []string{"abc", "-1"} {
			rec := servePane(&stubPaneDriver{}, http.MethodGet, "/api/1.0/panes/5/text?scrollback="+raw, "")
			Expect(rec.Code).To(Equal(http.StatusBadRequest))
		}
	})

	It("types text without submitting", func() {
		driver := &stubPaneDriver{}
		rec := servePane(driver, http.MethodPost, "/api/1.0/panes/5/text", `{"text":"answer"}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(driver.typedID).To(Equal(5))
		Expect(driver.typedText).To(Equal("answer"))
	})

	It("refuses a non-integer pane id", func() {
		rec := servePane(&stubPaneDriver{}, http.MethodPost, "/api/1.0/panes/abc/activate", "")
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("404s an unknown action", func() {
		rec := servePane(&stubPaneDriver{}, http.MethodPost, "/api/1.0/panes/5/explode", "")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})
})

var _ = Describe("Tab", func() {
	It("activates the named tab", func() {
		driver := &stubPaneDriver{}
		rec := serveTab(driver, http.MethodPost, "/api/1.0/tabs/7/activate")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(driver.activatedTabID).To(Equal(7))
		Expect(rec.Body.String()).To(ContainSubstring(`"status":"activated"`))
	})

	It("maps a stale tab id to 404", func() {
		driver := &stubPaneDriver{activateTab: errors.Wrapf(
			context.Background(), pkg.ErrPaneNotFound, "tab 9 is not live")}
		rec := serveTab(driver, http.MethodPost, "/api/1.0/tabs/9/activate")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})

	It("refuses a non-POST on activate", func() {
		rec := serveTab(&stubPaneDriver{}, http.MethodGet, "/api/1.0/tabs/7/activate")
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	It("refuses a non-integer tab id", func() {
		rec := serveTab(&stubPaneDriver{}, http.MethodPost, "/api/1.0/tabs/abc/activate")
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("404s an unknown tab action", func() {
		rec := serveTab(&stubPaneDriver{}, http.MethodPost, "/api/1.0/tabs/7/explode")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})

	It("404s a trailing path after the action", func() {
		rec := serveTab(&stubPaneDriver{}, http.MethodPost, "/api/1.0/tabs/7/activate/extra")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})
})

func serveDtach(driver pkg.PaneDriver, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.Dtach(driver).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("Dtach", func() {
	It("reads the dtach session text by socket", func() {
		driver := &stubPaneDriver{dtachReadText: "hello MARKER\n"}
		rec := serveDtach(driver, http.MethodGet,
			"/api/1.0/dtach/text?socket=%2Ftmp%2Fcc-detach-501%2Fcc-190.sock", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"text":"hello MARKER\n"`))
		Expect(driver.dtachSocket).To(Equal("/tmp/cc-detach-501/cc-190.sock"))
	})

	It("sends text into the dtach session by socket", func() {
		driver := &stubPaneDriver{}
		rec := serveDtach(driver, http.MethodPost, "/api/1.0/dtach/text",
			`{"socket":"/tmp/cc-detach-501/cc-190.sock","text":"MARKER"}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(driver.dtachSocket).To(Equal("/tmp/cc-detach-501/cc-190.sock"))
		Expect(driver.dtachText).To(Equal("MARKER"))
	})

	It("refuses a GET without a socket", func() {
		rec := serveDtach(&stubPaneDriver{}, http.MethodGet, "/api/1.0/dtach/text", "")
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("404s an unknown dtach action", func() {
		rec := serveDtach(&stubPaneDriver{}, http.MethodPost, "/api/1.0/dtach/explode", "")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
	})
})

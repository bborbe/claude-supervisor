// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/handler"
)

type fakeRunningSessions struct {
	mu   sync.Mutex
	name string
	err  error
}

func (f *fakeRunningSessions) set(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.name = name
}

func (f *fakeRunningSessions) List(context.Context) (*pkg.RunningSessionList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return &pkg.RunningSessionList{Sessions: []pkg.RunningSession{{ID: "s1", Name: f.name}}}, nil
}

var _ = Describe("session page", func() {
	get := func(h http.Handler, host, origin, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = host
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	page := func(files fstest.MapFS) *http.ServeMux {
		mux := http.NewServeMux()
		handler.RegisterSessionPage(mux, files)
		return mux
	}
	built := fstest.MapFS{
		"index.html":    {Data: []byte("<title>Claude Sessions</title>")},
		"assets/app.js": {Data: []byte("app")},
	}

	It("serves the page and its assets, and keeps 404 for an unknown route", func() {
		mux := page(built)
		index := get(mux, "localhost:18090", "", "/")
		Expect(index.Code).To(Equal(http.StatusOK))
		Expect(index.Body.String()).To(ContainSubstring("Claude Sessions"))
		Expect(index.Header().Get("Content-Security-Policy")).To(ContainSubstring("frame-ancestors 'none'"))
		Expect(get(mux, "localhost:18090", "", "/assets/app.js").Body.String()).To(Equal("app"))
		Expect(get(mux, "localhost:18090", "", "/api/1.0/not-there").Code).To(Equal(http.StatusNotFound))
	})

	It("says so when the frontend was not built", func() {
		Expect(get(page(fstest.MapFS{}), "localhost", "", "/").Code).To(Equal(http.StatusServiceUnavailable))
	})

	It("answers the list to this machine only", func() {
		list := handler.RunningSessions(&fakeRunningSessions{name: "one"})
		Expect(get(list, "127.0.0.1:18090", "", "/").Body.String()).To(ContainSubstring(`"name":"one"`))
		Expect(get(list, "evil.example", "", "/").Code).To(Equal(http.StatusForbidden))
		Expect(get(list, "127.0.0.1", "https://evil.example", "/").Code).To(Equal(http.StatusForbidden))
		Expect(get(page(built), "evil.example", "", "/").Code).To(Equal(http.StatusForbidden))
		failing := handler.RunningSessions(&fakeRunningSessions{err: errors.New("boom")})
		Expect(get(failing, "127.0.0.1", "", "/").Code).To(Equal(http.StatusInternalServerError))
	})

	It("sends an event only when the list changed, and ends with the daemon", func() {
		stop, cancel := context.WithCancel(context.Background())
		defer cancel()
		sessions := &fakeRunningSessions{name: "one"}
		server := httptest.NewServer(handler.RunningSessionEvents(stop, sessions, 5*time.Millisecond))
		defer server.Close()
		resp, err := http.Get(server.URL)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = resp.Body.Close() }()
		lines := make(chan string, 1000)
		go func() {
			defer close(lines)
			scanner := bufio.NewScanner(resp.Body)
			for scanner.Scan() {
				lines <- scanner.Text()
			}
		}()
		events := func(quiet int) int {
			count := 0
			for line := range lines {
				if strings.HasPrefix(line, "event: sessions") {
					count++
				}
				if strings.HasPrefix(line, ": unchanged") {
					if quiet--; quiet == 0 {
						break
					}
				}
			}
			return count
		}
		Expect(events(5)).To(Equal(1))
		sessions.set("two")
		Expect(events(5)).To(Equal(1))
		cancel()
		Eventually(func() bool {
			select {
			case _, open := <-lines:
				return open
			default:
				return true
			}
		}, "2s", "1ms").Should(BeFalse())
	})
})

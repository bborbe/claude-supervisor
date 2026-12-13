// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// ⚠️ **This suite exists because the narrow DECODE was never a narrow READ.**
// LedgerIdentity was introduced to stop decoding fields the census does not
// count, and it did that — but IdentityRows still asked for the whole array, so
// the server kept sending all twenty-six fields and the caller kept reading them
// off the wire. Only the request URL proves the difference: a response-size
// assertion would pass on a build that never switched, because a decoded struct
// can be small while the body is 22 MB.
//
// The double fails on the whole-array request and compares the FULL URL,
// including its query string. A path-only match would accept the whole array —
// the projection rides the same path — and this spec would then pass on the very
// build it exists to reject.
var _ = ginkgo.Describe("ledger identity projection", func() {
	var server *httptest.Server
	var requests chan string

	ginkgo.BeforeEach(func() {
		requests = make(chan string, 4)
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests <- r.URL.RequestURI()
			if r.URL.Query().Get("fields") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(
				`[{"session_id":"aaaa","agent_id":"agent_1","role":"agent",` +
					`"mode":"headless","cwd":"/tmp","label":"one"}]`,
			))
		}))
	})

	ginkgo.AfterEach(func() {
		server.Close()
	})

	ginkgo.It("requests the projected URL rather than the whole array", func() {
		reader, ok := NewLedgerClient(server.URL, nil, libtime.NewCurrentDateTime()).
			(LedgerIdentityReader)
		gomega.Expect(ok).To(gomega.BeTrue())

		rows, err := reader.IdentityRows(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("aaaa"))
		gomega.Expect(rows[0].Mode).To(gomega.Equal("headless"))

		gomega.Expect(<-requests).To(gomega.Equal(LedgerIdentityPath))
	})

	ginkgo.It("keeps the six identity fields on the wire", func() {
		gomega.Expect(LedgerIdentityPath).To(gomega.HaveSuffix(
			"?fields=session_id,agent_id,role,mode,cwd,label",
		))
	})
})

// ⚠️ **SC2(a): freshness through the projection, not through the snapshot
// reader.** The census must count a row written AFTER its previous read. A
// snapshot-serving variant answers the same array twice and reads 1 on the
// second call, so this spec is RED on that shape and GREEN on the live client —
// which is the whole reason the census reads fresh rather than cached.
var _ = ginkgo.Describe("census freshness through the projection", func() {
	ginkgo.It("counts a row written after the previous read", func() {
		var mutex sync.Mutex
		rows := []string{`{"session_id":"w1","role":"agent","mode":"headless"}`}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mutex.Lock()
			defer mutex.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
		}))
		defer server.Close()

		client := NewLedgerClient(server.URL, nil, libtime.NewCurrentDateTime())
		caps := testCaps(client, &stubHeartbeats{}, "", ginkgo.GinkgoT().TempDir())
		caps.registry = &capsRegistry{live: []RegistryEntry{
			{SessionID: "w1"}, {SessionID: "w2"},
		}}

		first, err := caps.countWorkersByMode(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(first.Headless).To(gomega.Equal(1))

		mutex.Lock()
		rows = append(rows, `{"session_id":"w2","role":"agent","mode":"headless"}`)
		mutex.Unlock()

		second, err := caps.countWorkersByMode(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(second.Headless).To(gomega.Equal(2))
	})
})

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// ledgerClient.Post marks a flagged-tick row with an empty spawner as
// spawner_less, so the ownership check can tell "no spawner" from "spawner
// unknown". Every other row keeps the key absent.
var _ = ginkgo.Describe("ledgerClient.Post spawner_less", func() {
	var (
		ctx      context.Context
		server   *httptest.Server
		client   LedgerReader
		lastBody map[string]json.RawMessage
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		lastBody = nil
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(json.Unmarshal(body, &lastBody)).To(gomega.Succeed())
			w.WriteHeader(http.StatusOK)
		}))
		client = NewLedgerClient(server.URL, nil, libtime.NewCurrentDateTime())
	})

	ginkgo.AfterEach(func() {
		server.Close()
	})

	ginkgo.It("marks a flagged-tick row with an empty spawner as spawner_less", func() {
		err := client.Post(ctx, "", LedgerRow{
			SessionID:  "11111111-1111-4111-8111-111111111111",
			Mode:       SpawnModeHeadless,
			ModeSource: modeSourceFlaggedTick,
			Role:       "agent",
			SpawnedAt:  "2026-12-11T08:39:34Z",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(lastBody["spawner_session_id"])).To(gomega.Equal(`""`))
		gomega.Expect(string(lastBody["spawner_less"])).To(gomega.Equal(`true`))
	})

	ginkgo.It("does not mark an unknown-caller non-tick row as spawner_less", func() {
		err := client.Post(ctx, "", LedgerRow{
			SessionID:  "22222222-2222-4222-8222-222222222222",
			Mode:       SpawnModeHeadless,
			ModeSource: "default",
			Role:       "agent",
			SpawnedAt:  "2026-12-11T08:39:34Z",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(lastBody).NotTo(gomega.HaveKey("spawner_less"))
	})

	ginkgo.It("does not mark a row that carries a spawner", func() {
		err := client.Post(ctx, "33333333-3333-4333-8333-333333333333", LedgerRow{
			SessionID:  "44444444-4444-4444-8444-444444444444",
			Mode:       SpawnModeHeadless,
			ModeSource: modeSourceFlaggedTick,
			Role:       "agent",
			SpawnedAt:  "2026-12-11T08:39:34Z",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(lastBody).NotTo(gomega.HaveKey("spawner_less"))
	})
})

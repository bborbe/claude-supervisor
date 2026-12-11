// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("delivery", func() {
	report := func(body map[string]any) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(body)
		}))
	}

	ginkgo.It("returns a terminal status and its carrier", func() {
		server := report(map[string]any{"status": "delivered", "carrier": "claude-wrapper:board"})
		defer server.Close()
		status, carrier, reason := WaitForDelivery(context.Background(),
			Config{StoreURL: server.URL, Timeout: 3 * time.Second},
			"i1", "", 2*time.Second)
		gomega.Expect(status).To(gomega.Equal("delivered"))
		gomega.Expect(carrier).To(gomega.Equal("claude-wrapper:board"))
		gomega.Expect(reason).To(gomega.BeEmpty())
	})

	ginkgo.It("skips a report written before the answer, rather than reporting it as the outcome", func() {
		// The settle arm writes `held by tier-manager` while a manager-tier gate is OPEN.
		// Reading that straight after the answer would report this answer as held before any
		// carrier had a chance to deliver.
		server := report(map[string]any{
			"status": "held", "carrier": "tier-manager",
			"attempted_at": "2026-12-11T00:00:00Z"})
		defer server.Close()
		status, _, reason := WaitForDelivery(context.Background(),
			Config{StoreURL: server.URL, Timeout: 3 * time.Second},
			"i1", "2026-12-11T00:05:00Z", 300*time.Millisecond)
		gomega.Expect(status).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.Equal("only a pre-answer report so far"))
	})

	ginkgo.It("never reads an unreadable report as delivered", func() {
		server := report(map[string]any{"carrier": "x"})
		defer server.Close()
		status, _, reason := WaitForDelivery(context.Background(),
			Config{StoreURL: server.URL, Timeout: 3 * time.Second},
			"i1", "", 300*time.Millisecond)
		gomega.Expect(status).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.Equal("delivery report unreadable (no status field)"))
	})

	ginkgo.Describe("DeliveryWaitSeconds", func() {
		ginkgo.It("falls back to the default for a value that would become a bound", func() {
			// A NaN deadline makes the loop's comparison permanently false: the command would
			// hang instead of reporting.
			for _, raw := range []string{"", "nan", "inf", "-inf", "0", "-5", "abc"} {
				gomega.Expect(osSetenv("ATTENTION_DELIVERY_WAIT", raw)).
					To(gomega.Succeed(), raw)
				gomega.Expect(DeliveryWaitSeconds()).To(gomega.Equal(DefaultDeliveryWaitSeconds), raw)
			}
		})

		ginkgo.It("clamps an oversized wait to the ceiling", func() {
			gomega.Expect(osSetenv("ATTENTION_DELIVERY_WAIT", "100000")).To(gomega.Succeed())
			gomega.Expect(DeliveryWaitSeconds()).To(gomega.Equal(MaxDeliveryWaitSeconds))
		})

		ginkgo.It("honours a sane override", func() {
			gomega.Expect(osSetenv("ATTENTION_DELIVERY_WAIT", "12")).To(gomega.Succeed())
			gomega.Expect(DeliveryWaitSeconds()).To(gomega.Equal(12 * time.Second))
		})
	})
})

// osSetenv is os.Setenv, named locally so the suite reads as one intent.
func osSetenv(key, value string) error {
	if value == "" {
		return os.Unsetenv(key)
	}
	return os.Setenv(key, value)
}

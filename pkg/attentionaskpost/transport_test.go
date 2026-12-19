// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("IsStoreItemID", func() {
	ginkgo.It("accepts a 32-char lowercase hex id", func() {
		gomega.Expect(attentionaskpost.IsStoreItemID("0123456789abcdef0123456789abcdef")).To(gomega.BeTrue())
	})

	ginkgo.It("rejects wrong length, uppercase, or non-hex", func() {
		gomega.Expect(attentionaskpost.IsStoreItemID("abc")).To(gomega.BeFalse())
		gomega.Expect(attentionaskpost.IsStoreItemID("0123456789ABCDEF0123456789abcdef")).To(gomega.BeFalse())
		gomega.Expect(attentionaskpost.IsStoreItemID("0123456789abcdef0123456789abcdeg")).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("KeeperTag", func() {
	ginkgo.It("stamps a manager tier", func() {
		gomega.Expect(attentionaskpost.KeeperTag("goal", "abc123", "OK")).
			To(gomega.Equal("keeper=goal/abc123/OK tier=manager"))
	})

	ginkgo.It("defaults an empty tier/sid/loop and marks operator", func() {
		gomega.Expect(attentionaskpost.KeeperTag("", "", "")).
			To(gomega.Equal("keeper=unknown/-/- tier=operator"))
	})
})

var _ = ginkgo.Describe("Headers", func() {
	ginkgo.It("carries the bearer token when ATTENTION_STORE_TOKEN is set", func() {
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TOKEN", " tok ")
		headers := attentionaskpost.Headers(map[string]string{"Content-Type": "application/json"})
		gomega.Expect(headers["Authorization"]).To(gomega.Equal("Bearer tok"))
		gomega.Expect(headers["Content-Type"]).To(gomega.Equal("application/json"))
	})

	ginkgo.It("omits Authorization without a token", func() {
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TOKEN", "")
		headers := attentionaskpost.Headers(nil)
		gomega.Expect(headers).NotTo(gomega.HaveKey("Authorization"))
	})
})

var _ = ginkgo.Describe("Carriers", func() {
	ginkgo.It("writes and reads a carrier record atomically", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", dir)
		gomega.Expect(attentionaskpost.WriteCarrier("p1", attentionaskpost.AskedSuffix,
			map[string]any{"questions": map[string]any{}})).To(gomega.BeTrue())
		record := attentionaskpost.ReadCarrier("p1", attentionaskpost.AskedSuffix)
		gomega.Expect(record).NotTo(gomega.BeNil())
		gomega.Expect(record).To(gomega.HaveKey("questions"))
		gomega.Expect(attentionaskpost.CarrierPath("p1", attentionaskpost.AskedSuffix)).
			To(gomega.Equal(filepath.Join(dir, "p1.asked.json")))
	})

	ginkgo.It("returns nil for a missing or non-object carrier", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", dir)
		gomega.Expect(attentionaskpost.ReadCarrier("missing", attentionaskpost.AskedSuffix)).To(gomega.BeNil())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "p2.answer.json"), []byte("[1]"), 0o600)).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.ReadCarrier("p2", attentionaskpost.AnswerSuffix)).To(gomega.BeNil())
	})

	ginkgo.It("refuses an empty producer id", func() {
		gomega.Expect(attentionaskpost.WriteCarrier("", attentionaskpost.AskedSuffix, map[string]any{})).To(gomega.BeFalse())
		gomega.Expect(attentionaskpost.ReadCarrier("", attentionaskpost.AskedSuffix)).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("ReportTransportFailure", func() {
	ginkgo.It("names a timeout as a timeout and warns about unknown existence", func() {
		var buf bytes.Buffer
		rc := attentionaskpost.ReportTransportFailure(context.DeadlineExceeded, true,
			"http://store", 10, &buf)
		gomega.Expect(rc).To(gomega.Equal(1))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("did not answer within 10s (timed out"))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("existence is UNKNOWN"))
	})

	ginkgo.It("keeps the unreachable wording for a refused connection", func() {
		var buf bytes.Buffer
		rc := attentionaskpost.ReportTransportFailure(errors.New("connection refused"), false,
			"http://store", 10, &buf)
		gomega.Expect(rc).To(gomega.Equal(1))
		gomega.Expect(buf.String()).To(gomega.Equal("FAILED: attention store unreachable at http://store (connection refused)\n"))
	})
})

var _ = ginkgo.Describe("DeliverToManagerWith", func() {
	ginkgo.It("maps exit codes to verdicts and builds the message", func() {
		var gotSession, gotText string
		deliver := func(_ context.Context, sid, text string) int {
			gotSession, gotText = sid, text
			return 0
		}
		verdict := attentionaskpost.DeliverToManagerWith(context.Background(), deliver,
			"sid-1", "payload", "reason", "tag", "worker-1", "dedup-1")
		gomega.Expect(verdict).To(gomega.Equal("delivered"))
		gomega.Expect(gotSession).To(gomega.Equal("sid-1"))
		gomega.Expect(gotText).To(gomega.ContainSubstring("[manager-first] reason: payload (tag)"))
		gomega.Expect(gotText).To(gomega.ContainSubstring("worker=worker-1 dedup=dedup-1"))
		gomega.Expect(gotText).To(gomega.ContainSubstring("attention-ask decline --worker worker-1"))
	})

	ginkgo.It("maps exit 2 to unknown and others to refused", func() {
		unknown := func(context.Context, string, string) int { return 2 }
		refused := func(context.Context, string, string) int { return 1 }
		gomega.Expect(attentionaskpost.DeliverToManagerWith(context.Background(), unknown,
			"sid", "p", "r", "", "", "")).To(gomega.Equal("unknown"))
		gomega.Expect(attentionaskpost.DeliverToManagerWith(context.Background(), refused,
			"sid", "p", "r", "", "", "")).To(gomega.Equal("refused"))
	})
})

var _ = ginkgo.Describe("RefuseAndRoute", func() {
	ginkgo.It("stamps asked-at only after a delivered refusal", func() {
		var buf bytes.Buffer
		recorded := false
		deliver := func(context.Context, string, string) int { return 0 }
		rc, refused := attentionaskpost.RefuseAndRoute(context.Background(), deliver,
			func() string { return "" },
			func(string, string, string, int) { recorded = true },
			"worker-1", "dedup-1", "reason", "sid-1", 900, "payload", "", &buf)
		gomega.Expect(refused).To(gomega.BeTrue())
		gomega.Expect(rc).To(gomega.Equal(2))
		gomega.Expect(recorded).To(gomega.BeTrue())
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("REFUSED: reason — the question was delivered"))
	})

	ginkgo.It("falls back to posting the card when no delivery succeeds", func() {
		var buf bytes.Buffer
		recorded := false
		var addresses []string
		deliver := func(_ context.Context, sid, _ string) int {
			addresses = append(addresses, sid)
			return 1
		}
		rc, refused := attentionaskpost.RefuseAndRoute(context.Background(), deliver,
			func() string { return "fleet-sid" },
			func(string, string, string, int) { recorded = true },
			"worker-1", "dedup-1", "reason", "", 900, "payload", "", &buf)
		gomega.Expect(refused).To(gomega.BeFalse())
		gomega.Expect(rc).To(gomega.Equal(0))
		gomega.Expect(recorded).To(gomega.BeFalse())
		gomega.Expect(addresses).To(gomega.Equal([]string{"fleet-sid"}))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("WARNING: refused (reason) but no manager accepted delivery"))
	})
})

var _ = ginkgo.Describe("CABundleCandidates", func() {
	ginkgo.It("orders SSL_CERT_FILE, certifi, then platform paths", func() {
		got := attentionaskpost.CABundleCandidates("/env.pem", "/certifi.pem")
		gomega.Expect(got[:2]).To(gomega.Equal([]string{"/env.pem", "/certifi.pem"}))
		gomega.Expect(got[2:]).To(gomega.Equal(attentionaskpost.CABundlePaths))
		gomega.Expect(attentionaskpost.CABundleCandidates("", "")).To(gomega.Equal(attentionaskpost.CABundlePaths))
	})
})

var _ = ginkgo.Describe("transport parity fixtures", func() {
	ginkgo.It("replays every captured slice-3 case", func() {
		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "attentionaskpost", "transport", "fixtures.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		}
		gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
		byName := map[string]any{}
		for _, c := range cases {
			byName[c.Name] = c.Value
		}
		gomega.Expect(attentionaskpost.IsStoreItemID("0123456789abcdef0123456789abcdef")).
			To(gomega.Equal(byName["store-item-id-valid"]))
		gomega.Expect(attentionaskpost.IsStoreItemID("abc")).To(gomega.Equal(byName["store-item-id-short"]))
		gomega.Expect(attentionaskpost.KeeperTag("goal", "abc123", "OK")).To(gomega.Equal(byName["keeper-tag-manager"]))
		gomega.Expect(attentionaskpost.KeeperTag("", "", "")).To(gomega.Equal(byName["keeper-tag-operator"]))
		gomega.Expect(attentionaskpost.TruncatedRef("owner:abc123")).To(gomega.Equal(byName["truncated-ref-hex-short"]))
		gomega.Expect(attentionaskpost.TruncatedRef("owner:0123456789abcdef0123456789abcdef")).To(gomega.BeEmpty())
		gomega.Expect(byName["truncated-ref-dashless-uuid"]).To(gomega.BeNil())

		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TOKEN", "")
		noToken := attentionaskpost.Headers(map[string]string{})
		gomega.Expect(noToken).To(gomega.HaveLen(len(byName["headers-no-token"].(map[string]any))))
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TOKEN", "tok")
		withToken := attentionaskpost.Headers(map[string]string{"Content-Type": "application/json"})
		wantToken := byName["headers-with-token"].(map[string]any)
		gomega.Expect(withToken["Authorization"]).To(gomega.Equal(wantToken["Authorization"]))
		gomega.Expect(withToken["Content-Type"]).To(gomega.Equal(wantToken["Content-Type"]))

		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", dir)
		roundtrip, ok := byName["carrier-roundtrip"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(attentionaskpost.WriteCarrier("p1", attentionaskpost.AskedSuffix,
			map[string]any{"questions": map[string]any{}})).To(gomega.Equal(roundtrip["written"]))
		gomega.Expect(attentionaskpost.ReadCarrier("p1", attentionaskpost.AskedSuffix)).
			To(gomega.Equal(roundtrip["read"]))
		gomega.Expect(byName["carrier-missing"]).To(gomega.BeNil())
		gomega.Expect(attentionaskpost.ReadCarrier("missing", attentionaskpost.AskedSuffix)).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("StoreURL and StoreTimeoutSeconds", func() {
	ginkgo.It("defaults and strips a trailing slash", func() {
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", "")
		gomega.Expect(attentionaskpost.StoreURL()).To(gomega.Equal("http://localhost:18080"))
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", "https://store.example/")
		gomega.Expect(attentionaskpost.StoreURL()).To(gomega.Equal("https://store.example"))
	})

	ginkgo.It("parses the timeout and errors on a malformed value", func() {
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TIMEOUT", "")
		value, err := attentionaskpost.StoreTimeoutSeconds(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(value).To(gomega.Equal(10.0))
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TIMEOUT", "2.5")
		value, err = attentionaskpost.StoreTimeoutSeconds(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(value).To(gomega.Equal(2.5))
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TIMEOUT", "10s")
		_, err = attentionaskpost.StoreTimeoutSeconds(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

type timeoutNetErr struct{}

func (timeoutNetErr) Error() string   { return "i/o timeout" }
func (timeoutNetErr) Timeout() bool   { return true }
func (timeoutNetErr) Temporary() bool { return true }

var _ = ginkgo.Describe("IsTimeoutError", func() {
	ginkgo.It("recognises a net.Error timeout and rejects a plain error", func() {
		gomega.Expect(attentionaskpost.IsTimeoutError(timeoutNetErr{})).To(gomega.BeTrue())
		gomega.Expect(attentionaskpost.IsTimeoutError(errors.New("refused"))).To(gomega.BeFalse())
	})
})

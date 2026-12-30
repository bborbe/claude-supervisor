// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("HTTPOperatorCardChecker", func() {
	ctx := context.Background()
	row := OpenRow{
		Kind: OpenKindTopic, Vault: "private-personal",
		Name: "Development Pipeline Throughput",
	}

	card := func(body string) OperatorCardChecker {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		ginkgo.DeferCleanup(server.Close)
		return NewHTTPOperatorCardChecker(server.URL, nil)
	}

	const boardAnswer = `{"payload":"open this row?","context":"",` +
		`"answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered","answered_by":"attention-board",` +
		`"answer":{"kind":"option","value":"yes","answerer":"operator"},` +
		`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh) Chrome/159.0","remote_addr":"127.0.0.1:51848","automation":false},` +
		`"subject":{"kind":"topic","vault":"private-personal","name":"Development Pipeline Throughput"}}`

	ginkgo.It("accepts an operator board answer for the exact row", func() {
		ok, err := card(boardAnswer).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
	})

	ginkgo.It("accepts an operator arm with an exact obsidian link", func() {
		body := `{"payload":"pick","context":"Task: [Development Pipeline Throughput](obsidian://open?vault=private-personal&file=23%20Topics%2FDevelopment%20Pipeline%20Throughput)",` +
			`"answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered","answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
			`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:51848","automation":false}}`
		ok, err := card(body).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
	})

	ginkgo.It("refuses a manager answerer", func() {
		body := `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
			`"answered_by":"operator","answer":{"kind":"option","value":"yes","answerer":"manager"},` +
			`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:51848","automation":false}}`
		ok, err := card(body).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a CLI answer with a declared operator arm", func() {
		body := `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
			`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
			`"answered_client":{"user_agent":"curl/8.7.1","remote_addr":"127.0.0.1:51848","automation":false}}`
		ok, err := card(body).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an answer resolved by a session id", func() {
		body := `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
			`"answered_by":"operator","resolved_by":"11111111-1111-1111-1111-111111111111",` +
			`"answer":{"kind":"option","value":"yes"},` +
			`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:51848","automation":false}}`
		ok, err := card(body).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an automation client, a non-loopback client and a missing client", func() {
		for _, client := range []string{
			`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":true}`,
			`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"10.0.0.5:1","automation":false}`,
			`"answered_client":null`,
		} {
			body := `{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` + client + `}`
			ok, err := card(body).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(ok).To(gomega.BeFalse(), client)
		}
	})

	ginkgo.It("refuses a card for a longer-named row", func() {
		bodies := []string{
			`{"payload":"pick","context":"private-personal/topic/Development Pipeline Throughput Planning",` +
				`"answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered","answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered","answered_by":"operator",` +
				`"answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false},` +
				`"subject":{"kind":"topic","vault":"private-personal","name":"Development Pipeline Throughput Planning"}}`,
			`{"payload":"pick","context":"Development Pipeline Throughput Planning",` +
				`"answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered","answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
		}
		for _, body := range bodies {
			ok, err := card(body).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(ok).To(gomega.BeFalse(), body)
		}
	})

	ginkgo.It("refuses a reference that does not bind vault and kind", func() {
		bodies := []string{
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"Task: [Development Pipeline Throughput](obsidian://open?vault=other-vault&file=23%20Topics%2FDevelopment%20Pipeline%20Throughput)",` +
				`"answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered","answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"Task: [Development Pipeline Throughput](obsidian://open?vault=private-personal&file=24%20Goals%2FDevelopment%20Pipeline%20Throughput)",` +
				`"answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered","answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"Task: [Development Pipeline Throughput](obsidian://open?vault=private-personal&file=Development%20Pipeline%20Throughput)",` +
				`"answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered","answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
		}
		for _, body := range bodies {
			ok, err := card(body).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(ok).To(gomega.BeFalse(), body)
		}
	})

	ginkgo.It("refuses an unanswered, declined, unknown or non-object answer", func() {
		bodies := []string{
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_by":"operator"}`,
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"decline"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":{"kind":"hidden","value":""},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"nope, wait"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":{"kind":"text","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":"yes",` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"failed_returned",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"failed_closed",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"[[Development Pipeline Throughput]]","answered_at":"2026-12-30T09:00:00Z",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false}}`,
			`{"payload":"pick","context":"","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false},` +
				`"subject":{"kind":"topic","vault":"","name":"Development Pipeline Throughput"}}`,
			`{"payload":"pick","context":"","answered_at":"2026-12-30T09:00:00Z","answer_delivery":"delivered",` +
				`"answered_by":"operator","answer":{"kind":"option","value":"yes"},` +
				`"answered_client":{"user_agent":"Mozilla/5.0 (Macintosh)","remote_addr":"127.0.0.1:1","automation":false},` +
				`"subject":{"kind":"","vault":"private-personal","name":"Development Pipeline Throughput"}}`,
		}
		for _, body := range bodies {
			ok, err := card(body).OperatorAnsweredForRow(ctx, "0123456789abcdef0123456789abcdef", row)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(ok).To(gomega.BeFalse(), body)
		}
	})
})

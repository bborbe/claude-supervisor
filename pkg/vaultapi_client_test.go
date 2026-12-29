// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// errorTransport returns a fixed error from every round trip, so the transport
// classifier can be exercised without a network.
type errorTransport struct{ err error }

func (t errorTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, t.err
}

var _ = ginkgo.Describe("HTTPVaultAPIClient", func() {
	var (
		ctx      context.Context
		requests []string
		server   *httptest.Server
		client   HTTPVaultAPIClient
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		requests = nil
	})

	ginkgo.AfterEach(func() {
		if server != nil {
			server.Close()
			server = nil
		}
	})

	serve := func(status int, body string) {
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}
	}

	ginkgo.It("sends the flagged/open/due query for tasks and decodes the rows", func() {
		serve(http.StatusOK, `{"items":[{"id":"abc","title":"A Row","path":"25 Tasks/A Row.md",
			"status":"in_progress","flag":true,"vault":"private-personal",
			"claude_session_id":"11111111-1111-1111-1111-111111111111",
			"goals":["[[Some Goal]]"]}]}`)

		rows, err := client.List(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("A Row"))
		gomega.Expect(rows[0].Flag).To(gomega.BeTrue())
		gomega.Expect(rows[0].SessionID).
			To(gomega.Equal("11111111-1111-1111-1111-111111111111"))
		gomega.Expect(rows[0].Goals).To(gomega.Equal([]string{"[[Some Goal]]"}))
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/tasks?flag=true&status=in_progress&due=now",
		}))
	})

	ginkgo.It("sends the in_progress status filter for goals and topics", func() {
		serve(http.StatusOK, `{"items":[{"id":"g1","title":"Some Goal","status":"in_progress"}]}`)

		_, err := client.List(ctx, "goal")
		gomega.Expect(err).To(gomega.BeNil())
		_, err = client.List(ctx, "topic")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/goals?status=in_progress",
			"/api/v1/topics?status=in_progress",
		}))
	})

	ginkgo.It("fails loudly when the status filter returns no rows but the vault has goals", func() {
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
			w.WriteHeader(http.StatusOK)
			if r.URL.RawQuery == "status=in_progress" {
				_, _ = w.Write([]byte(`{"items":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"g1","title":"Some Goal","status":"in_progress"}]}`))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}

		rows, err := client.List(ctx, "goal")
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(err).ToNot(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
	})

	ginkgo.It("trusts an empty result when the vault is genuinely empty", func() {
		serve(http.StatusOK, `{"items":[]}`)

		rows, err := client.List(ctx, "goal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("scopes ListVault to one vault instead of pulling every vault", func() {
		// ListAll answers across all ten vaults the local instance serves — 42 MB
		// and 2.4-3.9 s. The sweep gate knows which vault it is reading, so the
		// filter is what makes the read cheaper than the filesystem scan it
		// replaces; without it the port would be slower than the code it deleted.
		serve(http.StatusOK, `{"items":[{"id":"abc","title":"A Row","path":"25 Tasks/A Row.md",
			"status":"completed","vault":"private-personal"}]}`)

		rows, err := client.ListVault(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/tasks?vault=private-personal",
		}))
	})

	ginkgo.It("reads topics without a vault filter and scopes them client-side", func() {
		// `/topics` serves no `vault` filter — it answers 400 unknown_filter, which
		// the tick logged as `spawn-refused: resolve the topic page`. The read is
		// therefore unfiltered and the scoping happens here, inside the client: the
		// keepalive topic lister takes this same call and stamps the vault it is
		// iterating onto every row it receives, so the filter cannot move to a
		// caller without labelling one vault's topics as another's.
		serve(http.StatusOK, `{"items":[
			{"id":"a","title":"Shared Topic","vault":"private-personal"},
			{"id":"b","title":"Shared Topic","vault":"seibert-personal"},
			{"id":"c","title":"Only Here","vault":"private-personal"}]}`)

		rows, err := client.ListVault(ctx, "topic", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		for _, row := range rows {
			gomega.Expect(row.Vault).To(gomega.Equal("private-personal"))
		}
		gomega.Expect(requests).To(gomega.Equal([]string{"/api/v1/topics?"}))
	})

	ginkgo.It("reads goals without a vault filter and scopes them client-side", func() {
		// `/goals` shares `goalTopicQuery` with `/topics`, and that parser refuses
		// every filter except `flag` and `status` with 400 unknown_filter. The goal
		// branch used to fall through to the `?vault=` read, so the 400 became a nil
		// row in `phasePreconditionRow` and every goal manager loop arm stood down on
		// `refuse phase=none`. The read is unfiltered and the scoping happens here,
		// inside the client, for the same reason the topic branch does it: a caller
		// that stamps the iterated vault onto the rows it receives cannot be handed
		// an unscoped list.
		serve(http.StatusOK, `{"items":[
			{"id":"a","title":"Shared Goal","vault":"private-personal","phase":"execution"},
			{"id":"b","title":"Shared Goal","vault":"seibert-personal","phase":"execution"},
			{"id":"c","title":"Only Here","vault":"private-personal","phase":"execution"}]}`)

		rows, err := client.ListVault(ctx, "goal", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			gomega.Expect(row.Vault).To(gomega.Equal("private-personal"))
			ids = append(ids, row.ID)
		}
		gomega.Expect(ids).To(gomega.ConsistOf("a", "c"))
		gomega.Expect(ids).NotTo(gomega.ContainElement("b"))
		gomega.Expect(requests).To(gomega.Equal([]string{"/api/v1/goals?"}))
	})

	ginkgo.It("resolves a same-titled topic to its own vault, not the first match", func() {
		// One unfiltered read carries both vaults' topics. A title-only match would
		// resolve whichever came first, which is the collision this goal keeps
		// hitting; the vault comparison is what makes the answer exact.
		serve(http.StatusOK, `{"items":[
			{"id":"a","title":"Shared Topic","vault":"private-personal"},
			{"id":"b","title":"Shared Topic","vault":"seibert-personal"}]}`)

		ok, err := topicPageExists(ctx, client, "seibert-personal", "Shared Topic")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(ok).To(gomega.BeTrue())

		ok, err = topicPageExists(ctx, client, "third-vault", "Shared Topic")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("counts ListVault downloads at the transport, not cache hits", func() {
		// The close-on-terminal reaper reads this counter before and after a pass,
		// so the difference must be the number of whole-vault downloads that pass
		// issued — not a logical-fetch count kept above the read cache.
		serve(http.StatusOK, `{"items":[]}`)

		counting := VaultAPIClientFromEnv(server.URL + "/api/v1")
		gomega.Expect(counting.ListVaultCalls()).To(gomega.BeZero())
		for range 3 {
			_, err := counting.ListVault(ctx, "task", "private-personal")
			gomega.Expect(err).To(gomega.BeNil())
		}
		gomega.Expect(counting.ListVaultCalls()).To(gomega.Equal(int64(1)))
		for _, vault := range []string{"seibert-personal", "third-vault"} {
			_, err := counting.ListVault(ctx, "task", vault)
			gomega.Expect(err).To(gomega.BeNil())
		}
		gomega.Expect(counting.ListVaultCalls()).To(gomega.Equal(int64(3)))
	})

	ginkgo.It("escapes a vault name that would otherwise become a second filter", func() {
		// `vault=a&flag=true` is two parameters, so an unescaped name answers a
		// different question than the caller asked — silently, and with rows that
		// look plausible.
		serve(http.StatusOK, `{"items":[]}`)

		_, err := client.ListVault(ctx, "task", "a&flag=true")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/tasks?vault=a%26flag%3Dtrue",
		}))
	})

	ginkgo.It("refuses an empty vault name rather than reading the default vault", func() {
		serve(http.StatusOK, `{"items":[]}`)

		rows, err := client.ListVault(ctx, "task", "")
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(err).ToNot(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.BeEmpty())
	})

	ginkgo.It("sends vault and fields together for ListVaultFields", func() {
		// The spawn path's title lookup reads six of a row's nineteen fields; the
		// vault-scoped projection is what keeps it from decoding the whole vault list
		// (measured 2026-12-14: 3.55 MB against 13.98 MB for private-personal).
		serve(http.StatusOK, `{"items":[{"id":"abc","title":"A Row","status":"in_progress",
			"vault":"private-personal","claude_session_id":"sess-1","launcher":"/bin/cc"}]}`)

		rows, err := client.ListVaultFields(ctx, "task", "private-personal", []string{
			"id", "title", "status", "vault", "claude_session_id", "launcher",
		})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("A Row"))
		gomega.Expect(rows[0].Launcher).To(gomega.Equal("/bin/cc"))
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/tasks?vault=private-personal&fields=id,title,status,vault,claude_session_id,launcher",
		}))
	})

	ginkgo.It("falls back to the full vault list when the server refuses the projection", func() {
		// A vault-api that predates `fields` on the vault-scoped route answers 400
		// unknown_filter; the read must still return the rows rather than fail.
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
			if r.URL.Query().Get("fields") != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unknown_filter"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"items":[{"id":"abc","title":"A Row","status":"in_progress","vault":"private-personal"}]}`))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}

		rows, err := client.ListVaultFields(ctx, "task", "private-personal", []string{"title"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("A Row"))
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/tasks?vault=private-personal&fields=title",
			"/api/v1/tasks?vault=private-personal",
		}))
	})

	ginkgo.It("does not fall back to the full vault list on a 503 or timeout", func() {
		// Only 400 unknown_filter may fall back. A 5xx is a fault: falling back
		// there doubles the read's cost (5 s + 5 s, 54.6 MB) and hides the real
		// failure behind a second full download.
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"starting"}`))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}

		rows, err := client.ListVaultFields(ctx, "task", "private-personal", []string{"title"})
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(err).ToNot(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/tasks?vault=private-personal&fields=title",
		}))
	})

	ginkgo.It("escapes each requested field in the query string", func() {
		serve(http.StatusOK, `{"items":[]}`)

		_, err := client.ListVaultFields(ctx, "task", "private-personal", []string{"title", "a&b"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/tasks?vault=private-personal&fields=title,a%26b",
		}))
	})

	ginkgo.It("falls back to ListVault for goals and topics, which serve no vault filter", func() {
		serve(http.StatusOK, `{"items":[{"id":"g1","title":"Some Goal","vault":"private-personal"}]}`)

		rows, err := client.ListVaultFields(ctx, "goal", "private-personal", []string{"title"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(requests).To(gomega.Equal([]string{"/api/v1/goals?"}))
	})

	ginkgo.It("refuses an empty vault name on ListVaultFields too", func() {
		serve(http.StatusOK, `{"items":[]}`)

		rows, err := client.ListVaultFields(ctx, "task", "", []string{"title"})
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(err).ToNot(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.BeEmpty())
	})

	ginkgo.It("returns empty without error when the vault's goals are all completed", func() {
		// All-completed is a normal steady state: the filtered result is empty
		// because no goal is in_progress, not because the filter is broken. Erroring
		// here would fail the whole tick and discard the task rows it collected.
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
			w.WriteHeader(http.StatusOK)
			if r.URL.RawQuery == "status=in_progress" {
				_, _ = w.Write([]byte(`{"items":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"g1","title":"Done Goal","status":"completed"}]}`))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}

		rows, err := client.List(ctx, "goal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("lists every row unfiltered for the subject index", func() {
		serve(http.StatusOK, `{"items":[{"id":"g1","title":"Some Goal","status":"completed"}]}`)

		rows, err := client.ListAll(ctx, "goal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Title).To(gomega.Equal("Some Goal"))
		gomega.Expect(requests).To(gomega.Equal([]string{"/api/v1/goals?"}))
	})

	ginkgo.It("answers an empty slice, never nil, when the index holds no rows", func() {
		serve(http.StatusOK, `{"items":[]}`)

		rows, err := client.List(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).ToNot(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.It("reports an outage as ErrVaultAPIUnavailable, never as no rows", func() {
		serve(http.StatusServiceUnavailable, `{"error":"down"}`)

		rows, err := client.List(ctx, "task")
		gomega.Expect(rows).To(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring(`{"error":"down"}`))
	})

	ginkgo.It("carries the response body on a PageText outage, so a 503 names its own source", func() {
		serve(http.StatusServiceUnavailable, `{"error":"index_not_fresh"}`)

		_, found, err := client.PageText(ctx, "25 Tasks/A.md")
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring(`{"error":"index_not_fresh"}`))
	})

	ginkgo.It("treats an unreachable server as an outage", func() {
		server = httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		base := server.URL
		server.Close()
		server = nil
		client = HTTPVaultAPIClient{BaseURL: base + "/api/v1"}

		_, err := client.List(ctx, "task")
		gomega.Expect(isVaultAPIOutage(err)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIConnectionRefused)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeFalse())
	})

	ginkgo.It("treats an undecodable body as an outage", func() {
		serve(http.StatusOK, `not json`)

		_, err := client.List(ctx, "task")
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses an unknown kind rather than falling back to tasks", func() {
		serve(http.StatusOK, `{"items":[]}`)

		_, err := client.List(ctx, "widget")
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.BeEmpty())
	})

	ginkgo.It("decodes one task record's frontmatter", func() {
		serve(http.StatusOK, `{"id":"abc","frontmatter":{"role":"agent","mode":"headless",
			"claude_session_id":"22222222-2222-2222-2222-222222222222",
			"flag_set_by":"operator"},"body":"Body\n"}`)

		page, err := client.Page(ctx, "task", "abc", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.Frontmatter["role"]).To(gomega.Equal("agent"))
		gomega.Expect(page.Frontmatter["mode"]).To(gomega.Equal("headless"))
		gomega.Expect(page.Frontmatter["flag_set_by"]).To(gomega.Equal("operator"))
		gomega.Expect(page.Body).To(gomega.Equal("Body\n"))
		gomega.Expect(requests).To(gomega.Equal([]string{"/api/v1/tasks/abc?"}))
	})

	ginkgo.It("decodes the record's typed card_id and running alongside the map", func() {
		serve(http.StatusOK, `{"frontmatter":{"card_id":"0123456789abcdef0123456789abcdef",
			"running":false},"body":"Body\n"}`)

		page, err := client.Page(ctx, "task", "abc", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.CardID).To(gomega.Equal("0123456789abcdef0123456789abcdef"))
		gomega.Expect(page.Running).NotTo(gomega.BeNil())
		gomega.Expect(*page.Running).To(gomega.BeFalse())
	})

	ginkgo.It("decodes the record's typed last_auto_resume from the frontmatter map", func() {
		serve(http.StatusOK, `{"frontmatter":{"last_auto_resume":"2026-12-26T04:00:00+01:00"},
			"body":"# Progress\n"}`)

		page, err := client.Page(ctx, "task", "abc", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.LastAutoResume).To(gomega.Equal("2026-12-26T04:00:00+01:00"))
		gomega.Expect(page.Body).To(gomega.Equal("# Progress\n"))
	})

	ginkgo.It("leaves last_auto_resume empty when the frontmatter carries none", func() {
		serve(http.StatusOK, `{"frontmatter":{"status":"in_progress"},"body":"# Progress\n"}`)

		page, err := client.Page(ctx, "task", "abc", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.LastAutoResume).To(gomega.BeEmpty())
	})

	ginkgo.It("decodes the frontmatter wikilink targets from the typed wikilink_targets field", func() {
		serve(http.StatusOK, `{"frontmatter":{"goals":["[[A]]","[[B]]"]},
			"body":"Body\n","wikilink_targets":["A","B"]}`)

		page, err := client.Page(ctx, "task", "abc", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.WikilinkTargets()).To(gomega.Equal([]string{"A", "B"}))
	})

	ginkgo.It("returns zero wikilink targets when the response carries no typed field", func() {
		serve(http.StatusOK, `{"frontmatter":{"goals":["[[X]]"]},"body":"Body\n"}`)

		page, err := client.Page(ctx, "task", "abc", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.WikilinkTargets()).To(gomega.Equal([]string{}))
	})

	ginkgo.It("reads running spelled as a string or number without failing the page", func() {
		for body, want := range map[string]bool{
			`{"frontmatter":{"running":"false"},"body":"Body\n"}`: false,
			`{"frontmatter":{"running":"yes"},"body":"Body\n"}`:   true,
			`{"frontmatter":{"running":1},"body":"Body\n"}`:       true,
			`{"frontmatter":{"running":0},"body":"Body\n"}`:       false,
		} {
			serve(http.StatusOK, body)
			page, err := client.Page(ctx, "task", "abc", "")
			gomega.Expect(err).To(gomega.BeNil(), body)
			gomega.Expect(page.Running).NotTo(gomega.BeNil(), body)
			gomega.Expect(*page.Running).To(gomega.Equal(want), body)
			gomega.Expect(page.Body).To(gomega.Equal("Body\n"), body)
		}
	})

	ginkgo.It("leaves running nil when the page carries no parseable running", func() {
		serve(http.StatusOK, `{"frontmatter":{"running":"maybe"},"body":"Body\n"}`)
		page, err := client.Page(ctx, "task", "abc", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.Running).To(gomega.BeNil())
		gomega.Expect(page.Body).To(gomega.Equal("Body\n"))
	})

	ginkgo.It("reports a 400 unknown_field projection refusal as ErrVaultAPIUnknownField", func() {
		serve(http.StatusBadRequest, `{"error":"unknown_field","field":"card_id"}`)

		_, err := client.ListFields(ctx, "task", []string{"card_id"})
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnknownField)).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.Equal([]string{"/api/v1/tasks?fields=card_id"}))
	})

	ginkgo.It("serves a goal page from its content route", func() {
		serve(http.StatusOK, `{"frontmatter":{"status":"in_progress"},"body":"Tags: [[Goal]]\n"}`)

		page, err := client.Page(ctx, "goal", "some-goal", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.Frontmatter["status"]).To(gomega.Equal("in_progress"))
		gomega.Expect(page.Body).To(gomega.Equal("Tags: [[Goal]]\n"))
		gomega.Expect(requests).To(gomega.Equal([]string{"/api/v1/goals/some-goal/content?"}))
	})

	ginkgo.It("serves a record's approval fields typed, with missing ones empty", func() {
		serve(http.StatusOK, `{"frontmatter":{"approved_at":"2026-12-24T00:05:51+01:00",`+
			`"approved_by":"manager","approved_for":"Fast Board","approved_for_item":"SC1"},`+
			`"body":"Body\n"}`)

		page, err := client.Page(ctx, "goal", "some-goal", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.Approval).To(gomega.Equal(VaultAPIApproval{
			At: "2026-12-24T00:05:51+01:00", By: "manager", For: "Fast Board", ForItem: "SC1",
		}))

		serve(http.StatusOK, `{"frontmatter":{"status":"in_progress"},"body":"Body\n"}`)
		page, err = client.Page(ctx, "goal", "some-goal", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.Approval).To(gomega.Equal(VaultAPIApproval{}))
	})

	ginkgo.It("sends the vault qualifier on a goal content read", func() {
		serve(http.StatusOK, `{"frontmatter":{"status":"in_progress"},"body":"Body\n"}`)

		_, err := client.Page(ctx, "goal", "some-goal", "seibert-personal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(requests).To(gomega.Equal([]string{
			"/api/v1/goals/some-goal/content?vault=seibert-personal",
		}))
	})

	ginkgo.It("serves a topic page's declared members", func() {
		serve(http.StatusOK, `{"frontmatter":{"page_type":"topic"},
			"body":"## Goals\n\n- [[A Goal]]\n","members":["A Goal","B Task"]}`)

		page, err := client.Page(ctx, "topic", "some-topic", "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page.Frontmatter["page_type"]).To(gomega.Equal("topic"))
		gomega.Expect(page.Members).To(gomega.Equal([]string{"A Goal", "B Task"}))
		gomega.Expect(requests).To(gomega.Equal([]string{"/api/v1/topics/some-topic/content?"}))
	})

	ginkgo.It("refuses a page read for an unknown kind", func() {
		serve(http.StatusOK, `{}`)

		_, err := client.Page(ctx, "widget", "some-widget", "")
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(requests).To(gomega.BeEmpty())
	})

	ginkgo.It("sends X-Gateway-Secret when the client carries one", func() {
		var seen string
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = r.Header.Get("X-Gateway-Secret")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"items":[]}`))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1", GatewaySecret: "s3cr3t"}

		_, err := client.List(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(seen).To(gomega.Equal("s3cr3t"))
	})

	ginkgo.It("omits X-Gateway-Secret when the client carries none", func() {
		var present bool
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, present = r.Header["X-Gateway-Secret"]
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"items":[]}`))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}

		_, err := client.List(ctx, "task")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(present).To(gomega.BeFalse())
	})

	ginkgo.It("reads GATEWAY_SECRET into VaultAPIClientFromEnv", func() {
		ginkgo.DeferCleanup(func() { _ = os.Unsetenv(GatewaySecretEnv) })
		gomega.Expect(os.Setenv(GatewaySecretEnv, "from-env")).To(gomega.Succeed())

		built := VaultAPIClientFromEnv("http://localhost:9091/api/v1")
		gomega.Expect(built.GatewaySecret).To(gomega.Equal("from-env"))

		gomega.Expect(os.Unsetenv(GatewaySecretEnv)).To(gomega.Succeed())
		gomega.Expect(VaultAPIClientFromEnv("http://localhost:9091/api/v1").GatewaySecret).
			To(gomega.BeEmpty())
	})

	ginkgo.It("decodes one decision record by name and escapes the name", func() {
		var escapedPath, askedVault string
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			escapedPath = r.URL.EscapedPath()
			askedVault = r.URL.Query().Get("vault")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"name":"TDR Foo","related_task":"1111",
				"acked_revision":"abc123","body":"\nthe decision text\n"}`))
		}))
		client = HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}

		decision, found, err := client.Decision(ctx, "TDR Foo", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(decision).To(gomega.Equal(VaultAPIDecision{
			Name: "TDR Foo", RelatedTask: "1111", AckedRevision: "abc123",
			Body: "\nthe decision text\n",
		}))
		gomega.Expect(escapedPath).To(gomega.Equal("/api/v1/decisions/TDR%20Foo"))
		gomega.Expect(askedVault).To(gomega.Equal("private-personal"))
	})

	ginkgo.It("reports a missing decision record as not found, not as an outage", func() {
		serve(http.StatusNotFound, `{"error":"not_found"}`)

		_, found, err := client.Decision(ctx, "TDR Nope", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("reports a 503 on the decision route as an outage", func() {
		serve(http.StatusServiceUnavailable, `{"status":"starting"}`)

		_, found, err := client.Decision(ctx, "TDR Foo", "private-personal")
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
	})

	ginkgo.It("reports a malformed decision body as an outage, never as not found", func() {
		serve(http.StatusOK, `not json`)

		_, found, err := client.Decision(ctx, "TDR Foo", "private-personal")
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("HTTPVaultAPIClient transport failure classes", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("reports a timeout as ErrVaultAPITimeout with the bound and path, never as unavailable", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(200 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		ginkgo.DeferCleanup(server.Close)

		client := HTTPVaultAPIClient{
			BaseURL: server.URL + "/api/v1",
			Timeout: 50 * time.Millisecond,
		}
		_, err := client.ListVault(ctx, "task", "private-personal")
		gomega.Expect(err).ToNot(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPITimeout)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeFalse())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("50ms"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("tasks?vault=private-personal"))
		gomega.Expect(err.Error()).ToNot(gomega.ContainSubstring("vault-api unavailable"))
	})

	ginkgo.It("reports a refused connection as ErrVaultAPIConnectionRefused", func() {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		gomega.Expect(err).To(gomega.BeNil())
		addr := listener.Addr().String()
		gomega.Expect(listener.Close()).To(gomega.Succeed())

		client := HTTPVaultAPIClient{
			BaseURL: "http://" + addr + "/api/v1",
			Timeout: 2 * time.Second,
		}
		_, err = client.ListVault(ctx, "task", "private-personal")
		gomega.Expect(err).ToNot(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIConnectionRefused)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeFalse())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("tasks?vault=private-personal"))
	})

	ginkgo.It("reports a DNS failure as ErrVaultAPIUnreachable", func() {
		client := HTTPVaultAPIClient{
			BaseURL: "http://vault-api.invalid/api/v1",
			HTTPClient: &http.Client{Transport: errorTransport{err: &net.DNSError{
				Err: "no such host", Name: "vault-api.invalid", IsNotFound: true,
			}}},
		}
		_, err := client.ListVault(ctx, "task", "private-personal")
		gomega.Expect(err).ToNot(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnreachable)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeFalse())
	})

	ginkgo.It("names the default 5s bound and the path in a timeout error", func() {
		gomega.Expect(DefaultVaultAPITimeout).To(gomega.Equal(5 * time.Second))
		err := vaultAPITransportError(
			ctx, "tasks?vault=private-personal", DefaultVaultAPITimeout, context.DeadlineExceeded,
		)
		gomega.Expect(stderrors.Is(err, ErrVaultAPITimeout)).To(gomega.BeTrue())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeFalse())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("5s"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("tasks?vault=private-personal"))
	})
})

var _ = ginkgo.Describe("VaultAPIRow.Topics", func() {
	ginkgo.It("decodes the topics list the goal projection serves", func() {
		var row VaultAPIRow
		gomega.Expect(json.Unmarshal(
			[]byte(`{"id":"g1","title":"G","topics":["[[T]]","[[Other]]"]}`), &row,
		)).To(gomega.Succeed())
		gomega.Expect(row.Topics).To(gomega.Equal([]string{"[[T]]", "[[Other]]"}))
	})

	ginkgo.It("leaves Topics empty when the row carries none", func() {
		var row VaultAPIRow
		gomega.Expect(json.Unmarshal([]byte(`{"id":"g1","title":"G"}`), &row)).To(gomega.Succeed())
		gomega.Expect(row.Topics).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("pageScalarStringList", func() {
	ginkgo.It("reads a comma-joined string, a YAML list, and nothing else", func() {
		gomega.Expect(pageScalarStringList("a, b ,c")).To(gomega.Equal([]string{"a", "b", "c"}))
		gomega.Expect(pageScalarStringList([]any{"a", "b"})).To(gomega.Equal([]string{"a", "b"}))
		gomega.Expect(pageScalarStringList("")).To(gomega.BeEmpty())
		gomega.Expect(pageScalarStringList(nil)).To(gomega.BeEmpty())
		gomega.Expect(pageScalarStringList(42)).To(gomega.BeEmpty())
	})
})

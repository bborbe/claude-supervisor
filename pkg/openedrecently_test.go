// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// openedRecentlySuite pins the branches the Python suite covered one test at a
// time — the glyph/suffix fold, the unreadable-is-not-empty contract, the window
// edges, and the newest-row rule — so the parity fixture run is not the only
// evidence a branch still behaves.

const openedNow = "2026-11-07T12:00:00Z"

func openedStamp(minutesAgo int) string {
	now, _ := ParseSpawnStamp(openedNow)
	return now.Add(-time.Duration(minutesAgo) * time.Minute).Format(time.RFC3339)
}

// serveOpenedLedger serves the payload at every path with status.
func serveOpenedLedger(payload interface{}, status int) *httptest.Server {
	body, err := json.Marshal(payload)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		_, _ = writer.Write(body)
	}))
}

var _ = ginkgo.Describe("opened-recently", func() {
	ginkgo.Describe("OpenedRecentlySubject", func() {
		ginkgo.DescribeTable("strips the glyph and the collision suffix",
			func(label, want string) {
				gomega.Expect(OpenedRecentlySubject(label)).To(gomega.Equal(want))
			},
			ginkgo.Entry("plain", "a task", "a task"),
			ginkgo.Entry("glyph", "⚙ a task", "a task"),
			ginkgo.Entry("glyph and suffix", "⚙ a task (2)", "a task"),
			ginkgo.Entry("suffix only", "a task (12)", "a task"),
			ginkgo.Entry("empty", "", ""),
			ginkgo.Entry("glyph only", "⚙ ", ""),
		)
	})

	ginkgo.Describe("ParseSpawnStamp", func() {
		ginkgo.It("parses a Z instant as UTC", func() {
			when, ok := ParseSpawnStamp("2026-11-07T11:50:00Z")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(when.Format(time.RFC3339)).To(gomega.Equal("2026-11-07T11:50:00Z"))
		})

		ginkgo.It("treats an offsetless instant as UTC", func() {
			when, ok := ParseSpawnStamp("2026-11-07T11:50:00")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(when.Location()).To(gomega.Equal(time.UTC))
		})

		ginkgo.It("refuses an absent or unparseable stamp", func() {
			for _, value := range []interface{}{nil, "", "yesterday", 42} {
				_, ok := ParseSpawnStamp(value)
				gomega.Expect(ok).To(gomega.BeFalse(), "%v must not parse", value)
			}
		})
	})

	ginkgo.Describe("OpenedWithin", func() {
		now, _ := ParseSpawnStamp(openedNow)

		ginkgo.It("finds a row inside the window", func() {
			ledger := SpawnLedger{"s1": SpawnLedgerRow{
				"label": "a task", "spawned_at": openedStamp(10)}}
			hit, found := OpenedWithin(ledger, "a task", time.Hour, now)
			gomega.Expect(found).To(gomega.BeTrue())
			gomega.Expect(hit.SessionID).To(gomega.Equal("s1"))
		})

		ginkgo.It("ignores a row outside the window", func() {
			ledger := SpawnLedger{"s1": SpawnLedgerRow{
				"label": "a task", "spawned_at": openedStamp(120)}}
			_, found := OpenedWithin(ledger, "a task", time.Hour, now)
			gomega.Expect(found).To(gomega.BeFalse())
		})

		ginkgo.It("ignores a row with no parseable stamp", func() {
			ledger := SpawnLedger{"s1": SpawnLedgerRow{"label": "a task"}}
			_, found := OpenedWithin(ledger, "a task", time.Hour, now)
			gomega.Expect(found).To(gomega.BeFalse())
		})

		ginkgo.It("returns the newest matching row", func() {
			ledger := SpawnLedger{
				"old": SpawnLedgerRow{"label": "a task", "spawned_at": openedStamp(50)},
				"new": SpawnLedgerRow{"label": "⚙ a task (2)", "spawned_at": openedStamp(5)},
			}
			hit, found := OpenedWithin(ledger, "a task", time.Hour, now)
			gomega.Expect(found).To(gomega.BeTrue())
			gomega.Expect(hit.SessionID).To(gomega.Equal("new"))
		})

		ginkgo.It("breaks a same-instant tie by session id, not map order", func() {
			ledger := SpawnLedger{
				"bbb": SpawnLedgerRow{"label": "a task", "spawned_at": openedStamp(5)},
				"aaa": SpawnLedgerRow{"label": "a task", "spawned_at": openedStamp(5)},
			}
			for run := 0; run < 20; run++ {
				hit, found := OpenedWithin(ledger, "a task", time.Hour, now)
				gomega.Expect(found).To(gomega.BeTrue())
				gomega.Expect(hit.SessionID).To(gomega.Equal("aaa"))
			}
		})

		ginkgo.It("refuses an empty subject", func() {
			ledger := SpawnLedger{"s1": SpawnLedgerRow{
				"label": "", "spawned_at": openedStamp(5)}}
			_, found := OpenedWithin(ledger, "", time.Hour, now)
			gomega.Expect(found).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("RunOpenedRecently", func() {
		run := func(endpoint string, config OpenedRecentlyConfig) (string, string, int) {
			var stdout, stderr bytes.Buffer
			config.Endpoint = endpoint
			config.Now = openedNow
			exit := RunOpenedRecently(config, &stdout, &stderr)
			return stdout.String(), stderr.String(), exit
		}

		ginkgo.It("exits 1 for an empty ledger", func() {
			server := serveOpenedLedger([]interface{}{}, http.StatusOK)
			defer server.Close()
			_, _, exit := run(server.URL, OpenedRecentlyConfig{Subject: "a task", Minutes: 60})
			gomega.Expect(exit).To(gomega.Equal(1))
		})

		// The fold that matters: an unreadable ledger is never "not opened".
		ginkgo.It("exits 2 for an unreadable ledger", func() {
			server := serveOpenedLedger(map[string]string{"error": "not found"}, http.StatusNotFound)
			defer server.Close()
			_, stderr, exit := run(server.URL, OpenedRecentlyConfig{Subject: "a task", Minutes: 60})
			gomega.Expect(exit).To(gomega.Equal(2))
			gomega.Expect(stderr).To(gomega.ContainSubstring("could not be read"))
		})

		ginkgo.It("exits 2 for a non-positive window", func() {
			_, _, exit := run("", OpenedRecentlyConfig{Subject: "a task", Minutes: 0})
			gomega.Expect(exit).To(gomega.Equal(2))
		})

		ginkgo.It("exits 2 for an unparseable --now", func() {
			var stdout, stderr bytes.Buffer
			exit := RunOpenedRecently(OpenedRecentlyConfig{
				Subject: "a task", Minutes: 60, Now: "yesterday",
			}, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(2))
		})

		ginkgo.It("renders the row as Python's isoformat and tab columns", func() {
			server := serveOpenedLedger([]interface{}{map[string]interface{}{
				"session_id": "s1", "label": "a task", "spawned_at": openedStamp(10),
			}}, http.StatusOK)
			defer server.Close()
			stdout, _, exit := run(server.URL, OpenedRecentlyConfig{Subject: "a task", Minutes: 60})
			gomega.Expect(exit).To(gomega.Equal(0))
			gomega.Expect(stdout).To(gomega.Equal("2026-11-07T11:50:00+00:00\ts1\ta task\n"))
		})
	})
})

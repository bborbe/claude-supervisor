// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

func TestNotifyGate(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "notify-gate cadence suite")
}

// fixture is every case captured from `scripts/notify-gate.py` before any change, one list per
// function. `testdata/cadence.json` is its output, not a hand-written expectation.
type fixture struct {
	Normalise []struct {
		In  string `json:"in"`
		Out string `json:"out"`
	} `json:"normalise"`
	GateKey []struct {
		Owner string `json:"owner"`
		Text  string `json:"text"`
		Out   string `json:"out"`
	} `json:"gate_key"`
	ParseTime []struct {
		In        string `json:"in"`
		OK        bool   `json:"ok"`
		Epoch     int64  `json:"epoch"`
		Formatted string `json:"formatted"`
	} `json:"parse_time"`
	Decide []struct {
		Label string `json:"label"`
		Entry *struct {
			Deliveries    int    `json:"deliveries"`
			FirstRaisedAt string `json:"firstRaisedAt"`
		} `json:"entry"`
		Out bool `json:"out"`
	} `json:"decide"`
	OwnedByThisSweep []struct {
		Entry struct {
			EscalatedBy string `json:"escalatedBy"`
		} `json:"entry"`
		Me  string `json:"me"`
		Out bool   `json:"out"`
	} `json:"owned_by_this_sweep"`
	LedgerPath []struct {
		Layer    string  `json:"layer"`
		Override *string `json:"override"`
		Out      string  `json:"out"`
	} `json:"ledger_path"`
	LoadLedger []struct {
		Label string          `json:"label"`
		Body  *string         `json:"body"`
		Out   map[string]leaf `json:"out"`
	} `json:"load_ledger"`
	Commit []struct {
		Label   string             `json:"label"`
		Ledger  map[string]leaf    `json:"ledger"`
		Current map[string]any     `json:"current"`
		Updates map[string]leaf    `json:"updates"`
		Me      string             `json:"me"`
		Kept    map[string]leaf    `json:"kept"`
		File    string             `json:"file"`
	} `json:"commit"`
}

// leaf is one ledger entry as the Python wrote it.
type leaf struct {
	Deliveries    int    `json:"deliveries"`
	EscalatedBy   string `json:"escalatedBy"`
	FirstRaisedAt string `json:"firstRaisedAt"`
}

func (l leaf) toEntry() notifygate.Entry {
	return notifygate.Entry{
		Deliveries:    l.Deliveries,
		EscalatedBy:   l.EscalatedBy,
		FirstRaisedAt: l.FirstRaisedAt,
	}
}

func entriesFrom(leaves map[string]leaf) map[string]notifygate.Entry {
	out := make(map[string]notifygate.Entry, len(leaves))
	for key, value := range leaves {
		out[key] = value.toEntry()
	}
	return out
}

func entriesToLeaves(entries map[string]notifygate.Entry) map[string]leaf {
	out := make(map[string]leaf, len(entries))
	for key, value := range entries {
		out[key] = leaf{
			Deliveries:    value.Deliveries,
			EscalatedBy:   value.EscalatedBy,
			FirstRaisedAt: value.FirstRaisedAt,
		}
	}
	return out
}

var captured fixture

func init() {
	data, err := os.ReadFile("testdata/cadence.json")
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(data, &captured); err != nil {
		panic(err)
	}
}

var _ = ginkgo.Describe("the cadence half of notify-gate", func() {
	ctx := context.Background()
	ginkgo.It("normalises whitespace the way the Python did", func() {
		gomega.Expect(captured.Normalise).NotTo(gomega.BeEmpty())
		for _, entry := range captured.Normalise {
			gomega.Expect(notifygate.Normalise(entry.In)).
				To(gomega.Equal(entry.Out), "normalise(%q)", entry.In)
		}
	})

	ginkgo.It("builds the gate key the way the Python did", func() {
		gomega.Expect(captured.GateKey).NotTo(gomega.BeEmpty())
		for _, entry := range captured.GateKey {
			gomega.Expect(notifygate.GateKey(entry.Owner, entry.Text)).
				To(gomega.Equal(entry.Out), "gate_key(%q, %q)", entry.Owner, entry.Text)
		}
	})

	ginkgo.It("parses and formats a stamp the way the Python did", func() {
		gomega.Expect(captured.ParseTime).NotTo(gomega.BeEmpty())
		for _, entry := range captured.ParseTime {
			parsed, err := notifygate.ParseTime(ctx, entry.In)
			if !entry.OK {
				gomega.Expect(err).NotTo(gomega.BeNil(), "parse_time(%q) must fail", entry.In)
				continue
			}
			gomega.Expect(err).To(gomega.BeNil(), "parse_time(%q)", entry.In)
			gomega.Expect(parsed.Unix()).To(gomega.Equal(entry.Epoch), "parse_time(%q)", entry.In)
			gomega.Expect(notifygate.FormatTime(parsed)).
				To(gomega.Equal(entry.Formatted), "format_time(parse_time(%q))", entry.In)
		}
	})

	ginkgo.It("decides the re-raise the way the Python did", func() {
		gomega.Expect(captured.Decide).NotTo(gomega.BeEmpty())
		// 2026-12-12T05:00:00Z, the `now` every captured decide case was taken at.
		now := time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)
		for _, entry := range captured.Decide {
			var pointer *notifygate.Entry
			if entry.Entry != nil {
				pointer = &notifygate.Entry{
					Deliveries:    entry.Entry.Deliveries,
					FirstRaisedAt: entry.Entry.FirstRaisedAt,
				}
			}
			due, err := notifygate.Decide(ctx, pointer, now)
			gomega.Expect(err).To(gomega.BeNil(), "decide(%s)", entry.Label)
			gomega.Expect(due).To(gomega.Equal(entry.Out), "decide(%s)", entry.Label)
		}
	})

	ginkgo.It("scopes the prune to one manager the way the Python did", func() {
		gomega.Expect(captured.OwnedByThisSweep).NotTo(gomega.BeEmpty())
		for _, entry := range captured.OwnedByThisSweep {
			gomega.Expect(notifygate.OwnedByThisSweep(
				notifygate.Entry{EscalatedBy: entry.Entry.EscalatedBy}, entry.Me,
			)).To(gomega.Equal(entry.Out), "owned_by_this_sweep(%q, %q)", entry.Entry.EscalatedBy, entry.Me)
		}
	})

	ginkgo.It("names the ledger file per layer the way the Python did", func() {
		gomega.Expect(captured.LedgerPath).NotTo(gomega.BeEmpty())
		// The captured values carry `<HOME>` rather than an absolute prefix: the path is
		// home-relative by construction, so pinning this machine's home would fail on CI's.
		home, err := os.UserHomeDir()
		gomega.Expect(err).To(gomega.BeNil())
		for _, entry := range captured.LedgerPath {
			if entry.Override == nil {
				gomega.Expect(os.Unsetenv("SUPERVISOR_GATE_STATE")).To(gomega.Succeed())
			} else {
				gomega.Expect(os.Setenv("SUPERVISOR_GATE_STATE", *entry.Override)).To(gomega.Succeed())
			}
			want := strings.Replace(entry.Out, "<HOME>", home, 1)
			gomega.Expect(notifygate.LedgerPath(entry.Layer)).
				To(gomega.Equal(want), "ledger_path(%q, %v)", entry.Layer, entry.Override)
		}
		gomega.Expect(os.Unsetenv("SUPERVISOR_GATE_STATE")).To(gomega.Succeed())
	})

	ginkgo.It("reads a ledger the way the Python did", func() {
		gomega.Expect(captured.LoadLedger).NotTo(gomega.BeEmpty())
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "ledger.json")
		for _, entry := range captured.LoadLedger {
			if entry.Body == nil {
				_ = os.Remove(path)
			} else {
				gomega.Expect(os.WriteFile(path, []byte(*entry.Body), 0o600)).To(gomega.Succeed())
			}
			loaded, err := notifygate.LoadLedger(context.Background(), path)
			gomega.Expect(err).To(gomega.BeNil(), "load_ledger(%s)", entry.Label)
			gomega.Expect(entriesToLeaves(loaded)).
				To(gomega.Equal(entry.Out), "load_ledger(%s)", entry.Label)
		}
	})

	ginkgo.It("commits the ledger the way the Python did", func() {
		gomega.Expect(captured.Commit).NotTo(gomega.BeEmpty())
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "ledger.json")
		for _, entry := range captured.Commit {
			open := make([]string, 0, len(entry.Current))
			for key := range entry.Current {
				open = append(open, key)
			}
			kept, err := notifygate.Commit(
				context.Background(),
				path,
				entriesFrom(entry.Ledger),
				open,
				entriesFrom(entry.Updates),
				entry.Me,
			)
			gomega.Expect(err).To(gomega.BeNil(), "commit(%s)", entry.Label)
			gomega.Expect(entriesToLeaves(kept)).
				To(gomega.Equal(entry.Kept), "commit(%s) kept set", entry.Label)
			written, readErr := os.ReadFile(path)
			gomega.Expect(readErr).To(gomega.BeNil())
			gomega.Expect(string(written)).
				To(gomega.Equal(entry.File), "commit(%s) file bytes", entry.Label)
		}
	})

	ginkgo.It("keeps the three write-only fields the Python records", func() {
		// `publish_round` writes lastDeliveryAt, owner and text into every entry it commits, and
		// nothing reads them. A port that dropped them would shrink the record silently — the
		// kind of tidiness that is a behaviour change — so the round-trip is pinned rather than
		// assumed.
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "ledger.json")
		original := `{"gate-1":{"deliveries":2,"escalatedBy":"session-x",` +
			`"firstRaisedAt":"2026-12-12T10:00:00Z","lastDeliveryAt":"2026-12-12T11:00:00Z",` +
			`"owner":"session-a","text":"answer it"}}`
		gomega.Expect(os.WriteFile(path, []byte(original), 0o600)).To(gomega.Succeed())

		ledger, err := notifygate.LoadLedger(context.Background(), path)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(ledger).To(gomega.HaveLen(1))
		for _, entry := range ledger {
			gomega.Expect(entry.Deliveries).To(gomega.Equal(2))
			gomega.Expect(entry.EscalatedBy).To(gomega.Equal("session-x"))
			gomega.Expect(entry.LastDeliveryAt).To(gomega.Equal("2026-12-12T11:00:00Z"))
			gomega.Expect(entry.Owner).To(gomega.Equal("session-a"))
			gomega.Expect(entry.Text).To(gomega.Equal("answer it"))
		}

		// A commit that carries the entry through must write them back, not drop them.
		updates := map[string]notifygate.Entry{}
		for key, entry := range ledger {
			updates[key] = entry
		}
		_, err = notifygate.Commit(
			context.Background(), path, ledger, []string{"gate-1"}, updates, "session-x")
		gomega.Expect(err).To(gomega.BeNil())
		written, readErr := os.ReadFile(path)
		gomega.Expect(readErr).To(gomega.BeNil())
		// Commit writes the indented form `json.dump(indent=2)` produced, so the assertion is
		// per-field rather than byte-for-byte against the compact input — and a re-read is what
		// proves the record survived, not the presence of a substring.
		for _, fragment := range []string{
			`"lastDeliveryAt": "2026-12-12T11:00:00Z"`,
			`"owner": "session-a"`,
			`"text": "answer it"`,
		} {
			gomega.Expect(string(written)).To(gomega.ContainSubstring(fragment))
		}
		reread, err := notifygate.LoadLedger(context.Background(), path)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(reread).To(gomega.HaveLen(1))
		for _, entry := range reread {
			gomega.Expect(entry.LastDeliveryAt).To(gomega.Equal("2026-12-12T11:00:00Z"))
			gomega.Expect(entry.Owner).To(gomega.Equal("session-a"))
			gomega.Expect(entry.Text).To(gomega.Equal("answer it"))
		}
	})

	ginkgo.It("returns an error rather than silence for an unparsable stamp", func() {
		// Decide's contract: `false` is "not due", so a bad stamp must never read as one.
		_, err := notifygate.Decide(
			ctx, &notifygate.Entry{Deliveries: 1, FirstRaisedAt: "nope"}, time.Now(),
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
	})
})

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestParkEvent(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "parkevent suite")
}

var _ = ginkgo.Describe("Humanize", func() {
	ginkgo.DescribeTable("renders the threshold the way `threshold` prints it",
		func(seconds int, want string) {
			gomega.Expect(Humanize(seconds)).To(gomega.Equal(want))
		},
		ginkgo.Entry("the park threshold", ThresholdSeconds, "15m"),
		ginkgo.Entry("whole hours", 2*3600, "2h"),
		ginkgo.Entry("whole minutes", 45*60, "45m"),
		ginkgo.Entry("seconds", 45, "45s"),
	)
})

var _ = ginkgo.Describe("Slugify", func() {
	ginkgo.It("keeps two keys that collapse to the same readable form distinct", func() {
		a, err := Slugify("metric a/b")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		b, err := Slugify("metric a-b")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(a).NotTo(gomega.Equal(b))
	})

	ginkgo.It("is stable across whitespace and case", func() {
		a, err := Slugify("  Deploy   Window ")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		b, err := Slugify("deploy window")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(a).To(gomega.Equal(b))
	})

	ginkgo.It("refuses an empty key", func() {
		_, err := Slugify("   ")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("ParseInstant", func() {
	ginkgo.It("parses a full instant with an offset", func() {
		parsed, err := ParseInstant("2026-11-02T02:00:00+01:00", "--recheck")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(parsed.Hour()).To(gomega.Equal(2))
	})

	ginkgo.It("refuses a date-only value rather than defaulting to midnight", func() {
		_, err := ParseInstant("2026-11-02", "--recheck")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("date-only"))
	})

	ginkgo.It("refuses an instant with no offset", func() {
		_, err := ParseInstant("2026-11-02T02:00:00", "--recheck")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("round-trips through Iso at seconds precision", func() {
		parsed, err := ParseInstant("2026-11-02T02:00:00+01:00", "--recheck")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(Iso(parsed)).To(gomega.Equal("2026-11-02T02:00:00+01:00"))
	})
})

var _ = ginkgo.Describe("IsFuture", func() {
	ginkgo.It("is true for an instant after the clock", func() {
		now := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
		gomega.Expect(IsFuture("2026-11-02T02:00:00+01:00", now)).To(gomega.BeTrue())
	})

	ginkgo.It("is false for a past instant — the row is due, not parked", func() {
		now := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
		gomega.Expect(IsFuture("2026-11-02T02:00:00+01:00", now)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("the watch store", func() {
	var dir string
	var store *Store

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		store = &Store{Dir: dir}
	})

	ginkgo.It("reports an absent store as absent, not empty", func() {
		state, reason := (&Store{Dir: filepath.Join(dir, "nope")}).State()
		gomega.Expect(state).To(gomega.Equal(StoreAbsent))
		gomega.Expect(reason).To(gomega.ContainSubstring("does not exist"))
	})

	ginkgo.It("reports a readable store once it exists", func() {
		state, reason := store.State()
		gomega.Expect(state).To(gomega.Equal(StoreReadable))
		gomega.Expect(reason).To(gomega.BeEmpty())
	})

	ginkgo.It("round-trips a watch", func() {
		ctx := context.Background()
		record := &Watch{
			Event:     "deploy window",
			Slug:      mustSlug("deploy window"),
			RecheckAt: "2026-11-02T02:00:00+01:00",
			CreatedAt: "2026-11-01T10:00:00+01:00",
			Sessions:  []string{"session-a"},
			Tasks:     map[string]string{"session-a": "Some Task"},
		}
		_, err := store.Write(ctx, "deploy window", record)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		read, err := store.Read(ctx, "deploy window")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(read.Event).To(gomega.Equal("deploy window"))
		gomega.Expect(read.Sessions).To(gomega.Equal([]string{"session-a"}))
		gomega.Expect(read.Tasks["session-a"]).To(gomega.Equal("Some Task"))
	})

	ginkgo.It("names the keys that exist when a watch is missing", func() {
		ctx := context.Background()
		_, err := store.Write(ctx, "deploy window", &Watch{
			Event: "deploy window", Slug: mustSlug("deploy window"), RecheckAt: "2026-11-02T02:00:00+01:00",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = store.Read(ctx, "some other event")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("known: deploy window"))
	})

	ginkgo.It("returns a corrupt watch as a defect instead of skipping it", func() {
		ctx := context.Background()
		_, err := store.Write(ctx, "deploy window", &Watch{
			Event: "deploy window", Slug: mustSlug("deploy window"), RecheckAt: "2026-11-02T02:00:00+01:00",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{not json"), 0o644)).
			To(gomega.Succeed())
		records, corrupt := store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(corrupt).To(gomega.Equal([]string{"broken.json"}))
	})

	ginkgo.It("resolves a slug back to the stored event description", func() {
		ctx := context.Background()
		slug := mustSlug("deploy window")
		_, err := store.Write(ctx, "deploy window", &Watch{
			Event: "deploy window", Slug: slug, RecheckAt: "2026-11-02T02:00:00+01:00",
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		resolved, err := store.Resolve(slug)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(resolved).To(gomega.Equal("deploy window"))
	})
})

var _ = ginkgo.Describe("replaceOrInsert", func() {
	ginkgo.It("replaces an existing line for the same key instead of stacking a second", func() {
		text := "# Progress\n\n- later (on deploy window): old instant\n\n# Next\n"
		updated := replaceOrInsert(text, "deploy window", "- later (on deploy window): new instant")
		gomega.Expect(updated).To(gomega.ContainSubstring("new instant"))
		gomega.Expect(updated).NotTo(gomega.ContainSubstring("old instant"))
	})

	ginkgo.It("inserts under an existing `# Progress` heading", func() {
		text := "# Impact\n\n- something\n\n# Progress\n\n- an entry\n"
		updated := replaceOrInsert(text, "deploy window", "- later (on deploy window): x")
		gomega.Expect(updated).To(gomega.ContainSubstring("# Progress"))
		gomega.Expect(updated).To(gomega.ContainSubstring("- later (on deploy window): x"))
		gomega.Expect(updated).To(gomega.MatchRegexp(`(?s)- an entry\n- later`))
	})

	ginkgo.It("uses a `## Progress` heading rather than adding a second `# Progress`", func() {
		text := "# Impact\n\n- something\n\n## Progress\n\n- an entry\n"
		updated := replaceOrInsert(text, "deploy window", "- later (on deploy window): x")
		headings := 0
		for _, line := range strings.Split(updated, "\n") {
			if strings.HasSuffix(strings.TrimSpace(line), "Progress") {
				headings++
				gomega.Expect(strings.TrimSpace(line)).To(gomega.Equal("## Progress"))
			}
		}
		gomega.Expect(headings).To(gomega.Equal(1))
	})

	ginkgo.It("creates the section when the page carries none", func() {
		text := "# Impact\n\n- something\n"
		updated := replaceOrInsert(text, "deploy window", "- later (on deploy window): x")
		gomega.Expect(updated).To(gomega.ContainSubstring("# Progress"))
		gomega.Expect(updated).To(gomega.ContainSubstring("- later (on deploy window): x"))
	})
})

// fixtureCase is one captured invocation of the Python oracle, replayed through
// the Go binary. The fixture is captured BEFORE the script is deleted and is
// never regenerated by this test.
type fixtureCase struct {
	Name         string            `json:"name"`
	Args         []string          `json:"args"`
	Env          map[string]string `json:"env"`
	Store        map[string]Watch  `json:"store"`
	LivenessExit int               `json:"liveness_exit"`
	Exit         int               `json:"exit"`
	Stdout       string            `json:"stdout"`
	Stderr       string            `json:"stderr"`
}

var _ = ginkgo.Describe("parity with scripts/park-event.py", func() {
	ginkgo.It("replays every captured case byte for byte", func() {
		payload, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cmdhelpers", "park_event.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []fixtureCase
		gomega.Expect(json.Unmarshal(payload, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())

		for _, tc := range cases {
			dir := ginkgo.GinkgoT().TempDir()
			state := filepath.Join(dir, "state")
			if len(tc.Store) > 0 {
				gomega.Expect(os.MkdirAll(state, 0o755)).To(gomega.Succeed())
				for event, record := range tc.Store {
					slug, slugErr := Slugify(event)
					gomega.Expect(slugErr).NotTo(gomega.HaveOccurred())
					encoded, marshalErr := json.MarshalIndent(record, "", "  ")
					gomega.Expect(marshalErr).NotTo(gomega.HaveOccurred())
					gomega.Expect(os.WriteFile(
						filepath.Join(state, slug+".json"), append(encoded, '\n'), 0o644,
					)).To(gomega.Succeed())
				}
			}
			stub := filepath.Join(dir, "liveness.sh")
			gomega.Expect(os.WriteFile(
				stub,
				[]byte("#!/bin/sh\nexit "+itoa(tc.LivenessExit)+"\n"),
				0o755,
			)).To(gomega.Succeed())

			ginkgo.GinkgoT().Setenv("PARK_EVENT_STATE_DIR", state)
			ginkgo.GinkgoT().Setenv("PARK_EVENT_NOW", "2026-11-02T12:00:00+01:00")
			ginkgo.GinkgoT().Setenv("PARK_EVENT_LIVENESS", stub)
			for name, value := range tc.Env {
				ginkgo.GinkgoT().Setenv(name, value)
			}

			deps, depsErr := DefaultDeps(context.Background())
			gomega.Expect(depsErr).NotTo(gomega.HaveOccurred())
			var stdout, stderr bytes.Buffer
			code := RunCLI(context.Background(), deps, tc.Args, &stdout, &stderr)

			gomega.Expect(code).To(gomega.Equal(tc.Exit), "exit code for %s", tc.Name)
			gomega.Expect(stdout.String()).To(
				gomega.Equal(strings.ReplaceAll(tc.Stdout, "<TMP>", dir)),
				"stdout for %s", tc.Name,
			)
			gomega.Expect(stderr.String()).To(
				gomega.Equal(strings.ReplaceAll(tc.Stderr, "<TMP>", dir)),
				"stderr for %s", tc.Name,
			)
		}
	})
})

var _ = ginkgo.Describe("RunCLI", func() {
	ginkgo.It("prints the human threshold and exits 0", func() {
		var stdout, stderr bytes.Buffer
		code := RunCLI(
			context.Background(),
			&Deps{Now: time.Now, Store: &Store{Dir: ginkgo.GinkgoT().TempDir()}},
			[]string{"threshold"},
			&stdout,
			&stderr,
		)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(stdout.String()).To(gomega.Equal("15m\n"))
	})

	ginkgo.It("prints raw seconds with --seconds", func() {
		var stdout, stderr bytes.Buffer
		code := RunCLI(
			context.Background(),
			&Deps{Now: time.Now, Store: &Store{Dir: ginkgo.GinkgoT().TempDir()}},
			[]string{"threshold", "--seconds"},
			&stdout,
			&stderr,
		)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(stdout.String()).To(gomega.Equal("900\n"))
	})

	ginkgo.It("exits 4 with an empty stderr when the store cannot be read", func() {
		// ⚠️ `chmod 000` denies nobody root: under uid 0 the directory stays
		// readable, the store resolves as readable, and the spec would assert
		// exit 4 against a run that correctly exits 0. The reviewer's own
		// container runs as root, which is where this surfaced.
		if os.Geteuid() == 0 {
			ginkgo.Skip("chmod 000 does not deny root; run this spec as a non-root user")
		}
		dir := ginkgo.GinkgoT().TempDir()
		state := filepath.Join(dir, "state")
		gomega.Expect(os.MkdirAll(state, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(state, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(state, 0o755) })

		var stdout, stderr bytes.Buffer
		code := RunCLI(
			context.Background(),
			&Deps{Now: time.Now, Store: &Store{Dir: state}},
			[]string{"due"},
			&stdout,
			&stderr,
		)
		// The Python returns EXIT_STORE_UNREADABLE and prints its own UNREADABLE
		// line on stdout; it never writes the REFUSED line every other refusal
		// carries. Exit 2 here would be the usage-error code, which a caller
		// reads as "bad arguments" rather than "the store is unreadable".
		gomega.Expect(code).To(gomega.Equal(ExitStoreUnreadable))
		gomega.Expect(stderr.String()).To(gomega.BeEmpty())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("UNREADABLE store="))
	})

	ginkgo.It("refuses an unknown verb with exit 2", func() {
		var stdout, stderr bytes.Buffer
		code := RunCLI(
			context.Background(),
			&Deps{Now: time.Now, Store: &Store{Dir: ginkgo.GinkgoT().TempDir()}},
			[]string{"nonsense"},
			&stdout,
			&stderr,
		)
		gomega.Expect(code).To(gomega.Equal(ExitUsage))
	})
})

var _ = ginkgo.Describe("probeLiveness", func() {
	ginkgo.It("invokes claude-wrapper liveness-oracle --check with the session id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		record := filepath.Join(dir, "argv.txt")
		stub := filepath.Join(dir, "claude-wrapper.sh")
		script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + record + "\"\nexit 0\n"
		gomega.Expect(os.WriteFile(stub, []byte(script), 0o755)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("PARK_EVENT_LIVENESS", "")
		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_BIN", stub)

		got := probeLiveness(context.Background(), "session-a")
		gomega.Expect(got).To(gomega.Equal("yes"))
		raw, err := os.ReadFile(record)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(strings.Split(strings.TrimSpace(string(raw)), "\n")).To(
			gomega.Equal([]string{"liveness-oracle", "--check", "session-a"}),
		)
	})
})

var _ = ginkgo.Describe("a re-park of a due watch", func() {
	var dir string
	var now time.Time
	var deps *Deps
	var taskPath string
	var calls [][]string

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		now = time.Date(2026, 12, 13, 22, 33, 0, 0, time.UTC)
		taskPath = filepath.Join(dir, "Some Task.md")
		peerTaskPath := filepath.Join(dir, "Peer Task.md")
		gomega.Expect(os.WriteFile(taskPath, []byte("# Impact\n\n# Progress\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(peerTaskPath, []byte("# Impact\n\n# Progress\n"), 0o644)).To(gomega.Succeed())
		calls = nil
		deps = &Deps{
			Now:      func() time.Time { return now },
			Store:    &Store{Dir: dir},
			Liveness: func(ctx context.Context, sessionID string) string { return "no" },
			VaultCLI: func(ctx context.Context, args ...string) (string, string, int, error) {
				calls = append(calls, append([]string{}, args...))
				path := taskPath
				if len(args) >= 3 && args[0] == "task" && args[1] == "show" && args[2] == "Peer Task" {
					path = peerTaskPath
				}
				return `{"file_path":"` + path + `"}`, "", 0, nil
			},
		}
	})

	lastFieldValue := func(field string) string {
		value := ""
		for _, call := range calls {
			if len(call) >= 5 && call[0] == "task" && call[1] == "set" && call[3] == field {
				value = call[4]
			}
		}
		return value
	}

	register := func(event string, recheck string, subject string, session string) int {
		var stdout, stderr bytes.Buffer
		return RunCLI(context.Background(), deps, []string{
			"register",
			"--event", event,
			"--recheck", recheck,
			"--subject", subject,
			"--session", session,
		}, &stdout, &stderr)
	}

	ginkgo.It("updates the existing watch in place on a defer → come-due → re-defer cycle", func() {
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due",
			"2026-12-14T18:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		before, corrupt := deps.Store.All()
		gomega.Expect(corrupt).To(gomega.BeEmpty())
		gomega.Expect(before).To(gomega.HaveLen(1))
		originalSlug := before[0].Slug

		// The first watch has come due: 18:00+01:00 is 17:00Z, the clock is 17:40Z.
		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)

		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due",
			"2026-12-14T20:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))

		records, corrupt := deps.Store.All()
		gomega.Expect(corrupt).To(gomega.BeEmpty())
		gomega.Expect(records).To(gomega.HaveLen(1), "a re-park must reuse the due watch, not register a second record")
		gomega.Expect(records[0].Slug).To(gomega.Equal(originalSlug))
		gomega.Expect(records[0].Event).To(gomega.Equal(
			"the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due"))
		gomega.Expect(records[0].RecheckAt).To(gomega.Equal("2026-12-14T20:00:00+01:00"))
		gomega.Expect(records[0].CreatedAt).To(gomega.Equal("2026-12-13T22:33:00+00:00"))
		gomega.Expect(records[0].ReparkCount).To(gomega.Equal(1))
		gomega.Expect(records[0].Subject).To(gomega.Equal("topic:AI Character Studio"))
		files, err := filepath.Glob(filepath.Join(dir, "*.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(files).To(gomega.HaveLen(1), "the store must hold one record file, not two")
	})

	ginkgo.It("keeps the stored event text when a re-park names the watch by its slug", func() {
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due",
			"2026-12-14T18:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		before, _ := deps.Store.All()
		gomega.Expect(before).To(gomega.HaveLen(1))
		slug := before[0].Slug
		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), deps, []string{
			"register", "--repark", "--event", slug,
			"--recheck", "2026-12-14T20:00:00+01:00", "--session", "session-a",
		}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		after, _ := deps.Store.All()
		gomega.Expect(after).To(gomega.HaveLen(1))
		gomega.Expect(after[0].Slug).To(gomega.Equal(slug))
		gomega.Expect(after[0].Event).To(gomega.Equal(
			"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due"))
		gomega.Expect(after[0].RecheckAt).To(gomega.Equal("2026-12-14T20:00:00+01:00"))
		gomega.Expect(after[0].ReparkCount).To(gomega.Equal(1))
	})

	ginkgo.It("holds one record across a second come-due → re-defer cycle", func() {
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due",
			"2026-12-14T18:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		before, _ := deps.Store.All()
		gomega.Expect(before).To(gomega.HaveLen(1))
		originalSlug := before[0].Slug

		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due",
			"2026-12-14T20:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))

		// 20:00+01:00 is 19:00Z; the second watch has come due too.
		now = time.Date(2026, 12, 14, 21, 0, 0, 0, time.UTC)
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T22:00+01:00 comes due",
			"2026-12-14T22:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))

		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].Slug).To(gomega.Equal(originalSlug))
		gomega.Expect(records[0].Event).To(gomega.Equal(
			"the AI Character Studio topic's defer_date 2026-12-14T22:00+01:00 comes due"))
		gomega.Expect(records[0].RecheckAt).To(gomega.Equal("2026-12-14T22:00:00+01:00"))
		gomega.Expect(records[0].CreatedAt).To(gomega.Equal("2026-12-13T22:33:00+00:00"))
		gomega.Expect(records[0].ReparkCount).To(gomega.Equal(2))
	})

	ginkgo.It("releases a re-parked watch by its slug and by its new event text", func() {
		seed := func() string {
			now = time.Date(2026, 12, 13, 22, 33, 0, 0, time.UTC)
			gomega.Expect(register(
				"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due",
				"2026-12-14T18:00:00+01:00",
				"topic:AI Character Studio",
				"session-a",
			)).To(gomega.Equal(ExitOK))
			before, _ := deps.Store.All()
			slug := before[0].Slug
			now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
			gomega.Expect(register(
				"the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due",
				"2026-12-14T20:00:00+01:00",
				"topic:AI Character Studio",
				"session-a",
			)).To(gomega.Equal(ExitOK))
			return slug
		}
		release := func(event string) int {
			var stdout, stderr bytes.Buffer
			return RunCLI(context.Background(), deps, []string{
				"release", "--event", event, "--session", "session-a",
			}, &stdout, &stderr)
		}

		slug := seed()
		gomega.Expect(release(slug)).To(gomega.Equal(ExitOK))
		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.BeEmpty())

		seed()
		gomega.Expect(release("the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due")).
			To(gomega.Equal(ExitOK))
		records, _ = deps.Store.All()
		gomega.Expect(records).To(gomega.BeEmpty())
	})

	ginkgo.It("joins a re-parked watch by its new event text instead of minting a duplicate", func() {
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due",
			"2026-12-14T18:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		newEvent := "the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due"
		gomega.Expect(register(
			newEvent, "2026-12-14T20:00:00+01:00", "topic:AI Character Studio", "session-a",
		)).To(gomega.Equal(ExitOK))
		// Same event text again, without --repark: joins the same record.
		gomega.Expect(register(
			newEvent, "2026-12-14T20:00:00+01:00", "topic:AI Character Studio", "session-b",
		)).To(gomega.Equal(ExitOK))
		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].Sessions).To(gomega.ConsistOf("session-a", "session-b"))
	})

	ginkgo.It("registers a second watch for a different subject", func() {
		gomega.Expect(register(
			"the Echo Sky Run topic's defer_date 2026-12-14T18:00+01:00 comes due",
			"2026-12-14T18:00:00+01:00",
			"topic:Echo Sky Run",
			"session-b",
		)).To(gomega.Equal(ExitOK))
		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due",
			"2026-12-14T20:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(2))
	})

	ginkgo.It("does not re-park a plain join against a due watch", func() {
		e1 := "the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due"
		gomega.Expect(register(e1, "2026-12-14T18:00:00+01:00", "topic:AI Character Studio", "session-a")).
			To(gomega.Equal(ExitOK))
		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), deps, []string{
			"register", "--event", e1, "--recheck", "2026-12-14T20:00:00+01:00", "--session", "session-b",
		}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].ReparkCount).To(gomega.Equal(0))
		gomega.Expect(records[0].Event).To(gomega.Equal(e1))
		gomega.Expect(records[0].RecheckAt).To(gomega.Equal("2026-12-14T18:00:00+01:00"))
		gomega.Expect(records[0].Sessions).To(gomega.ConsistOf("session-a", "session-b"))
	})

	ginkgo.It("reuses the subject's watch even while it is still future — one watch per subject", func() {
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due",
			"2026-12-14T18:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due",
			"2026-12-14T20:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].Event).To(gomega.Equal(
			"the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due"))
		gomega.Expect(records[0].RecheckAt).To(gomega.Equal("2026-12-14T20:00:00+01:00"))
		gomega.Expect(records[0].ReparkCount).To(gomega.Equal(1))
	})

	ginkgo.It("defaults the subject from --task so a task re-park also reuses its due watch", func() {
		run := func(event string, recheck string) int {
			var stdout, stderr bytes.Buffer
			return RunCLI(context.Background(), deps, []string{
				"register",
				"--task", "Some Task",
				"--event", event,
				"--recheck", recheck,
				"--session", "session-a",
			}, &stdout, &stderr)
		}
		gomega.Expect(run(
			"wait on the deploy window 2026-12-14T18:00+01:00",
			"2026-12-14T18:00:00+01:00",
		)).To(gomega.Equal(ExitOK))
		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		gomega.Expect(run(
			"wait on the deploy window 2026-12-14T20:00+01:00",
			"2026-12-14T20:00:00+01:00",
		)).To(gomega.Equal(ExitOK))
		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].Subject).To(gomega.Equal("task:Some Task"))
		gomega.Expect(records[0].ReparkCount).To(gomega.Equal(1))
	})

	ginkgo.It("keeps park_event resolvable and stacks no second later-line across two task re-park cycles", func() {
		run := func(event string, recheck string) int {
			var stdout, stderr bytes.Buffer
			return RunCLI(context.Background(), deps, []string{
				"register",
				"--task", "Some Task",
				"--event", event,
				"--recheck", recheck,
				"--session", "session-a",
			}, &stdout, &stderr)
		}
		e1 := "wait on the deploy window 2026-12-14T18:00+01:00"
		e2 := "wait on the deploy window 2026-12-14T20:00+01:00"
		e3 := "wait on the deploy window 2026-12-14T22:00+01:00"
		gomega.Expect(run(e1, "2026-12-14T18:00:00+01:00")).To(gomega.Equal(ExitOK))

		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		gomega.Expect(run(e2, "2026-12-14T20:00:00+01:00")).To(gomega.Equal(ExitOK))

		// 20:00+01:00 is 19:00Z; the second watch has come due and the new
		// re-check (22:00+01:00 = 21:00Z) is still in the future.
		now = time.Date(2026, 12, 14, 20, 30, 0, 0, time.UTC)
		gomega.Expect(run(e3, "2026-12-14T22:00:00+01:00")).To(gomega.Equal(ExitOK))

		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].ReparkCount).To(gomega.Equal(2))
		parkEvent := lastFieldValue("park_event")
		gomega.Expect(parkEvent).To(gomega.Equal(e3))
		found := deps.Store.Find(parkEvent)
		gomega.Expect(found).NotTo(gomega.BeNil(), "park_event must resolve to the watch")
		gomega.Expect(found.Slug).To(gomega.Equal(records[0].Slug))

		payload, err := os.ReadFile(taskPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		text := string(payload)
		gomega.Expect(strings.Count(text, "later (on ")).To(gomega.Equal(1), "one later-line, not one per cycle")
		gomega.Expect(text).To(gomega.ContainSubstring("later (on " + e3 + ")"))
		gomega.Expect(text).NotTo(gomega.ContainSubstring("later (on " + e1 + ")"))
	})

	ginkgo.It("serialises two concurrent re-parks of one due subject onto one record", func() {
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due",
			"2026-12-14T18:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		var wg sync.WaitGroup
		for _, event := range []string{
			"the AI Character Studio topic's defer_date 2026-12-14T20:00+01:00 comes due",
			"the AI Character Studio topic's defer_date 2026-12-14T21:00+01:00 comes due",
		} {
			wg.Add(1)
			go func(event string) {
				defer wg.Done()
				register(event, "2026-12-14T20:00:00+01:00", "topic:AI Character Studio", "session-a")
			}(event)
		}
		wg.Wait()
		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].ReparkCount).To(gomega.Equal(2))
	})

	ginkgo.It("keeps a key carrying path separators inside the store directory", func() {
		outside := filepath.Clean(filepath.Join(dir, "..", "settings.json"))
		gomega.Expect(os.WriteFile(outside, []byte("sentinel"), 0o644)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Remove(outside) })

		gomega.Expect(register(
			"../settings",
			"2026-12-14T18:00:00+01:00",
			"topic:probe",
			"session-a",
		)).To(gomega.Equal(ExitOK))

		content, err := os.ReadFile(outside)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(content)).To(gomega.Equal("sentinel"))
		records, _ := deps.Store.All()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].Slug).To(gomega.HavePrefix("settings-"))
	})

	ginkgo.It("replaces a peer's previous later-line on a re-park", func() {
		registerTask := func(task string, session string, event string, recheck string) int {
			var stdout, stderr bytes.Buffer
			return RunCLI(context.Background(), deps, []string{
				"register", "--task", task, "--event", event, "--recheck", recheck, "--session", session,
			}, &stdout, &stderr)
		}
		e1 := "wait on the deploy window 2026-12-14T18:00+01:00"
		e2 := "wait on the deploy window 2026-12-14T20:00+01:00"
		gomega.Expect(registerTask("Some Task", "session-a", e1, "2026-12-14T18:00:00+01:00")).
			To(gomega.Equal(ExitOK))
		gomega.Expect(registerTask("Peer Task", "session-b", e1, "2026-12-14T18:00:00+01:00")).
			To(gomega.Equal(ExitOK))
		now = time.Date(2026, 12, 14, 17, 40, 48, 0, time.UTC)
		gomega.Expect(registerTask("Some Task", "session-a", e2, "2026-12-14T20:00:00+01:00")).
			To(gomega.Equal(ExitOK))

		peerPayload, err := os.ReadFile(filepath.Join(dir, "Peer Task.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		peerText := string(peerPayload)
		gomega.Expect(strings.Count(peerText, "later (on ")).To(gomega.Equal(1))
		gomega.Expect(peerText).To(gomega.ContainSubstring("later (on " + e2 + ")"))
		gomega.Expect(peerText).NotTo(gomega.ContainSubstring("later (on " + e1 + ")"))
	})

	ginkgo.It("replaces both an old and a new later-line with one line", func() {
		text := "# Progress\n\n- later (on old): a\n- later (on new): b\n"
		updated := replaceOrInsertKeys(text, []string{"new", "old"}, "- later (on new): c")
		gomega.Expect(strings.Count(updated, "later (on ")).To(gomega.Equal(1))
		gomega.Expect(updated).To(gomega.ContainSubstring("- later (on new): c"))
		gomega.Expect(updated).NotTo(gomega.ContainSubstring("later (on old)"))
	})

	ginkgo.It("emits subject in list --json only for watches that carry one", func() {
		gomega.Expect(register(
			"the AI Character Studio topic's defer_date 2026-12-14T18:00+01:00 comes due",
			"2026-12-14T18:00:00+01:00",
			"topic:AI Character Studio",
			"session-a",
		)).To(gomega.Equal(ExitOK))
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), deps, []string{"list", "--json"}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"subject": "topic:AI Character Studio"`))

		plainDeps := &Deps{
			Now:      deps.Now,
			Store:    &Store{Dir: ginkgo.GinkgoT().TempDir()},
			Liveness: deps.Liveness,
			VaultCLI: deps.VaultCLI,
		}
		var plain, plainErr bytes.Buffer
		code = RunCLI(context.Background(), plainDeps, []string{
			"register", "--event", "deploy window", "--recheck", "2026-12-14T18:00:00+01:00",
			"--session", "session-a",
		}, &plain, &plainErr)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		plain.Reset()
		code = RunCLI(context.Background(), plainDeps, []string{"list", "--json"}, &plain, &plainErr)
		gomega.Expect(code).To(gomega.Equal(ExitOK))
		gomega.Expect(plain.String()).NotTo(gomega.ContainSubstring(`"subject"`))
	})
})

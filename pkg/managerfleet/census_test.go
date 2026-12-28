// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// deadPID is a pid no process holds, the one pkg's own registry specs use.
const deadPID = 999999

// testVault is the name the fixture vault is configured under.
const testVault = "test-vault"

// fixedVaults is a VaultLister over a fixed list, or a fixed failure.
type fixedVaults struct {
	vaults []pkg.Vault
	err    error
}

func (f fixedVaults) List(context.Context) ([]pkg.Vault, error) {
	return f.vaults, f.err
}

// fleet is one temp machine: a session registry, the manager registrations, the
// sweep gate's state directory and one vault. Every store is a real directory
// read by the real readers; the subject pages are ALSO registered in a fake
// vault-api index, because the census reads a subject's fields from the index now.
type fleet struct {
	sessions      string
	workerManager string
	state         string
	vault         string
	base          sweepgate.Config
	// rows is the fake vault-api index. Every page the fixture writes is registered
	// here too, so a spec's page and its index row agree — unless the spec overrides
	// one, which is what the disagreement specs do.
	rows *indexRows
}

// indexRows is a fake VaultTaskRows backed by the fixture vault on disk, so every
// page a spec writes is also served by the index — unless the spec overrides a
// row, which is how a disagreement spec makes the index differ from the page.
type indexRows struct {
	dir       string
	overrides map[string][]pkg.VaultAPIRow
	err       error
}

func newIndexRows(dir string) *indexRows {
	return &indexRows{dir: dir, overrides: map[string][]pkg.VaultAPIRow{}}
}

func (r *indexRows) ListVault(
	_ context.Context,
	kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	if r.err != nil {
		return nil, r.err
	}
	if vault != testVault {
		return nil, nil
	}
	rows := r.rowsFromDisk(kind)
	for _, override := range r.overrides[kind] {
		replaced := false
		for i := range rows {
			if rows[i].Title == override.Title {
				rows[i] = override
				replaced = true
			}
		}
		if !replaced {
			rows = append(rows, override)
		}
	}
	return rows, nil
}

// Page serves one record's typed frontmatter, as the task record endpoint does.
func (r *indexRows) Page(
	_ context.Context,
	kind, id, _ string,
) (pkg.VaultAPIPage, error) {
	if r.err != nil {
		return pkg.VaultAPIPage{}, r.err
	}
	folder, ok := indexFolderFor(kind)
	if !ok {
		return pkg.VaultAPIPage{}, nil
	}
	raw, readErr := os.ReadFile(filepath.Join(r.dir, folder, id+".md"))
	if readErr != nil {
		return pkg.VaultAPIPage{}, nil
	}
	return pkg.VaultAPIPage{Frontmatter: indexFrontmatter(string(raw))}, nil
}

// indexFrontmatter parses the fixture's own scalar frontmatter lines into the
// typed map the record endpoint serves.
func indexFrontmatter(raw string) map[string]any {
	fields := map[string]any{}
	lines := strings.Split(raw, "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != "---" {
		return fields
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		trimmed := strings.Trim(strings.TrimSpace(value), `"'`)
		switch trimmed {
		case "true":
			fields[strings.TrimSpace(key)] = true
		case "false":
			fields[strings.TrimSpace(key)] = false
		default:
			fields[strings.TrimSpace(key)] = trimmed
		}
	}
	return fields
}

// rowsFromDisk serves the rows vault-api would hold for the fixture's pages.
func (r *indexRows) rowsFromDisk(kind string) []pkg.VaultAPIRow {
	folder, ok := indexFolderFor(kind)
	if !ok {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(r.dir, folder))
	if err != nil {
		return nil
	}
	rows := make([]pkg.VaultAPIRow, 0, len(entries))
	for _, entry := range entries {
		title := strings.TrimSuffix(entry.Name(), ".md")
		if title == entry.Name() {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(r.dir, folder, entry.Name()))
		if readErr != nil {
			continue
		}
		rows = append(rows, indexRowFromPage(title, string(raw)))
	}
	return rows
}

// put replaces one row, so a spec can make the index disagree with its page.
func (r *indexRows) put(kind string, row pkg.VaultAPIRow) {
	rows := make([]pkg.VaultAPIRow, 0, len(r.overrides[kind])+1)
	for _, existing := range r.overrides[kind] {
		if existing.Title != row.Title {
			rows = append(rows, existing)
		}
	}
	r.overrides[kind] = append(rows, row)
}

// indexFolderFor maps a row kind to the folder its fixture pages live in.
func indexFolderFor(kind string) (string, bool) {
	switch kind {
	case "task":
		return "25 Tasks", true
	case "goal":
		return "24 Goals", true
	case "topic":
		return "23 Topics", true
	}
	return "", false
}

// indexRowFromPage builds the row vault-api would serve for a fixture page.
func indexRowFromPage(title, raw string) pkg.VaultAPIRow {
	running, runningSet := scalarPresent(raw, "running")
	return pkg.VaultAPIRow{
		ID:         title,
		Title:      title,
		Vault:      testVault,
		Status:     scalar(raw, "status"),
		DeferDate:  scalar(raw, "defer_date"),
		Flag:       scalar(raw, "flag") == "true",
		FlagSetBy:  scalar(raw, "flag_set_by"),
		Running:    strings.EqualFold(running, "true"),
		RunningSet: runningSet,
		Stopped:    scalar(raw, "stopped") == "true",
	}
}

// scalarPresent reads one scalar and reports whether the key was there at all —
// `running` absent and `running: false` are different answers.
func scalarPresent(frontmatter, key string) (string, bool) {
	for _, line := range strings.Split(frontmatter, "\n") {
		trimmed := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(trimmed, key+":"); ok {
			return strings.Trim(strings.TrimSpace(rest), `"'`), true
		}
	}
	return "", false
}

// scalar reads one top-level frontmatter scalar out of the text a fixture wrote.
//
// Deliberately naive: it exists so a spec's page and its index row come from the
// SAME input, not so the test can re-implement a YAML parser.
func scalar(frontmatter, key string) string {
	for _, line := range strings.Split(frontmatter, "\n") {
		trimmed := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(trimmed, key+":"); ok {
			return strings.Trim(strings.TrimSpace(rest), `"'`)
		}
	}
	return ""
}

func newFleet() *fleet {
	root := GinkgoT().TempDir()
	f := &fleet{
		sessions:      filepath.Join(root, "sessions"),
		workerManager: filepath.Join(root, "worker-manager"),
		state:         filepath.Join(root, "sweep-gate"),
		vault:         filepath.Join(root, "vault"),
		rows:          newIndexRows(filepath.Join(root, "vault")),
	}
	for _, dir := range []string{
		f.sessions, f.workerManager, f.state,
		filepath.Join(f.vault, "24 Goals"),
		filepath.Join(f.vault, "23 Topics"),
		filepath.Join(f.vault, "25 Tasks"),
	} {
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
	}
	// Every directory is pinned inside the temp root, and the store URL names a
	// port nothing listens on, so no spec reads the operator's own state.
	f.base = withFixtureSources(sweepgate.Config{
		StateDir:         f.state,
		SettledDir:       filepath.Join(root, "settled"),
		FeedDir:          filepath.Join(root, "attention"),
		HoldsPath:        filepath.Join(root, "session-holds.json"),
		PredispatchDir:   filepath.Join(root, "predispatch"),
		WorkerManagerDir: f.workerManager,
		RegistryDir:      f.sessions,
		HeartbeatDir:     filepath.Join(root, "live"),
		ToolMarkerDir:    filepath.Join(root, "attention"),
		TranscriptDir:    filepath.Join(root, "projects"),
		StoreURL:         "http://127.0.0.1:1",
	})
	return f
}

func write(path, content string) {
	Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
}

// session writes one registry entry. The pid decides whether it is live.
func (f *fleet) session(sessionID, name string, pid int) {
	write(filepath.Join(f.sessions, sessionID+".json"),
		fmt.Sprintf(`{"sessionId":%q,"pid":%d,"name":%q,"status":"idle","cwd":%q}`,
			sessionID, pid, name, f.vault))
}

// manager writes a live session and its registration.
func (f *fleet) manager(sessionID, branch, subject, vault string) {
	f.session(sessionID, subject+" Manager", os.Getpid())
	write(filepath.Join(f.workerManager, sessionID+".json"),
		fmt.Sprintf(`{"subject":%q,"branch":%q,"vault":%q}`, subject, branch, vault))
}

func (f *fleet) goal(name, status string) {
	f.goalWith(name, "status: "+status+"\n")
}

// goalWith writes a goal page carrying the given frontmatter lines verbatim, so a
// spec can put `running: false` on the page without a stand-down marker beside it.
func (f *fleet) goalWith(name, frontmatter string) {
	write(filepath.Join(f.vault, "24 Goals", name+".md"),
		"---\n"+frontmatter+"---\nTags:\n")
}

func (f *fleet) topic(name string, goals ...string) {
	body := "---\npage_type: topic\nstatus: in_progress\n---\n## Goals\n\n"
	for _, goal := range goals {
		body += "- [[" + goal + "]]\n"
	}
	write(filepath.Join(f.vault, "23 Topics", name+".md"), body)
}

// task writes a task page under goal with the given extra frontmatter lines.
func (f *fleet) task(name, goal, frontmatter string) {
	write(filepath.Join(f.vault, "25 Tasks", name+".md"),
		"---\n"+frontmatter+"goals:\n  - \"[["+goal+"]]\"\n---\n# Tasks\n")
}

func (f *fleet) registry() pkg.SessionRegistry {
	return pkg.NewSessionRegistry(f.sessions)
}

func (f *fleet) census() *managerfleet.Census {
	return f.censusOver(fixedVaults{vaults: []pkg.Vault{{Name: testVault, Path: f.vault}}})
}

// censusOver builds the census over a given vault list, on the pinned clock.
func (f *fleet) censusOver(vaults pkg.VaultLister) *managerfleet.Census {
	return managerfleet.NewCensus(
		f.registry(),
		vaults,
		f.rows,
		f.base,
		libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(censusNow)
		}),
	)
}

// rowFor returns the report's row for one session, failing when it has none.
func rowFor(report managerfleet.Report, sessionID string) managerfleet.Row {
	for _, row := range report.Managers {
		if row.SessionID == sessionID {
			return row
		}
	}
	Fail("the census has no row for session " + sessionID)
	return managerfleet.Row{}
}

var _ = Describe("Enumerate", func() {
	ctx := context.Background()

	It("keeps the live goal and topic managers, sorted by subject", func() {
		f := newFleet()
		f.manager("s-goal", "goal", "Zeta Goal", testVault)
		f.manager("s-topic", "topic", "Alpha Topic", "/somewhere/Test-Vault")
		// Not census rows: the fleet manager has no subject page, a task
		// registration is a worker's, and a session with no registration is a tab.
		f.manager("s-fleet", "fleet", "Fleet", testVault)
		f.manager("s-task", "task", "Some Task", testVault)
		f.session("s-worker", "a worker", os.Getpid())
		// A registered manager whose process is gone is not live.
		f.session("s-dead", "Dead Goal Manager", deadPID)
		write(filepath.Join(f.workerManager, "s-dead.json"),
			`{"subject":"Dead Goal","branch":"goal","vault":"test-vault"}`)

		managers, err := managerfleet.Enumerate(ctx, f.registry(), f.workerManager)

		Expect(err).To(BeNil())
		Expect(managers).To(Equal([]managerfleet.Manager{
			{
				SessionID: "s-topic", Name: "Alpha Topic Manager",
				Kind: managerfleet.KindTopic, Subject: "Alpha Topic", Vault: testVault,
			},
			{
				SessionID: "s-goal", Name: "Zeta Goal Manager",
				Kind: managerfleet.KindGoal, Subject: "Zeta Goal", Vault: testVault,
			},
		}))
	})

	It("lists a live session whose registration cannot be parsed, with the reason", func() {
		// Its tier is unknown, so it cannot be filtered — and dropping it would make
		// a manager invisible. It is listed and the census refuses to bucket it.
		f := newFleet()
		f.session("s-broken", "Broken Manager", os.Getpid())
		write(filepath.Join(f.workerManager, "s-broken.json"), `{"subject":`)

		managers, err := managerfleet.Enumerate(ctx, f.registry(), f.workerManager)

		Expect(err).To(BeNil())
		Expect(managers).To(HaveLen(1))
		Expect(managers[0].SessionID).To(Equal("s-broken"))
		Expect(managers[0].Unreadable).To(Equal("manager registration is unreadable"))
		Expect(managers[0].Kind).To(BeEmpty())
	})

	It("counts a session listed under two registry entries once", func() {
		f := newFleet()
		f.manager("s-goal", "goal", "Zeta Goal", testVault)
		write(filepath.Join(f.sessions, "second-entry.json"),
			fmt.Sprintf(`{"sessionId":"s-goal","pid":%d,"name":"renamed"}`, os.Getpid()))

		managers, err := managerfleet.Enumerate(ctx, f.registry(), f.workerManager)

		Expect(err).To(BeNil())
		Expect(managers).To(HaveLen(1))
	})

	It("errors when the session registry cannot be read", func() {
		// "No managers" and "could not ask" must differ.
		f := newFleet()
		Expect(os.RemoveAll(f.sessions)).To(Succeed())

		_, err := managerfleet.Enumerate(ctx, f.registry(), f.workerManager)

		Expect(err).NotTo(BeNil())
	})
})

var _ = Describe("Census", func() {
	ctx := context.Background()

	It("buckets every live manager from its subject page and tracked tasks", func() {
		f := newFleet()

		f.goal("Working Goal", "in_progress")
		f.task("Ready Task", "Working Goal", "status: next\nphase: planning\n")
		f.task("Done Task", "Working Goal", "status: completed\nphase: done\n")
		f.manager("s-working", "goal", "Working Goal", testVault)

		f.goal("Review Goal", "in_progress")
		f.task("Review Task", "Review Goal", "status: in_progress\nphase: human_review\n")
		f.manager("s-review", "goal", "Review Goal", testVault)

		f.goal("Waiting Goal", "in_progress")
		f.task("Deferred Task", "Waiting Goal",
			"status: in_progress\nphase: execution\ndefer_date: \"2099-01-01\"\n")
		f.task("Blocked Task", "Waiting Goal",
			"status: next\nphase: planning\nblocked_by: ['[[Deferred Task]]']\n")
		f.manager("s-waiting", "goal", "Waiting Goal", testVault)

		f.goal("Closed Goal", "completed")
		f.task("Leftover Task", "Closed Goal", "status: next\nphase: planning\n")
		f.manager("s-closed", "goal", "Closed Goal", testVault)

		f.goalWith("Stopped Goal", "status: in_progress\nrunning: false\n")
		f.task("Stopped Task", "Stopped Goal", "status: next\nphase: planning\n")
		f.manager("s-stopped", "goal", "Stopped Goal", testVault)

		f.topic("Fleet Topic", "Working Goal", "Review Goal")
		f.manager("s-topic", "topic", "Fleet Topic", testVault)

		report, err := f.census().Run(ctx)

		Expect(err).To(BeNil())
		Expect(report.GeneratedAt).To(Equal(censusNow.Format(time.RFC3339)))

		working := rowFor(report, "s-working")
		Expect(working.Bucket).To(Equal(managerfleet.BucketWorking))
		Expect(working.Reason).To(Equal("1 runnable task"))
		Expect(working.Kind).To(Equal("goal"))
		Expect(working.Name).To(Equal("Working Goal Manager"))
		Expect(working.Vault).To(Equal(testVault))
		Expect(working.Counts).To(Equal(managerfleet.Counts{Runnable: 1, Terminal: 1}))

		review := rowFor(report, "s-review")
		Expect(review.Bucket).To(Equal(managerfleet.BucketWaitOperator))
		Expect(review.Reason).To(Equal("waits on your review: Review Task"))

		waiting := rowFor(report, "s-waiting")
		Expect(waiting.Bucket).To(Equal(managerfleet.BucketWaitExternal))
		Expect(waiting.Reason).To(Equal("all 2 open tasks are deferred, blocked or held"))
		Expect(waiting.Counts.External).To(Equal(2))

		closed := rowFor(report, "s-closed")
		Expect(closed.Bucket).To(Equal(managerfleet.BucketReadyClose))
		Expect(closed.Reason).To(Equal("goal page is completed"))

		stopped := rowFor(report, "s-stopped")
		Expect(stopped.Bucket).To(Equal(managerfleet.BucketWaitOperator))
		Expect(stopped.Reason).To(Equal("stood down with 1 runnable task — only you release it"))

		// A topic tracks the tasks of the goals it declares.
		topic := rowFor(report, "s-topic")
		Expect(topic.Kind).To(Equal("topic"))
		Expect(topic.Bucket).To(Equal(managerfleet.BucketWorking))
		Expect(topic.Counts).To(Equal(managerfleet.Counts{Runnable: 1, Operator: 1, Terminal: 1}))

		subjects := make([]string, 0, len(report.Managers))
		for _, row := range report.Managers {
			subjects = append(subjects, row.Subject)
		}
		Expect(subjects).To(Equal([]string{
			"Closed Goal", "Fleet Topic", "Review Goal", "Stopped Goal", "Waiting Goal", "Working Goal",
		}))
		Expect(report.Counts).To(Equal(managerfleet.BucketCounts{
			Working: 2, WaitOperator: 2, WaitExternal: 1, ReadyClose: 1,
		}))
	})

	It("reads the page's running: false as a stand-down with no marker", func() {
		// The census must read the PREFERRED signal, not the markers alone: a page
		// carrying `running: false` and no `.stopped` file is a deliberate stand-down,
		// and a census that saw only the markers would call it working and drive it.
		f := newFleet()
		f.goalWith("Page Stopped Goal", "status: in_progress\nrunning: false\n")
		f.task("Page Stopped Task", "Page Stopped Goal", "status: next\nphase: planning\n")
		f.manager("s-page-stopped", "goal", "Page Stopped Goal", testVault)

		report, err := f.census().Run(ctx)

		Expect(err).To(BeNil())
		row := rowFor(report, "s-page-stopped")
		Expect(row.Stopped).To(BeTrue(), "running: false is a stand-down with no marker")
		Expect(row.Bucket).To(Equal(managerfleet.BucketWaitOperator))
		Expect(row.Reason).To(Equal("stood down with 1 runnable task — only you release it"))
	})

	It("counts a task whose blocker is completed as runnable", func() {
		f := newFleet()
		f.goal("Unblocked Goal", "in_progress")
		f.task("Blocker", "Unblocked Goal", "status: completed\nphase: done\n")
		f.task("Follow-Up", "Unblocked Goal",
			"status: next\nphase: planning\nblocked_by: ['[[Blocker]]']\n")
		f.manager("s-unblocked", "goal", "Unblocked Goal", testVault)

		report, err := f.census().Run(ctx)

		Expect(err).To(BeNil())
		row := rowFor(report, "s-unblocked")
		Expect(row.Bucket).To(Equal(managerfleet.BucketWorking))
		Expect(row.Counts).To(Equal(managerfleet.Counts{Runnable: 1, Terminal: 1}))
	})

	It("reads a live worker under a subject with nothing runnable as WORKING", func() {
		f := newFleet()
		f.goal("Busy Goal", "in_progress")
		f.task("Held Task", "Busy Goal",
			"status: hold\nphase: execution\nclaude_session_id: s-worker\n")
		f.session("s-worker", "a worker", os.Getpid())
		f.manager("s-busy", "goal", "Busy Goal", testVault)

		report, err := f.census().Run(ctx)

		Expect(err).To(BeNil())
		row := rowFor(report, "s-busy")
		Expect(row.Bucket).To(Equal(managerfleet.BucketWorking))
		Expect(row.Reason).To(Equal("1 live worker"))
		Expect(row.Counts).To(Equal(managerfleet.Counts{External: 1, LiveWorkers: 1}))
	})

	// A parked worker is reported and decides nothing: the same subject with a live
	// worker is WORKING (above), with a parked one it stays where its tasks put it.
	It("reports a parked worker without letting it change the bucket", func() {
		f := newFleet()
		f.goal("Parked Goal", "in_progress")
		f.task("Held Task", "Parked Goal",
			"status: hold\nphase: execution\nclaude_session_id: s-worker\n")
		// Alive and sitting on an open gate: the census's own spelling of a parked
		// session (the registry's transient `waiting` status alone is not a gate).
		write(filepath.Join(f.sessions, "s-worker.json"),
			fmt.Sprintf(`{"sessionId":"s-worker","pid":%d,"name":"a worker","status":"waiting"}`,
				os.Getpid()))
		Expect(os.MkdirAll(f.base.FeedDir, 0o700)).To(Succeed())
		write(filepath.Join(f.base.FeedDir, "s-worker.events.jsonl"),
			`{"type":"open","item_id":"item-1","session_id":"s-worker","kind":"permission","event":"PermissionRequest","detail":"seeded park"}`+"\n")
		f.manager("s-parked", "goal", "Parked Goal", testVault)

		report, err := f.census().Run(ctx)

		Expect(err).To(BeNil())
		row := rowFor(report, "s-parked")
		Expect(row.Bucket).To(Equal(managerfleet.BucketWaitExternal))
		Expect(row.Reason).To(Equal("the only open task is deferred, blocked or held"))
		Expect(row.Counts).To(Equal(managerfleet.Counts{External: 1, ParkedWorkers: 1}))
	})

	DescribeTable("answers UNRESOLVED with the reason, never a guessed bucket",
		func(arrange func(f *fleet), reason string) {
			f := newFleet()
			f.goal("Real Goal", "completed")
			arrange(f)

			report, err := f.census().Run(ctx)

			Expect(err).To(BeNil())
			row := rowFor(report, "s-odd")
			Expect(row.Bucket).To(Equal(managerfleet.BucketUnresolved))
			Expect(row.Reason).To(ContainSubstring(reason))
			Expect(report.Counts).To(Equal(managerfleet.BucketCounts{Unresolved: 1}))
		},
		Entry("a subject with no page",
			func(f *fleet) { f.manager("s-odd", "goal", "Ghost Goal", testVault) },
			`subject does not resolve in vault test-vault: no subject page for "Ghost Goal"`),
		Entry("a subject registered under the other tier",
			func(f *fleet) { f.manager("s-odd", "topic", "Real Goal", testVault) },
			"registered as a topic but the page is a goal"),
		Entry("a vault that is not configured",
			func(f *fleet) { f.manager("s-odd", "goal", "Real Goal", "elsewhere") },
			`vault "elsewhere" is not a configured vault`),
		// The page says completed, but the tasks cannot be read: the census does not
		// answer READY-CLOSE from half of its inputs.
		Entry("a vault whose tasks directory cannot be listed",
			func(f *fleet) {
				f.manager("s-odd", "goal", "Real Goal", testVault)
				Expect(os.RemoveAll(filepath.Join(f.vault, "25 Tasks"))).To(Succeed())
			},
			"tasks of vault test-vault could not be read"),
		Entry("a registration that names no subject",
			func(f *fleet) { f.manager("s-odd", "goal", "", testVault) },
			"manager registration names no subject"),
		Entry("a registration that cannot be parsed",
			func(f *fleet) {
				f.session("s-odd", "Broken Manager", os.Getpid())
				write(filepath.Join(f.workerManager, "s-odd.json"), `{"subject":`)
			},
			"manager registration is unreadable"),
	)

	It("answers UNRESOLVED for every manager when the vaults cannot be listed", func() {
		f := newFleet()
		f.goal("Real Goal", "in_progress")
		f.manager("s-goal", "goal", "Real Goal", testVault)
		census := f.censusOver(fixedVaults{err: errors.Errorf(ctx, "vault-cli is not installed")})

		report, err := census.Run(ctx)

		Expect(err).To(BeNil())
		Expect(rowFor(report, "s-goal").Bucket).To(Equal(managerfleet.BucketUnresolved))
		Expect(rowFor(report, "s-goal").Reason).To(Equal("configured vaults could not be listed"))
	})

	It("errors, rather than answering an empty fleet, when the registry cannot be read", func() {
		f := newFleet()
		Expect(os.RemoveAll(f.sessions)).To(Succeed())

		_, err := f.census().Run(ctx)

		Expect(err).NotTo(BeNil())
	})

	// A cancelled census is refused whole: a cut-short pass must never hand back
	// rows, least of all rows that read UNRESOLVED because their reads were cancelled.
	It("errors, rather than answering a partial fleet, when the context is cancelled", func() {
		f := newFleet()
		f.goal("Real Goal", "in_progress")
		f.manager("s-goal", "goal", "Real Goal", testVault)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		report, err := f.census().Run(cancelled)

		Expect(err).NotTo(BeNil())
		Expect(report.Managers).To(BeEmpty())
	})

	It("serves the report as the documented JSON shape", func() {
		f := newFleet()
		f.goal("Working Goal", "in_progress")
		f.task("Ready Task", "Working Goal", "status: next\nphase: planning\n")
		f.manager("s-working", "goal", "Working Goal", testVault)

		body, err := f.census().Serve(ctx)

		key := managerfleet.StateKey(managerfleet.BucketWorking, []managerfleet.TaskFacts{
			{Name: "Ready Task", Status: "next", Phase: "planning"},
		})
		Expect(err).To(BeNil())
		Expect(body).To(MatchJSON(`{
			"generated_at": "` + censusNow.Format(time.RFC3339) + `",
			"managers": [{
				"session_id": "s-working",
				"name": "Working Goal Manager",
				"kind": "goal",
				"subject": "Working Goal",
				"vault": "test-vault",
				"bucket": "WORKING",
				"reason": "1 runnable task",
				"counts": {"runnable": 1, "operator": 0, "external": 0, "terminal": 0, "live_workers": 0, "parked_workers": 0},
				"state_key": "` + key + `",
				"driven": false,
				"wake": "",
				"park_count": 0,
				"subject_defer_date": ""
			}],
			"counts": {"working": 1, "wait_operator": 0, "wait_external": 0, "ready_close": 0, "unresolved": 0}
		}`))
	})

	It("serves an empty fleet as an empty list, not null", func() {
		f := newFleet()

		body, err := f.census().Serve(ctx)

		Expect(err).To(BeNil())
		var decoded map[string]json.RawMessage
		Expect(json.Unmarshal(body, &decoded)).To(Succeed())
		Expect(string(decoded["managers"])).To(Equal("[]"))
	})
})

var _ = Describe("subject page disagreement", func() {
	ctx := context.Background()

	It("takes the subject's status from the index when the page says otherwise", func() {
		// The page on disk says completed; the index row says in_progress. The
		// census reads the index, so the row must NOT close on "goal page is
		// completed" — a reader that still parsed the page would.
		f := newFleet()
		f.goal("Split Goal", "completed")
		f.task("Open Task", "Split Goal", "status: in_progress\nphase: execution\n")
		f.manager("s-split", "goal", "Split Goal", testVault)
		f.rows.put("goal", pkg.VaultAPIRow{
			Title: "Split Goal", Vault: testVault, Status: "in_progress",
		})

		report, err := f.census().Run(ctx)

		Expect(err).To(BeNil())
		row := rowFor(report, "s-split")
		Expect(row.Bucket).NotTo(Equal(managerfleet.BucketReadyClose))
		Expect(row.Reason).NotTo(Equal("goal page is completed"))
	})

	It("takes the subject's status from the index when the index says completed", func() {
		// The reverse direction: the page says in_progress, the index row says
		// completed. A reader that ignored the index would see a runnable task.
		f := newFleet()
		f.goal("Index Closed Goal", "in_progress")
		f.task("Leftover Task", "Index Closed Goal", "status: next\nphase: planning\n")
		f.manager("s-index-closed", "goal", "Index Closed Goal", testVault)
		f.rows.put("goal", pkg.VaultAPIRow{
			Title: "Index Closed Goal", Vault: testVault, Status: "completed",
		})

		report, err := f.census().Run(ctx)

		Expect(err).To(BeNil())
		row := rowFor(report, "s-index-closed")
		Expect(row.Bucket).To(Equal(managerfleet.BucketReadyClose))
		Expect(row.Reason).To(Equal("goal page is completed"))
	})
})

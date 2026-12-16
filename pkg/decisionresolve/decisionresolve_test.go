// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package decisionresolve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/decisionresolve"
)

func TestDecisionResolve(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "decision-resolve suite")
}

// The cases were captured from `scripts/task-decision-resolver.py` before this port: each
// status, both refusal arms and the two CLI usage arms, over the same fixture.
type parityCase struct {
	Name         string   `json:"name"`
	Task         string   `json:"task"`
	Argv         []string `json:"argv"`
	WantLine     string   `json:"want_line"`
	WantStatus   string   `json:"want_status"`
	WantReasonPF string   `json:"want_reason_prefix"`
	WantStderr   string   `json:"want_stderr"`
	WantExit     int      `json:"want_exit"`
}

// fakeVaultAPIClient serves the fixture rows, task bodies and decision records, and an
// outage on demand.
//
// It is the seam the resolver now reads through: a spec writes rows and records and
// asserts the ROW answer, which is what proves the resolver no longer derives its
// answer from a page it read off disk itself.
type fakeVaultAPIClient struct {
	rows         []decisionresolve.TaskRow
	bodies       map[string]string
	decisions    []decisionresolve.DecisionRecord
	rowsErr      error
	bodyErr      error
	decisionsErr error
}

func (f *fakeVaultAPIClient) TaskRows(
	context.Context, string,
) ([]decisionresolve.TaskRow, error) {
	if f.rowsErr != nil {
		return nil, f.rowsErr
	}
	return f.rows, nil
}

func (f *fakeVaultAPIClient) TaskBody(_ context.Context, id, _ string) (string, error) {
	if f.bodyErr != nil {
		return "", f.bodyErr
	}
	body, ok := f.bodies[id]
	if !ok {
		return "", errors.New("no such task body")
	}
	return body, nil
}

func (f *fakeVaultAPIClient) Decisions(
	context.Context, string,
) ([]decisionresolve.DecisionRecord, error) {
	if f.decisionsErr != nil {
		return nil, f.decisionsErr
	}
	return f.decisions, nil
}

// The fixture bodies are the text after the closing frontmatter fence, exactly as
// vault-api serves them (the leading newline after the fence kept).
const (
	taskNoneBody     = "\n# Impact\nnothing marked.\n"
	taskFlaggedBody  = "\nbody\n"
	taskHeadingBody  = "\n# Decision\n"
	taskAcceptedBody = "\nbody of the task\n"
	taskPendingBody  = "\nbody\n"
	taskMissingBody  = "\nbody\n"
	recordFooBody    = "\nthe decision text\n"
	recordBarBody    = "\nbar text\n"
)

// buildFixture is the row-and-record fixture the parity cases run against. It replaces
// the temp-dir page tree the cases were captured over: the resolver reads no page off
// disk, so the fixture is a client, not a directory.
func buildFixture() *fakeVaultAPIClient {
	return &fakeVaultAPIClient{
		rows: []decisionresolve.TaskRow{
			{ID: "task-none", Title: "Task None", Path: "25 Tasks/Task None.md", Vault: "vaultA",
				Status: "in_progress", TaskIdentifier: "11111111-1111-4111-8111-111111111111"},
			{ID: "task-flagged", Title: "Task Flagged", Path: "25 Tasks/Task Flagged.md", Vault: "vaultA",
				WideReachDecision: "pending", TaskIdentifier: "22222222-2222-4222-8222-222222222222"},
			{ID: "task-heading", Title: "Task Heading", Path: "25 Tasks/Task Heading.md", Vault: "vaultA",
				TaskIdentifier: "33333333-3333-4333-8333-333333333333"},
			{ID: "task-accepted", Title: "Task Accepted", Path: "25 Tasks/Task Accepted.md", Vault: "vaultA",
				TaskIdentifier:   "44444444-4444-4444-8444-444444444444",
				RequiredDecision: "TDR Foo"},
			{ID: "task-pending", Title: "Task PendingRecord", Path: "25 Tasks/Task PendingRecord.md", Vault: "vaultA",
				TaskIdentifier:   "55555555-5555-4555-8555-555555555555",
				RequiredDecision: "TDR Bar"},
			{ID: "task-missing", Title: "Task MissingRecord", Path: "25 Tasks/Task MissingRecord.md", Vault: "vaultA",
				TaskIdentifier:   "66666666-6666-4666-8666-666666666666",
				RequiredDecision: "TDR Nope"},
		},
		bodies: map[string]string{
			"task-none":     taskNoneBody,
			"task-flagged":  taskFlaggedBody,
			"task-heading":  taskHeadingBody,
			"task-accepted": taskAcceptedBody,
			"task-pending":  taskPendingBody,
			"task-missing":  taskMissingBody,
		},
		decisions: []decisionresolve.DecisionRecord{
			// The ack binds to the record's own body hash, which is what makes it evidence.
			{Name: "TDR Foo", RelatedTask: "44444444-4444-4444-8444-444444444444",
				AckedRevision: decisionresolve.BodyHash(recordFooBody), Body: recordFooBody},
			{Name: "TDR Bar", RelatedTask: "55555555-5555-4555-8555-555555555555", Body: recordBarBody},
		},
	}
}

func loadCases() []parityCase {
	data, err := os.ReadFile("testdata/parity.json")
	if err != nil {
		ginkgo.Fail("read fixture: " + err.Error())
	}
	var cases []parityCase
	if err := json.Unmarshal(data, &cases); err != nil {
		ginkgo.Fail("parse fixture: " + err.Error())
	}
	return cases
}

// fixtureRoot is the root the Python was run against when the cases were captured.
const fixtureRoot = "/tmp/tdr-root"

func writePage(path, content string) {
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("task-decision-resolver", func() {
	var root string

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
	})

	ginkgo.It("resolves every captured case to the Python's own answer", func() {
		cases := loadCases()
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		client := buildFixture()
		for _, tc := range cases {
			ginkgo.By(tc.Name)
			if tc.Argv != nil {
				stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
				argv := append([]string{}, tc.Argv...)
				for i, arg := range argv {
					if arg == "--root" {
						argv[i+1] = root
					}
				}
				gomega.Expect(decisionresolve.Run(context.Background(), client, argv, stdout, stderr)).
					To(gomega.Equal(tc.WantExit), tc.Name)
				gomega.Expect(stderr.String()).To(gomega.Equal(tc.WantStderr), tc.Name)
				continue
			}
			result := decisionresolve.Resolve(context.Background(), client, filepath.Join(root, tc.Task), root)
			if tc.WantLine != "" {
				line, err := decisionresolve.MarshalJSONLine(result)
				gomega.Expect(err).To(gomega.BeNil())
				gomega.Expect(line).To(gomega.Equal(replaceRoot(tc.WantLine, root)), tc.Name)
			}
			if tc.WantStatus != "" {
				gomega.Expect(result.Status).To(gomega.Equal(tc.WantStatus), tc.Name)
			}
			if tc.WantReasonPF != "" {
				gomega.Expect(result.Reason).To(gomega.HavePrefix(tc.WantReasonPF), tc.Name)
			}
			allowed := result.Status == decisionresolve.StatusAccepted || result.Status == decisionresolve.StatusNone
			wantExit := decisionresolve.ExitRefused
			if allowed {
				wantExit = decisionresolve.ExitAllowed
			}
			gomega.Expect(wantExit).To(gomega.Equal(tc.WantExit), tc.Name)
		}
	})

	ginkgo.It("takes the client's answer over the page on disk", func() {
		// The page on disk carries BOTH decision marks; the client's row and body say
		// the task carries neither. The client's answer must win — a resolver that still
		// read the page would answer pending.
		taskPath := filepath.Join(root, "vaultA/25 Tasks/Task None.md")
		writePage(taskPath, "---\ntask_identifier: 11111111-1111-4111-8111-111111111111\n"+
			"wide_reach_decision: pending\n---\n# Decision\n")
		result := decisionresolve.Resolve(context.Background(), buildFixture(), taskPath, root)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusNone))

		// And the other way round: the disk page carries no mark, the client's row does.
		writePage(taskPath, "---\ntask_identifier: 22222222-2222-4222-8222-222222222222\n---\nbody\n")
		client := buildFixture()
		client.rows[0].WideReachDecision = "pending"
		result = decisionresolve.Resolve(context.Background(), client, taskPath, root)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusPending))
	})

	ginkgo.It("fails closed when the vault-api is unavailable", func() {
		taskPath := filepath.Join(root, "vaultA/25 Tasks/Task Flagged.md")
		for _, tc := range []struct {
			name   string
			mutate func(*fakeVaultAPIClient)
		}{
			{"task rows", func(f *fakeVaultAPIClient) { f.rowsErr = pkg.ErrVaultAPIUnavailable }},
			{"task body", func(f *fakeVaultAPIClient) { f.bodyErr = pkg.ErrVaultAPIUnavailable }},
			{"decision records", func(f *fakeVaultAPIClient) { f.decisionsErr = pkg.ErrVaultAPIUnavailable }},
		} {
			client := buildFixture()
			tc.mutate(client)
			result := decisionresolve.Resolve(context.Background(), client, taskPath, root)
			gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusUnresolvable), tc.name)
		}
	})

	ginkgo.It("splits no-task from scan-failed on the post path", func() {
		client := buildFixture()
		// No vault root at all: a machine with no tasks is `no-task`, never a refusal —
		// refusing here would be a fleet-wide card outage on CI and fresh boxes. The
		// missing root is checked before the scan's own failure is reported, so an
		// unreachable client on such a host still answers `no-task`.
		missing := filepath.Join(root, "not-a-vault-root")
		noRoot := buildFixture()
		noRoot.rowsErr = pkg.ErrVaultAPIUnavailable
		result := decisionresolve.ResolveForSession(context.Background(), noRoot, "any-session", missing)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusNoTask))
		result = decisionresolve.ResolveForSession(context.Background(), client, "any-session", missing)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusNoTask))

		// A root that exists but whose task list could not be read is a failed scan,
		// not an empty one: the answer is unknown, so the caller must refuse.
		empty := ginkgo.GinkgoT().TempDir()
		outage := buildFixture()
		outage.rowsErr = pkg.ErrVaultAPIUnavailable
		result = decisionresolve.ResolveForSession(context.Background(), outage, "any-session", empty)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusScanFailed))

		// A session with no matching task is `no-task`.
		result = decisionresolve.ResolveForSession(context.Background(), client, "no-such-session", root)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusNoTask))
	})

	ginkgo.It("resolves through the CLI, printing the Python's line and exit code", func() {
		// The CLI path is the one `vault-cli` will call; a spec that only exercises
		// Resolve would leave the argument parsing and the exit mapping unproven.
		client := buildFixture()
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		argv := []string{"resolve", "--task", filepath.Join(root, "vaultA/25 Tasks/Task Accepted.md"),
			"--root", root}
		gomega.Expect(decisionresolve.Run(context.Background(), client, argv, stdout, stderr)).
			To(gomega.Equal(decisionresolve.ExitAllowed))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix(`{"status": "accepted", "task": "`))
		gomega.Expect(stdout.String()).To(gomega.HaveSuffix(`"reason": ""}` + "\n"))
		gomega.Expect(stderr.String()).To(gomega.BeEmpty())

		stdout.Reset()
		argv = []string{"resolve", "--task", filepath.Join(root, "vaultA/25 Tasks/Task Flagged.md"),
			"--root", root}
		gomega.Expect(decisionresolve.Run(context.Background(), client, argv, stdout, stderr)).
			To(gomega.Equal(decisionresolve.ExitRefused))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix(`{"status": "pending", "task": "`))
	})

	ginkgo.It("hashes the body the way the ack binds to it", func() {
		// Pinned against the value the Python computed for the fixture's record, so a
		// change to the trimming rule cannot silently invalidate every existing ack.
		gomega.Expect(decisionresolve.BodyHash(recordFooBody)).
			To(gomega.Equal("720a4357c70e46da39cb92596647458c6a540d6636f0cba97acb91aa97e8dc1c"))
		// A body edit moves the hash.
		gomega.Expect(decisionresolve.BodyHash(recordFooBody + "revised\n")).
			NotTo(gomega.Equal(decisionresolve.BodyHash(recordFooBody)))
	})

	ginkgo.It("hashes the client body the same as the page's body on disk", func() {
		// The client body is the text vault-api serves after the closing fence; the disk
		// page is the whole file. The ack binds to the body, so the two must hash alike
		// for the same page, and a frontmatter-only edit must not move the hash.
		diskPath := filepath.Join(root, "vaultA/40 Decisions/TDR Hash.md")
		diskBody := func() string {
			raw, err := os.ReadFile(diskPath)
			gomega.Expect(err).To(gomega.BeNil())
			// The Python's own split: text.split("---", 2)[2].
			parts := strings.SplitN(string(raw), "---", 3)
			gomega.Expect(parts).To(gomega.HaveLen(3))
			return parts[2]
		}

		writePage(diskPath, "---\ntype: Trading Decision Record\n"+
			"related_task: \"44444444-4444-4444-8444-444444444444\"\n---"+recordFooBody)
		gomega.Expect(decisionresolve.BodyHash(recordFooBody)).
			To(gomega.Equal(decisionresolve.BodyHash(diskBody())))

		// A frontmatter-only difference: same body, different header — same hash.
		writePage(diskPath, "---\ntype: Trading Decision Record\nreviewed: true\n"+
			"related_task: \"44444444-4444-4444-8444-444444444444\"\n---"+recordFooBody)
		gomega.Expect(decisionresolve.BodyHash(recordFooBody)).
			To(gomega.Equal(decisionresolve.BodyHash(diskBody())))

		// A body change moves the hash.
		writePage(diskPath, "---\ntype: Trading Decision Record\n"+
			"related_task: \"44444444-4444-4444-8444-444444444444\"\n---"+recordFooBody+"revised\n")
		gomega.Expect(decisionresolve.BodyHash(recordFooBody)).
			NotTo(gomega.Equal(decisionresolve.BodyHash(diskBody())))
	})

	ginkgo.It("treats a spacing-variant Decision heading as the same mark", func() {
		// The Python's regex is `^#\s+Decision\s*$`; an exact-literal match would resolve
		// these to `none` and let the close path through — the fail-open this package closes.
		for _, heading := range []string{"#  Decision", "#\tDecision", "# Decision  "} {
			client := buildFixture()
			client.rows = append(client.rows, decisionresolve.TaskRow{
				ID: "task-spaced", Title: "Spaced", Path: "25 Tasks/Spaced.md", Vault: "vaultA",
				TaskIdentifier: "77777777-7777-4777-8777-777777777777",
			})
			client.bodies["task-spaced"] = "\n" + heading + "\n"
			result := decisionresolve.Resolve(context.Background(), client,
				filepath.Join(root, "vaultA/25 Tasks/Spaced.md"), root)
			gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusPending), heading)
		}
	})

	ginkgo.It("finds the session's in-progress task and resolves through it", func() {
		client := buildFixture()
		client.rows[1].Status = "in_progress"
		client.rows[1].SessionID = "sess-1"
		result := decisionresolve.ResolveForSession(context.Background(), client, "sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusPending))
	})

	ginkgo.It("finds the session's task in the normalised next status", func() {
		// vault-api normalises the legacy `todo` status to `next`; the session scan
		// accepts it as the Python accepted `todo`.
		client := buildFixture()
		client.rows[1].Status = "next"
		client.rows[1].SessionID = "sess-next"
		result := decisionresolve.ResolveForSession(context.Background(), client, "sess-next", root)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusPending))
	})

	ginkgo.It("joins a record by [[title]] only when the title is unique", func() {
		client := buildFixture()
		client.decisions = append(client.decisions, decisionresolve.DecisionRecord{
			Name: "TDR Title", RelatedTask: "[[Task None]]", Body: recordFooBody,
		})
		taskPath := filepath.Join(root, "vaultA/25 Tasks/Task None.md")
		result := decisionresolve.Resolve(context.Background(), client, taskPath, root)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusPending))
		gomega.Expect(result.Record).NotTo(gomega.BeNil())
		gomega.Expect(*result.Record).To(gomega.Equal("TDR Title"))

		// A second row with the same title makes the title ambiguous: the title join
		// must not match, and the unmarked task resolves to none.
		client.rows = append(client.rows, decisionresolve.TaskRow{
			ID: "task-none-dup", Title: "Task None", Path: "25 Tasks/Task None.md", Vault: "vaultB",
		})
		result = decisionresolve.Resolve(context.Background(), client, taskPath, root)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusNone))
	})
})

// replaceRoot substitutes the fixture's `<ROOT>` placeholder with the temp tree.
func replaceRoot(want, root string) string {
	// The cases were captured against a fixed fixture root; the spec runs them against a
	// temp tree, so that literal is what has to be substituted.
	return strings.ReplaceAll(want, fixtureRoot, root)
}

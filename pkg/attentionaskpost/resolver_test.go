// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
	"github.com/bborbe/claude-supervisor/pkg/decisionresolve"
)

// fakeVaultAPIClient serves the task rows, task bodies and decision records the
// resolver reads through vault-api, and an outage on demand.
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

var _ = ginkgo.Describe("ResolveForSession", func() {
	ctx := context.Background()

	ginkgo.It("returns no-task when the root does not exist", func() {
		client := &fakeVaultAPIClient{rowsErr: errors.New("must not be called")}
		result := attentionaskpost.ResolveForSession(ctx, client, "sess-1", "/nonexistent-root")
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusNoTask))
	})

	ginkgo.It("returns scan-failed when vault-api is unavailable", func() {
		root := ginkgo.GinkgoT().TempDir()
		client := &fakeVaultAPIClient{rowsErr: pkg.ErrVaultAPIUnavailable}
		result := attentionaskpost.ResolveForSession(ctx, client, "sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusScanFailed))
	})

	ginkgo.It("returns no-task when no task row matches the session", func() {
		root := ginkgo.GinkgoT().TempDir()
		client := &fakeVaultAPIClient{rows: []decisionresolve.TaskRow{{
			ID: "other", Title: "Other", Path: "25 Tasks/Other.md", Vault: "private-personal",
			Status: "in_progress", SessionID: "other",
		}}}
		result := attentionaskpost.ResolveForSession(ctx, client, "sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusNoTask))
	})

	ginkgo.It("resolves none when the task row has no decision mark", func() {
		root := ginkgo.GinkgoT().TempDir()
		client := &fakeVaultAPIClient{
			rows: []decisionresolve.TaskRow{{
				ID: "my-task", Title: "My Task", Path: "25 Tasks/My Task.md",
				Vault: "private-personal", Status: "in_progress", SessionID: "sess-1",
			}},
			bodies: map[string]string{"my-task": "\nbody\n"},
		}
		result := attentionaskpost.ResolveForSession(ctx, client, "sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusNone))
	})

	ginkgo.It("resolves pending when the row carries a decision mark and no record", func() {
		root := ginkgo.GinkgoT().TempDir()
		client := &fakeVaultAPIClient{
			rows: []decisionresolve.TaskRow{{
				ID: "my-task", Title: "My Task", Path: "25 Tasks/My Task.md",
				Vault: "private-personal", Status: "in_progress", SessionID: "sess-1",
				WideReachDecision: "pending",
			}},
			bodies: map[string]string{"my-task": "\nbody\n"},
		}
		result := attentionaskpost.ResolveForSession(ctx, client, "sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusPending))
	})

	ginkgo.It("resolves accepted when a matching record carries the body hash", func() {
		root := ginkgo.GinkgoT().TempDir()
		recordBody := "\nrecord body\n"
		client := &fakeVaultAPIClient{
			rows: []decisionresolve.TaskRow{{
				ID: "my-task", Title: "My Task", Path: "25 Tasks/My Task.md",
				Vault: "private-personal", Status: "in_progress", SessionID: "sess-1",
				TaskIdentifier: "tid-1",
			}},
			bodies: map[string]string{"my-task": "\nbody\n"},
			decisions: []decisionresolve.DecisionRecord{{
				Name:          "TDR 1",
				RelatedTask:   "tid-1",
				AckedRevision: decisionresolve.BodyHash(recordBody),
				Body:          recordBody,
			}},
		}
		result := attentionaskpost.ResolveForSession(ctx, client, "sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusAccepted))
	})

	ginkgo.It("returns unresolvable when a decision read fails", func() {
		root := ginkgo.GinkgoT().TempDir()
		client := &fakeVaultAPIClient{
			rows: []decisionresolve.TaskRow{{
				ID: "my-task", Title: "My Task", Path: "25 Tasks/My Task.md",
				Vault: "private-personal", Status: "in_progress", SessionID: "sess-1",
			}},
			bodies:       map[string]string{"my-task": "\nbody\n"},
			decisionsErr: pkg.ErrVaultAPIUnavailable,
		}
		taskPath := filepath.Join(root, "private-personal", "25 Tasks", "My Task.md")
		result := attentionaskpost.Resolve(ctx, client, taskPath, root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusUnresolvable))
	})

	ginkgo.It("answers from the client even when an on-disk page says otherwise", func() {
		root := ginkgo.GinkgoT().TempDir()
		taskPath := filepath.Join(root, "private-personal", "25 Tasks", "My Task.md")
		gomega.Expect(os.MkdirAll(filepath.Dir(taskPath), 0o755)).To(gomega.Succeed())
		// The disk page carries no decision mark; the client row does.
		gomega.Expect(os.WriteFile(taskPath,
			[]byte("---\nclaude_session_id: sess-1\nstatus: in_progress\n---\nbody\n"),
			0o600)).To(gomega.Succeed())
		client := &fakeVaultAPIClient{
			rows: []decisionresolve.TaskRow{{
				ID: "my-task", Title: "My Task", Path: "25 Tasks/My Task.md",
				Vault: "private-personal", Status: "in_progress", SessionID: "sess-1",
				WideReachDecision: "pending",
			}},
			bodies: map[string]string{"my-task": "\nbody\n"},
		}
		result := attentionaskpost.Resolve(ctx, client, taskPath, root)
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusPending))
	})

	ginkgo.It("defaults to the vault root under HOME when root is empty", func() {
		home := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.Setenv("HOME", home)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("HOME") }()
		client := &fakeVaultAPIClient{
			rows: []decisionresolve.TaskRow{{
				ID: "my-task", Title: "My Task", Path: "25 Tasks/My Task.md",
				Vault: "private-personal", Status: "in_progress", SessionID: "sess-1",
			}},
			bodies: map[string]string{"my-task": "\nbody\n"},
		}
		result := attentionaskpost.ResolveForSession(ctx, client, "sess-1", "")
		gomega.Expect(result.Status).To(gomega.Equal(attentionaskpost.StatusNone))
	})
})

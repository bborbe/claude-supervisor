// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// blockingOpenExecutor blocks in OpenRequest until released, so a spec can
// force the open request past OpenRequestBudget.
type blockingOpenExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (e *blockingOpenExecutor) OpenRequest(
	_ context.Context,
	_ []OpenRow,
	_ string,
) []OpenVerdict {
	close(e.started)
	<-e.release
	return []OpenVerdict{{Branch: OpenBranchCreate, Path: OpenPathHeadless}}
}

func (e *blockingOpenExecutor) OpenTick(_ context.Context, _ []OpenRow) []OpenVerdict {
	return nil
}

// immediateOpenExecutor returns its verdicts at once, so the budget never fires.
type immediateOpenExecutor struct {
	verdicts []OpenVerdict
}

func (e *immediateOpenExecutor) OpenRequest(
	_ context.Context,
	_ []OpenRow,
	_ string,
) []OpenVerdict {
	return e.verdicts
}

func (e *immediateOpenExecutor) OpenTick(_ context.Context, _ []OpenRow) []OpenVerdict {
	return nil
}

// slowOpenPages blocks in ListVault until its context expires, so a spec can
// prove the timeout path's identifier lookup is bounded.
type slowOpenPages struct{}

func (slowOpenPages) ListVault(
	ctx context.Context,
	_, _ string,
) ([]VaultAPIRow, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Second):
		return nil, nil
	}
}

func (slowOpenPages) Page(
	_ context.Context,
	_, _, _ string,
) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}

var _ = ginkgo.Describe("OpenSurface request budget", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("answers in-progress verdicts and writes a failure record naming the task id", func() {
		previous := OpenRequestBudget
		OpenRequestBudget = 20 * time.Millisecond
		ginkgo.DeferCleanup(func() { OpenRequestBudget = previous })

		dir := ginkgo.GinkgoT().TempDir()
		recordPath := filepath.Join(dir, "open-timeouts.jsonl")
		executor := &blockingOpenExecutor{
			started: make(chan struct{}),
			release: make(chan struct{}),
		}
		surface := &OpenSurface{
			Executor: executor,
			Vaults: &fakeVaultLister{vaults: []Vault{
				{Name: "v1", Path: "/tmp/v1"},
			}},
			Pages: &executorFakePages{
				dir: dir,
				override: map[string][]VaultAPIRow{
					OpenKindTask: {{
						ID:    "task-uuid-1234",
						Title: "Slow Task",
						Vault: "v1",
					}},
				},
			},
			TimeoutRecordPath: recordPath,
		}
		body, err := json.Marshal(OpenRequestBody{
			Rows: []OpenRow{{Kind: OpenKindTask, Vault: "v1", Name: "Slow Task"}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		start := time.Now()
		out, err := surface.Serve(ctx, body, "caller-9")
		elapsed := time.Since(start)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(elapsed).To(gomega.BeNumerically("<", 2*time.Second))

		var resp OpenResponseBody
		gomega.Expect(json.Unmarshal(out, &resp)).To(gomega.Succeed())
		gomega.Expect(resp.Verdicts).To(gomega.HaveLen(1))
		gomega.Expect(resp.Verdicts[0].Name).To(gomega.Equal("Slow Task"))
		gomega.Expect(resp.Verdicts[0].Branch).To(gomega.Equal(OpenBranchInProgress))
		gomega.Expect(resp.Verdicts[0].Path).To(gomega.Equal(OpenPathNone))
		gomega.Expect(resp.Verdicts[0].Message).To(gomega.ContainSubstring("in progress"))

		raw, readErr := os.ReadFile(recordPath)
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		gomega.Expect(lines).To(gomega.HaveLen(1))
		var record OpenTimeoutRecord
		gomega.Expect(json.Unmarshal([]byte(lines[0]), &record)).To(gomega.Succeed())
		gomega.Expect(record.Task).To(gomega.Equal("Slow Task"))
		gomega.Expect(record.TaskIdentifier).To(gomega.Equal("task-uuid-1234"))
		gomega.Expect(record.Key).To(gomega.Equal("v1/task/Slow Task"))
		gomega.Expect(record.CallerSessionID).To(gomega.Equal("caller-9"))
		gomega.Expect(record.BudgetMs).To(gomega.Equal(int64(20)))

		// The executor keeps running in the background after the early answer.
		close(executor.release)
		gomega.Eventually(func() bool {
			select {
			case <-executor.started:
				return true
			default:
				return false
			}
		}).Should(gomega.BeTrue())
	})

	ginkgo.It("keeps the timeout answer bounded when the task-identifier lookup is slow", func() {
		previous := OpenRequestBudget
		previousLookup := OpenTimeoutLookupBudget
		OpenRequestBudget = 20 * time.Millisecond
		OpenTimeoutLookupBudget = 50 * time.Millisecond
		ginkgo.DeferCleanup(func() {
			OpenRequestBudget = previous
			OpenTimeoutLookupBudget = previousLookup
		})

		dir := ginkgo.GinkgoT().TempDir()
		recordPath := filepath.Join(dir, "open-timeouts.jsonl")
		executor := &blockingOpenExecutor{
			started: make(chan struct{}),
			release: make(chan struct{}),
		}
		ginkgo.DeferCleanup(func() { close(executor.release) })
		surface := &OpenSurface{
			Executor: executor,
			Vaults: &fakeVaultLister{vaults: []Vault{
				{Name: "v1", Path: "/tmp/v1"},
			}},
			Pages:             slowOpenPages{},
			TimeoutRecordPath: recordPath,
		}
		body, err := json.Marshal(OpenRequestBody{
			Rows: []OpenRow{{Kind: OpenKindTask, Vault: "v1", Name: "Slow Task"}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		start := time.Now()
		out, err := surface.Serve(ctx, body, "caller-9")
		elapsed := time.Since(start)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(elapsed).To(gomega.BeNumerically("<", 2*time.Second))

		var resp OpenResponseBody
		gomega.Expect(json.Unmarshal(out, &resp)).To(gomega.Succeed())
		gomega.Expect(resp.Verdicts).To(gomega.HaveLen(1))
		gomega.Expect(resp.Verdicts[0].Branch).To(gomega.Equal(OpenBranchInProgress))

		raw, readErr := os.ReadFile(recordPath)
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
		var record OpenTimeoutRecord
		gomega.Expect(json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &record)).To(gomega.Succeed())
		gomega.Expect(record.Task).To(gomega.Equal("Slow Task"))
		gomega.Expect(record.TaskIdentifier).To(gomega.BeEmpty())
		gomega.Expect(record.Key).To(gomega.Equal("v1/task/Slow Task"))
	})

	ginkgo.It("returns the executor's verdicts unchanged when the open finishes in budget", func() {
		previous := OpenRequestBudget
		OpenRequestBudget = 2 * time.Second
		ginkgo.DeferCleanup(func() { OpenRequestBudget = previous })

		dir := ginkgo.GinkgoT().TempDir()
		recordPath := filepath.Join(dir, "open-timeouts.jsonl")
		want := OpenVerdict{
			Kind:    OpenKindTask,
			Vault:   "v1",
			Name:    "Fast Task",
			Branch:  OpenBranchRefused,
			Path:    OpenPathNone,
			Reason:  OpenReasonParked,
			Message: "parked",
		}
		surface := &OpenSurface{
			Executor: &immediateOpenExecutor{verdicts: []OpenVerdict{want}},
			Vaults: &fakeVaultLister{vaults: []Vault{
				{Name: "v1", Path: "/tmp/v1"},
			}},
			TimeoutRecordPath: recordPath,
		}
		body, err := json.Marshal(OpenRequestBody{
			Rows: []OpenRow{{Kind: OpenKindTask, Vault: "v1", Name: "Fast Task"}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		out, err := surface.Serve(ctx, body, "caller-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		var resp OpenResponseBody
		gomega.Expect(json.Unmarshal(out, &resp)).To(gomega.Succeed())
		gomega.Expect(resp.Verdicts).To(gomega.Equal([]OpenVerdict{want}))
		_, statErr := os.Stat(recordPath)
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
	})
})

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("worker keep-alive record-resume", func() {
	ctx := context.Background()
	now := time.Unix(1700000000, 0)

	liveProbe := SessionLivenessProbe(func(context.Context, string) (string, error) {
		return SessionVerdictLive, nil
	})

	writeTask := func(vault, dir, name, body string) string {
		tasksDir := filepath.Join(vault, dir)
		gomega.Expect(os.MkdirAll(tasksDir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasksDir, name+".md"), []byte(body), 0o600)).To(gomega.Succeed())
		return tasksDir
	}

	ginkgo.BeforeEach(func() {
		gomega.Expect(os.Setenv("MANAGER_RESUMES_STATE_DIR", ginkgo.GinkgoT().TempDir())).To(gomega.Succeed())
	})

	// The tick resolves a vault's tasks folder through resolve-folders.py and hands
	// that ABSOLUTE path through. A record path hardcoding `25 Tasks` finds no page
	// in a vault that renamed the folder, so the progress-reset cap silently
	// degrades.
	ginkgo.It("reads the task page from the resolved absolute tasks folder", func() {
		vault := ginkgo.GinkgoT().TempDir()
		taskBody := "---\nstatus: in_progress\n---\n\n# Tasks\n\n- [ ] one open box\n"
		writeTask(vault, "Tasks", "My Task", taskBody)

		err := RecordWorkerResume(ctx, vault, "My Task", "s1", liveProbe, fixtureWorkerPageProbe(taskBody), now)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))

		state := loadWorkerState(workerResumePath(vault, "My Task"))
		gomega.Expect(state.Progress).NotTo(gomega.BeNil())
		gomega.Expect(state.Progress["open_boxes"]).To(gomega.Equal(float64(1)))
		gomega.Expect(state.Resumes).To(gomega.HaveLen(1))
	})

	ginkgo.It("resets the cap when the open-box count dropped since the last record", func() {
		vault := ginkgo.GinkgoT().TempDir()
		taskBody := "---\nstatus: in_progress\n---\n\n# Tasks\n\n- [ ] one open box\n"
		writeTask(vault, "25 Tasks", "My Task", taskBody)
		path := workerResumePath(vault, "My Task")
		gomega.Expect(saveWorkerState(path, workerState{
			Resumes: []float64{1, 2},
			Progress: map[string]interface{}{
				"open_boxes":    float64(2),
				"progress_hash": "old",
				"head_sha":      "",
				"recorded_at":   float64(1),
			},
		})).To(gomega.Succeed())

		err := RecordWorkerResume(ctx, vault, "My Task", "s1", liveProbe, fixtureWorkerPageProbe(taskBody), now)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))

		state := loadWorkerState(path)
		gomega.Expect(state.Resumes).To(gomega.HaveLen(1))
		gomega.Expect(state.Progress["open_boxes"]).To(gomega.Equal(float64(1)))
	})

	// The deleted adapter refused to arm the cap for a session the liveness
	// instrument does not read LIVE — a refusal means the resume did not take.
	ginkgo.It("surfaces a page-probe outage instead of recording the resume with no progress signal", func() {
		vault := ginkgo.GinkgoT().TempDir()
		writeTask(vault, "25 Tasks", "My Task", "---\nstatus: in_progress\n---\n\n- [ ] one open box\n")
		pageErr := WorkerKeepalivePageProbe(func(context.Context) (WorkerKeepalivePage, bool, error) {
			return WorkerKeepalivePage{}, false, ErrVaultAPIUnavailable
		})

		err := RecordWorkerResume(ctx, vault, "My Task", "s1", liveProbe, pageErr, now)
		gomega.Expect(err).To(gomega.HaveOccurred(),
			"a vault-api outage must fail the record, not read as 'no page'")
		_, statErr := os.Stat(workerResumePath(vault, "My Task"))
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses to arm the cap for a session that does not read LIVE", func() {
		vault := ginkgo.GinkgoT().TempDir()
		taskBody := "---\nstatus: in_progress\n---\n\n# Tasks\n\n- [ ] one open box\n"
		writeTask(vault, "25 Tasks", "My Task", taskBody)
		absentProbe := SessionLivenessProbe(func(context.Context, string) (string, error) {
			return SessionVerdictAbsent, nil
		})

		err := RecordWorkerResume(ctx, vault, "My Task", "s1", absentProbe, fixtureWorkerPageProbe(taskBody), now)
		gomega.Expect(err).To(gomega.HaveOccurred())
		_, statErr := os.Stat(workerResumePath(vault, "My Task"))
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
	})
})

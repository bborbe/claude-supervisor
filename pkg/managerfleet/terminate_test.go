// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = ginkgo.Describe("terminating a session", func() {
	ginkgo.It("signals a live process and reports it dead", func() {
		cmd := exec.Command("sleep", "300")
		gomega.Expect(cmd.Start()).To(gomega.Succeed())
		pid := cmd.Process.Pid
		// Reap CONCURRENTLY: an unreaped child is a zombie, and `kill(pid, 0)`
		// still succeeds on a zombie, so without this the wait runs to the
		// deadline and reports a failed close for a process that already exited.
		reaped := make(chan struct{})
		go func() { _, _ = cmd.Process.Wait(); close(reaped) }()
		defer func() { _ = cmd.Process.Kill(); <-reaped }()

		gomega.Expect(managerfleet.TerminateSession(context.Background(), pid)).
			To(gomega.BeTrue())
		<-reaped
	})

	// A pid that is already gone is the close's goal, reached another way — not a
	// failure to report.
	ginkgo.It("treats an already-exited process as closed", func() {
		cmd := exec.Command("sleep", "300")
		gomega.Expect(cmd.Start()).To(gomega.Succeed())
		pid := cmd.Process.Pid
		gomega.Expect(cmd.Process.Kill()).To(gomega.Succeed())
		_, _ = cmd.Process.Wait()

		gomega.Expect(managerfleet.TerminateSession(context.Background(), pid)).
			To(gomega.BeTrue())
	})

	// A non-positive pid is not a target: refusing keeps a zero value from
	// signalling the whole process group.
	ginkgo.It("refuses a non-positive pid", func() {
		gomega.Expect(managerfleet.TerminateSession(context.Background(), 0)).To(gomega.BeFalse())
		gomega.Expect(managerfleet.TerminateSession(context.Background(), -1)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("closing a pane", func() {
	ginkgo.It("closes the pane through the claude-wrapper kill route", func() {
		requested := make(chan string, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested <- r.Method + " " + r.URL.Path
			_, _ = w.Write([]byte(`{"status":"killed"}`))
		}))
		defer srv.Close()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		gomega.Expect(managerfleet.KillPane(context.Background(), "83")).To(gomega.Succeed())
		gomega.Expect(<-requested).To(gomega.Equal("POST /api/1.0/panes/83/kill"))
	})

	ginkgo.It("reports a route refusal as an error", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "pane 83 is not a live pane", http.StatusNotFound)
		}))
		defer srv.Close()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		gomega.Expect(managerfleet.KillPane(context.Background(), "83")).NotTo(gomega.Succeed())
	})

	ginkgo.It("refuses a non-numeric pane id", func() {
		gomega.Expect(managerfleet.KillPane(context.Background(), "pane-83")).NotTo(gomega.Succeed())
		gomega.Expect(managerfleet.KillPane(context.Background(), "  ")).NotTo(gomega.Succeed())
	})
})

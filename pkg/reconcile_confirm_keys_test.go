// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// keyRecordingRunner answers `vault-cli … get -- <name> <key>` from a field map
// and records every key asked for, in order.
type keyRecordingRunner struct {
	fields map[string]string
	keys   []string
}

func (r *keyRecordingRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	key := args[len(args)-1]
	r.keys = append(r.keys, key)
	return []byte(r.fields[key]), nil
}

var _ = ginkgo.Describe("the reconcile confirmers read only the fields their decision uses", func() {
	ginkgo.It("ConfirmWanted reads the five fields DecideReconcile consumes", func() {
		runner := &keyRecordingRunner{fields: map[string]string{
			"status": "in_progress", "running": "false", "flag": "true", "flag_set_by": "operator",
		}}
		wanted, err := VaultCLIStoppedRowConfirmer{VaultCLI: runner}.ConfirmWanted(
			context.Background(), FlaggedRow{Kind: "task", Vault: "v", Name: "Row"},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(wanted).To(gomega.BeTrue())
		gomega.Expect(runner.keys).To(gomega.Equal([]string{
			"status", "flag", "flag_set_by", "defer_date", "running",
		}))
	})

	ginkgo.It("ConfirmWantedMode reads ConfirmWanted's fields plus mode", func() {
		runner := &keyRecordingRunner{fields: map[string]string{
			"status": "in_progress", "running": "true", "flag": "true", "flag_set_by": "operator", "mode": "interactive",
		}}
		mode, wanted, err := VaultCLIStoppedRowConfirmer{VaultCLI: runner}.ConfirmWantedMode(
			context.Background(),
			FlaggedRow{Kind: "task", Vault: "v", Name: "Row", Mode: SpawnModeHeadless},
			RowModeHeadless,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(mode).To(gomega.Equal(RowModeInteractive))
		gomega.Expect(wanted).To(gomega.BeTrue())
		gomega.Expect(runner.keys).To(gomega.Equal([]string{
			"status", "flag", "flag_set_by", "defer_date", "running", "mode",
		}))
	})

	ginkgo.It("ConfirmWantedMode answers no switch when the page's mode already matches the actual mode", func() {
		runner := &keyRecordingRunner{fields: map[string]string{
			"status": "in_progress", "running": "true", "flag": "true", "flag_set_by": "operator", "mode": "interactive",
		}}
		mode, wanted, err := VaultCLIStoppedRowConfirmer{VaultCLI: runner}.ConfirmWantedMode(
			context.Background(),
			FlaggedRow{Kind: "task", Vault: "v", Name: "Row", Mode: SpawnModeHeadless},
			RowModeInteractive,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(mode).To(gomega.Equal(RowModeInteractive))
		gomega.Expect(wanted).To(gomega.BeFalse())
	})

	ginkgo.It("ConfirmStopped reads the six fields DecideReconcile consumes", func() {
		runner := &keyRecordingRunner{fields: map[string]string{
			"status": "in_progress", "claude_session_id": "s1", "running": "false",
		}}
		stopped, err := VaultCLIStoppedRowConfirmer{VaultCLI: runner}.ConfirmStopped(
			context.Background(),
			ClosableRow{Kind: "task", Vault: "v", Name: "Row", SessionID: "s1"},
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(stopped).To(gomega.BeTrue())
		gomega.Expect(runner.keys).To(gomega.Equal([]string{
			"status", "claude_session_id", "flag", "flag_set_by", "defer_date", "running",
		}))
	})

	ginkgo.It("readReconcilePage still reads every reconcile field with status first", func() {
		runner := &keyRecordingRunner{fields: map[string]string{"status": "in_progress"}}
		_, err := readReconcilePage(context.Background(), runner, "v", "task", "Row")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(runner.keys).To(gomega.HaveLen(len(reconcilePageKeys)))
		gomega.Expect(runner.keys[0]).To(gomega.Equal("status"))
	})
})

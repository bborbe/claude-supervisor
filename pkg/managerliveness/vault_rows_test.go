// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"bytes"
	"context"
	stderrors "errors"
	"encoding/json"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// fakeVaultSubjectRows is the index the defer-date gate reads.
//
// It records the kind and path each lookup asked for, so a spec can assert the
// reader asked for the subject's OWN tier and passed the PATH it was given — the
// two things that decide whether the gate sees the right row at all.
type fakeVaultSubjectRows struct {
	rows  []managerliveness.VaultSubjectRow
	err   error
	calls []string
}

func (f *fakeVaultSubjectRows) Rows(
	_ context.Context,
	kind, vaultPath string,
) ([]managerliveness.VaultSubjectRow, error) {
	f.calls = append(f.calls, kind+"@"+vaultPath)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

var _ = ginkgo.Describe("the defer-date gate reads the index", func() {
	var (
		ctx    context.Context
		state  string
		vault  string
		stdout *bytes.Buffer
		stderr *bytes.Buffer
		runner *managerliveness.Runner
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		state = ginkgo.GinkgoT().TempDir()
		vault = ginkgo.GinkgoT().TempDir()
		stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
		runner = managerliveness.NewRunner(stdout, stderr)
		runner.Config = managerliveness.ConfigFromEnv(func(name string) (string, bool) {
			if name == "MANAGER_LIVENESS_STATE_DIR" {
				return state, true
			}
			return "", false
		})
		runner.Getenv = func(string) string { return "" }
		runner.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(time.Unix(1800000000, 0))
		})
	})

	decode := func() map[string]interface{} {
		var view map[string]interface{}
		gomega.Expect(json.Unmarshal(stdout.Bytes(), &view)).To(gomega.Succeed())
		return view
	}

	// The client's answer wins: a future `defer_date` on the row gates the
	// subject, and there is no page on disk to disagree with.
	ginkgo.It("takes the defer date from the row and gates the subject", func() {
		rows := &fakeVaultSubjectRows{rows: []managerliveness.VaultSubjectRow{
			{Title: "Deferred Goal", DeferDate: "2030-01-01"},
		}}
		runner.Config.Rows = rows

		gomega.Expect(runner.Run(ctx, []string{
			"--json", "--subject", "Deferred Goal", "--branch", "goal", "--vault", vault,
		})).To(gomega.Equal(0))

		gomega.Expect(decode()["state"]).To(gomega.Equal("SLEEPING"))
		// The subject's OWN tier, and the PATH the flag carried — not a name.
		gomega.Expect(rows.calls).To(gomega.Equal([]string{"goal@" + vault}))
	})

	// A same-named topic must not lend its defer_date to a goal: the row is
	// matched inside the kind the caller named.
	ginkgo.It("matches the row by title, case-insensitively", func() {
		runner.Config.Rows = &fakeVaultSubjectRows{rows: []managerliveness.VaultSubjectRow{
			{Title: "deferred goal", DeferDate: "2030-01-01"},
		}}

		gomega.Expect(runner.Run(ctx, []string{
			"--json", "--subject", "Deferred Goal", "--branch", "goal", "--vault", vault,
		})).To(gomega.Equal(0))

		gomega.Expect(decode()["state"]).To(gomega.Equal("SLEEPING"))
	})

	// Fail closed: an unreadable index is "no gate", so the stand-down stands and
	// the subject is NOT reported as sleeping on a date nobody could read.
	ginkgo.It("fails closed when the index is unavailable", func() {
		runner.Config.Rows = &fakeVaultSubjectRows{
			err: stderrors.New("vault-api unavailable"),
		}

		gomega.Expect(runner.Run(ctx, []string{
			"--json", "--subject", "Deferred Goal", "--branch", "goal", "--vault", vault,
		})).To(gomega.Equal(0))

		gomega.Expect(decode()["state"]).NotTo(gomega.Equal("SLEEPING"))
	})

	// An unwired seam is the same answer as an unreadable one, and it must not
	// panic.
	ginkgo.It("answers no gate when no index is wired", func() {
		runner.Config.Rows = nil

		gomega.Expect(runner.Run(ctx, []string{
			"--json", "--subject", "Deferred Goal", "--branch", "goal", "--vault", vault,
		})).To(gomega.Equal(0))

		gomega.Expect(decode()["state"]).NotTo(gomega.Equal("SLEEPING"))
	})
})

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// headlessModel is the whole of the headless spawn's model resolution: a child is a
// bare `claude --print`, so whatever this returns is the only model it can start on.
//
// ⚠️ The task's launcher is a ROW now, not a page on disk. Every spec below that
// asserts the task's own launcher names a model DIFFERENT from the vault's worker
// launcher, so a regression that stops reading the row falls back to the worker
// launcher and fails instead of passing on two launchers that happen to agree.
var _ = ginkgo.Describe("RosterToolServer.headlessModel", func() {
	var (
		ctx       context.Context
		dir       string
		launcher  string
		deepseek  = "deepseek-v4-flash-max[1m]"
		opus      = "claude-opus-5-5[1m]"
		server    *RosterToolServer
		taskTitle = "A Task"
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		var err error
		dir, err = os.MkdirTemp("", "headless-model-*")
		gomega.Expect(err).To(gomega.BeNil())

		launcher = filepath.Join(dir, "cc-test-deepseek")
		gomega.Expect(os.WriteFile(launcher, []byte(
			"export ANTHROPIC_DEFAULT_OPUS_MODEL=\""+deepseek+"\"\n"+
				"# a launch that passes no --model inherits the ambient\n"+
				"claude --model \"${ANTHROPIC_DEFAULT_OPUS_MODEL}\" \"$@\"\n"), 0o600)).
			To(gomega.BeNil())

		// No row by default: the fallback specs are the ones that assert what
		// happens when the index holds nothing for this task.
		server = &RosterToolServer{
			Vaults: &fakeVaults{vaults: []Vault{{
				Name:           "test-vault",
				Path:           dir,
				WorkerLauncher: launcher,
			}}},
			VaultAPI: &fakeVaultTaskRows{},
		}
	})

	ginkgo.AfterEach(func() {
		_ = os.RemoveAll(dir)
	})

	// launcherNaming writes a launcher script whose model is model, and returns
	// its path.
	launcherNaming := func(name, model string) string {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte(
			"claude --model "+model+" \"$@\"\n"), 0o600)).To(gomega.BeNil())
		return path
	}

	ginkgo.It("returns the caller's explicit model even when the row names another", func() {
		// The row deliberately names a DIFFERENT model, so a regression that
		// reordered TaskLauncherModel above body.Model would fail here instead of
		// passing on a task that names none.
		server.VaultAPI = taskRows("test-vault", VaultAPIRow{
			Title: taskTitle, Vault: "test-vault", Launcher: launcherNaming("cc-test-claude", opus),
		})

		model := server.headlessModel(ctx, spawnAgentArgs{
			Vault: "test-vault", Task: taskTitle, Model: "claude-sonnet-5-5",
		}, dir)
		gomega.Expect(model).To(gomega.Equal("claude-sonnet-5-5"))
	})

	ginkgo.It("resolves the task's own launcher model", func() {
		server.VaultAPI = taskRows("test-vault", VaultAPIRow{
			Title: taskTitle, Vault: "test-vault", Launcher: launcherNaming("cc-task-opus", opus),
		})

		model := server.headlessModel(ctx, spawnAgentArgs{Vault: "test-vault", Task: taskTitle}, dir)
		// The vault's worker launcher names deepseek, so opus proves the ROW was
		// read rather than the fallback answering.
		gomega.Expect(model).To(gomega.Equal(opus))
	})

	ginkgo.It("falls back to the vault's worker launcher when the row names none", func() {
		server.VaultAPI = taskRows("test-vault", VaultAPIRow{Title: taskTitle, Vault: "test-vault"})

		model := server.headlessModel(ctx, spawnAgentArgs{Vault: "test-vault", Task: taskTitle}, dir)
		gomega.Expect(model).To(gomega.Equal(deepseek))
	})

	ginkgo.It("falls back to the vault's worker launcher when the task is absent", func() {
		model := server.headlessModel(ctx, spawnAgentArgs{Vault: "test-vault"}, dir)
		gomega.Expect(model).To(gomega.Equal(deepseek))
	})

	ginkgo.It("fails closed to the vault launcher when the index is unavailable", func() {
		server.VaultAPI = &fakeVaultTaskRows{err: ErrVaultAPIUnavailable}

		model := server.headlessModel(ctx, spawnAgentArgs{Vault: "test-vault", Task: taskTitle}, dir)
		gomega.Expect(model).To(gomega.Equal(deepseek))
	})

	ginkgo.It("returns empty rather than a guess when no vault is wired", func() {
		bare := &RosterToolServer{}
		gomega.Expect(bare.headlessModel(ctx, spawnAgentArgs{Vault: "test-vault"}, dir)).
			To(gomega.BeEmpty())
	})
})

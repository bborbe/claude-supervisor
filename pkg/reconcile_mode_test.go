// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// reconcileModeRegistry is a SessionRegistry whose Live answers one fixed
// entry list or error.
type reconcileModeRegistry struct {
	entries []RegistryEntry
	err     error
}

func (r reconcileModeRegistry) Status(context.Context, string) (*string, error) {
	return nil, nil
}

func (r reconcileModeRegistry) Cwd(context.Context, string) (*string, error) {
	return nil, nil
}

func (r reconcileModeRegistry) Live(context.Context) ([]RegistryEntry, error) {
	return r.entries, r.err
}

func (r reconcileModeRegistry) Entries(context.Context) ([]RegistryEntry, error) {
	return r.entries, r.err
}

func (r reconcileModeRegistry) Named(context.Context, string) ([]string, error) {
	return nil, nil
}

func (r reconcileModeRegistry) NamesForSession(context.Context, string) ([]string, error) {
	return nil, nil
}

var _ = ginkgo.Describe("LiveVerdictLiveness.ActualMode", func() {
	ctx := context.Background()

	ginkgo.It("reads an interactive tab from a registry entry with entrypoint cli", func() {
		liveness := LiveVerdictLiveness{
			Registry: reconcileModeRegistry{entries: []RegistryEntry{{
				PID: 1, SessionID: "sid-1", Entrypoint: "cli",
			}}},
		}

		mode, err := liveness.ActualMode(ctx, "task", "T", "sid-1")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(mode).To(gomega.Equal(RowModeInteractive))
	})

	ginkgo.It("reads a headless child from a registry entry with entrypoint sdk-cli", func() {
		liveness := LiveVerdictLiveness{
			Registry: reconcileModeRegistry{entries: []RegistryEntry{{
				PID: 1, SessionID: "sid-1", Entrypoint: "sdk-cli",
			}}},
		}

		mode, err := liveness.ActualMode(ctx, "task", "T", "sid-1")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(mode).To(gomega.Equal(RowModeHeadless))
	})

	ginkgo.It("falls back to the child table's own mode when the registry does not list it", func() {
		liveness := LiveVerdictLiveness{
			Registry: reconcileModeRegistry{},
			Children: func(context.Context) ([]Session, error) {
				return []Session{{ID: "sid-1", Mode: SpawnModeHeadless}}, nil
			},
		}

		mode, err := liveness.ActualMode(ctx, "task", "T", "sid-1")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(mode).To(gomega.Equal(RowModeHeadless))
	})

	ginkgo.It("falls through to the child table when the registry entrypoint is unknown", func() {
		liveness := LiveVerdictLiveness{
			Registry: reconcileModeRegistry{entries: []RegistryEntry{{
				PID: 1, SessionID: "sid-1", Entrypoint: "",
			}}},
			Children: func(context.Context) ([]Session, error) {
				return []Session{{ID: "sid-1", Mode: SpawnModeInteractive}}, nil
			},
		}

		mode, err := liveness.ActualMode(ctx, "task", "T", "sid-1")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(mode).To(gomega.Equal(RowModeInteractive))
	})

	ginkgo.It("returns the children error so the surface refuses liveness-unreadable", func() {
		liveness := LiveVerdictLiveness{
			Registry: reconcileModeRegistry{},
			Children: func(context.Context) ([]Session, error) {
				return nil, errors.New("children unreadable")
			},
		}

		_, err := liveness.ActualMode(ctx, "task", "T", "sid-1")

		gomega.Expect(err).NotTo(gomega.BeNil())
	})

	ginkgo.It("answers unknown when neither source names the session", func() {
		liveness := LiveVerdictLiveness{
			Registry: reconcileModeRegistry{entries: []RegistryEntry{{
				PID: 1, SessionID: "other", Entrypoint: "cli",
			}}},
		}

		mode, err := liveness.ActualMode(ctx, "task", "T", "sid-1")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(mode).To(gomega.Equal(RowModeUnknown))
	})

	ginkgo.It("answers unknown for an empty session id", func() {
		liveness := LiveVerdictLiveness{Registry: reconcileModeRegistry{}}

		mode, err := liveness.ActualMode(ctx, "task", "T", "")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(mode).To(gomega.Equal(RowModeUnknown))
	})

	ginkgo.It("returns the registry error so the surface refuses liveness-unreadable", func() {
		liveness := LiveVerdictLiveness{
			Registry: reconcileModeRegistry{err: errors.New("registry unreadable")},
		}

		_, err := liveness.ActualMode(ctx, "task", "T", "sid-1")

		gomega.Expect(err).NotTo(gomega.BeNil())
	})

	ginkgo.DescribeTable("modeFromEntrypoint and modeFromChildMode",
		func(got, want RowMode) {
			gomega.Expect(got).To(gomega.Equal(want))
		},
		ginkgo.Entry("entrypoint cli is interactive",
			modeFromEntrypoint("cli"), RowModeInteractive),
		ginkgo.Entry("entrypoint sdk-cli is headless",
			modeFromEntrypoint("sdk-cli"), RowModeHeadless),
		ginkgo.Entry("an empty entrypoint is unknown",
			modeFromEntrypoint(""), RowModeUnknown),
		ginkgo.Entry("child mode headless is headless",
			modeFromChildMode(SpawnModeHeadless), RowModeHeadless),
		ginkgo.Entry("child mode interactive is interactive",
			modeFromChildMode(SpawnModeInteractive), RowModeInteractive),
		ginkgo.Entry("an empty child mode is unknown",
			modeFromChildMode(""), RowModeUnknown),
	)
})

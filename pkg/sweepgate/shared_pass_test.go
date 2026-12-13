// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// sharedPassConfig is one subject's config over the checked-in fixture vault.
//
// It carries the same reads prepareConfig does plus the StateDir Tick writes to,
// so a spec can run the whole tick rather than Prepare alone.
func sharedPassConfig(subject string) Config {
	return withDiskSources(Config{
		Vault:         fixtureVault(),
		Pages:            diskPages{fixtureVault()},
		Subject:       subject,
		StateDir:      ginkgo.GinkgoT().TempDir(),
		FeedDir:       filepath.Join("..", "..", "testdata", "sweepgate", "inputs", "feed"),
		HoldsPath:     filepath.Join("..", "..", "testdata", "sweepgate", "inputs", "session-holds.json"),
		RegistryDir:   ginkgo.GinkgoT().TempDir(),
		HeartbeatDir:  ginkgo.GinkgoT().TempDir(),
		ToolMarkerDir: ginkgo.GinkgoT().TempDir(),
		TranscriptDir: ginkgo.GinkgoT().TempDir(),
		StoreURL:      "http://127.0.0.1:1",
		Now:           fixedClock(),
		Interval:      DefaultInterval,
		ReadTimeout:   DefaultReadTimeout,
		Logf:          func(string, ...any) {},
	})
}

// sharedPassRunner builds a runner whose passes are observed through built.
//
// The fleet snapshot is redirected to a temp file so a spec never writes the
// operator's own store.
func sharedPassRunner(subjects []string, built *[]*SharedReads) *TickRunner {
	ginkgo.GinkgoT().Setenv(
		"FLEET_SNAPSHOT_PATH",
		filepath.Join(ginkgo.GinkgoT().TempDir(), "fleet-snapshot.json"),
	)
	base := sharedPassConfig(subjects[0])
	configs := make([]Config, 0, len(subjects))
	for _, subject := range subjects {
		configs = append(configs, childConfig(base, subject))
	}
	return &TickRunner{
		Configs:  configs,
		Base:     base,
		Interval: DefaultInterval,
		Logf:     func(string, ...any) {},
		NewPass: func() *SharedReads {
			shared := NewSharedReads(diskTaskSource{})
			*built = append(*built, shared)
			return shared
		},
	}
}

// normalizeStateDir replaces a config's state dir with a fixed token.
//
// The state dir is the one input the two comparison ticks must not share — each
// needs a fresh state to read as a change — and the `park:` line names the
// cadence file under it, so it is normalised rather than compared.
func normalizeStateDir(text, stateDir string) string {
	return strings.ReplaceAll(text, stateDir, "<STATE>")
}

// storedDigest is the digest Tick recorded for cfg's subject.
func storedDigest(ctx context.Context, cfg Config) string {
	statePath, err := StatePath(ctx, cfg, cfg.Subject)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	stored, failReason, err := LoadStored(ctx, statePath)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(failReason).To(gomega.BeEmpty())
	return stored
}

// tickFile is the rendered table Tick wrote for cfg's subject.
func tickFile(ctx context.Context, cfg Config) string {
	tickPath, err := TickPath(ctx, cfg, cfg.Subject)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	content, err := os.ReadFile(tickPath)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(content)
}

var _ = ginkgo.Describe("one snapshot per pass", func() {
	ctx := context.Background()

	ginkgo.It("scans a vault once for a pass over three subjects", func() {
		var built []*SharedReads
		runner := sharedPassRunner(
			[]string{"Parity Topic", "Parity Goal", "Parity Topic Two"}, &built)

		runner.tickOnce(ctx)

		// One snapshot for the pass, and one `25 Tasks/` scan inside it — not one
		// per subject. Three subjects share the vault, so three scans would be the
		// unshared behaviour this change removes.
		gomega.Expect(built).To(gomega.HaveLen(1))
		gomega.Expect(built[0].TaskScans()).To(gomega.Equal(1))
	})

	ginkgo.It("scans again on the next pass rather than reusing the last one", func() {
		var built []*SharedReads
		runner := sharedPassRunner(
			[]string{"Parity Topic", "Parity Goal", "Parity Topic Two"}, &built)

		runner.tickOnce(ctx)
		runner.tickOnce(ctx)

		// Two passes, two snapshots, one scan each: the count goes 1 then 2, so a
		// page changed between passes is read by the second pass. A cross-pass
		// cache would leave the total at 1.
		gomega.Expect(built).To(gomega.HaveLen(2))
		gomega.Expect(built[0].TaskScans()).To(gomega.Equal(1))
		gomega.Expect(built[1].TaskScans()).To(gomega.Equal(1))
	})
})

// failingSnapshotter refuses every subject, the shape of one unreadable page.
type failingSnapshotter struct{}

// Snapshot always fails.
func (failingSnapshotter) Snapshot(ctx context.Context, _ string) (Snapshot, error) {
	return Snapshot{}, errors.Errorf(ctx, "subject is unreadable")
}

var _ = ginkgo.Describe("one subject's failure does not stop the pass", func() {
	// ⚠️ The pass is fail-soft by contract: a subject that cannot be prepared is
	// named and skipped, and the rest still classify. Without this a single
	// unreadable page would blank the whole table, which reads as "nothing is
	// tracked" — the direction that hides a fleet.
	ginkgo.It("still writes rows for the other subjects", func() {
		ctx := context.Background()
		var built []*SharedReads
		runner := sharedPassRunner([]string{"Parity Topic", "Parity Goal"}, &built)
		// The second subject is the one that fails; the first must still classify.
		runner.Configs[1].Source = failingSnapshotter{}

		runner.tickOnce(ctx)

		failed := runner.Configs[1]
		failedRows, err := RowsPath(ctx, failed, failed.Subject)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, statErr := os.Stat(failedRows)
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue(),
			"the failing subject must produce no rows")

		cfg := runner.Configs[0]
		rowsPath, err := RowsPath(ctx, cfg, cfg.Subject)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, statErr = os.Stat(rowsPath)
		gomega.Expect(statErr).NotTo(gomega.HaveOccurred(),
			"subject %q must still classify", cfg.Subject)
	})
})

var _ = ginkgo.Describe("shared reads change no output", func() {
	ctx := context.Background()

	ginkgo.It("renders the same table and digest with and without them", func() {
		// The two ticks must differ ONLY in the state dir: the second one needs a
		// fresh state so it reads as a change, and the state path is the one thing
		// the rendered output is allowed to name differently.
		root := ginkgo.GinkgoT().TempDir()
		// Tick persists the fleet snapshot; point it at the temp root so a spec
		// never rewrites the operator's own store.
		ginkgo.GinkgoT().Setenv("FLEET_SNAPSHOT_PATH", filepath.Join(root, "fleet-snapshot.json"))
		plainCfg := sharedPassConfig("Parity Topic")
		plainCfg.StateDir = filepath.Join(root, "plain-state")
		sharedCfg := plainCfg
		sharedCfg.StateDir = filepath.Join(root, "shared-state")

		var plainOut, plainErr, sharedOut, sharedErr bytes.Buffer
		plainCode := Tick(ctx, plainCfg, nil, &plainOut, &plainErr, nil)
		sharedCode := Tick(ctx, sharedCfg, NewSharedReads(diskTaskSource{}), &sharedOut, &sharedErr, nil)

		// Same verdict on both paths.
		gomega.Expect(sharedCode).To(gomega.Equal(plainCode))
		gomega.Expect(plainCode).To(gomega.Equal(ExitChange))

		plainBody := normalizeStateDir(plainOut.String(), plainCfg.StateDir)
		sharedBody := normalizeStateDir(sharedOut.String(), sharedCfg.StateDir)

		// The whole rendered body, not a row count: the fixture carries a parked
		// row and a blocked row, so a differing order or status shows up here.
		gomega.Expect(sharedBody).To(gomega.Equal(plainBody))
		gomega.Expect(plainBody).To(gomega.ContainSubstring("⏸️ deferred"))
		gomega.Expect(plainBody).To(gomega.ContainSubstring("blocked/hold"))
		gomega.Expect(normalizeStateDir(sharedErr.String(), sharedCfg.StateDir)).
			To(gomega.Equal(normalizeStateDir(plainErr.String(), plainCfg.StateDir)))

		// The tick file is the operator-facing table; it must match byte for byte.
		gomega.Expect(normalizeStateDir(tickFile(ctx, sharedCfg), sharedCfg.StateDir)).
			To(gomega.Equal(normalizeStateDir(tickFile(ctx, plainCfg), plainCfg.StateDir)))

		// And the change signal — the digest — must be the same value.
		gomega.Expect(storedDigest(ctx, sharedCfg)).To(gomega.Equal(storedDigest(ctx, plainCfg)))
	})
})

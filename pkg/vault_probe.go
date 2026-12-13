// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// The vault-read probe exists because a cask upgrade replaces the binary on disk
// under a RUNNING daemon, and macOS re-evaluates the Full Disk Access grant
// against the new binary rather than the one the daemon started from. The daemon
// keeps serving; every read under `~/Documents` starts returning EPERM; and the
// only trace is a `job=keepalive action=lister result=error` line on stderr,
// which nobody reads. Measured 2026-12-05: 30 such lines between 10:23:27 and
// 10:53:29 across nine vaults, cleared only by a manual restart at 11:07:37.
//
// The probe turns that trace into a card on the attention board, so the operator
// sees "the daemon cannot read the vault" instead of discovering a broken fleet
// hours later.
const (
	// VaultProbeJobName is the `job=` value the probe writes.
	VaultProbeJobName = "vault-probe"
	// DefaultVaultProbeInterval matches the keepalive cadence. A permission
	// failure is not a transient, so there is nothing to gain from a shorter
	// probe: one interval is the delay the Success Criterion allows.
	DefaultVaultProbeInterval = 15 * time.Minute
	// VaultProbeProducerID names this producer on the attention board. The
	// producer is also the dedupe scope, so a card is recognisable as the probe's.
	VaultProbeProducerID = "claude-wrapper-vault-probe"
)

// VaultProbeFailure is one vault whose read the operating system refused.
type VaultProbeFailure struct {
	// Vault is the configured vault name.
	Vault string
	// Path is the directory the probe tried to read.
	Path string
	// Err is the read error.
	Err error
	// PermissionDenied marks the Full Disk Access signature specifically:
	// `fs.ErrPermission`. Every other error (a missing directory, an I/O fault)
	// is reported and logged but does NOT card — the card exists to say "the
	// grant is gone", and a card that fires on an unrelated read error is one the
	// operator learns to ignore.
	PermissionDenied bool
}

// VaultReadProbe reads each configured vault's task directory and reports the
// ones that could not be read.
//
// The read targets the vault's TasksDir when it is set, and the vault root
// otherwise. TasksDir is the path the keepalive lister reads, so the probe
// exercises the same directory that failed on 2026-12-05 rather than a proxy
// one level up.
type VaultReadProbe struct {
	// Vaults is the configured set. Empty probes nothing and is logged as such,
	// never reported as healthy.
	Vaults []Vault
	// ReadDir is the directory read. Nil means os.ReadDir. It is injected so a
	// test can force `fs.ErrPermission` without owning a TCC-protected path; the
	// live daemon always uses os.ReadDir.
	ReadDir func(path string) ([]os.DirEntry, error)
}

// Probe reads every vault once and returns the failures, in vault-name order.
//
// It never returns a top-level error: one vault failing to read is the data this
// type exists to produce, and a caller that had to distinguish "the probe broke"
// from "a vault is unreadable" would lose the signal it wants.
// VaultProbeResult is one tick's reading: the vaults that could not be read, and
// the vaults skipped because their configured tasks directory simply does not
// exist.
//
// The two are separate because they mean different things. A failure is the
// signal this probe exists to raise; a skipped vault is a legitimate
// configuration — a vault that holds no tasks directory — and reporting it as a
// failure made every tick log `result=error`, the shape a real fault owns.
type VaultProbeResult struct {
	// Failures are the vaults whose directory could not be read.
	Failures []VaultProbeFailure
	// Skipped are the vaults whose resolved tasks directory does not exist.
	Skipped []string
}

// Probe reads every vault once and returns the failures, in vault-name order.
//
// It never returns a top-level error: one vault failing to read is the data this
// type exists to produce, and a caller that had to distinguish "the probe broke"
// from "a vault is unreadable" would lose the signal it wants.
func (p *VaultReadProbe) Probe(ctx context.Context) []VaultProbeFailure {
	return p.ProbeResult(ctx).Failures
}

// ProbeResult reads every vault once, reporting failures and skips separately.
//
// A missing tasks directory (`fs.ErrNotExist`) is a skip, never a failure: the
// vault resolves to a directory that does not exist, which is exactly what a
// vault holding no tasks directory looks like from here. Every other error —
// `fs.ErrPermission` above all — stays a failure, so suppressing the error
// branch wholesale is not a way to pass this.
func (p *VaultReadProbe) ProbeResult(_ context.Context) VaultProbeResult {
	readDir := p.ReadDir
	if readDir == nil {
		readDir = os.ReadDir
	}
	result := VaultProbeResult{
		Failures: make([]VaultProbeFailure, 0),
		Skipped:  make([]string, 0),
	}
	for _, vault := range p.Vaults {
		path := vaultProbePath(vault)
		if path == "" {
			continue
		}
		if _, err := readDir(path); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				result.Skipped = append(result.Skipped, vault.Name)
				continue
			}
			result.Failures = append(result.Failures, VaultProbeFailure{
				Vault:            vault.Name,
				Path:             path,
				Err:              err,
				PermissionDenied: errors.Is(err, fs.ErrPermission),
			})
		}
	}
	sort.Slice(result.Failures, func(i, j int) bool {
		return result.Failures[i].Vault < result.Failures[j].Vault
	})
	sort.Strings(result.Skipped)
	return result
}

// vaultProbePath is the directory the probe reads for one vault.
func vaultProbePath(vault Vault) string {
	if strings.TrimSpace(vault.Path) == "" {
		return ""
	}
	if strings.TrimSpace(vault.TasksDir) != "" {
		return filepath.Join(vault.Path, vault.TasksDir)
	}
	return vault.Path
}

// VaultProbeJob runs the probe on an interval and cards a permission failure.
//
// ⚠️ One card per OUTAGE-DAY, not per tick. The dedupe key carries the local date
// and the failing vault set, so every tick of the same outage finds the card it
// already posted, while an outage that recurs on a later day is carded again —
// the operator acking a card must not silence the same failure tomorrow. The
// lookup is the guarantee across restarts (the daemon restarts on every deploy);
// the in-process `carded` flag only saves the store read on the ticks between.
type VaultProbeJob struct {
	// Lister returns the configured vaults each tick.
	//
	// ⚠️ Read per tick, not frozen at startup: a vault added to the config later
	// must be probed, and a transient `vault-cli config list` failure must be
	// retried next tick rather than disabling the probe for the process's whole
	// life — the restart after a cask upgrade is exactly when this job matters.
	Lister VaultLister
	// Vaults is a fixed set used when Lister is nil. Tests use it; the daemon
	// always sets Lister.
	Vaults []Vault
	// ReadDir is the directory read. Nil means os.ReadDir.
	ReadDir func(path string) ([]os.DirEntry, error)
	// Poster writes the card. Nil disables carding — the probe still logs.
	Poster AttentionPoster
	// Cards answers "have I already carded this outage". Nil disables carding.
	Cards CardLookup
	// Interval is the probe cadence. Zero means DefaultVaultProbeInterval.
	Interval time.Duration
	// Now supplies the clock. Nil means time.Now. It is injected so a test can
	// drive the date bucket.
	Now func() time.Time
	// Logf writes the job's lines. Nil means log.Printf.
	Logf func(line string)

	// carded remembers the last outage key this process posted, so the ticks
	// between two store reads do not each pay one. It is written only from the
	// tick goroutine (RunTick is serial), so it needs no lock.
	carded string
	// wasFailing lets a recovery be logged once instead of on every quiet tick.
	wasFailing bool
}

// Run probes once immediately and then once per interval, until ctx is done.
//
// The first tick runs before the first wait (RunTick's contract), so a daemon
// that restarts into a broken grant cards within seconds rather than after one
// interval — the restart is exactly when the grant is re-evaluated.
func (j *VaultProbeJob) Run(ctx context.Context) error {
	interval := j.Interval
	if interval <= 0 {
		interval = DefaultVaultProbeInterval
	}
	return RunTick(ctx, interval, j.TickAndLog)
}

// TickAndLog runs one probe and writes its line.
func (j *VaultProbeJob) TickAndLog(ctx context.Context) {
	vaults, err := j.vaults(ctx)
	if err != nil {
		j.logf(JobLine(VaultProbeJobName, "probe",
			"result", "list-failed", "reason", err.Error()))
		return
	}
	probe := &VaultReadProbe{Vaults: vaults, ReadDir: j.ReadDir}
	result := probe.ProbeResult(ctx)
	j.logSkipped(result.Skipped)
	denied := permissionDeniedFailures(result.Failures)
	if len(denied) == 0 {
		j.logRecoveredOrQuiet(result.Failures, len(vaults))
		return
	}
	j.logf(JobLine(VaultProbeJobName, "probe",
		"result", "denied",
		"vaults", strings.Join(vaultProbeNames(denied), ","),
		"reason", denied[0].Err.Error(),
	))
	j.escalate(ctx, denied)
}

// vaults returns the set to probe this tick.
func (j *VaultProbeJob) vaults(ctx context.Context) ([]Vault, error) {
	if j.Lister == nil {
		return j.Vaults, nil
	}
	return j.Lister.List(ctx)
}

// logRecoveredOrQuiet reports a clean tick, naming a recovery once.
//
// `probed` is the count this tick actually read — taken from the lister's answer,
// not from a field, so a line that says `vaults=0` really means the lister
// returned nothing rather than the job having been built without a set.
func (j *VaultProbeJob) logRecoveredOrQuiet(failures []VaultProbeFailure, probed int) {
	if len(failures) > 0 {
		// A non-permission failure is still a vault the daemon cannot read, so it
		// is named — but it does not card, and it does not count as a recovery of a
		// permission outage either.
		j.logf(JobLine(VaultProbeJobName, "probe",
			"result", "error",
			"vaults", strings.Join(vaultProbeNames(failures), ","),
			"reason", failures[0].Err.Error(),
		))
		return
	}
	if j.wasFailing {
		j.wasFailing = false
		j.carded = ""
		j.logf(JobLine(VaultProbeJobName, "probe", "result", "recovered"))
		return
	}
	j.logf(JobLine(VaultProbeJobName, "probe",
		"result", "none", "vaults", strconv.Itoa(probed)))
}

// logSkipped names the vaults whose configured tasks directory does not exist.
//
// It is a separate line rather than a change to the clean one: `result=none
// vaults=<n>` is the shape the fleet's own evidence is worded on, so the skip is
// reported alongside it and never replaces it. A vault that holds no tasks
// directory is a configuration, not a fault, and it stays visible here so the
// skip is never mistaken for a read that succeeded.
func (j *VaultProbeJob) logSkipped(skipped []string) {
	if len(skipped) == 0 {
		return
	}
	j.logf(JobLine(VaultProbeJobName, "probe",
		"result", "skipped",
		"vaults", strings.Join(skipped, ","),
	))
}

// escalate posts one card for an outage episode.
//
// A failure to post never changes the probe's reading: the failure is logged and
// the next tick retries. An unreachable store must not turn a broken grant into
// a probe that also panics.
func (j *VaultProbeJob) escalate(ctx context.Context, denied []VaultProbeFailure) {
	j.wasFailing = true
	if j.Poster == nil || j.Cards == nil {
		return
	}
	key := vaultProbeDedupKey(j.now(), denied)
	if j.carded == key {
		return
	}
	existing, err := j.Cards.ExistingCard(ctx, VaultProbeProducerID, key)
	if err != nil {
		// Fail closed: posting on a lookup error would re-post every tick during a
		// store outage, which is the spam this dedupe exists to prevent.
		//
		// ⚠️ Accepted gap, stated rather than hidden: while the attention store
		// cannot be read, an outage is logged but NOT carded. The trade is
		// deliberate — a store that is down is its own alarm, and one card per tick
		// is worse than a silent probe. The `result=lookup-failed` line is the
		// fallback evidence, and it is greppable:
		//   grep 'job=vault-probe action=probe result=lookup-failed' stderr.log
		j.logf(JobLine(VaultProbeJobName, "probe", "result", "lookup-failed",
			"reason", err.Error()))
		return
	}
	if existing != "" {
		j.carded = key
		return
	}
	itemID, err := j.Poster.Post(ctx, AttentionPostRequest{
		ProducerID:      VaultProbeProducerID,
		ProducerKind:    "cron",
		LivenessRef:     "owner:" + VaultProbeProducerID,
		DedupKey:        key,
		InterruptClass:  "routine",
		Payload:         vaultProbePayload(denied),
		AnswerMechanism: "ack",
	})
	if err != nil {
		j.logf(JobLine(VaultProbeJobName, "probe", "result", "post-failed",
			"reason", err.Error()))
		return
	}
	j.carded = key
	j.logf(JobLine(VaultProbeJobName, "probe",
		"result", "carded",
		"card", itemID,
		"vaults", strings.Join(vaultProbeNames(denied), ","),
	))
}

// vaultProbeDedupKey identifies one outage episode: the local date plus the
// failing vault set.
//
// The date bounds a card to one per day per set, so a recurrence is not silenced
// by the previous day's ack; the set means a different failure shape is a new
// episode rather than a duplicate.
func vaultProbeDedupKey(now time.Time, denied []VaultProbeFailure) string {
	return "vault-probe|" + now.In(time.Local).Format("2006-01-02") + "|" +
		strings.Join(vaultProbeNames(denied), ",")
}

// vaultProbePayload is the card body: what failed, where, and what to do.
func vaultProbePayload(denied []VaultProbeFailure) string {
	var b strings.Builder
	b.WriteString("The claude-wrapper daemon cannot read the vault: ")
	b.WriteString(strconv.Itoa(len(denied)))
	b.WriteString(" vault(s) returned EPERM.\n")
	b.WriteString("This is the macOS Full Disk Access signature — the grant is bound to a binary ")
	b.WriteString("that no longer matches the one the daemon started from, usually because ")
	b.WriteString("`brew upgrade --cask claude-wrapper` replaced it.\n\n")
	for _, failure := range denied {
		b.WriteString("- ")
		b.WriteString(failure.Vault)
		b.WriteString(" (")
		b.WriteString(failure.Path)
		b.WriteString("): ")
		b.WriteString(failure.Err.Error())
		b.WriteString("\n")
	}
	b.WriteString("\nFix: restart the daemon under the existing grant — ")
	b.WriteString("`launchctl kickstart -k gui/$UID/de.bborbe.claude-wrapper` — then confirm ")
	b.WriteString("`job=vault-probe action=probe result=none` in ")
	b.WriteString("~/Library/Logs/claude-wrapper/stderr.log.")
	return b.String()
}

// permissionDeniedFailures keeps the failures that are the Full Disk Access
// signature.
func permissionDeniedFailures(failures []VaultProbeFailure) []VaultProbeFailure {
	denied := make([]VaultProbeFailure, 0, len(failures))
	for _, failure := range failures {
		if failure.PermissionDenied {
			denied = append(denied, failure)
		}
	}
	return denied
}

// vaultProbeNames is the vault names of a failure set, in order.
func vaultProbeNames(failures []VaultProbeFailure) []string {
	names := make([]string, 0, len(failures))
	for _, failure := range failures {
		names = append(names, failure.Vault)
	}
	return names
}

func (j *VaultProbeJob) logf(line string) {
	if j.Logf != nil {
		j.Logf(line)
		return
	}
	log.Printf("%s", line)
}

func (j *VaultProbeJob) now() time.Time {
	if j.Now == nil {
		return time.Now()
	}
	return j.Now()
}

// ProbeVaults answers the one question a per-row read cannot: can this daemon
// read its vaults at all?
//
// A daemon that has lost macOS Full-Disk-Access fails every page read with the
// same EPERM. Reporting that as one `row-unreadable` per row turns a single
// broken process into a fleet of broken pages, and makes the diagnosis cost
// proportional to the number of rows. The probe reads each configured vault's
// root once, so a caller can name the daemon-wide fault once instead of N times.
//
// It returns the first failure, naming the vault and the OS error, or nil when
// every vault root is readable. A vault with no configured path is skipped: that
// is a configuration fault the per-row read already reports by name.
func ProbeVaults(ctx context.Context, vaults []Vault) error {
	for _, vault := range vaults {
		if vault.Path == "" {
			continue
		}
		if err := probeVaultRoot(ctx, vault); err != nil {
			return err
		}
	}
	return nil
}

// probeVaultRoot opens one vault root and reads a single directory entry.
//
// The directory read is load-bearing: `os.Stat` on a TCC-denied path can succeed
// while every read below it fails, so a stat-only probe would report a healthy
// vault on exactly the daemon this exists to catch.
func probeVaultRoot(ctx context.Context, vault Vault) error {
	dir, err := os.Open(vault.Path)
	if err != nil {
		return errors.Wrapf(ctx, err, "read vault %q at %s", vault.Name, vault.Path)
	}
	defer func() {
		_ = dir.Close()
	}()
	if _, err := dir.Readdirnames(1); err != nil && !stderrors.Is(err, io.EOF) {
		return errors.Wrapf(ctx, err, "read vault %q at %s", vault.Name, vault.Path)
	}
	return nil
}

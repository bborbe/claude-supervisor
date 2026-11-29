// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
)

// wakeTimeout bounds one wake invocation. A pane wake types one prompt and
// returns; a hung wake must not stall the tick, so it is abandoned at this bound.
const wakeTimeout = 60 * time.Second

// Runner ticks every configured subject on an interval until the context ends.
type Runner interface {
	Run(ctx context.Context) error
}

// TickRunner is the periodic tick. Its collaborators are exported fields, the
// same shape as pkg.FlaggedTick, so a test can drive it without a vault.
//
// Configs carries one Config per configured subject, each with Subject set. Base
// is the config those were expanded from; when Base.Armed is set, every pass also
// ticks the subjects a live manager has armed (ArmedSubjects) — read fresh each
// pass, because a manager arms and stands down between passes.
type TickRunner struct {
	Configs  []Config
	Base     Config
	Interval time.Duration
	Logf     func(format string, args ...any)

	// armedLast is the armed set the previous pass derived, keyed by slug. It is
	// what makes "newly armed" a fact about the arm rather than about a file.
	armedLast map[string]bool
}

// Run ticks immediately, then waits one interval between passes.
//
// A daemon that restarts after a deploy must not wait a full interval to
// re-render, so the first pass runs before the first wait. The loop is
// sequential: a pass that overruns the interval delays the next pass rather than
// starting a second one concurrently.
func (r *TickRunner) Run(ctx context.Context) error {
	interval := r.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.tickOnce(ctx)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// tickOnce runs one pass over every configured subject, then every armed one.
func (r *TickRunner) tickOnce(ctx context.Context) {
	for _, cfg := range r.passConfigs(ctx) {
		if ctx.Err() != nil {
			return
		}
		r.tickSubject(ctx, cfg)
	}
}

// passConfigs is this pass's subject set: the configured subjects, then the
// armed subjects that are not already configured.
//
// The enumeration is logged on EVERY pass, including one that adds nothing: a
// pass that found no armed subject and a pass that never looked must not read
// the same in the log.
func (r *TickRunner) passConfigs(ctx context.Context) []Config {
	if !r.Base.Armed {
		return r.Configs
	}
	logf := r.logfFor(r.Base)
	seen := make(map[string]bool, len(r.Configs))
	for _, cfg := range r.Configs {
		seen[foldSubject(ctx, cfg.Subject)] = true
	}
	armed, withheld := ArmedSubjects(ctx, r.Base)
	configs := append([]Config{}, r.Configs...)
	added := make([]string, 0, len(armed))
	armedNow := make(map[string]bool, len(armed))
	for _, subject := range armed {
		key := foldSubject(ctx, subject)
		armedNow[key] = true
		if seen[key] {
			continue
		}
		seen[key] = true
		child := childConfig(r.Base, subject)
		child.newlyArmed = !r.armedLast[key]
		configs = append(configs, child)
		added = append(added, subject)
	}
	r.armedLast = armedNow
	logf("sweep-gate subjects: configured=%d armed=%d added=%d [%s]",
		len(r.Configs), len(armed), len(added), strings.Join(added, "; "))
	if len(withheld) > 0 {
		logf("sweep-gate subjects: withheld=%d [%s]", len(withheld), strings.Join(withheld, "; "))
	}
	return configs
}

// tickSubject ticks one subject and never stops the pass.
//
// stdout is discarded: the daemon has no Monitor, so the change signal is the
// log line plus the tick file's mtime. A subject that fails is named through the
// stderr line's prefix and the next subject still runs.
func (r *TickRunner) tickSubject(ctx context.Context, cfg Config) {
	logf := r.logfFor(cfg)
	stderr := newLogWriter(logf, "sweep-gate "+cfg.Subject+": ")
	reason := "digest differs"
	baseline := false
	if statePath, err := StatePath(ctx, cfg, cfg.Subject); err == nil {
		if _, failReason, _ := LoadStored(ctx, statePath); failReason != "" {
			reason = failReason
		}
		baseline = r.baselineTick(cfg, statePath)
	}
	if exit := Tick(ctx, cfg, io.Discard, stderr, CardBuilder(cfg)); exit == ExitChange {
		logf("sweep-gate %s: VERDICT change (%s)", cfg.Subject, reason)
		if baseline {
			// A newly armed subject's first tick reads as a change against no
			// digest, or against a stale one, and its manager has just run the round
			// that armed it. Waking on it would type one prompt per newly armed
			// subject in a single pass. The tick has recorded the digest, so the
			// next real change wakes.
			logf("sweep-gate %s: WAKE skipped (baseline tick of a newly armed subject)",
				cfg.Subject)
			return
		}
		r.wake(ctx, cfg, logf)
	}
}

// baselineTick reports whether this tick only records a baseline for a newly
// armed subject, so a change it reads wakes nobody.
//
// "Newly armed" is a fact about the arm: the previous pass did not derive this
// subject. It used to be read off the state file's absence, which is a fact
// about a file — a subject ticked long ago (it was configured once, or armed by
// an earlier manager) kept a stale digest, read as a change on its first pass
// back, and was woken straight after the round that armed it.
//
// The stored digest still decides one case: a subject the previous pass did not
// derive whose digest is FRESH (younger than two intervals) is not new at all —
// the daemon restarted, and its in-memory armed set is empty. Treating that as
// a baseline would swallow one real change per armed subject on every restart.
func (r *TickRunner) baselineTick(cfg Config, statePath string) bool {
	if !cfg.newlyArmed {
		return false
	}
	info, err := os.Stat(statePath)
	if err != nil {
		return true // no digest at all, or one that cannot be dated: nothing to compare with
	}
	interval := r.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	clock := cfg.Now
	if clock == nil {
		clock = libtime.NewCurrentDateTime()
	}
	return time.Time(clock.Now()).Sub(info.ModTime()) > 2*interval
}

// Wake runs the configured wake command for a verdict change.
//
// It is the port of the vault script's stdout CHANGE line: the vault sweep-gate.py
// woke a manager by printing a line a Monitor read; the Go tick has no Monitor, so
// on ExitChange it invokes manager-wake.py directly, which resolves the subject's
// manager pane and types the wake prompt. A no-op when no command is configured.
// Exported as a function (not only a method) so the one-shot tick mode in main can
// invoke it too — that mode calls Tick directly and bypasses TickRunner.
func Wake(ctx context.Context, cfg Config, logf func(format string, args ...any)) {
	if len(cfg.WakeCmd) == 0 {
		return
	}
	wakeCtx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	args := append(append([]string{}, cfg.WakeCmd[1:]...),
		"--vault", cfg.Vault, "--subject", cfg.Subject)
	cmd := exec.CommandContext(wakeCtx, cfg.WakeCmd[0], args...) //nolint:gosec // argv is the operator-set --sweep-gate-wake-cmd flag plus the config's Vault/Subject, never user input
	out, err := cmd.CombinedOutput()
	if err != nil {
		logf("sweep-gate %s: WAKE failed: %v (output: %s)",
			cfg.Subject, err, strings.TrimSpace(string(out)))
		return
	}
	logf("sweep-gate %s: WAKE ok (%s)", cfg.Subject, strings.TrimSpace(string(out)))
}

// wake is the TickRunner's call site; it delegates to the exported Wake.
func (r *TickRunner) wake(ctx context.Context, cfg Config, logf func(format string, args ...any)) {
	Wake(ctx, cfg, logf)
}

// logfFor prefers the per-subject logger and falls back to the runner's.
func (r *TickRunner) logfFor(cfg Config) func(format string, args ...any) {
	if cfg.Logf != nil {
		return cfg.Logf
	}
	if r.Logf != nil {
		return r.Logf
	}
	return log.Printf
}

// NewTickRunner expands cfg.Subjects into one Config per subject and keeps cfg
// as the base the armed subjects are expanded from on every pass.
func NewTickRunner(cfg Config) (Runner, error) {
	configs := make([]Config, 0, len(cfg.Subjects))
	for _, subject := range cfg.Subjects {
		configs = append(configs, childConfig(cfg, subject))
	}
	return &TickRunner{Configs: configs, Base: cfg, Interval: cfg.Interval, Logf: cfg.Logf}, nil
}

// childConfig is the one-subject Config a pass ticks, derived from the daemon's.
func childConfig(cfg Config, subject string) Config {
	child := cfg
	child.Subject = subject
	child.Subjects = nil
	if child.Now == nil {
		child.Now = libtime.NewCurrentDateTime()
	}
	if child.ReadTimeout <= 0 {
		child.ReadTimeout = DefaultReadTimeout
	}
	return child
}

// logWriter forwards complete lines to a log function, prefixing each.
//
// It never writes to the process's stdout: the daemon's stderr is a log line,
// not a Monitor event stream.
type logWriter struct {
	logf   func(format string, args ...any)
	prefix string
	line   strings.Builder
}

// newLogWriter builds a line writer, defaulting to the standard logger.
func newLogWriter(logf func(format string, args ...any), prefix string) *logWriter {
	if logf == nil {
		logf = log.Printf
	}
	return &logWriter{logf: logf, prefix: prefix}
}

// Write logs every complete line and buffers the trailing partial one.
func (w *logWriter) Write(p []byte) (int, error) {
	w.line.Write(p)
	for {
		text := w.line.String()
		index := strings.IndexByte(text, '\n')
		if index < 0 {
			break
		}
		w.logf("%s%s", w.prefix, text[:index])
		w.line.Reset()
		w.line.WriteString(text[index+1:])
	}
	return len(p), nil
}

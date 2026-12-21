// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetkeepalive answers the fleet tier's keep-alive question: is the
// fleet ROUND still running?
//
// ⚠️ The signal is the digest, NOT the heartbeat. `manager-liveness` answers OK
// for a fleet manager whose model has not run in two hours, because the
// heartbeat is written every 60s by the model-free gate loop — a launchd job
// that keeps ticking whether or not a round ever happens. A heartbeat proves the
// timer works; only the digest proves the round did.
//
// Verdicts (first line of stdout): ok · stale · unknown. Exit 0 for ok, 10 for
// stale (the code `fleet-digest --check` already uses for a lapsed round), 2 for
// unknown.
//
// Ported from `scripts/fleet-keepalive.py` with identical arguments, stdout and
// exit codes.
package fleetkeepalive

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// DefaultLedger is the digest ledger the fleet round appends to.
//
// The folder belongs to attention-controller, whose notify job writes it, so the path is
// that service's own state root — not this one's, and not the shared `~/.claude/state`
// tree that belongs to the claude-wrapper daemon. `FLEET_DIGEST_STATE_DIR` is the same
// override `scripts/fleet-digest.py` honours and still wins.
func DefaultLedger() string {
	dir := os.Getenv("FLEET_DIGEST_STATE_DIR")
	if dir == "" {
		dir = "~/Library/Application Support/attention-controller/fleet-digest"
	}
	return filepath.Join(expandHome(dir), "ledger.txt")
}

var (
	agePattern    = regexp.MustCompile(`\bage=(\d+)s\b`)
	limitPattern  = regexp.MustCompile(`\blimit=(\d+)s\b`)
	digestPattern = regexp.MustCompile(`\bdigest=(\S+)`)
)

// TailBytes bounds the read. The ledger is append-only and grows one line a
// minute forever, so a whole-file read costs more every day for a reading that
// only ever needs the tail. 256 KB is ~1700 lines, roughly 28 hours.
const TailBytes = 256 * 1024

// Reading is one digest ledger line's verdict inputs.
type Reading struct {
	Age    int
	Limit  int
	Digest string
}

// Runner is one fleet-keepalive invocation.
type Runner struct {
	// Out is the command's stdout.
	Out io.Writer
	// Read returns the ledger's tail lines; nil reads the filesystem.
	Read func(path string) []string
}

// Run parses args, prints the verdict and returns the exit code.
func (r *Runner) Run(ctx context.Context, args []string) int {
	ledger := DefaultLedger()
	for index := 0; index < len(args); index++ {
		if err := ctx.Err(); err != nil {
			fmt.Fprintln(r.Out, "unknown")
			fmt.Fprintln(r.Out, "cancelled before the ledger was read")
			return 2
		}
		name, value, hasValue := strings.Cut(args[index], "=")
		switch name {
		case "--ledger":
			if !hasValue {
				if index+1 >= len(args) {
					fmt.Fprintln(r.Out, "unknown")
					fmt.Fprintln(r.Out, "--ledger expects a value")
					return 2
				}
				index++
				value = args[index]
			}
			ledger = value
		default:
			fmt.Fprintln(r.Out, "unknown")
			fmt.Fprintf(r.Out, "unexpected argument %q\n", args[index])
			return 2
		}
	}

	read := r.Read
	if read == nil {
		read = func(path string) []string { return tailLines(ctx, path) }
	}
	reading, ok := lastReading(read(ledger))
	if !ok {
		fmt.Fprintln(r.Out, "unknown")
		fmt.Fprintf(r.Out, "no readable digest reading in %s — cannot tell, never 'fine'\n", ledger)
		return 2
	}

	if reading.Age <= reading.Limit {
		fmt.Fprintln(r.Out, "ok")
		fmt.Fprintf(r.Out, "digest %s is %ds old, inside its %ds limit\n", reading.Digest, reading.Age, reading.Limit)
		return 0
	}

	fmt.Fprintln(r.Out, "stale")
	fmt.Fprintf(r.Out,
		"digest %s is %ds old against a %ds limit — the round has not completed. "+
			"Resume the fleet manager; a heartbeat will read OK throughout, so do not probe liveness instead\n",
		reading.Digest, reading.Age, reading.Limit)
	return 10
}

// lastReading takes the LAST non-blank line's age, limit and digest. The ledger
// is append-only and the tick writes one line a minute, so the tail is the
// current reading even when the digest itself is hours old — that staleness is
// exactly what this reads.
func lastReading(lines []string) (Reading, bool) {
	var last string
	for index := len(lines) - 1; index >= 0; index-- {
		if strings.TrimSpace(lines[index]) != "" {
			last = lines[index]
			break
		}
	}
	if last == "" {
		return Reading{}, false
	}
	age := agePattern.FindStringSubmatch(last)
	limit := limitPattern.FindStringSubmatch(last)
	if age == nil || limit == nil {
		return Reading{}, false
	}
	reading := Reading{Digest: "-"}
	reading.Age, _ = strconv.Atoi(age[1])
	reading.Limit, _ = strconv.Atoi(limit[1])
	if digest := digestPattern.FindStringSubmatch(last); digest != nil {
		reading.Digest = digest[1]
	}
	return reading, true
}

// tailLines returns the file's last TailBytes as lines, with the first
// (partial) line dropped when the seek landed inside one.
func tailLines(ctx context.Context, path string) []string {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	if info.Size() > TailBytes {
		if _, err := file.Seek(info.Size()-TailBytes, io.SeekStart); err != nil {
			return nil
		}
		// Discard the partial line the seek landed inside.
		buffer := make([]byte, 1)
		for {
			if err := ctx.Err(); err != nil {
				return nil
			}
			if _, err := file.Read(buffer); err != nil {
				return nil
			}
			if buffer[0] == '\n' {
				break
			}
		}
	}
	body, err := io.ReadAll(file)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
}

func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := statehome.HomeDir()
	if err != nil {
		return path
	}
	return home + path[1:]
}

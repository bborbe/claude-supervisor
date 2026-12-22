// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// oldSumTranscriptFile is the previous implementation, kept as the parity
// oracle: the streaming rewrite must return the same total on every input.
func oldSumTranscriptFile(
	path string, started, ended float64, seen map[string]bool,
) int {
	body, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	total := 0
	for _, line := range splitLines(string(body)) {
		trimmed := stripSpace(line)
		if trimmed == "" {
			continue
		}
		decoded, decodeErr := decodeJSON(trimmed)
		if decodeErr != nil {
			continue
		}
		record := asMap(decoded)
		if record == nil {
			continue
		}
		ts, ok := recordEpoch(record)
		if !ok || ts < started || ts >= ended {
			continue
		}
		message := asMap(record["message"])
		if message == nil {
			continue
		}
		messageID := message["id"]
		key := pyStr(messageID)
		if !truthy(messageID) || seen[key] {
			continue
		}
		usage := asMap(message["usage"])
		if usage == nil {
			continue
		}
		out, ok := jsonIntStrict(usage["output_tokens"])
		if !ok {
			continue
		}
		seen[key] = true
		total += out
	}
	return total
}

func tokensTestTranscript(lines []string, sep string) string {
	dir := os.TempDir()
	file, err := os.CreateTemp(dir, "tokens-fixture-*.jsonl")
	if err != nil {
		panic(err)
	}
	path := file.Name()
	for i, line := range lines {
		if i > 0 {
			if _, err := file.WriteString(sep); err != nil {
				panic(err)
			}
		}
		if _, err := file.WriteString(line); err != nil {
			panic(err)
		}
	}
	if err := file.Close(); err != nil {
		panic(err)
	}
	return path
}

func tokensFixtureLines(base time.Time) []string {
	ts := func(offset time.Duration) string {
		return base.Add(offset).UTC().Format(time.RFC3339Nano)
	}
	return []string{
		// in-window, counted
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m1","usage":{"output_tokens":10}}}`, ts(-10*time.Minute)),
		// duplicate id, later in the file — the first qualifying row wins
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m1","usage":{"output_tokens":99}}}`, ts(-9*time.Minute)),
		// out of window (before start): must not mark m2 seen
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m2","usage":{"output_tokens":50}}}`, ts(-2*time.Hour)),
		// m2 inside the window: counted
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m2","usage":{"output_tokens":7}}}`, ts(-8*time.Minute)),
		// float output_tokens: not an integer, must not mark m3 seen
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m3","usage":{"output_tokens":3.0}}}`, ts(-7*time.Minute)),
		// m3 inside the window with a strict integer: counted
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m3","usage":{"output_tokens":4}}}`, ts(-6*time.Minute)),
		// malformed line: skipped
		`{"timestamp":`,
		// no message: skipped
		fmt.Sprintf(`{"timestamp":%q}`, ts(-5*time.Minute)),
		// message without usage: skipped
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m4"}}`, ts(-4*time.Minute)),
		// out-of-window (at or after end): not counted, does not mark m5 seen
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m5","usage":{"output_tokens":60}}}`, ts(time.Minute)),
		// m5 inside the window, out-of-order (earlier timestamp than the line above): counted
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m5","usage":{"output_tokens":6}}}`, ts(-3*time.Minute)),
		// no timestamp: skipped
		`{"message":{"id":"m6","usage":{"output_tokens":8}}}`,
		// user line that merely mentions the marker: no usage, skipped
		fmt.Sprintf(`{"timestamp":%q,"message":{"role":"user","content":"output_tokens"}}`, ts(-2*time.Minute)),
	}
}

func TestSumTranscriptFileMatchesTheOldTotals(t *testing.T) {
	base := time.Now()
	started := float64(base.Add(-30*time.Minute).UnixNano()) / 1e9
	ended := float64(base.UnixNano()) / 1e9
	lines := tokensFixtureLines(base)
	path := tokensTestTranscript(lines, "\n")
	defer func() { _ = os.Remove(path) }()

	want := 10 + 7 + 4 + 6
	oldSeen := map[string]bool{}
	newSeen := map[string]bool{}
	oldTotal := oldSumTranscriptFile(path, started, ended, oldSeen)
	newTotal := (&Runner{}).sumTranscriptFile(path, started, ended, newSeen)

	if oldTotal != want {
		t.Fatalf("oracle total = %d, want %d", oldTotal, want)
	}
	if newTotal != want {
		t.Fatalf("new total = %d, want %d", newTotal, want)
	}
	if fmt.Sprint(oldSeen) != fmt.Sprint(newSeen) {
		t.Fatalf("seen sets differ: old %v new %v", oldSeen, newSeen)
	}
}

func TestSumTranscriptFileSplitsLikeSplitLines(t *testing.T) {
	base := time.Now()
	started := float64(base.Add(-30*time.Minute).UnixNano()) / 1e9
	ended := float64(base.UnixNano()) / 1e9
	lines := tokensFixtureLines(base)

	for _, sep := range []string{"\n", "\r\n", "\r"} {
		path := tokensTestTranscript(lines, sep)
		oldTotal := oldSumTranscriptFile(path, started, ended, map[string]bool{})
		newTotal := (&Runner{}).sumTranscriptFile(path, started, ended, map[string]bool{})
		_ = os.Remove(path)
		if oldTotal != newTotal {
			t.Fatalf("sep %q: new total %d != old total %d", sep, newTotal, oldTotal)
		}
	}
}

func TestSumTranscriptFileDedupesAcrossFiles(t *testing.T) {
	base := time.Now()
	started := float64(base.Add(-30*time.Minute).UnixNano()) / 1e9
	ended := float64(base.UnixNano()) / 1e9
	ts := base.Add(-5 * time.Minute).UTC().Format(time.RFC3339Nano)
	first := tokensTestTranscript([]string{
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m1","usage":{"output_tokens":11}}}`, ts),
	}, "\n")
	second := tokensTestTranscript([]string{
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m1","usage":{"output_tokens":22}}}`, ts),
		fmt.Sprintf(`{"timestamp":%q,"message":{"id":"m2","usage":{"output_tokens":3}}}`, ts),
	}, "\n")
	defer func() { _ = os.Remove(first) }()
	defer func() { _ = os.Remove(second) }()

	seen := map[string]bool{}
	runner := &Runner{}
	got := runner.sumTranscriptFile(first, started, ended, seen) +
		runner.sumTranscriptFile(second, started, ended, seen)
	if got != 14 {
		t.Fatalf("cross-file dedupe total = %d, want 14", got)
	}
}

// A file last written before the window opened cannot hold a record written in
// the window, so it is skipped without being opened.
func TestSumTranscriptFileSkipsFilesWrittenBeforeTheWindow(t *testing.T) {
	base := time.Now()
	path := tokensTestTranscript([]string{
		fmt.Sprintf(
			`{"timestamp":%q,"message":{"id":"m1","usage":{"output_tokens":10}}}`,
			base.Add(-5*time.Minute).UTC().Format(time.RFC3339Nano),
		),
	}, "\n")
	defer func() { _ = os.Remove(path) }()
	past := base.Add(-2 * time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	started := float64(base.Add(-30*time.Minute).UnixNano()) / 1e9
	ended := float64(base.UnixNano()) / 1e9

	if got := (&Runner{}).sumTranscriptFile(path, started, ended, map[string]bool{}); got != 0 {
		t.Fatalf("stale file total = %d, want 0", got)
	}
}

// A file whose mtime is inside the window is still read in full, including
// records whose own timestamp predates the window.
func TestSumTranscriptFileReadsAFileModifiedInTheWindow(t *testing.T) {
	base := time.Now()
	path := tokensTestTranscript([]string{
		fmt.Sprintf(
			`{"timestamp":%q,"message":{"id":"m1","usage":{"output_tokens":10}}}`,
			base.Add(-5*time.Minute).UTC().Format(time.RFC3339Nano),
		),
	}, "\n")
	defer func() { _ = os.Remove(path) }()
	started := float64(base.Add(-30*time.Minute).UnixNano()) / 1e9
	ended := float64(base.UnixNano()) / 1e9

	if got := (&Runner{}).sumTranscriptFile(path, started, ended, map[string]bool{}); got != 10 {
		t.Fatalf("fresh file total = %d, want 10", got)
	}
}

// BenchmarkSumTranscriptFileLarge measures the streaming read against the old
// read-the-whole-file path on a real transcript when one is present.
func BenchmarkSumTranscriptFileLarge(b *testing.B) {
	path := os.Getenv("TOKENS_BENCH_TRANSCRIPT")
	if path == "" {
		b.Skip("set TOKENS_BENCH_TRANSCRIPT to a large transcript path")
	}
	info, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	// The window opens before the file's mtime so the mtime skip does not fire:
	// the benchmark measures the read, not the skip.
	started := float64(info.ModTime().UnixNano())/1e9 - 3600
	ended := started + 7200
	runner := &Runner{}
	if oldTotal := oldSumTranscriptFile(path, started, ended, map[string]bool{}); oldTotal != runner.sumTranscriptFile(path, started, ended, map[string]bool{}) {
		b.Fatalf("totals differ on the real transcript")
	}
	b.Run("streaming", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			runner.sumTranscriptFile(path, started, ended, map[string]bool{})
		}
	})
	b.Run("old", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			oldSumTranscriptFile(path, started, ended, map[string]bool{})
		}
	})
}

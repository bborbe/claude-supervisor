// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
)

// NewDirAnchoredTaskResolver scans each directory (non-recursive, `*.md`) for a
// file whose frontmatter names the session in `claude_session_id`.
//
// Test-only: it has no production construction — production resolves through
// NewVaultAPIAnchoredTaskResolver, which answers every session from one vault
// listing — so it lives in a test file and its disk frontmatter parse leaves the
// production package. This scan stays because it is what the resolver's behaviour
// specs exercise — the glob shape, the subdirectory exclusion and the
// configured-set boundary are asserted against it, not against the vault-api path.
func NewDirAnchoredTaskResolver(dirs []string) AnchoredTaskResolver {
	return &dirAnchoredTaskResolver{dirs: dirs}
}

type dirAnchoredTaskResolver struct {
	dirs []string
}

func (r *dirAnchoredTaskResolver) Resolve(
	ctx context.Context,
	sessionID string,
) (AnchoredTask, error) {
	var result AnchoredTask
	for _, dir := range r.dirs {
		paths, err := filepath.Glob(filepath.Join(dir, "*.md"))
		if err != nil {
			return AnchoredTask{}, errors.Wrapf(ctx, err, "glob task dir %q failed", dir)
		}
		for _, path := range paths {
			fields, err := readFrontmatter(ctx, path)
			if err != nil {
				// A file renamed or deleted between the glob and the open (Obsidian
				// renames) must not abort the scan for every other task.
				if !errors.Is(err, os.ErrNotExist) {
					log.Printf("WARNING: read task %q failed, skipped: %v", path, err)
				}
				continue
			}
			if fields["claude_session_id"] != sessionID {
				continue
			}
			result.Matches++
			result.Path = path
			result.Status = fields["status"]
			result.DeferDate = fields["defer_date"]
			// Read once per matched page, at turn end: the continuation compares it
			// with the previous turn's reading to decide whether the worker moved.
			result.Progress = progressReadingFor(path)
		}
	}
	return result, nil
}

// readFrontmatter returns the top-level scalar keys of the block between the
// first two `---` lines. A file without frontmatter yields an empty map.
func readFrontmatter(ctx context.Context, path string) (map[string]string, error) {
	// #nosec G304 -- path comes from the operator's configured task dirs
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "open failed")
	}
	defer file.Close()
	fields := map[string]string{}
	scanner := bufio.NewScanner(file)
	// ⚠️ The STARTING size is 4 KiB, not 64 KiB, and that is a memory fix, not a
	// style choice. bufio.Scanner allocates its initial buffer per call, so a
	// 64 KiB start costs 64 KiB for EVERY page read: the resolver reads all
	// 17 309 task pages across the three configured `25 Tasks` dirs, i.e. ~1.1 GB
	// of buffers for one full scan. Measured 2026-12-10 on the deployed daemon,
	// that burst is what pushed the heap arena to 2.4 GB while only ~143 MB was
	// live (`pprof -sample_index=inuse_space`), against a 150 MB footprint bar.
	// 4 KiB covers a normal frontmatter block outright; the 1 MiB ceiling is
	// unchanged, so an unusually long line still scans — the buffer just grows
	// for the pages that need it instead of for all of them.
	scanner.Buffer(make([]byte, 0, 4*1024), 1024*1024)
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "---" {
		return fields, nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "---" {
			return fields, nil
		}
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields[strings.TrimSpace(key)] = unquoteYAMLScalar(value)
	}
	if err := scanner.Err(); err != nil {
		return nil, errors.Wrap(ctx, err, "scan failed")
	}
	// No closing delimiter: not a frontmatter block.
	return map[string]string{}, nil
}

func unquoteYAMLScalar(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		first, last := value[0], value[len(value)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
			return value[1 : len(value)-1]
		}
	}
	if idx := strings.Index(value, " #"); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	return value
}

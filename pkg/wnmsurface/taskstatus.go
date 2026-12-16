// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/errors"
)

// taskLink matches the anchored-task line a closer renders. The closer names its own
// task, so no vault scan is needed.
var taskLink = regexp.MustCompile(`📌 Task: \[[^\]]*\]\(obsidian://open\?vault=[^&]+&file=([^)]+)\)`)

// statusLine matches a vault task's frontmatter `status:` value.
var statusLine = regexp.MustCompile(`(?m)^status:\s*(\S+)`)

// TaskStatusFromCloser returns the `status:` of the vault task this session
// anchored, read from its closer, and whether one was found.
//
// An empty result with false is the Python's `None` — no anchor, or the file is not
// on disk — which keeps the record an open gate rather than suppressing it.
//
// `obsidianRoot` is the vaults' parent directory, injected rather than read from a
// package constant so the rule is testable against a fixture tree.
func TaskStatusFromCloser(ctx context.Context, cfg Config, rec Record) (string, bool, error) {
	blocks, err := assistantBlocksFor(ctx, cfg, rec)
	if err != nil {
		return "", false, err
	}
	if len(blocks) == 0 {
		return "", false, nil
	}
	match := taskLink.FindStringSubmatch(blocks[len(blocks)-1])
	if match == nil {
		return "", false, nil
	}
	rel, err := url.PathUnescape(match[1])
	if err != nil {
		return "", false, nil
	}
	vaults, err := os.ReadDir(cfg.ObsidianRoot)
	if err != nil {
		return "", false, nil
	}
	for _, vault := range vaults {
		// A vault root can hold stray files (.DS_Store, a README). The reference
		// lists directories only, so a non-directory entry is skipped rather
		// than turned into a fatal ENOTDIR read on `<root>/<file>/<task>.md`.
		if !vault.IsDir() {
			continue
		}
		path := filepath.Join(cfg.ObsidianRoot, vault.Name(), rel+".md")
		status, ok, err := readTaskStatus(ctx, path)
		if err != nil {
			return "", false, err
		}
		if ok {
			return status, true, nil
		}
	}
	return "", false, nil
}

// assistantBlocksFor resolves the record's transcript and returns its assistant
// text blocks, oldest first. A record with no readable transcript yields none.
func assistantBlocksFor(ctx context.Context, cfg Config, rec Record) ([]string, error) {
	path, err := TranscriptPath(ctx, cfg, rec.SessionID)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, nil
	}
	return assistantBlocks(ctx, path)
}

// readTaskStatus returns the task file's `status:` value, and whether the file
// exists at all.
func readTaskStatus(ctx context.Context, path string) (string, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, errors.Wrapf(ctx, err, "read task %s", path)
	}
	head := string(raw)
	if len(head) > 4000 {
		head = head[:4000]
	}
	if !strings.HasPrefix(head, "---") {
		return "", false, nil
	}
	parts := strings.SplitN(head, "---", 3)
	if len(parts) < 3 {
		return "", false, nil
	}
	match := statusLine.FindStringSubmatch(parts[1])
	if match == nil {
		return "", false, nil
	}
	return strings.Trim(match[1], `"'`), true, nil
}

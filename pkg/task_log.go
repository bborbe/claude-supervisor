// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// taskLogTextReader is the narrow vault-api capability that reads one page's
// raw markdown by vault-relative path.
//
// Declared where it is used rather than widened onto VaultAPIClient: only the
// liveness readers ask for a task's log file, and the shared interface already
// carries the reads every consumer needs.
type taskLogTextReader interface {
	PageTextInVault(
		ctx context.Context,
		vault, relPath string,
	) (content string, found bool, err error)
}

// readTaskLog returns a task's log file content when one exists and holds at
// least one dated entry.
//
// A client that does not serve the page-text read (a test fake, an older
// client) answers "no log file", which keeps the page as the change signal
// exactly as today. A read ERROR is returned rather than read as "no log": a
// log-backed task whose page has not moved would otherwise fall back to the
// page and read as stuck on that tick.
func readTaskLog(
	ctx context.Context,
	client any,
	vault, pageName string,
) (string, bool, error) {
	if pageName == "" {
		return "", false, nil
	}
	reader, ok := client.(taskLogTextReader)
	if !ok {
		return "", false, nil
	}
	content, found, err := reader.PageTextInVault(ctx, vault, sweepgate.TaskLogPath(pageName))
	if err != nil {
		return "", false, err
	}
	if !found || sweepgate.LogEntryBody(content) == "" {
		return "", false, nil
	}
	return content, true, nil
}

// ReadTaskLogFile reads a task's log file from disk, returning its content and
// the file's own change instant.
//
// It is the disk twin of readTaskLog, for the readers that already hold the
// vault root on disk (the sweep-gate task source and manager-predispatch stat
// the task page there). A missing file or a file with no dated entry answers
// ok=false, keeping the page as the change signal; a read error is returned so
// the caller never falls back to the page on a failed read.
func ReadTaskLogFile(vaultPath, pageName string) (string, time.Time, bool, error) {
	if strings.TrimSpace(vaultPath) == "" || pageName == "" {
		return "", time.Time{}, false, nil
	}
	path := filepath.Join(vaultPath, filepath.FromSlash(sweepgate.TaskLogPath(pageName)))
	return readTaskLogPath(path)
}

// readTaskLogPath reads one log file by its absolute path.
func readTaskLogPath(path string) (string, time.Time, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", time.Time{}, false, nil
		}
		return "", time.Time{}, false, err
	}
	content, err := os.ReadFile(path) // #nosec G304 -- vault path plus a task page name
	if err != nil {
		return "", time.Time{}, false, err
	}
	if sweepgate.LogEntryBody(string(content)) == "" {
		return "", time.Time{}, false, nil
	}
	return string(content), info.ModTime(), true, nil
}

// taskLogPathsInVault lists the log file of every task that has one, keyed by
// the task's page name — one directory listing instead of a stat per task.
//
// A missing `logs/tasks` directory is "no task has a log file" (nil error). Any
// other listing failure is returned: reading it as "no logs" would silently
// fall back to the page for every task, the fail-open the readers refuse.
func taskLogPathsInVault(vaultPath string) (map[string]string, error) {
	out := map[string]string{}
	dir := filepath.Join(vaultPath, "logs", "tasks")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		pageName, ok := strings.CutSuffix(entry.Name(), " Log.md")
		if !ok || pageName == "" {
			continue
		}
		out[pageName] = filepath.Join(dir, entry.Name())
	}
	return out, nil
}

// ApplyTaskLogs sets every log-backed task's change signal from its log file:
// the progress hash is the log's dated entry body and the change instant is the
// log file's own mtime. A task with no log file keeps the page's values.
func ApplyTaskLogs(vaultPath string, tasks []sweepgate.Task) error {
	logs, err := taskLogPathsInVault(vaultPath)
	if err != nil {
		return err
	}
	if len(logs) == 0 {
		return nil
	}
	for i := range tasks {
		path, ok := logs[tasks[i].Name]
		if !ok {
			continue
		}
		content, mtime, hasLog, err := readTaskLogPath(path)
		if err != nil {
			return err
		}
		if !hasLog {
			continue
		}
		tasks[i].ProgressHash = sweepgate.LogProgressHash(content)
		if !mtime.IsZero() {
			tasks[i].Mtime = mtime
		}
	}
	return nil
}

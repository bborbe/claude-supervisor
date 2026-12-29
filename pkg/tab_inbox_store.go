// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/errors"
)

// TabInboxStore keeps the inbox items of tab sessions, one file per session.
type TabInboxStore interface {
	// Sessions returns the id of every session with a file.
	Sessions(ctx context.Context) ([]string, error)
	// Load returns a session's items, none when it has no file.
	Load(ctx context.Context, sessionID string) ([]InboxItem, error)
	// Save replaces a session's items. When it returns nil they are on disk.
	Save(ctx context.Context, sessionID string, items []InboxItem) error
	// Remove deletes a session's file.
	Remove(ctx context.Context, sessionID string) error
}

// NewTabInboxStore creates a TabInboxStore over dir.
func NewTabInboxStore(dir string) TabInboxStore {
	return &tabInboxStore{dir: dir}
}

// TabInboxDir resolves the directory from the --state-dir flag's value: the
// flag, then the state directory's environment variable, then its default.
func TabInboxDir(ctx context.Context, stateDir string) (string, error) {
	base := stateDir
	if base == "" {
		base = os.Getenv(StateDirEnv)
	}
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.Wrap(ctx, err, "resolve home dir failed")
		}
		base = filepath.Join(home, ".claude", "state", "claude-wrapper")
	}
	return filepath.Join(base, "tab-inbox"), nil
}

const tabInboxFileSuffix = ".json"

// tabInboxSessionID is what a session id must look like before it becomes part of
// a path. The id comes from a request's URL.
var tabInboxSessionID = regexp.MustCompile(
	`\A[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\z`,
)

type tabInboxStore struct {
	dir string
}

type tabInboxFile struct {
	Items []InboxItem `json:"items"`
}

func (s *tabInboxStore) Sessions(ctx context.Context) ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(ctx, err, "list tab inboxes failed")
	}
	sessionIDs := make([]string, 0, len(entries))
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), tabInboxFileSuffix)
		if ok && tabInboxSessionID.MatchString(id) {
			sessionIDs = append(sessionIDs, id)
		}
	}
	return sessionIDs, nil
}

func (s *tabInboxStore) Load(ctx context.Context, sessionID string) ([]InboxItem, error) {
	path, err := s.path(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(path) // #nosec G304 G703 -- the name is a validated UUID
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read tab inbox of %s failed", sessionID)
	}
	var file tabInboxFile
	if err := json.Unmarshal(content, &file); err != nil {
		return nil, errors.Wrapf(ctx, err, "parse tab inbox of %s failed", sessionID)
	}
	return file.Items, nil
}

// Save writes a temporary file and renames it, so a reader and a crash see either
// the old items or the new ones.
func (s *tabInboxStore) Save(ctx context.Context, sessionID string, items []InboxItem) error {
	path, err := s.path(ctx, sessionID)
	if err != nil {
		return err
	}
	content, err := json.Marshal(tabInboxFile{Items: items})
	if err != nil {
		return errors.Wrapf(ctx, err, "encode tab inbox of %s failed", sessionID)
	}
	// #nosec G703 -- the directory is the daemon's own state directory.
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return errors.Wrap(ctx, err, "create tab inbox directory failed")
	}
	temp, err := os.CreateTemp(s.dir, sessionID+".*.tmp")
	if err != nil {
		return errors.Wrapf(ctx, err, "create temporary tab inbox of %s failed", sessionID)
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(content)
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.Wrapf(ctx, err, "write tab inbox of %s failed", sessionID)
	}
	// #nosec G703 -- both are in the state directory, the name is a validated UUID.
	if err := os.Rename(temp.Name(), path); err != nil {
		return errors.Wrapf(ctx, err, "replace tab inbox of %s failed", sessionID)
	}
	return nil
}

func (s *tabInboxStore) Remove(ctx context.Context, sessionID string) error {
	path, err := s.path(ctx, sessionID)
	if err != nil {
		return err
	}
	// #nosec G703 -- the name is a validated UUID.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(ctx, err, "remove tab inbox of %s failed", sessionID)
	}
	return nil
}

func (s *tabInboxStore) path(ctx context.Context, sessionID string) (string, error) {
	if !tabInboxSessionID.MatchString(sessionID) {
		return "", errors.Errorf(ctx, "session id %q is no UUID", sessionID)
	}
	return filepath.Join(s.dir, sessionID+tabInboxFileSuffix), nil
}

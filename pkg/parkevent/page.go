// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
)

// ErrPageChanged reports that a page no longer holds the text its writer read.
var ErrPageChanged = stderrors.New("the page changed since it was read")

// PagePath resolves the page of a task, goal or topic, as the CLI that owns the
// vault resolves it. See taskFilePath for why nothing else may resolve it.
func PagePath(ctx context.Context, cli VaultCLI, kind, name, vault string) (string, error) {
	stdout, err := runPageVerb(ctx, cli, vault, "resolve the file for "+kind+" '"+name+"'",
		kind, "show", name, "--output", "json")
	if err != nil {
		return "", err
	}
	var payload struct {
		FilePath string `json:"file_path"`
	}
	if unmarshalErr := json.Unmarshal([]byte(stdout), &payload); unmarshalErr != nil {
		return "", errors.Wrap(ctx, unmarshalErr, "vault-cli returned no readable "+kind+" for '"+name+"'")
	}
	path := strings.TrimSpace(payload.FilePath)
	if path == "" {
		return "", errors.New(ctx, "vault-cli resolved no file for "+kind+" '"+name+"' — the park record has "+
			"nowhere to go, and a park with no record reads unverifiable for ever")
	}
	return path, nil
}

// GetField reads one frontmatter field from the page on disk; "" when absent.
func GetField(ctx context.Context, cli VaultCLI, kind, name, field, vault string) (string, error) {
	stdout, err := runPageVerb(ctx, cli, vault, "read "+field+" of '"+name+"'", kind, "get", name, field)
	return strings.TrimSpace(stdout), err
}

// ClearField removes one frontmatter field.
func ClearField(ctx context.Context, cli VaultCLI, kind, name, field, vault string) error {
	_, err := runPageVerb(ctx, cli, vault, "clear "+field+" on '"+name+"'", kind, "clear", name, field)
	return err
}

// runPageVerb runs one vault-cli verb and turns a non-zero exit into its message.
func runPageVerb(
	ctx context.Context,
	cli VaultCLI,
	vault, what string,
	args ...string,
) (string, error) {
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	stdout, stderr, code, err := cli(ctx, args...)
	if err != nil {
		return "", errors.Wrap(ctx, err, "run vault-cli "+args[0]+" "+args[1])
	}
	if code == 0 {
		return stdout, nil
	}
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = strings.TrimSpace(stdout)
	}
	if detail == "" {
		detail = "vault-cli failed"
	}
	return "", errors.New(ctx, "could not "+what+": "+detail)
}

// ReplacePage writes updated over the page only while it still holds expected,
// else ErrPageChanged. The page keeps its file mode, and a symlinked page its link.
func ReplacePage(ctx context.Context, path string, expected, updated []byte) error {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return errors.Wrap(ctx, err, "resolve page "+path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return errors.Wrap(ctx, err, "stat page "+path)
	}
	handle, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return errors.Wrap(ctx, err, "create temp file for "+path)
	}
	tmp := handle.Name()
	defer func() { _ = os.Remove(tmp) }()
	_, writeErr := handle.Write(updated)
	if err := stderrors.Join(writeErr, handle.Chmod(info.Mode().Perm()), handle.Close()); err != nil {
		return errors.Wrap(ctx, err, "write temp file for "+path)
	}
	// Compared last, right before the rename, so the window for a lost edit is as
	// small as a file system without compare-and-swap allows.
	current, err := os.ReadFile(path)
	if err != nil {
		return errors.Wrap(ctx, err, "re-read page "+path)
	}
	if !bytes.Equal(current, expected) {
		return errors.Wrap(ctx, ErrPageChanged, path)
	}
	return errors.Wrap(ctx, os.Rename(tmp, path), "replace page "+path)
}

// WatchMember is one session's membership in one park watch.
type WatchMember struct {
	Slug    string
	Session string
}

// MembersOf returns the watch memberships of one row, due or not: the row's own
// session, and the unnamed members of a watch registered for it.
//
// ⚠️ A watch names its task by title only, so a member of the same title under
// another session may belong to another vault's page. It is left alone.
//
// An unreadable store is an error; an absent one holds no watch.
func (s *Store) MembersOf(ctx context.Context, kind, name, own string) ([]WatchMember, error) {
	if state, why := s.State(); state == StoreUnreadable {
		return nil, errors.New(ctx, "park watch store: "+why)
	}
	records, _ := s.All()
	var members []WatchMember
	for _, record := range records {
		ours := record.Subject == kind+":"+name
		for _, session := range record.Sessions {
			parked := record.Tasks[session]
			mine := own != "" && session == own && parked == name && (ours || kind == "task")
			if mine || (ours && parked == "") {
				members = append(members, WatchMember{Slug: record.Slug, Session: session})
			}
		}
	}
	return members, nil
}

// Release drops one membership through the `release` verb; the watch goes with its
// last member.
func Release(ctx context.Context, deps *Deps, member WatchMember) error {
	var stdout, stderr bytes.Buffer
	code := RunCLI(ctx, deps,
		[]string{"release", "--event", member.Slug, "--session", member.Session}, &stdout, &stderr)
	if code != ExitOK {
		return errors.New(ctx, "release park watch "+member.Slug+": "+strings.TrimSpace(stderr.String()))
	}
	return nil
}

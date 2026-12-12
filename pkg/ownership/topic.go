// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"
)

// DeclaringTopic returns the name of the topic whose `## Goals` lists goal, or "" when no topic
// does, plus the reason it could not be shown that none does.
//
// A goal's manager is the topic manager that declares it, so this is the only place that edge is
// resolved — the ownership verdict and the tier that drives the goal cannot disagree while there
// is one resolver.
//
// An unreadable folder or page is NOT "no topic declares it": the caller answers not-owner when
// none does, and not-owner licenses a second keeper. A folder or page this process cannot read
// therefore returns a reason, and the caller answers cannot-tell. A folder that genuinely is not
// there declares nothing — a known absence, not a failure.
//
// Entries are sorted, so a goal declared by two topics resolves to the same one on every machine;
// os.ReadDir's order is filesystem-dependent.
func DeclaringTopic(vault string, goal string, topicsDir string) (string, string) {
	roots := SubjectDirs["topic"]
	if topicsDir != "" {
		// An absolute override is used as-is: filepath.Join would nest it under the vault,
		// whereas os.path.join (the Python this ports) returns it, so the two would disagree
		// about which folder is searched.
		roots = []string{topicsDir}
	}
	for _, root := range roots {
		base := root
		if !filepath.IsAbs(root) {
			base = filepath.Join(vault, root)
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			// A missing folder and a path that is not a folder both declare nothing in the
			// Python (FileNotFoundError, NotADirectoryError); any other failure is unreadable.
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				continue
			}
			return "", fmt.Sprintf("cannot list %s (%v)", base, err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			if !strings.HasSuffix(name, ".md") {
				continue
			}
			path := filepath.Join(base, name)
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return "", fmt.Sprintf("cannot read %s (%v)", path, readErr)
			}
			// The Python opens these pages as UTF-8 and raises on a decode error, which its
			// caller reads as cannot-tell. Go would otherwise hand back the bytes as a string
			// and answer "no topic declares it" — the direction that licenses a second keeper.
			if !utf8.Valid(data) {
				return "", fmt.Sprintf("cannot read %s (invalid UTF-8)", path)
			}
			if Declares(string(data), goal) {
				return strings.TrimSuffix(name, ".md"), ""
			}
		}
	}
	return "", ""
}

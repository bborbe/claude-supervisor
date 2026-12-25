// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// VaultIndexReader is the vault-api surface the index build reads: each kind's
// rows and a topic's declared `## Goals` members.
type VaultIndexReader interface {
	ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// scopedVaultReader is the optional per-vault list a scoped index read uses so
// it lists only the wanted vaults; a reader without it falls back to ListAll.
type scopedVaultReader interface {
	ListVault(ctx context.Context, kind, vault string) ([]pkg.VaultAPIRow, error)
}

// scopedFieldsVaultReader is the optional projected per-vault list. The index
// build reads only id, vault, path, title, goals and managed_by; asking for those
// fields instead of the full row cut the vault-index build's allocation in the
// v0.589.1 allocation profile (98.98 MB in 30 s, 13.87 %).
type scopedFieldsVaultReader interface {
	ListVaultFields(
		ctx context.Context, kind, vault string, fields []string,
	) ([]pkg.VaultAPIRow, error)
}

// vaultIndexRowFields is the projection VaultIndexFromVaultAPI reads. vault-api
// serves the projection for task rows and falls back to the full list for
// goal/topic rows, which are small.
var vaultIndexRowFields = []string{"id", "vault", "path", "title", "goals", "managed_by"}

// sortedRowOrder returns the indices of rows in vault then path order, so a
// duplicate title resolves the same way every read (the old disk walk sorted
// paths too).
//
// Sorting indices instead of cloning the row slice leaves the vault-api read
// cache's shared slice untouched without copying every 872-byte row: the
// v0.597.4 allocation profile (pid 84075, ~1.7 h, 79.5 GB total) held 1.54 GB
// in slices.Clone here and another 1.54 GB in the per-vault append.
func sortedRowOrder(rows []pkg.VaultAPIRow) []int {
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		if rows[a].Vault != rows[b].Vault {
			return strings.Compare(rows[a].Vault, rows[b].Vault)
		}
		return strings.Compare(rows[a].Path, rows[b].Path)
	})
	return order
}

// VaultIndexFromVaultAPI builds the vault index from the vault-api row
// projection: topic, goal and task titles, each task's `goals` / `managed_by`,
// and the topic→goal/task links from each topic's declared members.
//
// `roots` scopes the read to the configured vaults whose path is one of them;
// nil keeps the fleet-wide behaviour. A read error or a cancelled ctx returns
// nil — the contract the deleted VaultIndexFromDiskContext had, so a caller can
// tell "unreadable" from "the vaults hold no rows" (an empty index). A caller
// that wants a flat board on an outage substitutes an empty index itself.
func VaultIndexFromVaultAPI(
	ctx context.Context,
	reader VaultIndexReader,
	lister pkg.VaultLister,
	roots []string,
) *VaultIndex {
	if reader == nil || lister == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	vaults, err := lister.List(ctx)
	if err != nil {
		return nil
	}
	wanted := wantedVaults(vaults, roots)
	if len(wanted) == 0 {
		// A scoped read that matched no configured vault is an unreadable scope
		// (stale vault list or an unregistered root), not a healthy empty fleet —
		// nil lets a caller refuse instead of answering "no manager".
		if roots != nil {
			return nil
		}
		return NewVaultIndex(VaultIndexInput{})
	}
	// A scoped read lists only the wanted vaults when the reader supports it, so
	// a single-vault index read does not download the whole fleet's rows.
	readKind := func(kind string) ([]pkg.VaultAPIRow, error) {
		if roots != nil {
			names := make([]string, 0, len(wanted))
			for name := range wanted {
				names = append(names, name)
			}
			sort.Strings(names)
			if scoped, ok := reader.(scopedFieldsVaultReader); ok {
				// The cache serves one vault at a time: hand back the cached rows
				// directly instead of copying them into a fresh slice first.
				if len(names) == 1 {
					rows, listErr := scoped.ListVaultFields(ctx, kind, names[0], vaultIndexRowFields)
					if listErr == nil {
						return rows, nil
					}
					if !stderrors.Is(listErr, pkg.ErrVaultAPIUnknownField) {
						return nil, listErr
					}
					if scopedFull, ok := reader.(scopedVaultReader); ok {
						rows, fullErr := scopedFull.ListVault(ctx, kind, names[0])
						if fullErr != nil {
							return nil, fullErr
						}
						return rows, nil
					}
					return reader.ListAll(ctx, kind)
				}
				var out []pkg.VaultAPIRow
				fallback := false
				for _, name := range names {
					rows, listErr := scoped.ListVaultFields(ctx, kind, name, vaultIndexRowFields)
					if listErr != nil {
						// A vault-api that predates one of the projected fields (e.g.
						// managed_by on TaskItem) refuses the whole projection with
						// ErrVaultAPIUnknownField. Fall back to the prior per-vault full
						// list rather than turning a readable index into nil.
						if stderrors.Is(listErr, pkg.ErrVaultAPIUnknownField) {
							fallback = true
							break
						}
						return nil, listErr
					}
					out = append(out, rows...)
				}
				if !fallback {
					return out, nil
				}
				if scopedFull, ok := reader.(scopedVaultReader); ok {
					var out []pkg.VaultAPIRow
					for _, name := range names {
						rows, listErr := scopedFull.ListVault(ctx, kind, name)
						if listErr != nil {
							return nil, listErr
						}
						out = append(out, rows...)
					}
					return out, nil
				}
				return reader.ListAll(ctx, kind)
			}
			if scoped, ok := reader.(scopedVaultReader); ok {
				var out []pkg.VaultAPIRow
				for _, name := range names {
					rows, listErr := scoped.ListVault(ctx, kind, name)
					if listErr != nil {
						return nil, listErr
					}
					out = append(out, rows...)
				}
				return out, nil
			}
		}
		return reader.ListAll(ctx, kind)
	}
	topicRows, err := readKind("topic")
	if err != nil {
		return nil
	}
	goalRows, err := readKind("goal")
	if err != nil {
		return nil
	}
	taskRows, err := readKind("task")
	if err != nil {
		return nil
	}
	topicOrder := sortedRowOrder(topicRows)
	goalOrder := sortedRowOrder(goalRows)
	taskOrder := sortedRowOrder(taskRows)

	var topics, goals, taskTitles []string
	type topicRef struct {
		id, vault, title string
	}
	var topicRefs []topicRef
	for _, i := range topicOrder {
		row := topicRows[i]
		if !wanted[row.Vault] {
			continue
		}
		title := rowPageName(row)
		if title == "" {
			continue
		}
		topics = append(topics, title)
		topicRefs = append(topicRefs, topicRef{id: row.ID, vault: row.Vault, title: title})
	}
	for _, i := range goalOrder {
		row := goalRows[i]
		if !wanted[row.Vault] {
			continue
		}
		if title := rowPageName(row); title != "" {
			goals = append(goals, title)
		}
	}
	taskGoals := map[string][]string{}
	taskManagedBy := map[string]string{}
	taskPaths := map[string]string{}
	for _, i := range taskOrder {
		row := taskRows[i]
		if !wanted[row.Vault] {
			continue
		}
		title := rowPageName(row)
		if title == "" {
			continue
		}
		taskTitles = append(taskTitles, title)
		key := strings.ToLower(title)
		if row.Path != "" {
			taskPaths[key] = row.Path
		}
		if links := trimAll(pkg.GoalNamesFromRow(row.Goals)); len(links) > 0 {
			taskGoals[key] = links
		}
		if owner := managedByOf(row); owner != "" {
			taskManagedBy[key] = owner
		}
	}
	goalSet := lowerSet(goals)
	taskSet := lowerSet(taskTitles)
	goalTopics := map[string][]string{}
	taskTopics := map[string][]string{}
	for _, ref := range topicRefs {
		if ctx.Err() != nil {
			return nil
		}
		page, pageErr := reader.Page(ctx, "topic", ref.id, ref.vault)
		if pageErr != nil {
			// A per-topic read error must not yield a partial membership index: a
			// dropped topic reads as "no manager" instead of unreadable.
			return nil
		}
		for _, member := range page.Members {
			key := strings.ToLower(strings.TrimSpace(member))
			switch {
			case goalSet[key]:
				goalTopics[key] = appendUnique(goalTopics[key], ref.title)
			case taskSet[key]:
				taskTopics[key] = appendUnique(taskTopics[key], ref.title)
			}
		}
	}
	return NewVaultIndex(VaultIndexInput{
		Topics:        topics,
		Goals:         goals,
		TaskTitles:    taskTitles,
		TaskPaths:     taskPaths,
		TaskGoals:     taskGoals,
		GoalTopics:    goalTopics,
		TaskManagedBy: taskManagedBy,
		TaskTopics:    taskTopics,
	})
}

// VaultIndexFromLiveVaultAPI builds the index from the local vault-api — the
// default URL, or VAULT_API_URL when set. Returns nil on a read error or a
// cancelled ctx, on the same terms as VaultIndexFromVaultAPI.
func VaultIndexFromLiveVaultAPI(ctx context.Context, roots []string) *VaultIndex {
	client := pkg.VaultAPIClientFromEnv(vaultAPIURL())
	return VaultIndexFromVaultAPI(ctx, client, pkg.NewVaultAPILister(client), roots)
}

// vaultAPIURL is the vault-api root the live index read targets.
func vaultAPIURL() string {
	return pkg.VaultAPIURL()
}

// wantedVaults is the set of vault names the read scopes to: every configured
// vault when roots is nil, else the vaults whose root path is one of roots.
func wantedVaults(vaults []pkg.Vault, roots []string) map[string]bool {
	out := make(map[string]bool, len(vaults))
	if len(roots) == 0 {
		for _, vault := range vaults {
			out[vault.Name] = true
		}
		return out
	}
	wantPaths := make(map[string]bool, len(roots))
	for _, root := range roots {
		if resolved := resolveRootPath(root); resolved != "" {
			wantPaths[resolved] = true
		}
	}
	for _, vault := range vaults {
		if vault.Path == "" {
			continue
		}
		if wantPaths[resolveRootPath(vault.Path)] {
			out[vault.Name] = true
		}
	}
	return out
}

// resolveRootPath returns the cleaned absolute form of a vault root path, with a
// leading `~` expanded.
func resolveRootPath(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	trimmed = expandHome(trimmed)
	if abs, err := filepath.Abs(trimmed); err == nil {
		trimmed = abs
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
		return resolved
	}
	return filepath.Clean(trimmed)
}

// rowPageName is a row's page title: the path's file stem, falling back to Title.
func rowPageName(row pkg.VaultAPIRow) string {
	if row.Path != "" {
		if stem := strings.TrimSuffix(filepath.Base(filepath.FromSlash(row.Path)), ".md"); stem != "" {
			return stem
		}
	}
	return strings.TrimSpace(row.Title)
}

// managedByOf returns the subject a task row's `managed_by` names.
func managedByOf(row pkg.VaultAPIRow) string {
	value := strings.TrimSpace(row.ManagedBy)
	if value == "" {
		return ""
	}
	// GoalNamesFromRow drops the YAML empty spellings (null, [], ~), so a
	// placeholder value resolves to no owner instead of a phantom one.
	if names := pkg.GoalNamesFromRow([]string{value}); len(names) > 0 {
		return names[0]
	}
	return ""
}

// trimAll trims every link.
func trimAll(links []string) []string {
	out := make([]string, len(links))
	for i, l := range links {
		out[i] = strings.TrimSpace(l)
	}
	return out
}

func lowerSet(titles []string) map[string]bool {
	out := make(map[string]bool, len(titles))
	for _, t := range titles {
		out[strings.ToLower(t)] = true
	}
	return out
}

func appendUnique(list []string, want string) []string {
	for _, s := range list {
		if s == want {
			return list
		}
	}
	return append(list, want)
}

func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

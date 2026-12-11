// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"

	"github.com/bborbe/errors"
)

// VaultCoverageIssue names one configured vault whose flagged rows no daemon
// serves: the vault, its family, and one flagged page as evidence.
type VaultCoverageIssue struct {
	Vault  string
	Family string
	Page   string
}

// CheckVaultCoverage reports every configured vault whose flagged rows sit in a
// vault family no daemon serves.
//
// The guard is per-FAMILY (see RefuseForeignVault), so "served" is a property of
// the family, not of one vault: a daemon named for one vault admits every vault
// sharing its prefix. A configured vault outside every served family can never
// have a row opened, and the failure is silent — every daemon reports healthy
// while the row stays dark for the whole window.
//
// ⚠️ **The rows come from vault-api, not from the vault directory.** The check
// asks which pages carry `flag:`, and the index already answers that for every
// kind — so the wrapper needs neither the vault's path on this host nor a second
// definition of where a page lives. An unreadable answer is an ERROR, never
// "nothing there": the check exists precisely to prove the absence, and "I could
// not look" must not read as "no flagged row".
//
// Two inputs are refused rather than trusted, because either would let the check
// report "all clear" without having established anything:
//
//   - An empty served set. A check told nothing would pass on every vault.
//   - A served family that matches no configured vault. A typo (`privte`) reads as
//     "no vault is in this family", which is indistinguishable from a covered one.
func CheckVaultCoverage(
	ctx context.Context,
	client VaultAPIClient,
	vaults []Vault,
	servedFamilies []string,
) ([]VaultCoverageIssue, error) {
	served := make(map[string]bool, len(servedFamilies))
	for _, family := range servedFamilies {
		if trimmed := strings.TrimSpace(family); trimmed != "" {
			served[trimmed] = true
		}
	}
	if len(served) == 0 {
		return nil, errors.New(
			ctx,
			"no served vault family named — the check would pass on every vault, so it "+
				"is refused rather than answered",
		)
	}
	configured := make(map[string]bool, len(vaults))
	for _, vault := range vaults {
		configured[vaultFamily(vault.Name)] = true
	}
	for family := range served {
		if !configured[family] {
			return nil, errors.Wrapf(
				ctx,
				ErrUnknownVault,
				"served family %q matches no configured vault — likely a typo, and it "+
					"would read as covered rather than unserved",
				family,
			)
		}
	}
	issues := make([]VaultCoverageIssue, 0)
	for _, vault := range vaults {
		family := vaultFamily(vault.Name)
		if served[family] {
			continue
		}
		page, err := firstFlaggedPage(ctx, client, vault)
		if err != nil {
			return nil, err
		}
		if page == "" {
			continue
		}
		issues = append(issues, VaultCoverageIssue{
			Vault: vault.Name, Family: family, Page: page,
		})
	}
	return issues, nil
}

// firstFlaggedPage returns the first page in the vault whose `flag:` opens it,
// or "" when the vault holds none.
//
// Every kind is scanned, not only tasks: the flagged row source yields tasks,
// goals and topics alike, so a flagged goal in an unserved family would be missed
// by a task-only scan.
//
// `ListAll`, not `List`: the tick's query returns only the rows eligible to open
// right now, and this check's question is wider — a flagged row that is blocked or
// deferred still needs a daemon serving its family, or it stays dark the moment it
// becomes eligible.
func firstFlaggedPage(
	ctx context.Context,
	client VaultAPIClient,
	vault Vault,
) (string, error) {
	for _, kind := range kindDirs {
		if err := ctx.Err(); err != nil {
			return "", errors.Wrap(ctx, err, "vault coverage scan cancelled")
		}
		rows, err := client.ListAll(ctx, kind.Kind)
		if err != nil {
			return "", errors.Wrapf(
				ctx, err, "list %s rows for vault %q failed", kind.Kind, vault.Name,
			)
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return "", errors.Wrap(ctx, err, "vault coverage scan cancelled")
			}
			if row.Vault != vault.Name || !row.Flag {
				continue
			}
			return row.Path, nil
		}
	}
	return "", nil
}

// frontmatterBlock returns the text between the leading `---` markers, or "" when
// the file does not open with one.
//
// FlagSet matches `^flag:` in a whole-frontmatter block, so the block is what it
// must be handed — a body line reading `flag:` must never be mistaken for the
// frontmatter field.
func frontmatterBlock(text string) string {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return strings.Join(lines[1:i], "\n")
		}
	}
	return ""
}

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/bborbe/errors"
)

// VaultWaitPage is the typed read of the page fields that say what a row waits on.
//
// vault-api parses the page; this only names the scalars, so a caller does not
// reach into the untyped record map.
type VaultWaitPage struct {
	Status    string
	SessionID string
	DeferDate string
	ParkEvent string
	Recurring string
	// CreatedBy names the page's producer, "" when unrecorded.
	CreatedBy string
	// Flag is the page's own `flag` scalar, "" when absent; Flagged is its reading
	// under the kind's truthiness rule (see FlagSet).
	Flag      string
	Flagged   bool
	BlockedBy []string
	Body      string
}

// WaitPage reads one task, goal or topic page by title, which the task
// route takes as well as the index id TaskRecord passes.
//
// found is false for a 404 — this vault has no such page of this kind — which a
// caller resolving a blocker needs apart from an outage. Every other failure is
// ErrVaultAPIUnavailable. A blank vault or name is refused: an unscoped read
// answers for a different vault's page.
func (c HTTPVaultAPIClient) WaitPage(
	ctx context.Context,
	vault, kind, name string,
) (VaultWaitPage, bool, error) {
	segment, ok := vaultAPIKindPath(kind)
	if !ok {
		return VaultWaitPage{}, false, errors.Wrapf(
			ctx, ErrVaultAPIUnavailable, "unknown kind %q", kind)
	}
	if strings.TrimSpace(vault) == "" || strings.TrimSpace(name) == "" {
		return VaultWaitPage{}, false, errors.Wrap(
			ctx, ErrVaultAPIUnavailable, "vault and name are required")
	}
	path := segment + "/" + url.PathEscape(name)
	if kind != "task" {
		path += "/content"
	}
	path += "?vault=" + url.QueryEscape(vault)
	// Fields decodes vault-api's JSON object; see TaskRecord for the naming.
	var payload struct {
		Fields map[string]any `json:"frontmatter"`
		Body   *string        `json:"body"`
	}
	found, err := c.getOptional(ctx, path, &payload)
	if err != nil {
		return VaultWaitPage{}, false, errors.Wrapf(ctx, err, "read %s %q", kind, name)
	}
	if !found {
		return VaultWaitPage{}, false, nil
	}
	status := recordScalarString(payload.Fields["status"])
	if payload.Body == nil || status == "" {
		return VaultWaitPage{}, false, errors.Wrapf(
			ctx, ErrVaultAPIUnavailable, "%s %q answered no body or no status", kind, name)
	}
	blockedBy, err := recordStringList(ctx, payload.Fields["blocked_by"])
	if err != nil {
		return VaultWaitPage{}, false, errors.Wrapf(ctx, err, "blocked_by of %s %q", kind, name)
	}
	return VaultWaitPage{
		Status:    status,
		SessionID: recordScalarString(payload.Fields["claude_session_id"]),
		DeferDate: recordScalarString(payload.Fields["defer_date"]),
		ParkEvent: recordScalarString(payload.Fields["park_event"]),
		Recurring: recordScalarString(payload.Fields["recurring"]),
		CreatedBy: recordScalarString(payload.Fields["created_by"]),
		Flag:      recordScalarString(payload.Fields["flag"]),
		Flagged:   recordFlagSet(payload.Fields["flag"], kind),
		BlockedBy: blockedBy,
		Body:      *payload.Body,
	}, true, nil
}

// recordFlagSet is FlagSet over a decoded record: a task flag must be a boolean, a
// goal or topic flag is read textually.
func recordFlagSet(value any, kind string) bool {
	if kind == "task" {
		set, _ := value.(bool)
		return set
	}
	return slices.Contains(flagTruthy, strings.ToLower(recordScalarString(value)))
}

// recordStringList renders a record field that is one string or a list of them.
// Any other shape is an error: a blocker that could not be read must not vanish.
func recordStringList(ctx context.Context, value any) ([]string, error) {
	switch typed := value.(type) {
	case nil:
		return nil, nil
	case string:
		if strings.TrimSpace(typed) == "" {
			return nil, nil
		}
		return []string{typed}, nil
	case []any:
		out := make([]string, 0, len(typed))
		for _, entry := range typed {
			text, ok := entry.(string)
			if !ok {
				return nil, errors.Wrapf(
					ctx, ErrVaultAPIUnavailable, "list entry is %T, not a string", entry)
			}
			if strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out, nil
	}
	return nil, errors.Wrapf(ctx, ErrVaultAPIUnavailable, "field is %T, not a list", value)
}

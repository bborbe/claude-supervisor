// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// ManagerSettleableOnly is true when EVERY option names a manager-owned action AND the
// asker is a manager.
//
// ⚠️ `all`, not `any`: one misclassification must not refuse a card carrying a genuine
// operator option.
// ⚠️ Fails OPEN everywhere: no registry entry, no manager arm → false.
// ⚠️ An option-less card is never settleable.
func ManagerSettleableOnly(options []Option, producerID string) bool {
	if len(options) == 0 {
		return false
	}
	if !IsManagerSession(producerID) {
		return false
	}
	for _, option := range options {
		if NamesManagerOwnedAction(option.Label, nil) == "" {
			return false
		}
	}
	return true
}

// OperatorOnlyByForm is condition (a): is this card one only the operator may answer?
//
// Two hooks: a `--closer` beginning `approve:`, and permission-tier's own return shape
// (`tier == "operator"` with a concrete form — `form == "unverifiable"` is deliberately
// NOT a match).
func OperatorOnlyByForm(closer, payload string) bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(closer)), "approve:") {
		return true
	}
	verdict := permissiontier.TierForPayload(payload, nil, false)
	form := ""
	if verdict.Form != nil {
		form = *verdict.Form
	}
	return verdict.Tier == "operator" && form != "" && form != "unverifiable"
}

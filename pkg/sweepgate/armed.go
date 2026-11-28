// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// armedBranches are the tiers whose subject is a vault page the gate can tick.
//
// `fleet` has no subject page and `task` is not a manager tier, so neither can be
// resolved by ResolveSubject and neither is enumerated.
var armedBranches = map[string]bool{"goal": true, "topic": true}

// retiredVaults maps a vault name a registration may still carry to the vault
// that replaced it. Stated, never inferred: `personal` is a suffix of two live
// vaults, so a suffix match would guess.
var retiredVaults = map[string]string{
	"personal":    "private-personal",
	"brogrammers": "seibert-brogrammers",
}

// ArmedSubjects returns the subjects a LIVE manager has armed a loop for.
//
// The tick used to cover only the operator-set `--sweep-gate-topics` list. A
// manager that armed its loop for any other subject was registered, resolvable
// by the wake command and never ticked — and because the tick is the loop's only
// wake source, that loop never ran while its liveness record kept reading
// healthy. Measured 2026-11-28: six configured subjects, while a goal manager
// armed outside them (its `.session` marker naming a live session) got no tick.
//
// The walk starts from the arm markers `manager-liveness.py --arm` writes
// (claude-supervisor) and a subject is armed when ALL of these hold:
//
//   - `<StateDir>/<branch>--<slug>.session` exists for branch `goal` or `topic`
//     and names a session the registry lists with a running pid;
//   - THAT session's own registration, `<WorkerManagerDir>/<session>.json`,
//     names a subject with the same branch and the same slug — the marker
//     carries a slug, which cannot be turned back into a name, and a session
//     that has since registered another subject no longer manages this one;
//   - the registration's `vault` is this gate's vault. Both stores are global to
//     the machine, so without this a manager armed in another vault would get a
//     same-named page here ticked, and woken, as its own;
//   - no `<StateDir>/<branch>--<slug>.stopped` marker stands — a stand-down is a
//     decision, never a lapse;
//   - the subject resolves to a page of that same branch in cfg.Vault.
//
// ⚠️ A `.sleeping` marker is deliberately NOT a filter. The wake command's guard
// already refuses a sleeper (`skip:sleeping`), and it reads the instant; a filter
// on the file's existence here would also drop a sleeper whose instant has passed,
// which is exactly the subject that is due.
//
// ⚠️ Every unreadable input reads as "not armed", never as armed. The second
// return names each live-armed marker that was withheld and why, so a quiet pass
// is distinguishable from a pass that could not read. A marker whose session is
// gone is silent: that is the ordinary end of a manager, not a finding. The
// configured list is unaffected either way.
func ArmedSubjects(ctx context.Context, cfg Config) (subjects []string, withheld []string) {
	entries, err := os.ReadDir(cfg.StateDir)
	if err != nil {
		return nil, nil
	}
	registry, _ := ReadRegistry(ctx, cfg.RegistryDir)
	for _, entry := range entries {
		if ctx.Err() != nil {
			// A cancelled pass ticks nothing; a partial list would read as complete.
			return nil, nil
		}
		key, isMarker := strings.CutSuffix(entry.Name(), ".session")
		branch, slug, hasBranch := strings.Cut(key, "--")
		if entry.IsDir() || !isMarker || !hasBranch || !armedBranches[branch] {
			continue
		}
		sessionID, ok := readMarker(filepath.Join(cfg.StateDir, entry.Name()))
		if !ok || !registry[sessionID].Alive {
			continue // never armed, or the arming session is gone
		}
		subject, reason := armedSubject(ctx, cfg, sessionID, branch, slug)
		if reason != "" {
			withheld = append(withheld, key+" ("+reason+")")
			continue
		}
		if subject != "" {
			subjects = append(subjects, subject)
		}
	}
	return subjects, withheld
}

// armedSubject names the subject one live arm marker stands for, or the reason
// it is withheld. Both empty means "stood down": a decision, not a finding.
func armedSubject(
	ctx context.Context,
	cfg Config,
	sessionID, branch, slug string,
) (subject string, reason string) {
	registration := filepath.Join(cfg.WorkerManagerDir, sessionID+".json")
	raw, err := os.ReadFile(registration) //nolint:gosec // the manager state dir plus a registry session id
	if err != nil {
		return "", "arming session has no registration"
	}
	var record struct {
		Subject string `json:"subject"`
		Branch  string `json:"branch"`
		Vault   string `json:"vault"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return "", "arming session's registration is unreadable"
	}
	subject = strings.TrimSpace(record.Subject)
	recordSlug, err := Slug(ctx, subject)
	if err != nil || recordSlug != slug ||
		strings.ToLower(strings.TrimSpace(record.Branch)) != branch {
		return "", "arming session now registers another subject"
	}
	if vaultName(record.Vault) != vaultName(cfg.Vault) {
		return "", "armed in vault " + vaultName(record.Vault)
	}
	_, err = os.Stat(filepath.Join(cfg.StateDir, branch+"--"+slug+".stopped"))
	if err == nil {
		return "", ""
	}
	if !os.IsNotExist(err) {
		return "", "stand-down unreadable"
	}
	resolved, _, err := ResolveSubject(ctx, cfg.Vault, subject)
	if err != nil || resolved != branch {
		return "", "no " + branch + " page in this vault"
	}
	return subject, ""
}

// vaultName folds a vault as a registration or a flag spells it — a bare name, a
// path, any case, or a retired name — to the live vault's directory name.
func vaultName(raw string) string {
	name := strings.ToLower(filepath.Base(strings.TrimRight(strings.TrimSpace(raw), "/")))
	if name == "." || name == "/" {
		return "(none)"
	}
	if replaced, ok := retiredVaults[name]; ok {
		return replaced
	}
	return name
}

// TickSubjects returns every subject one pass covers: the configured list first,
// in its configured order, then the armed subjects not already in it.
//
// The fold is on the slug, the key every state file is named by, so a subject
// configured in one case and armed in another is ticked once into one ledger.
func TickSubjects(ctx context.Context, cfg Config) (subjects []string, withheld []string) {
	if !cfg.Armed {
		// Verbatim, duplicates and all: the flag's off position is the rollback,
		// and a rollback must answer exactly what the configured list says.
		return cfg.Subjects, nil
	}
	seen := map[string]bool{}
	subjects = make([]string, 0, len(cfg.Subjects))
	for _, subject := range cfg.Subjects {
		if key := foldSubject(ctx, subject); !seen[key] {
			seen[key] = true
			subjects = append(subjects, subject)
		}
	}
	armed, withheld := ArmedSubjects(ctx, cfg)
	for _, subject := range armed {
		if key := foldSubject(ctx, subject); !seen[key] {
			seen[key] = true
			subjects = append(subjects, subject)
		}
	}
	return subjects, withheld
}

// foldSubject is the de-duplication key: the slug, or the lowered name for a
// subject that does not slug (which the tick then refuses by name).
func foldSubject(ctx context.Context, subject string) string {
	if slug, err := Slug(ctx, subject); err == nil {
		return slug
	}
	return strings.ToLower(strings.TrimSpace(subject))
}

// readMarker returns a marker file's trimmed content, and whether it has any.
func readMarker(path string) (string, bool) {
	raw, err := os.ReadFile(path) //nolint:gosec // the state dir plus a slugged key
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(raw))
	return value, value != ""
}

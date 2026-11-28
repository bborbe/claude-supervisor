// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// armedBranches are the tiers whose subject is a vault page the gate can tick.
//
// `fleet` has no subject page and `task` is not a manager tier, so neither can be
// resolved by ResolveSubject and neither is enumerated.
var armedBranches = map[string]bool{"goal": true, "topic": true}

// ArmedSubjects returns the subjects a LIVE manager has armed a loop for.
//
// The tick used to cover only the operator-set `--sweep-gate-topics` list. A
// manager that armed its loop for any other subject was registered, resolvable
// by the wake command and never ticked — and because the tick is the loop's only
// wake source, that loop never ran while its liveness record kept reading
// healthy. Measured 2026-11-28: six configured subjects, while a goal manager
// armed outside them (its `.session` marker naming a live session) got no tick.
//
// A subject is armed when ALL of these hold, read from the stores the arm itself
// writes (`manager-liveness.py --arm` in claude-supervisor), never re-derived:
//
//   - a `<WorkerManagerDir>/<session>.json` record names it with branch `goal`
//     or `topic` — the only place the subject's NAME is recorded; the marker
//     below carries a slug, which cannot be turned back into a name;
//   - `<StateDir>/<branch>--<slug>.session` exists and names a session the
//     registry lists with a running pid — the arm's own evidence, so a subject a
//     session merely resolved (a status read) is not ticked;
//   - no `<StateDir>/<branch>--<slug>.stopped` marker stands — a stand-down is a
//     decision, never a lapse, and ticking it would wake a manager that was told
//     to stop;
//   - the subject resolves to a page of that same branch in cfg.Vault — the
//     tick would fail open on anything else, and a subject armed in another
//     vault belongs to that vault's daemon.
//
// ⚠️ A `.sleeping` marker is deliberately NOT a filter. The wake command's guard
// already refuses a sleeper (`skip:sleeping`), and it reads the instant; a filter
// on the file's existence here would also drop a sleeper whose instant has passed,
// which is exactly the subject that is due.
//
// ⚠️ Every unreadable input reads as "not armed", never as armed: an unreadable
// registry or marker withholds the subject. The second return names each subject
// withheld for a reason a reader has to act on, so a quiet pass is
// distinguishable from a pass that could not read. The configured list is
// unaffected either way.
func ArmedSubjects(ctx context.Context, cfg Config) (subjects []string, withheld []string) {
	names := armedCandidates(ctx, cfg.WorkerManagerDir)
	if len(names) == 0 {
		return nil, nil
	}
	registry, _ := ReadRegistry(ctx, cfg.RegistryDir)
	keys := make([]string, 0, len(names))
	for key := range names {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		subject := names[key]
		branch, _, _ := strings.Cut(key, "--")
		sessionID, ok := readMarker(filepath.Join(cfg.StateDir, key+".session"))
		if !ok {
			continue // never armed: a resolution alone is not a loop
		}
		if !registry[sessionID].Alive {
			continue // the arming session is gone; there is nothing to wake
		}
		_, err := os.Stat(filepath.Join(cfg.StateDir, key+".stopped"))
		if err == nil {
			continue // stood down
		}
		if !os.IsNotExist(err) {
			withheld = append(withheld, subject+" (stand-down unreadable)")
			continue
		}
		resolved, _, err := ResolveSubject(ctx, cfg.Vault, subject)
		if err != nil || resolved != branch {
			withheld = append(withheld, subject+" (no "+branch+" page in this vault)")
			continue
		}
		subjects = append(subjects, subject)
	}
	return subjects, withheld
}

// TickSubjects returns every subject one pass covers: the configured list first,
// in its configured order, then the armed subjects not already in it.
//
// The fold is on the slug, the key every state file is named by, so a subject
// configured in one case and armed in another is ticked once into one ledger.
func TickSubjects(ctx context.Context, cfg Config) (subjects []string, withheld []string) {
	seen := map[string]bool{}
	subjects = make([]string, 0, len(cfg.Subjects))
	for _, subject := range cfg.Subjects {
		if key := foldSubject(ctx, subject); !seen[key] {
			seen[key] = true
			subjects = append(subjects, subject)
		}
	}
	if !cfg.Armed {
		return subjects, nil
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

// armedCandidates maps `<branch>--<slug>` to the subject name recorded for it.
//
// Every record counts, live or not: the name is the durable fact, and liveness
// is decided on the arm marker's session, not on whichever session resolved the
// subject last. Records are read in directory order, which os.ReadDir sorts, so
// the name kept for a slug two spellings share is stable from pass to pass.
func armedCandidates(ctx context.Context, dir string) map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(path) //nolint:gosec // a listing of the manager state dir
		if err != nil {
			continue
		}
		var record struct {
			Subject string `json:"subject"`
			Branch  string `json:"branch"`
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			continue
		}
		subject := strings.TrimSpace(record.Subject)
		branch := strings.ToLower(strings.TrimSpace(record.Branch))
		if subject == "" || !armedBranches[branch] {
			continue
		}
		slug, err := Slug(ctx, subject)
		if err != nil {
			continue
		}
		if _, ok := out[branch+"--"+slug]; !ok {
			out[branch+"--"+slug] = subject
		}
	}
	return out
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

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
package pkg

import (
	"slices"
	"strings"
)

// compactionDefaults are the environment values a spawned child must carry even
// when neither the caller nor this process supplies them.
//
// The daemon inherits its own launchd environment, which carries only the six
// keys the plist declares (ANTHROPIC_BASE_URL, HOME, LANG, PATH, SHELL, USER).
// The `cc-*` launcher exports CLAUDE_CODE_AUTO_COMPACT_WINDOW=900000, but that
// export never reaches a child this daemon starts: childEnv merges over the
// daemon's own os.Environ(), not the launcher's. A session therefore took its
// window from the model's `[1m]` marker alone, and a manager that could not read
// its own fill level inferred exhaustion at 42% of a 967k window.
//
// 900000 is the launcher's own value, not a new choice — this makes the daemon
// agree with the launcher that was previously the only source of it.
//
// ⚠️ CLAUDE_CODE_MAX_OUTPUT_TOKENS is deliberately absent. Nothing in this fleet
// names a value for it, and a default here would cap every spawned session's
// output on a guess: a wrong window costs an early compaction, a wrong output
// cap truncates a turn. It stays the caller's (or the plist's) to set.
var compactionDefaults = map[string]string{
	"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "900000",
}

// workerCredentialEnvNames are the daemon's own credentials, never a worker's.
// The daemon reads GATEWAY_SECRET for its vault-api calls and
// ATTENTION_SPAWNER_TOKEN for child-token registration in its own process; a
// child that inherited either could print it.
var workerCredentialEnvNames = []string{
	GatewaySecretEnv,
	SpawnerTokenEnv,
}

// StripWorkerCredentialEnv returns inherited without the daemon's worker
// credentials, unless overrides names one explicitly: a caller that sets a key
// has made a decision to hand that value to this child.
func StripWorkerCredentialEnv(inherited []string, overrides map[string]string) []string {
	kept := make([]string, 0, len(inherited))
	for _, entry := range inherited {
		key, _, ok := strings.Cut(entry, "=")
		if ok && slices.Contains(workerCredentialEnvNames, key) {
			if _, overridden := overrides[key]; !overridden {
				continue
			}
		}
		kept = append(kept, entry)
	}
	return kept
}

// strippedEnvPrefix is the prefix of every environment key a spawned child must
// never carry, even when the daemon's own environment (or an override) supplies
// it.
//
// The daemon resolves SUPERVISOR_A2A_TOKEN_<CLUSTER> from TeamVault at start (via
// the launchd wrapper) and needs them for its own calls to the A2A controllers. A
// child session never calls those controllers, and every child inherits the
// daemon's full environment, so without this strip the tokens reach every worker,
// every tab and every helper they start. The prefix is matched rather than a
// fixed list of names: the A2A config accepts any SUPERVISOR_A2A_TOKEN_<CLUSTER>
// key, so a fixed list would miss a target added later. Only the names are
// matched — the values stay in the daemon's own environment. Every other
// variable passes through unchanged.
const strippedEnvPrefix = "SUPERVISOR_A2A_TOKEN_"

// spawnEnv is the environment a child is started with: the compaction defaults
// filled in where nothing upstream supplies them, merged over the inherited
// environment without the daemon's own worker credentials, then stripped of the
// A2A token names a child must never carry.
func spawnEnv(inherited []string, overrides map[string]string) []string {
	env := childEnv(
		StripWorkerCredentialEnv(inherited, overrides),
		withDefaults(inherited, overrides, compactionDefaults),
	)
	return withoutEnv(env, strippedEnvPrefix)
}

// withoutEnv returns env with every KEY=VALUE entry whose key starts with prefix
// removed. An entry without "=" carries no key and is kept, as childEnv keeps it.
func withoutEnv(env []string, prefix string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if key, _, ok := strings.Cut(entry, "="); ok && strings.HasPrefix(key, prefix) {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

// withDefaults returns overrides plus every key of defaults that neither the
// inherited environment nor the overrides already carry.
//
// An inherited key counts as supplied even though it arrives through a different
// channel: a plist or a launcher that sets the value has made a decision, and a
// default that overwrote it would be the daemon silently overruling its own
// configuration.
func withDefaults(inherited []string, overrides map[string]string, defaults map[string]string) map[string]string {
	present := make(map[string]struct{}, len(inherited))
	for _, entry := range inherited {
		if key, _, ok := strings.Cut(entry, "="); ok {
			present[key] = struct{}{}
		}
	}
	merged := make(map[string]string, len(overrides)+len(defaults))
	for key, value := range overrides {
		merged[key] = value
	}
	for key, value := range defaults {
		if _, ok := merged[key]; ok {
			continue
		}
		if _, ok := present[key]; ok {
			continue
		}
		merged[key] = value
	}
	return merged
}

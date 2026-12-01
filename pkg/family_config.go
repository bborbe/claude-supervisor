// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// FamilyConfig is one vault family a consolidated daemon serves.
//
// A single-family daemon has exactly one of these, built from the global flags,
// and behaves exactly as it did before this type existed. A consolidated daemon
// carries one per family, each with its own state dir, sweep-gate topics, tick
// cadence and fleet-pusher decision, so every family keeps the value it runs
// today instead of inheriting the primary's.
type FamilyConfig struct {
	// Vault is the family's vault — its name decides the family the row gate
	// admits, its path the same-vault allowance.
	Vault DaemonVault
	// StateDir is the family's own state root: its flagged-row cache and, once
	// the session store is vault-aware, the sessions it records.
	StateDir string
	// Interval is this family's flagged-tick cadence. Zero disables the tick.
	Interval time.Duration
	// Topics are the sweep-gate topics this family's gate watches.
	Topics []string
	// FleetPusher reports whether this family's sessions receive fleet-pusher
	// wakes. Today only the private family does; the seibert daemon runs with
	// the pusher off, and a consolidated process must not change that.
	FleetPusher bool
	// fleetPusherSet records that the `-family` value named `fleet-pusher`
	// explicitly, so inherit can tell "false" from "omitted". Without it a family
	// that says nothing about the pusher would silently disable a wake its
	// globals enable.
	fleetPusherSet bool
}

// ParseFamilyConfig parses one `-family` value.
//
// The shape is comma-separated key=value pairs; every key is optional and an
// omitted key inherits the global flag's value, so a family that differs only in
// its state dir names only that. Keys: `vault`, `state-dir`, `interval`,
// `topics` (semicolon-separated) and `fleet-pusher` (true/false). An unknown key
// is an error rather than a silent default: a typo in a deployment flag must
// fail the start, not quietly run the wrong cadence.
func ParseFamilyConfig(ctx context.Context, value string) (FamilyConfig, error) {
	config := FamilyConfig{}
	for _, pair := range strings.Split(value, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		key, raw, found := strings.Cut(pair, "=")
		if !found {
			return FamilyConfig{}, errors.Errorf(
				ctx, "family config %q: %q is not key=value", value, pair,
			)
		}
		key = strings.TrimSpace(key)
		raw = strings.TrimSpace(raw)
		switch key {
		case "vault":
			config.Vault.Name = raw
		case "state-dir":
			config.StateDir = raw
		case "interval":
			interval, err := time.ParseDuration(raw)
			if err != nil {
				return FamilyConfig{}, errors.Wrapf(
					ctx, err, "family config %q: interval %q", value, raw,
				)
			}
			config.Interval = interval
		case "topics":
			config.Topics = splitTopics(raw)
		case "fleet-pusher":
			enabled, err := strconv.ParseBool(raw)
			if err != nil {
				return FamilyConfig{}, errors.Wrapf(
					ctx, err, "family config %q: fleet-pusher %q", value, raw,
				)
			}
			config.FleetPusher = enabled
			config.fleetPusherSet = true
		default:
			return FamilyConfig{}, errors.Errorf(
				ctx, "family config %q: unknown key %q", value, key,
			)
		}
	}
	return config, nil
}

// BuildFamilyConfigs returns one config per family the flags describe.
//
// A `-family` value inherits any field it omits from the globals. With no
// `-family` at all, a comma-separated `-vault` yields one family per vault —
// otherwise the guard would admit a vault no tick ever opens — and a single
// vault yields exactly the config the globals describe, so every existing
// deployment is unchanged.
//
// Two entries of the same family prefix are refused. The ticks partition the row
// set by family, so two private families would each admit every private row and
// both could open it; the duplication is invisible until a row opens twice.
func BuildFamilyConfigs(
	ctx context.Context,
	values []string,
	vaultName string,
	vaultPath string,
	stateDir string,
	interval time.Duration,
	topics []string,
	fleetPusher bool,
) ([]FamilyConfig, error) {
	base := FamilyConfig{
		Vault:       DaemonVault{Name: strings.TrimSpace(vaultName), Path: vaultPath},
		StateDir:    stateDir,
		Interval:    interval,
		Topics:      append([]string(nil), topics...),
		FleetPusher: fleetPusher,
	}
	configs := make([]FamilyConfig, 0, 1+len(values))
	if len(values) == 0 {
		names := splitVaultNames(vaultName)
		if len(names) <= 1 {
			configs = append(configs, base)
		} else {
			for i, name := range names {
				config := base
				config.Vault = DaemonVault{Name: name}
				if i == 0 {
					config.Vault.Path = vaultPath
				}
				configs = append(configs, config)
			}
		}
	} else {
		for _, value := range values {
			parsed, err := ParseFamilyConfig(ctx, value)
			if err != nil {
				return nil, err
			}
			configs = append(configs, inherit(base, parsed))
		}
	}
	if err := refuseDuplicateFamilies(ctx, configs); err != nil {
		return nil, err
	}
	return configs, nil
}

// refuseDuplicateFamilies rejects two configs of the same family prefix.
func refuseDuplicateFamilies(ctx context.Context, configs []FamilyConfig) error {
	seen := make(map[string]string, len(configs))
	for _, config := range configs {
		family := config.Vault.Family()
		if family == "" {
			continue
		}
		if previous, ok := seen[family]; ok {
			return errors.Errorf(
				ctx,
				"vaults %q and %q share the family %q, so one tick would open the "+
					"other's rows twice; name one vault per family",
				previous, config.Vault.Name, family,
			)
		}
		seen[family] = config.Vault.Name
	}
	return nil
}

// inherit fills every field the parsed config left unset from the base config.
func inherit(base FamilyConfig, parsed FamilyConfig) FamilyConfig {
	config := parsed
	if config.Vault.Name == "" && config.Vault.Path == "" {
		config.Vault = base.Vault
	}
	if config.StateDir == "" {
		config.StateDir = base.StateDir
	}
	if config.Interval == 0 {
		config.Interval = base.Interval
	}
	if len(config.Topics) == 0 {
		config.Topics = append([]string(nil), base.Topics...)
	}
	if !config.fleetPusherSet {
		config.FleetPusher = base.FleetPusher
	}
	return config
}

// SplitTopics splits a semicolon-separated topic list, dropping blanks. The
// separator is `;` because the topic names carry commas.
func SplitTopics(raw string) []string { return splitTopics(raw) }

// splitTopics splits a semicolon-separated topic list, dropping blanks. The
// separator is `;` because the topic names carry commas.
func splitTopics(raw string) []string {
	parts := strings.Split(raw, ";")
	topics := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			topics = append(topics, trimmed)
		}
	}
	return topics
}

// FamilySessionRoots maps each family to the sessions root its children are
// created under.
//
// A family that names no state dir is left out on purpose: it then resolves to
// the primary root, which is the same default the single-family store already
// uses. The map is keyed by the family prefix of the vault name, because that is
// what a spawn's vault resolves to.
func FamilySessionRoots(families []FamilyConfig) map[string]string {
	roots := make(map[string]string, len(families))
	for _, family := range families {
		name := family.Vault.Family()
		if name == "" || family.StateDir == "" {
			continue
		}
		roots[name] = family.StateDir
	}
	return roots
}

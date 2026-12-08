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
	// Vault is the family's vault; its name decides the rows the gate admits.
	Vault DaemonVault
	// StateDir is the family's own state root: its cache and its sessions.
	StateDir string
	// Interval is this family's flagged-tick cadence. Zero disables the tick.
	Interval time.Duration
	// Topics are the sweep-gate topics this family's gate watches.
	Topics []string
	// FleetPusher reports whether this family's sessions receive pusher wakes.
	FleetPusher bool
	// fleetPusherSet tells inherit "false" from "omitted", so a family that says
	// nothing keeps the global value instead of silently disabling the wake.
	fleetPusherSet bool
}

// ParseFamilyConfig parses one `-family` value: comma-separated key=value pairs
// (`vault`, `state-dir`, `interval`, `topics` semicolon-separated, `fleet-pusher`).
// An omitted key inherits the global; an unknown key fails the start.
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

// BuildFamilyConfigs returns one config per family the flags describe. A
// `-family` value inherits what it omits; with none, a comma-separated `-vault`
// yields one family per vault, and a single vault yields exactly the config the
// globals describe. Two entries of one family prefix are refused: their ticks
// would each admit the same rows and both could open one.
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
		configs = append(configs, defaultFamilyConfigs(base, vaultName, vaultPath)...)
	} else {
		parsed, err := parseFamilyConfigs(ctx, base, values)
		if err != nil {
			return nil, err
		}
		configs = append(configs, parsed...)
	}
	if err := refuseDuplicateFamilies(ctx, configs); err != nil {
		return nil, err
	}
	return configs, nil
}

// defaultFamilyConfigs expands the `-vault` flag into one config per named
// vault when no `-family` value is given. A single name yields exactly the
// base config; a comma-separated list yields one per vault, the first carrying
// the configured path.
func defaultFamilyConfigs(base FamilyConfig, vaultName string, vaultPath string) []FamilyConfig {
	names := splitVaultNames(vaultName)
	if len(names) <= 1 {
		return []FamilyConfig{base}
	}
	configs := make([]FamilyConfig, 0, len(names))
	for i, name := range names {
		config := base
		config.Vault = DaemonVault{Name: name}
		if i == 0 {
			config.Vault.Path = vaultPath
		}
		configs = append(configs, config)
	}
	return configs
}

// parseFamilyConfigs turns each explicit `-family` value into a config that
// inherits whatever the globals supply.
func parseFamilyConfigs(
	ctx context.Context,
	base FamilyConfig,
	values []string,
) ([]FamilyConfig, error) {
	configs := make([]FamilyConfig, 0, len(values))
	for _, value := range values {
		parsed, err := ParseFamilyConfig(ctx, value)
		if err != nil {
			return nil, err
		}
		configs = append(configs, inherit(base, parsed))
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

// FamilySessionRoots maps each family to its sessions root. A family with no
// state dir is left out so it resolves to the primary root, the single-family
// default.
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

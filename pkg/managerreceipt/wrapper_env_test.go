// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"strings"
	"testing"
)

func TestWrapperEnvStripsWorkerCredentialsWithoutOverrides(t *testing.T) {
	env := wrapperEnv([]string{
		"PATH=/usr/bin",
		"GATEWAY_SECRET=invented-gateway-value",
		"ATTENTION_SPAWNER_TOKEN=invented-spawner-value",
	}, nil)
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "PATH=/usr/bin") {
		t.Fatalf("PATH missing from %v", env)
	}
	for _, name := range []string{"GATEWAY_SECRET=", "ATTENTION_SPAWNER_TOKEN="} {
		if strings.Contains(joined, name) {
			t.Errorf("%s survived into %v", name, env)
		}
	}
}

func TestWrapperEnvKeepsExplicitOverride(t *testing.T) {
	env := wrapperEnv(
		[]string{"GATEWAY_SECRET=invented-inherited-value"},
		map[string]string{
			"GATEWAY_SECRET":             "invented-override-value",
			"MANAGER_LIVENESS_STATE_DIR": "/tmp/x",
		},
	)
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "GATEWAY_SECRET=invented-override-value") {
		t.Errorf("explicit override missing: %v", env)
	}
	if strings.Contains(joined, "GATEWAY_SECRET=invented-inherited-value") {
		t.Errorf("inherited value survived: %v", env)
	}
	if !strings.Contains(joined, "MANAGER_LIVENESS_STATE_DIR=/tmp/x") {
		t.Errorf("override missing: %v", env)
	}
}

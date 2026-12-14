// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

// envFloatCase is one row of testdata/env_float_golden.jsonl, captured from
// scripts/session-identity.py (_env_float) before the script is deleted.
type envFloatCase struct {
	Name    string  `json:"name"`
	Env     *string `json:"env"`
	Default float64 `json:"default"`
	Want    float64 `json:"want"`
}

// TestEnvFloatParity asserts envFloat against the Python's own output.
//
// The four refusals are the point, not the happy path: a tolerant parse keeps one typo'd
// SUPERVISOR_* variable from disabling every script that imports this module, and `nan`/`inf`
// are refused because `min(nan, remaining)` is nan and the probe would then never be killed.
func TestEnvFloatParity(t *testing.T) {
	f, err := os.Open("testdata/env_float_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	const name = "SUPERVISOR_TEST_VAR"
	var cases []envFloatCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c envFloatCase
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		cases = append(cases, c)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("golden file is empty")
	}

	for _, c := range cases {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			if c.Env == nil {
				os.Unsetenv(name)
			} else {
				t.Setenv(name, *c.Env)
			}
			if got := envFloat(name, c.Default); got != c.Want {
				t.Fatalf("envFloat(%q=%v, %v) = %v, want %v", name, c.Env, c.Default, got, c.Want)
			}
		})
	}
}

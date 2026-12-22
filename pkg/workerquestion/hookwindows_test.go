// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/workerquestion"
)

// The plugin's hook windows must equal attention-controller's one definition.
//
// Rule R17: a channel's waiting window must outlast the card's route to its last answerer.
// The definition is `pkg/windows/windows.json` in `bborbe/attention-controller`; this
// plugin's `hooks/hooks.json` and `pkg/workerquestion/router.go` carry copies of those
// numbers because a hook manifest is static JSON and cannot import Go.
//
// A copy that nothing checks is the defect, not the fix: the numbers can drift below the
// route again and every test still passes. This spec reads the canonical definition at the
// pinned release and fails when the plugin's copies disagree with it.
//
// A skip is NOT a pass. `make check-windows` runs this with the network available; an
// offline run reports the skip explicitly so it cannot be mistaken for coverage.
const (
	windowsSourceVersion = "v0.122.0"
	windowsCanonicalURL  = "https://raw.githubusercontent.com/bborbe/attention-controller/" +
		windowsSourceVersion + "/pkg/windows/windows.json"

	// windowsOfflineEnv set to 1 allows an offline run to pass. Unset (the default, and what
	// CI and `make check-windows` use) makes an unreadable definition a FAILURE.
	windowsOfflineEnv = "WINDOWS_CHECK_OFFLINE"

	windowsRouteSeconds       = 120 + 300 + 600
	routerOverheadSeconds     = 80
	permissionOverheadSeconds = 60
)

type windowsDefinition struct {
	TabHookSeconds        float64 `json:"tab_hook_seconds"`
	WorkerQuestionSeconds float64 `json:"worker_question_seconds"`
	HeadlessParkSeconds   float64 `json:"headless_park_seconds"`
}

type hookEntry struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Timeout float64  `json:"timeout"`
}

type hookGroup struct {
	Matcher string      `json:"matcher"`
	Hooks   []hookEntry `json:"hooks"`
}

type hooksManifest struct {
	Hooks struct {
		PermissionRequest []hookGroup `json:"PermissionRequest"`
		PreToolUse        []hookGroup `json:"PreToolUse"`
	} `json:"hooks"`
}

func fetchWindowsDefinition() (windowsDefinition, error) {
	var definition windowsDefinition
	client := &http.Client{Timeout: 20 * time.Second}
	response, err := client.Get(windowsCanonicalURL)
	if err != nil {
		return definition, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return definition, fmt.Errorf("GET %s: HTTP %d", windowsCanonicalURL, response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(&definition); err != nil {
		return definition, err
	}
	return definition, nil
}

func permissionHookTimeout(hooks hooksManifest) (float64, error) {
	if len(hooks.Hooks.PermissionRequest) == 0 || len(hooks.Hooks.PermissionRequest[0].Hooks) == 0 {
		return 0, fmt.Errorf("hooks.json declares no PermissionRequest hook")
	}
	return hooks.Hooks.PermissionRequest[0].Hooks[0].Timeout, nil
}

func workerQuestionHookTimeout(hooks hooksManifest) (float64, error) {
	for _, group := range hooks.Hooks.PreToolUse {
		for _, hook := range group.Hooks {
			if hook.Command == "claude-wrapper" && len(hook.Args) == 1 && hook.Args[0] == "worker-question" {
				return hook.Timeout, nil
			}
		}
	}
	return 0, fmt.Errorf("hooks.json declares no `claude-wrapper worker-question` hook")
}

var _ = ginkgo.Describe("hook windows match the shared definition", func() {
	var (
		definition windowsDefinition
		hooks      hooksManifest
	)

	ginkgo.BeforeEach(func() {
		def, err := fetchWindowsDefinition()
		if err != nil {
			if os.Getenv(windowsOfflineEnv) == "1" {
				ginkgo.Skip("offline run (" + windowsOfflineEnv + "=1) — the definition at " +
					windowsCanonicalURL + " was not read (" + err.Error() +
					"). This pass says NOTHING about whether the copies agree.")
			}
			ginkgo.Fail("could not read the canonical definition at " + windowsCanonicalURL +
				" (" + err.Error() + "). A skip that exits 0 is not a pass; set " +
				windowsOfflineEnv + "=1 only when you knowingly want an unverified run.")
		}
		definition = def
		body, readErr := os.ReadFile(filepath.Join("..", "..", "hooks", "hooks.json"))
		gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(json.Unmarshal(body, &hooks)).To(gomega.Succeed())
	})

	ginkgo.It("satisfies R17 for both channels", func() {
		gomega.Expect(definition.TabHookSeconds).To(gomega.BeNumerically(">=", windowsRouteSeconds),
			"the tab hook's own window is below the escalation route")
		gomega.Expect(definition.HeadlessParkSeconds).To(gomega.BeNumerically(">=", windowsRouteSeconds),
			"the headless park's own window is below the escalation route")
	})

	ginkgo.It("keeps the router budget equal to the definition", func() {
		gomega.Expect(workerquestion.MaxBudget.Seconds()).To(gomega.Equal(definition.WorkerQuestionSeconds),
			"the router's poll budget has drifted from the shared definition")
		gomega.Expect(workerquestion.DefaultTimeout.Seconds()).To(gomega.Equal(definition.WorkerQuestionSeconds),
			"the router's default budget has drifted from the shared definition")
	})

	ginkgo.It("keeps the permission hook manifest timeout past its window", func() {
		timeout, err := permissionHookTimeout(hooks)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(timeout).To(gomega.BeNumerically(">=", definition.TabHookSeconds+permissionOverheadSeconds),
			"the permission hook's manifest timeout would kill it before its window closes")
	})

	ginkgo.It("keeps the question hook manifest timeout past the router budget", func() {
		timeout, err := workerQuestionHookTimeout(hooks)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(timeout).To(gomega.BeNumerically(">=",
			workerquestion.MaxBudget.Seconds()+routerOverheadSeconds),
			"the question hook's manifest timeout would kill it before its budget closes")
	})
})

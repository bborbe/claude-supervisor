// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package heartbeatstate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestHeartbeatState(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "heartbeat-state suite")
}

// notificationHookArgs returns the arguments hooks/hooks.json passes to `claude-wrapper`
// for the Notification event — the production configuration, not a test-only spelling.
func notificationHookArgs() []string {
	body, err := os.ReadFile(filepath.Join("..", "..", "hooks", "hooks.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var manifest struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	gomega.Expect(json.Unmarshal(body, &manifest)).To(gomega.Succeed())
	for _, group := range manifest.Hooks["Notification"] {
		for _, hook := range group.Hooks {
			for i, arg := range hook.Args {
				if arg == "heartbeat-state" {
					return hook.Args[i+1:]
				}
			}
		}
	}
	ginkgo.Fail("hooks/hooks.json has no Notification heartbeat-state hook")
	return nil
}

var _ = ginkgo.Describe("heartbeat-state notification mode", func() {
	const sid = "11111111-1111-4111-8111-111111111111"
	var stateDir string

	ginkgo.BeforeEach(func() {
		stateDir = ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_STATE_DIR", stateDir)
		gomega.Expect(os.Unsetenv("SUPERVISOR_HEARTBEAT_STATE")).To(gomega.Succeed())
	})

	recordPath := func() string {
		return filepath.Join(stateDir, sid+".json")
	}

	runNotification := func(notificationType string) {
		payload := `{"session_id":"` + sid + `","hook_event_name":"Notification","notification_type":"` +
			notificationType + `","message":"x"}`
		exit := Run(notificationHookArgs(), strings.NewReader(payload), false, time.Unix(1797912000, 0))
		gomega.Expect(exit).To(gomega.Equal(0))
	}

	readRecord := func() map[string]string {
		body, err := os.ReadFile(recordPath())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var record map[string]string
		gomega.Expect(json.Unmarshal(body, &record)).To(gomega.Succeed())
		return record
	}

	seedIdle := func() {
		body := `{"session_id":"` + sid + `","state":"idle","at":"2026-12-22T00:36:49.703108Z"}` + "\n"
		gomega.Expect(os.WriteFile(recordPath(), []byte(body), 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("keeps the record idle when the idle_prompt reminder arrives", func() {
		seedIdle()
		runNotification("idle_prompt")
		gomega.Expect(readRecord()["state"]).To(gomega.Equal(StateIdle),
			"an idle reminder is not a wait on a person — the record must stay whatever Stop wrote")
	})

	ginkgo.It("records waiting-on-operator for a permission_prompt", func() {
		seedIdle()
		runNotification("permission_prompt")
		gomega.Expect(readRecord()["state"]).To(gomega.Equal(StateWaitingOnOperator))
	})

	ginkgo.It("records waiting-on-operator for the other prompt kinds", func() {
		for _, notificationType := range []string{
			"elicitation_dialog", "elicitation_url_dialog", "agent_needs_input",
		} {
			seedIdle()
			runNotification(notificationType)
			gomega.Expect(readRecord()["state"]).To(gomega.Equal(StateWaitingOnOperator), notificationType)
		}
	})

	ginkgo.It("leaves the record untouched for an unknown notification_type", func() {
		seedIdle()
		runNotification("some_future_type")
		gomega.Expect(readRecord()["state"]).To(gomega.Equal(StateIdle))
	})
})

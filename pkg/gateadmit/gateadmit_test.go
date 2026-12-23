// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateadmit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/gateadmit"
)

// fixtureCase is one row of `testdata/gateadmit/fixtures.json`, captured from the former
// gate-admit script by `testdata/gateadmit/capture.py` before the port.
type fixtureCase struct {
	Name            string            `json:"name"`
	Argv            []string          `json:"argv"`
	Items           json.RawMessage   `json:"items"`
	ItemsRaw        *string           `json:"items_raw"`
	ItemsMissing    bool              `json:"items_missing"`
	Registry        json.RawMessage   `json:"registry"`
	RegistryMissing bool              `json:"registry_missing"`
	Env             map[string]string `json:"env"`
	Stdout          string            `json:"stdout"`
	Stderr          string            `json:"stderr"`
	Exit            int               `json:"exit"`
}

const (
	itemsPlaceholder    = "{{items}}"
	registryPlaceholder = "{{registry}}"

	// A session that DOES hold an open item.
	session = "712a1385-4bf3-4922-bd14-d1aabe192247"
	// A session the registry lists with nothing open.
	idleSession = "476751ff-62d8-45e5-9398-dfa8ce428e18"
	itemID      = "0005cb010bf706af3416ea399735f08c"
	otherItem   = "1f0b9c7a5e3d2b4a8c6f0e1d2a3b4c5d"
	// 8 hex, session-SHAPED, and not a session anywhere.
	unknownToken = "deadbeef"
)

func item(id, producer, state string) map[string]any {
	return map[string]any{"item_id": id, "producer_id": producer, "state": state}
}

func openItem() map[string]any {
	return item(itemID, session, "open")
}

// wakeLoop is the manager's wake loop: admit each line, then dispatch a counted stub.
// admitFn is the seam the red-on-deletion test uses; a pass-through stands in for "the
// guard was never wired in".
func wakeLoop(
	tokens []string,
	items []map[string]any,
	sessions map[string]bool,
	admitFn func(string, []map[string]any, map[string]bool) string,
) (dispatches, answers []string) {
	if admitFn == nil {
		admitFn = gateadmit.Admit
	}
	for _, token := range tokens {
		if admitFn(token, items, sessions) != gateadmit.VerdictAdmit {
			continue
		}
		dispatches = append(dispatches, token)
		answers = append(answers, token)
	}
	return dispatches, answers
}

var _ = ginkgo.Describe("gate-admit parity", func() {
	var cases []fixtureCase

	ginkgo.BeforeEach(func() {
		body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "gateadmit", "fixtures.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		cases = nil
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("replays every captured Python case byte-identically", func() {
		for _, testCase := range cases {
			runFixtureCase(testCase)
		}
	})
})

// runFixtureCase rebuilds the case's filesystem and env, runs the Go port and asserts
// stdout, stderr and exit code byte-identically.
func runFixtureCase(testCase fixtureCase) {
	dir := ginkgo.GinkgoT().TempDir()
	itemsPath := filepath.Join(dir, "items.json")
	switch {
	case testCase.ItemsMissing:
		itemsPath = filepath.Join(dir, "missing", "items.json")
	case testCase.ItemsRaw != nil:
		gomega.Expect(os.WriteFile(itemsPath, []byte(*testCase.ItemsRaw), 0o600)).To(gomega.Succeed())
	case len(testCase.Items) > 0 && string(testCase.Items) != "null":
		gomega.Expect(os.WriteFile(itemsPath, testCase.Items, 0o600)).To(gomega.Succeed())
	}

	registryPath := filepath.Join(dir, "registry")
	switch {
	case testCase.RegistryMissing:
		registryPath = filepath.Join(dir, "missing-registry")
	case len(testCase.Registry) > 0 && string(testCase.Registry) != "null":
		gomega.Expect(os.MkdirAll(registryPath, 0o750)).To(gomega.Succeed())
		var records []json.RawMessage
		gomega.Expect(json.Unmarshal(testCase.Registry, &records)).To(gomega.Succeed())
		for index, record := range records {
			name := filepath.Join(registryPath, strconv.Itoa(index)+".json")
			gomega.Expect(os.WriteFile(name, record, 0o600)).To(gomega.Succeed())
		}
	}

	argv := make([]string, 0, len(testCase.Argv))
	for _, arg := range testCase.Argv {
		arg = strings.ReplaceAll(arg, itemsPlaceholder, itemsPath)
		arg = strings.ReplaceAll(arg, registryPlaceholder, registryPath)
		argv = append(argv, arg)
	}

	ginkgo.GinkgoT().Setenv("HOME", dir)
	ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_BIN", "")
	ginkgo.GinkgoT().Setenv(gateadmit.StoreURLEnv, "")
	ginkgo.GinkgoT().Setenv(gateadmit.StoreTimeoutEnv, "")
	for key, value := range testCase.Env {
		ginkgo.GinkgoT().Setenv(key, value)
	}

	var stdout, stderr bytes.Buffer
	code := gateadmit.Main(context.Background(), argv, &stdout, &stderr)
	gomega.Expect(code).To(gomega.Equal(testCase.Exit),
		"case %s stderr=%q", testCase.Name, stderr.String())
	gomega.Expect(stdout.String()).To(gomega.Equal(testCase.Stdout), "case %s stdout", testCase.Name)
	gomega.Expect(stderr.String()).To(gomega.Equal(testCase.Stderr), "case %s stderr", testCase.Name)
}

var _ = ginkgo.Describe("gate-admit verdicts", func() {
	ginkgo.Describe("Phantom — a line whose token names nothing open must cost nothing", func() {
		ginkgo.It("skips an unknown id", func() {
			gomega.Expect(gateadmit.Admit(unknownToken, []map[string]any{openItem()},
				map[string]bool{idleSession: true})).To(gomega.Equal(gateadmit.SkipNotStoreItem))
		})

		ginkgo.It("costs no dispatch for an unknown id", func() {
			dispatches, answers := wakeLoop([]string{unknownToken},
				[]map[string]any{openItem()}, map[string]bool{idleSession: true}, nil)
			gomega.Expect(dispatches).To(gomega.BeEmpty())
			gomega.Expect(answers).To(gomega.BeEmpty())
		})

		ginkgo.It("skips a session with zero open items", func() {
			gomega.Expect(gateadmit.Admit(idleSession, []map[string]any{openItem()},
				map[string]bool{idleSession: true})).To(gomega.Equal(gateadmit.SkipSessionNoOpenItems))
		})

		ginkgo.It("distinguishes a zero-item session from an unknown id", func() {
			zero := gateadmit.Admit(idleSession, []map[string]any{openItem()},
				map[string]bool{idleSession: true})
			unknown := gateadmit.Admit(unknownToken, []map[string]any{openItem()},
				map[string]bool{idleSession: true})
			gomega.Expect(zero).NotTo(gomega.Equal(unknown))
		})

		ginkgo.It("skips an id absent from every fixture", func() {
			minted := "9c1e4f7a2b8d6035"
			gomega.Expect(gateadmit.Admit(minted, []map[string]any{openItem()},
				map[string]bool{idleSession: true})).To(gomega.Equal(gateadmit.SkipNotStoreItem))
		})

		ginkgo.It("refuses when the registry is unreadable", func() {
			gomega.Expect(gateadmit.Admit(idleSession, []map[string]any{openItem()}, nil)).
				To(gomega.Equal(gateadmit.SkipRegistryUnreadable))
		})

		ginkgo.It("refuses when the store is unreadable", func() {
			var stdout, stderr bytes.Buffer
			code := gateadmit.Main(context.Background(),
				[]string{itemID, "--items", "/nonexistent/fixture.json"}, &stdout, &stderr)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(strings.TrimSpace(stdout.String())).To(gomega.Equal(gateadmit.SkipStoreUnreadable))
		})

		ginkgo.It("treats a closed item as not open", func() {
			gomega.Expect(gateadmit.Admit(itemID, []map[string]any{item(itemID, session, "answered")},
				map[string]bool{})).To(gomega.Equal(gateadmit.SkipNotStoreItem))
		})
	})

	ginkgo.Describe("Admitted — a token with an open item behind it must get through", func() {
		ginkgo.It("admits an open item id", func() {
			gomega.Expect(gateadmit.Admit(itemID, []map[string]any{openItem()}, map[string]bool{})).
				To(gomega.Equal(gateadmit.VerdictAdmit))
		})

		ginkgo.It("admits a session with one open item", func() {
			gomega.Expect(gateadmit.Admit(session, []map[string]any{openItem()},
				map[string]bool{session: true})).To(gomega.Equal(gateadmit.VerdictAdmit))
		})

		ginkgo.It("admits the 8-hex session prefix", func() {
			gomega.Expect(gateadmit.Admit(session[:8], []map[string]any{openItem()},
				map[string]bool{session: true})).To(gomega.Equal(gateadmit.VerdictAdmit))
		})

		ginkgo.It("dispatches a positive control exactly once", func() {
			dispatches, answers := wakeLoop([]string{itemID}, []map[string]any{openItem()},
				map[string]bool{}, nil)
			gomega.Expect(dispatches).To(gomega.Equal([]string{itemID}))
			gomega.Expect(answers).To(gomega.Equal([]string{itemID}))
		})

		ginkgo.It("admits an hst-prefixed item id", func() {
			gomega.Expect(gateadmit.Admit("hst:"+itemID, []map[string]any{openItem()},
				map[string]bool{})).To(gomega.Equal(gateadmit.VerdictAdmit))
		})

		ginkgo.It("still skips an hst-prefixed unknown id", func() {
			gomega.Expect(gateadmit.Admit("hst:"+unknownToken, []map[string]any{openItem()},
				map[string]bool{})).To(gomega.Equal(gateadmit.SkipNotStoreItem))
		})

		ginkgo.It("admits end to end through the CLI", func() {
			dir := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(dir, "items.json")
			body, err := json.Marshal([]map[string]any{openItem()})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(os.WriteFile(path, body, 0o600)).To(gomega.Succeed())
			var stdout, stderr bytes.Buffer
			code := gateadmit.Main(context.Background(),
				[]string{itemID, "--items", path}, &stdout, &stderr)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(strings.TrimSpace(stdout.String())).To(gomega.Equal(gateadmit.VerdictAdmit))
		})
	})

	ginkgo.Describe("SetRelation — membership is judged against the item set for this pass", func() {
		ginkgo.It("flips skip to admit when the item enters the set", func() {
			before := gateadmit.Admit(otherItem, []map[string]any{openItem()}, map[string]bool{})
			after := gateadmit.Admit(otherItem,
				[]map[string]any{openItem(), item(otherItem, session, "open")}, map[string]bool{})
			gomega.Expect([]string{before, after}).To(gomega.Equal([]string{
				gateadmit.SkipNotStoreItem, gateadmit.VerdictAdmit}))
		})

		ginkgo.It("fails a hardcoded allowlist on the flip", func() {
			allowlisted := func(token string, _ []map[string]any, _ map[string]bool) string {
				if token == otherItem {
					return gateadmit.VerdictAdmit
				}
				return gateadmit.SkipNotStoreItem
			}
			gomega.Expect(allowlisted(otherItem, []map[string]any{openItem()}, map[string]bool{})).
				To(gomega.Equal(gateadmit.VerdictAdmit))
			gomega.Expect(gateadmit.Admit(otherItem, []map[string]any{openItem()}, map[string]bool{})).
				To(gomega.Equal(gateadmit.SkipNotStoreItem))
		})
	})

	ginkgo.Describe("RedOnDeletion — removing the admission call dispatches phantoms", func() {
		ginkgo.It("dispatches phantoms only when the guard is replaced by a pass-through", func() {
			tokens := []string{unknownToken, idleSession, itemID}
			guarded, _ := wakeLoop(tokens, []map[string]any{openItem()},
				map[string]bool{idleSession: true}, nil)
			unguarded, _ := wakeLoop(tokens, []map[string]any{openItem()},
				map[string]bool{idleSession: true},
				func(string, []map[string]any, map[string]bool) string { return gateadmit.VerdictAdmit })
			gomega.Expect(guarded).To(gomega.Equal([]string{itemID}))
			gomega.Expect(unguarded).To(gomega.Equal(tokens))
		})
	})
})

var _ = ginkgo.Describe("Acknowledgement cards — no answerer kind accepts them", func() {
	ackItem := func(id string) map[string]any {
		it := item(id, session, "open")
		it["answer_mechanism"] = "ack"
		it["interrupt_class"] = "routine"
		return it
	}
	ackMessageItem := func(id string) map[string]any {
		it := item(id, session, "open")
		it["answer_mechanism"] = "message"
		it["interrupt_class"] = "ack"
		return it
	}

	ginkgo.DescribeTable("skips an open acknowledgement card",
		func(it map[string]any) {
			gomega.Expect(gateadmit.Admit(itemID, []map[string]any{it}, map[string]bool{})).
				To(gomega.Equal(gateadmit.SkipAcknowledgementCard))
		},
		ginkgo.Entry("answer_mechanism ack", ackItem(itemID)),
		ginkgo.Entry("answer_mechanism message + interrupt_class ack", ackMessageItem(itemID)),
	)

	ginkgo.It("skips the recorded 2026-12-23 acknowledgement card shapes", func() {
		// 20063e2ffbe03e18fe9af55a939ccd1b — lapsed manager, answer_mechanism ack
		lapsed := ackItem("20063e2ffbe03e18fe9af55a939ccd1b")
		// 3bf6d2a2c53d78d75b98aa560019d533 — broken flagged row, answer_mechanism ack
		broken := ackItem("3bf6d2a2c53d78d75b98aa560019d533")
		// a1222173895c1abc405de007c6dbc8fd — message + interrupt_class ack
		messageAck := ackMessageItem("a1222173895c1abc405de007c6dbc8fd")
		for _, it := range []map[string]any{lapsed, broken, messageAck} {
			id, _ := it["item_id"].(string)
			gomega.Expect(gateadmit.Admit(id, []map[string]any{it}, map[string]bool{})).
				To(gomega.Equal(gateadmit.SkipAcknowledgementCard), id)
		}
	})

	ginkgo.It("costs no dispatch for an acknowledgement card", func() {
		dispatches, answers := wakeLoop([]string{itemID}, []map[string]any{ackItem(itemID)},
			map[string]bool{}, nil)
		gomega.Expect(dispatches).To(gomega.BeEmpty())
		gomega.Expect(answers).To(gomega.BeEmpty())
	})

	ginkgo.It("prints the skip verdict and exits 1 through the CLI", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "items.json")
		body, err := json.Marshal([]map[string]any{ackItem(itemID)})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, body, 0o600)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		code := gateadmit.Main(context.Background(),
			[]string{itemID, "--items", path}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(strings.TrimSpace(stdout.String())).To(gomega.Equal(gateadmit.SkipAcknowledgementCard))
	})

	ginkgo.It("skips a session token holding only an acknowledgement card", func() {
		gomega.Expect(gateadmit.Admit(session, []map[string]any{ackItem(itemID)},
			map[string]bool{session: true})).To(gomega.Equal(gateadmit.SkipAcknowledgementCard))
		gomega.Expect(gateadmit.Admit(session[:8], []map[string]any{ackItem(itemID)},
			map[string]bool{session: true})).To(gomega.Equal(gateadmit.SkipAcknowledgementCard))
	})

	ginkgo.It("admits a session token holding an ack card and an answerable card", func() {
		pick := item(otherItem, session, "open")
		pick["answer_mechanism"] = "message"
		pick["interrupt_class"] = "routine"
		gomega.Expect(gateadmit.Admit(session, []map[string]any{ackItem(itemID), pick},
			map[string]bool{session: true})).To(gomega.Equal(gateadmit.VerdictAdmit))
		gomega.Expect(gateadmit.Admit(session[:8], []map[string]any{ackItem(itemID), pick},
			map[string]bool{session: true})).To(gomega.Equal(gateadmit.VerdictAdmit))
	})

	ginkgo.DescribeTable("still admits every card class the answerer accepts",
		func(it map[string]any) {
			gomega.Expect(gateadmit.Admit(itemID, []map[string]any{it}, map[string]bool{})).
				To(gomega.Equal(gateadmit.VerdictAdmit))
		},
		ginkgo.Entry("permission card", func() map[string]any {
			it := item(itemID, session, "open")
			it["answer_mechanism"] = "permission"
			return it
		}()),
		ginkgo.Entry("message + pick card", func() map[string]any {
			it := item(itemID, session, "open")
			it["answer_mechanism"] = "message"
			it["interrupt_class"] = "routine"
			return it
		}()),
		ginkgo.Entry("message + approve card", func() map[string]any {
			it := item(itemID, session, "open")
			it["answer_mechanism"] = "message"
			it["interrupt_class"] = "approve"
			return it
		}()),
		ginkgo.Entry("question card", func() map[string]any {
			it := item(itemID, session, "open")
			it["answer_mechanism"] = "question"
			return it
		}()),
		ginkgo.Entry("absent answer_mechanism", openItem()),
		ginkgo.Entry("unknown answer_mechanism", func() map[string]any {
			it := item(itemID, session, "open")
			it["answer_mechanism"] = "carrier-pigeon"
			return it
		}()),
		ginkgo.Entry("message with absent interrupt_class", func() map[string]any {
			it := item(itemID, session, "open")
			it["answer_mechanism"] = "message"
			return it
		}()),
	)
})

// TestGateadmit is the ginkgo entry point.
func TestGateadmit(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Gate Admit Suite")
}

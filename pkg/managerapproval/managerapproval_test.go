// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerapproval_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"go.yaml.in/yaml/v3"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/managerapproval"
)

const (
	filedAt    = "2026-12-01T09:00:00+01:00"
	approvedAt = "2026-12-01T10:00:00+01:00"
	commitAt   = "2026-12-01T10:01:00+01:00"
	laterAt    = "2026-12-05T10:00:00+01:00"
)

// vault is a throwaway vault in its own git repository.
type vault struct {
	root    string
	answers answers
	// cards is what the attention store says about the confirmation cards posted.
	cards cards
	// cardErr makes the card store unreadable when set.
	cardErr error
}

// failingCards is a card store that cannot be read.
type failingCards struct{ err error }

func (f failingCards) Card(context.Context, string) (managerapproval.Card, bool, error) {
	return managerapproval.Card{}, false, f.err
}

// cards is the store's answer for the confirmation cards a test posted, by item id.
type cards map[string]managerapproval.Card

func (c cards) Card(_ context.Context, itemID string) (managerapproval.Card, bool, error) {
	card, ok := c[itemID]
	return card, ok, nil
}

// answers holds what the operator did with the cards that named a row.
type answers map[string]error

func (a answers) OperatorAnswered(_ context.Context, row string) (string, error) {
	err, asked := a[row]
	if !asked || err != nil {
		return "", err
	}
	return "card-1", nil
}

func newVault() vault {
	v := vault{root: ginkgo.GinkgoT().TempDir(), cards: cards{}}
	v.git(commitAt, "init", "-q")
	return v
}

func (v vault) git(at string, args ...string) {
	full := append([]string{
		"-C", v.root, "-c", "user.name=test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
	out, err := cmd.CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
}

func (v vault) commit(at string) {
	v.git(at, "add", "-A")
	v.git(at, "commit", "-q", "--allow-empty", "-m", "sync")
}

// settle commits the pages as a sync around the approval does: once as they were filed,
// without the approval fields, and once with them.
func (v vault) settle() {
	pages, err := filepath.Glob(filepath.Join(v.root, "2*", "*.md"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	approved := map[string][]byte{}
	for _, page := range pages {
		content, err := os.ReadFile(page)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		approved[page] = content
		filed := regexp.MustCompile(`(?m)^approved_.*\n`).ReplaceAll(content, nil)
		gomega.Expect(os.WriteFile(page, filed, 0o600)).To(gomega.Succeed())
	}
	v.commit(filedAt)
	for page, content := range approved {
		gomega.Expect(os.WriteFile(page, content, 0o600)).To(gomega.Succeed())
	}
	v.commit(commitAt)
}

func (v vault) write(path, content string) {
	full := filepath.Join(v.root, path)
	gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(full, []byte(content), 0o600)).To(gomega.Succeed())
}

// ListVaultFields and Page make the throwaway vault answer like vault-api does.
func (v vault) ListVaultFields(
	_ context.Context, kind, _ string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	if v.root == "" {
		return nil, errors.New("vault-api is down")
	}
	dir := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	files, err := filepath.Glob(filepath.Join(v.root, dir, "*.md"))
	if err != nil {
		return nil, err
	}
	var rows []pkg.VaultAPIRow
	for _, file := range files {
		title := strings.TrimSuffix(filepath.Base(file), ".md")
		front, _ := v.record(dir + "/" + title + ".md")
		word := func(key string) string { value, _ := front[key].(string); return value }
		names := func(key string) []string {
			var result []string
			entries, _ := front[key].([]any)
			for _, entry := range entries {
				result = append(result, entry.(string))
			}
			return result
		}
		_, phaseSet := front["phase"]
		rows = append(rows, pkg.VaultAPIRow{
			ID: dir + "/" + title + ".md", Title: title, Path: dir + "/" + title + ".md",
			Status: word("status"), Phase: word("phase"), PhaseSet: phaseSet,
			Flag: word("flag") == "true", FlagSetBy: word("flag_set_by"),
			Goals: names("goals"), Topics: names("topics"),
		})
	}
	return rows, nil
}

func (v vault) Page(_ context.Context, _, id, _ string) (pkg.VaultAPIPage, error) {
	front, body := v.record(id)
	word := func(key string) string {
		switch value := front[key].(type) {
		case string:
			return value
		case time.Time:
			return value.Format(time.RFC3339Nano)
		}
		return ""
	}
	return pkg.VaultAPIPage{Body: body, Members: members(body),
		ConfirmedItems: tokens(word("criteria_confirmed_items")),
		ConfirmCard:    word("criteria_confirm_card"),
		DeclinedKey:    word("criteria_declined_key"),
		Approval: pkg.VaultAPIApproval{
			At: word("approved_at"), By: word("approved_by"),
			For: word("approved_for"), ForItem: word("approved_for_item"),
		}}, nil
}

// tokens splits a comma-joined list the way vault-api serves it.
func tokens(value string) []string {
	var result []string
	for _, token := range strings.Split(value, ",") {
		if token = strings.TrimSpace(token); token != "" {
			result = append(result, token)
		}
	}
	return result
}

func (v vault) record(path string) (map[string]any, string) {
	content, err := os.ReadFile(filepath.Join(v.root, path))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	parts := strings.SplitN(string(content), "---\n", 3)
	front := map[string]any{}
	gomega.Expect(yaml.Unmarshal([]byte(parts[1]), &front)).To(gomega.Succeed())
	return front, parts[2]
}

// members reads a topic's `## Goals` section the way vault-api serves it.
func members(body string) []string {
	var names []string
	inside := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "#") {
			inside = strings.TrimSpace(line) == "## Goals"
			continue
		}
		if inside {
			if match := regexp.MustCompile(`\[\[([^\]|#]+)`).FindStringSubmatch(line); match != nil {
				names = append(names, strings.TrimSpace(match[1]))
			}
		}
	}
	return names
}

func frontmatter(lines ...string) string {
	return "---\n" + strings.Join(lines, "\n") + "\n---\nTags: [[Goal]]\n\n---\n\n"
}

func approvedPage(extra ...string) string {
	return frontmatter(append([]string{
		"status: in_progress", "phase: execution",
		"approved_by: operator", "approved_at: " + approvedAt,
	}, extra...)...)
}

const goalBody = `# Success Criteria

- [ ] SC1: The board loads fast, so that nobody waits.
- [x] SC2: Already done.

# Definition of Done

- [ ] DoD1: Released.

# Tasks

- [ ] SC9: a tracking row is not a closing item
`

const topicBody = `# Success Criteria

- [ ] SC1: The fleet is quick.

# Completion Gate

- [ ] G1 — Every goal is closed.
`

func todoTask(parents string) string {
	return frontmatter("status: next", "phase: todo", parents) + "# Tasks\n"
}

const underGoal = "goals:\n    - '[[Fast Board]]'"

const sc1 = "SC1: The board loads fast, so that nobody waits."

// standard is a vault with an approved topic, an approved goal under it, and todo rows.
func standard() vault {
	v := newVault()
	v.write("23 Topics/Speed.md", approvedPage()+topicBody)
	v.write("24 Goals/Fast Board.md", approvedPage("topics:\n    - '[[Speed]]'")+goalBody)
	v.write("24 Goals/Next Goal.md", frontmatter("status: next", "phase: todo",
		"topics:\n    - '[[Speed]]'")+goalBody)
	v.write("25 Tasks/Cache It.md", todoTask(underGoal))
	v.write("25 Tasks/Second.md", todoTask(underGoal))
	v.write("25 Tasks/Direct.md", todoTask("topics:\n    - '[[Speed]]'"))
	v.settle()
	return v
}

func none() *string { empty := ""; return &empty }

func candidate(change func(*managerapproval.Candidate)) managerapproval.Candidate {
	c := managerapproval.Candidate{
		Name: "Cache It", Kind: "task", Item: sc1,
		Door: "two-way", DoorReason: "vault edit", CoveredBy: none(),
	}
	if change != nil {
		change(&c)
	}
	return c
}

func decideAs(
	v vault, tier managerapproval.Tier, subject string, live int, rows ...managerapproval.Candidate,
) managerapproval.Decision {
	soft := 10
	var cards managerapproval.Cards = v.cards
	if v.cardErr != nil {
		cards = failingCards{v.cardErr}
	}
	return managerapproval.Decider{
		Pages:   &managerapproval.VaultPages{Reader: v, Vault: "test"},
		History: managerapproval.GitHistory{Root: v.root},
		Answers: v.answers,
		Cards:   cards,
	}.Decide(context.Background(), managerapproval.Request{
		Tier: tier, Subject: subject, Candidates: rows,
		Capacity: managerapproval.Capacity{Live: &live, Soft: &soft},
	})
}

func asGoal(v vault, rows ...managerapproval.Candidate) managerapproval.Decision {
	return decideAs(v, managerapproval.TierGoal, "Fast Board", 1, rows...)
}

func asTopic(v vault, rows ...managerapproval.Candidate) managerapproval.Decision {
	return decideAs(v, managerapproval.TierTopic, "Speed", 1, rows...)
}

func expectRefused(decision managerapproval.Decision, reason string) {
	ginkgo.GinkgoHelper()
	gomega.Expect(decision.Approve).To(gomega.BeEmpty())
	gomega.Expect(decision.Refused).To(gomega.HaveLen(1))
	gomega.Expect(decision.Refused[0].Reason).To(gomega.Equal(reason))
}

var _ = ginkgo.Describe("manager approval", func() {
	ginkgo.Context("approves", func() {
		ginkgo.It("a goal manager's task that closes an open item of its goal", func() {
			decision := asGoal(standard(), candidate(nil))
			gomega.Expect(decision.Refused).To(gomega.BeEmpty())
			gomega.Expect(decision.Approve).To(gomega.Equal([]managerapproval.Approval{{
				Name: "Cache It", Kind: "task", ApprovedFor: "Fast Board", ApprovedForItem: "SC1",
			}}))
		})
		ginkgo.It("a topic manager's goal that closes an open gate item", func() {
			decision := asTopic(standard(), candidate(func(c *managerapproval.Candidate) {
				c.Name, c.Kind, c.Item = "Next Goal", "goal", "G1 — Every goal is closed."
			}))
			gomega.Expect(decision.Approve).To(gomega.Equal([]managerapproval.Approval{{
				Name: "Next Goal", Kind: "goal", ApprovedFor: "Speed", ApprovedForItem: "G1",
			}}))
		})
		ginkgo.It("a topic manager's task under one of its goals, and a topic-direct task", func() {
			decision := asTopic(standard(),
				candidate(func(c *managerapproval.Candidate) { c.Owner = "Fast Board" }),
				candidate(func(c *managerapproval.Candidate) {
					c.Name, c.Item = "Direct", "SC1: The fleet is quick."
				}))
			gomega.Expect(decision.Refused).To(gomega.BeEmpty())
			gomega.Expect(decision.Approve).To(gomega.HaveLen(2))
			gomega.Expect(decision.Approve[0].ApprovedFor).To(gomega.Equal("Fast Board"))
			gomega.Expect(decision.Approve[1].ApprovedFor).To(gomega.Equal("Speed"))
		})
	})

	ginkgo.Context("a task with one-way steps", func() {
		const restart = "⚠️ production-touching — restart the example service — SC1"
		const upload = "**⚠️ production-touching** — publish the example report"
		steps := func(lines string) vault {
			v := standard()
			v.write("25 Tasks/Cache It.md", todoTask(underGoal)+"\n# Tasks\n\n"+lines+
				"\n# Progress\n\n- [ ] ⚠️ production-touching — only a note\n")
			return v
		}
		oneWay := func(named ...string) managerapproval.Candidate {
			return candidate(func(c *managerapproval.Candidate) {
				c.Door, c.OneWaySteps = "one-way-self-contained", named
			})
		}

		ginkgo.It("is approved when the page marks every named step", func() {
			v := steps("- [ ] Build it\n- [ ] " + restart + "\n- [/] " + upload + "\n")
			decision := asGoal(v, oneWay(restart, "- [/] "+upload))
			gomega.Expect(decision.Refused).To(gomega.BeEmpty())
			gomega.Expect(decision.Approve).To(gomega.HaveLen(1))
			gomega.Expect(decision.Approve[0].Name).To(gomega.Equal("Cache It"))
		})

		ginkgo.DescribeTable("is refused as not marked",
			func(lines string, named ...string) {
				expectRefused(asGoal(steps(lines), oneWay(named...)), managerapproval.ReasonStepNotMarked)
			},
			ginkgo.Entry("no step named", "- [ ] "+restart+"\n"),
			ginkgo.Entry("one of two steps unmarked", "- [ ] "+restart+"\n- [ ] Delete the old data\n",
				restart, "Delete the old data"),
			ginkgo.Entry("the marker is only mentioned", "- [ ] Discuss production-touching steps\n",
				"Discuss production-touching steps"),
			ginkgo.Entry("a step that is not on the page", "- [ ] Build it\n", restart),
			ginkgo.Entry("a marked line outside the tasks", "- [ ] Build it\n",
				"⚠️ production-touching — only a note"),
			ginkgo.Entry("a step already ticked", "- [x] "+restart+"\n", restart),
		)

		ginkgo.It("stays with the operator when the door is wide or unsure, marked or not", func() {
			for _, door := range []string{"one-way-wide", "unsure", ""} {
				row := oneWay(restart)
				row.Door = door
				expectRefused(asGoal(steps("- [ ] "+restart+"\n"), row), managerapproval.ReasonOneWay)
			}
		})

		ginkgo.It("does not extend to a goal", func() {
			row := oneWay(restart)
			row.Name, row.Kind, row.Item = "Next Goal", "goal", "G1 — Every goal is closed."
			expectRefused(asTopic(standard(), row), managerapproval.ReasonOneWay)
		})
	})

	ginkgo.DescribeTable("refuses, and leaves the row in the inbox",
		func(change func(*managerapproval.Candidate), reason string) {
			expectRefused(asGoal(standard(), candidate(change)), reason)
		},
		ginkgo.Entry("a one-way step nobody named", func(c *managerapproval.Candidate) {
			c.Door = "one-way-self-contained"
		}, managerapproval.ReasonStepNotMarked),
		ginkgo.Entry("an unsure door", func(c *managerapproval.Candidate) { c.Door = "unsure" },
			managerapproval.ReasonOneWay),
		ginkgo.Entry("a door without a reason", func(c *managerapproval.Candidate) { c.DoorReason = " " },
			managerapproval.ReasonDoorReason),
		ginkgo.Entry("no item named", func(c *managerapproval.Candidate) { c.Item = "" },
			managerapproval.ReasonNoItem),
		ginkgo.Entry("an item already ticked", func(c *managerapproval.Candidate) {
			c.Item = "SC2: Already done."
		}, managerapproval.ReasonItemNotOpen),
		ginkgo.Entry("a tracking row posing as an item", func(c *managerapproval.Candidate) {
			c.Item = "SC9: a tracking row is not a closing item"
		}, managerapproval.ReasonItemNotOpen),
		ginkgo.Entry("a task of another subject", func(c *managerapproval.Candidate) { c.Name = "Direct" },
			managerapproval.ReasonOtherSubject),
		ginkgo.Entry("an item a running task covers", func(c *managerapproval.Candidate) {
			running := "Other Task"
			c.CoveredBy = &running
		}, managerapproval.ReasonCovered),
		ginkgo.Entry("coverage not stated", func(c *managerapproval.Candidate) { c.CoveredBy = nil },
			managerapproval.ReasonCoverageUnknown),
		ginkgo.Entry("a goal asked for by a goal manager", func(c *managerapproval.Candidate) {
			c.Name, c.Kind = "Next Goal", "goal"
		}, managerapproval.ReasonTier),
		ginkgo.Entry("a name pointing outside the directory", func(c *managerapproval.Candidate) {
			c.Name = "../24 Goals/Next Goal"
		}, managerapproval.ReasonUnreadable),
	)

	ginkgo.It("refuses every row while the vault cannot be read", func() {
		expectRefused(asGoal(vault{}, candidate(nil)), managerapproval.ReasonUnreadable)
	})

	ginkgo.It("reads a parent link with an alias or a heading", func() {
		for _, link := range []string{"[[Fast Board|the board]]", "[[Fast Board#Status]]", "Fast Board"} {
			v := standard()
			v.write("25 Tasks/Cache It.md", todoTask("goals:\n    - '"+link+"'"))
			gomega.Expect(asGoal(v, candidate(nil)).Approve).To(gomega.HaveLen(1), link)
		}
	})

	ginkgo.It("retries a list read that failed once", func() {
		pages := &managerapproval.VaultPages{Reader: &coldStart{vault: standard()}, Vault: "test"}
		page, found, err := pages.Page(context.Background(), "task", "Cache It")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(page.Phase).To(gomega.Equal("todo"))
	})

	ginkgo.It("refuses a title two pages share", func() {
		pages := &managerapproval.VaultPages{Reader: twins{}, Vault: "test"}
		_, found, err := pages.Page(context.Background(), "task", "Twin")
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("accepts as baseline a goal its topic manager approved with a recorded reason", func() {
		v := standard()
		byManager := strings.Replace(approvedPage(), "approved_by: operator",
			"approved_by: manager\napproved_for: Speed\napproved_for_item: G1", 1)
		v.write("24 Goals/Fast Board.md", byManager+goalBody)
		gomega.Expect(asGoal(v, candidate(nil)).Approve).To(gomega.HaveLen(1))
		v.write("24 Goals/Fast Board.md", strings.Replace(byManager, "\napproved_for_item: G1", "", 1)+goalBody)
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonNoApproval)
	})

	ginkgo.It("refuses a second task for the item it just approved", func() {
		decision := asGoal(standard(), candidate(nil),
			candidate(func(c *managerapproval.Candidate) { c.Name = "Second" }))
		gomega.Expect(decision.Approve).To(gomega.HaveLen(1))
		gomega.Expect(decision.Refused).To(gomega.Equal([]managerapproval.Refusal{
			{Name: "Second", Reason: managerapproval.ReasonCovered}}))
	})

	ginkgo.It("refuses a topic, and any other kind, whoever asks", func() {
		v := standard()
		v.write("23 Topics/Other.md", todoTask("topics:\n    - '[[Speed]]'"))
		expectRefused(asTopic(v, candidate(func(c *managerapproval.Candidate) {
			c.Name, c.Kind, c.Item = "Other", "topic", "SC1: The fleet is quick."
		})), managerapproval.ReasonKind)
	})

	ginkgo.DescribeTable("refuses a row whose status is not waiting", func(status string) {
		v := standard()
		v.write("25 Tasks/Cache It.md",
			strings.Replace(todoTask(underGoal), "status: next", "status: "+status, 1))
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonNotTodo)
	},
		ginkgo.Entry("held", "hold"), ginkgo.Entry("aborted", "aborted"),
		ginkgo.Entry("completed", "completed"), ginkgo.Entry("backlog", "backlog"),
		ginkgo.Entry("unknown", "someday"),
	)

	ginkgo.DescribeTable("refuses an item the operator took out", func(from, to string) {
		v := standard()
		v.write("24 Goals/Fast Board.md", approvedPage()+strings.Replace(goalBody, from, to, 1))
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonItemNotOpen)
	},
		ginkgo.Entry("cancelled", "- [ ] SC1", "- [-] SC1"),
		ginkgo.Entry("moved on", "- [ ] SC1", "- [>] SC1"),
		ginkgo.Entry("in an HTML comment", "- [ ] "+sc1, "<!--\n- [ ] "+sc1+"\n-->"),
		ginkgo.Entry("in an Obsidian comment", "- [ ] "+sc1, "%%\n- [ ] "+sc1+"\n%%"),
	)

	ginkgo.It("keeps an item approved when the next one is commented out, and when it is in progress", func() {
		v := standard()
		v.write("24 Goals/Fast Board.md", approvedPage()+strings.Replace(strings.Replace(goalBody,
			"- [x] SC2: Already done.", "<!--\n- [x] SC2: Already done.\n-->", 1), "- [ ] SC1", "- [/] SC1", 1))
		gomega.Expect(asGoal(v, candidate(nil)).Approve).To(gomega.HaveLen(1))
		gomega.Expect(asGoal(v, candidate(func(c *managerapproval.Candidate) {
			c.Item = "DoD1: Released."
		})).Approve).To(gomega.HaveLen(1))
	})

	ginkgo.Context("an item an earlier round approved a row for", func() {
		earlier := func(status, phase, item string) vault {
			v := standard()
			v.write("25 Tasks/Second.md", frontmatter("status: "+status, "phase: "+phase, underGoal,
				"approved_by: manager", "approved_for: Fast Board", "approved_for_item: \""+item+"\""))
			return v
		}
		ginkgo.It("is covered while that row is open, running or not", func() {
			expectRefused(asGoal(earlier("next", "planning", "SC1"), candidate(nil)),
				managerapproval.ReasonCovered)
		})
		ginkgo.DescribeTable("is free otherwise", func(status, phase, item string) {
			gomega.Expect(asGoal(earlier(status, phase, item), candidate(nil)).Approve).To(gomega.HaveLen(1))
		},
			ginkgo.Entry("the row is completed", "completed", "done", "SC1"),
			ginkgo.Entry("the row is aborted", "aborted", "planning", "SC1"),
			ginkgo.Entry("the approval never went through", "next", "todo", "SC1"),
			ginkgo.Entry("it was approved for another item", "next", "planning", "DoD1"),
		)
		ginkgo.It("is covered on a topic too, by a goal only the topic page declares", func() {
			v := newVault()
			v.write("23 Topics/Speed.md", approvedPage()+topicBody+"\n## Goals\n\n- [[Next Goal]]\n- [[Old Goal]]\n")
			v.write("24 Goals/Next Goal.md", frontmatter("status: next", "phase: todo")+goalBody)
			v.write("24 Goals/Old Goal.md", frontmatter("status: next", "phase: planning",
				"approved_for: Speed", "approved_for_item: G1")+goalBody)
			v.settle()
			v.write("24 Goals/Old Goal.md", frontmatter("status: next", "phase: planning",
				"approved_for: Speed", "approved_for_item: G1")+goalBody)
			expectRefused(asTopic(v, candidate(func(c *managerapproval.Candidate) {
				c.Name, c.Kind, c.Item = "Next Goal", "goal", "G1 — Every goal is closed."
			})), managerapproval.ReasonCovered)
		})
		ginkgo.It("is refused when a started row cannot be read", func() {
			v := earlier("next", "planning", "SC1")
			decision := managerapproval.Decider{
				Pages:   &managerapproval.VaultPages{Reader: unreadable{v, "25 Tasks/Second.md"}, Vault: "test"},
				History: managerapproval.GitHistory{Root: v.root},
				Answers: v.answers,
			}
			live, soft := 1, 10
			expectRefused(decision.Decide(context.Background(), managerapproval.Request{
				Tier: managerapproval.TierGoal, Subject: "Fast Board",
				Candidates: []managerapproval.Candidate{candidate(nil)},
				Capacity:   managerapproval.Capacity{Live: &live, Soft: &soft},
			}), managerapproval.ReasonCoverageUnknown)
		})
	})

	ginkgo.It("leaves a row the operator already answered a card about", func() {
		v := standard()
		v.answers = answers{"Cache It": nil}
		decision := asGoal(v, candidate(nil))
		expectRefused(decision, managerapproval.ReasonOperatorAnswered)
		gomega.Expect(decision.Refused[0].Card).To(gomega.Equal("card-1"))
		gomega.Expect(asGoal(v, candidate(func(c *managerapproval.Candidate) {
			c.Name = "Second"
		})).Approve).To(gomega.HaveLen(1))
	})

	ginkgo.It("refuses when the operator's answer cannot be read", func() {
		v := standard()
		v.answers = answers{"Cache It": errors.New("store is down")}
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonAnswerUnreadable)
	})

	ginkgo.It("accepts an item copied with its checkbox", func() {
		gomega.Expect(asGoal(standard(), candidate(func(c *managerapproval.Candidate) {
			c.Item = "- [ ] " + sc1
		})).Approve).To(gomega.HaveLen(1))
	})

	ginkgo.It("does not count an item cancelled at the approval as approved", func() {
		v := newVault()
		page := func(mark string) string {
			return approvedPage() + strings.Replace(goalBody, "- [ ] SC1", "- ["+mark+"] SC1", 1)
		}
		v.write("24 Goals/Fast Board.md", page("-"))
		v.write("25 Tasks/Cache It.md", todoTask(underGoal))
		v.settle()
		v.write("24 Goals/Fast Board.md", page(" "))
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonItemChanged)
	})

	ginkgo.It("accepts a task only the topic page declares", func() {
		v := newVault()
		v.write("23 Topics/Speed.md", approvedPage()+topicBody+"\n## Goals\n\n- [[Cache It]]\n")
		v.write("25 Tasks/Cache It.md", todoTask("priority: 1"))
		v.settle()
		gomega.Expect(asTopic(v, candidate(func(c *managerapproval.Candidate) {
			c.Item = "SC1: The fleet is quick."
		})).Approve).To(gomega.HaveLen(1))
	})

	ginkgo.It("approves one row once, whatever items it names", func() {
		decision := asGoal(standard(), candidate(nil),
			candidate(func(c *managerapproval.Candidate) { c.Item = "DoD1: Released." }))
		gomega.Expect(decision.Approve).To(gomega.HaveLen(1))
		gomega.Expect(decision.Refused).To(gomega.Equal([]managerapproval.Refusal{
			{Name: "Cache It", Reason: managerapproval.ReasonNotTodo}}))
	})

	ginkgo.It("reads the history of the page itself when its title holds a glob", func() {
		v := newVault()
		v.write("24 Goals/Board v*.md", approvedPage()+"# Success Criteria\n\n- [ ] SC7: New.\n")
		v.write("24 Goals/Board v2.md", approvedPage()+goalBody)
		v.write("25 Tasks/Cache It.md", todoTask("goals:\n    - '[[Board v*]]'"))
		v.settle()
		v.write("24 Goals/Board v*.md", approvedPage()+goalBody)
		v.commit(laterAt)
		v.write("24 Goals/Board v2.md", approvedPage("priority: 1")+goalBody)
		v.commit(laterAt)
		expectRefused(decideAs(v, managerapproval.TierGoal, "Board v*", 1, candidate(nil)),
			managerapproval.ReasonItemChanged)
	})

	ginkgo.It("refuses when no capacity is free", func() {
		row := candidate(func(c *managerapproval.Candidate) {
			c.Name, c.Kind, c.Item = "Next Goal", "goal", "G1 — Every goal is closed."
		})
		expectRefused(decideAs(standard(), managerapproval.TierTopic, "Speed", 10, row),
			managerapproval.ReasonNoCapacity)
	})

	ginkgo.It("refuses when the subject is not in execution", func() {
		v := standard()
		v.write("24 Goals/Fast Board.md", strings.Replace(
			approvedPage()+goalBody, "phase: execution", "phase: planning", 1))
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonSubjectNotActive)
	})

	ginkgo.It("accepts a goal, and its task, declared only in the topic's Goals section", func() {
		v := newVault()
		v.write("23 Topics/Speed.md", approvedPage()+"# Success Criteria\n\n- [ ] SC1: The fleet is quick.\n\n## Goals\n\n- [[Next Goal]] — G1\n- [[Fast Board]] — SC1\n\n# Completion Gate\n\n- [ ] G1 — Every goal is closed.\n")
		v.write("24 Goals/Next Goal.md", frontmatter("status: next", "phase: todo")+goalBody)
		v.write("24 Goals/Fast Board.md", approvedPage()+goalBody)
		v.write("25 Tasks/Cache It.md", todoTask(underGoal))
		v.settle()
		decision := asTopic(v,
			candidate(func(c *managerapproval.Candidate) {
				c.Name, c.Kind, c.Item = "Next Goal", "goal", "G1 — Every goal is closed."
			}),
			candidate(func(c *managerapproval.Candidate) { c.Owner = "Fast Board" }))
		gomega.Expect(decision.Refused).To(gomega.BeEmpty())
		gomega.Expect(decision.Approve).To(gomega.HaveLen(2))
	})

	ginkgo.It("refuses when a topic's own item changed, for a goal in its Goals section", func() {
		v := newVault()
		v.write("23 Topics/Speed.md", approvedPage()+"# Success Criteria\n\n- [ ] SC1: The fleet is quick.\n\n## Goals\n\n- [[Next Goal]] — SC1\n\n# Completion Gate\n\n- [ ] G1 — Every goal is closed.\n")
		v.write("24 Goals/Next Goal.md", frontmatter("status: next", "phase: todo")+goalBody)
		v.settle()
		v.write("23 Topics/Speed.md", approvedPage()+"# Success Criteria\n\n- [ ] SC1: The fleet is quick everywhere.\n\n## Goals\n\n- [[Next Goal]] — SC1\n\n# Completion Gate\n\n- [ ] G1 — Every goal is closed.\n")
		v.commit(laterAt)
		decision := asTopic(v, candidate(func(c *managerapproval.Candidate) {
			c.Name, c.Kind, c.Item = "Next Goal", "goal", "SC1: The fleet is quick everywhere."
		}))
		expectRefused(decision, managerapproval.ReasonItemChanged)
	})

	ginkgo.It("refuses a goal that is not under the asking topic", func() {
		v := standard()
		v.write("24 Goals/Fast Board.md", approvedPage()+goalBody)
		expectRefused(asTopic(v, candidate(func(c *managerapproval.Candidate) { c.Owner = "Fast Board" })),
			managerapproval.ReasonOtherSubject)
	})

	ginkgo.It("leaves a row alone that left the inbox or carries the operator's flag", func() {
		v := standard()
		v.write("25 Tasks/Cache It.md", strings.Replace(todoTask(underGoal), "phase: todo", "phase: planning", 1))
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonNotTodo)
		v.write("25 Tasks/Cache It.md", todoTask("flag: \"true\"\nflag_set_by: operator\n"+underGoal))
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonFlagged)
	})

	ginkgo.Context("changed criteria", func() {
		const reworded = "SC1: The board loads fast on every machine, so that nobody waits."
		change := func(v vault, extra ...string) {
			v.write("24 Goals/Fast Board.md", approvedPage(extra...)+
				strings.Replace(goalBody, sc1, reworded, 1))
			v.commit(laterAt)
		}
		rewordedRow := func() managerapproval.Candidate {
			return candidate(func(c *managerapproval.Candidate) { c.Item = reworded })
		}

		ginkgo.It("refuses an edit made between the approval and the next sync commit", func() {
			v := newVault()
			v.write("24 Goals/Fast Board.md", frontmatter("status: in_progress", "phase: planning")+goalBody)
			v.write("25 Tasks/Cache It.md", todoTask(underGoal))
			v.commit(filedAt)
			change(v)
			expectRefused(asGoal(v, rewordedRow()), managerapproval.ReasonItemChanged)
			gomega.Expect(asGoal(v, candidate(func(c *managerapproval.Candidate) {
				c.Item = "DoD1: Released."
			})).Approve).To(gomega.HaveLen(1))
		})
		ginkgo.It("still approves for the unchanged items of the same goal", func() {
			v := standard()
			change(v)
			decision := asGoal(v, candidate(func(c *managerapproval.Candidate) { c.Item = "DoD1: Released." }))
			gomega.Expect(decision.Approve).To(gomega.HaveLen(1))
		})
		ginkgo.DescribeTable("never takes a tracking row for an item, however a code fence is written",
			func(code, tasks string) {
				v := newVault()
				v.write("24 Goals/Fast Board.md", approvedPage()+"# Success Criteria\n\n- [ ] "+sc1+"\n"+code+
					"\n# Tasks\n\n"+tasks)
				v.write("25 Tasks/Cache It.md", todoTask(underGoal))
				v.settle()
				expectRefused(asGoal(v, candidate(func(c *managerapproval.Candidate) { c.Item = "Tidy up." })),
					managerapproval.ReasonItemNotOpen)
			},
			ginkgo.Entry("closed", "  ```\n  x\n  ```\n", "- [ ] Tidy up.\n"),
			ginkgo.Entry("unclosed in the item", "  ```\n  x\n", "```\n\n- [ ] Tidy up.\n"),
			ginkgo.Entry("unclosed at the margin", "\n```\nx\n", "```\n\n- [ ] Tidy up.\n"),
			ginkgo.Entry("the other marker inside", "\n```\n~~~\n```\n", "```\n\n- [ ] Tidy up.\n"),
			ginkgo.Entry("a longer fence around a shorter one", "\n````\n```\n````\n", "```\n\n- [ ] Tidy up.\n"),
			ginkgo.Entry("inline code on a line of its own", "  ```x```\n", "```\n\n- [ ] Tidy up.\n"),
		)
		ginkgo.It("counts a change in a line directly below an item", func() {
			v := standard()
			v.write("24 Goals/Fast Board.md", approvedPage()+strings.Replace(goalBody, sc1, sc1+"\nAlso phones.", 1))
			expectRefused(asGoal(v, candidate(func(c *managerapproval.Candidate) { c.Item = sc1 + " Also phones." })),
				managerapproval.ReasonItemChanged)
		})
		ginkgo.It("does not count ticking a sub-step", func() {
			v := newVault()
			page := func(mark string) string {
				return approvedPage() + strings.Replace(goalBody, sc1, sc1+"\n  - ["+mark+"] desktop", 1)
			}
			v.write("24 Goals/Fast Board.md", page(" "))
			v.write("25 Tasks/Cache It.md", todoTask(underGoal))
			v.settle()
			v.write("24 Goals/Fast Board.md", page("x"))
			gomega.Expect(asGoal(v, candidate(func(c *managerapproval.Candidate) {
				c.Item = sc1 + "\n  - [x] desktop"
			})).Approve).To(gomega.HaveLen(1))
		})
		ginkgo.It("counts cancelling a sub-step", func() {
			v := newVault()
			page := func(mark string) string {
				return approvedPage() + strings.Replace(goalBody, sc1, sc1+"\n  - ["+mark+"] desktop", 1)
			}
			v.write("24 Goals/Fast Board.md", page(" "))
			v.write("25 Tasks/Cache It.md", todoTask(underGoal))
			v.settle()
			v.write("24 Goals/Fast Board.md", page("-"))
			expectRefused(asGoal(v, candidate(func(c *managerapproval.Candidate) {
				c.Item = sc1 + "\n  - [-] desktop"
			})), managerapproval.ReasonItemChanged)
		})
		ginkgo.It("counts a change in an item's indented lines", func() {
			v := standard()
			v.write("24 Goals/Fast Board.md", approvedPage()+strings.Replace(goalBody, sc1, sc1+"\n  Also phones.", 1))
			expectRefused(asGoal(v, candidate(func(c *managerapproval.Candidate) { c.Item = sc1 + " Also phones." })),
				managerapproval.ReasonItemChanged)
		})
		ginkgo.It("refuses when the goal has no approval date", func() {
			v := standard()
			v.write("24 Goals/Fast Board.md", frontmatter("status: in_progress", "phase: execution")+goalBody)
			decision := asGoal(v, candidate(nil))
			expectRefused(decision, managerapproval.ReasonNoApproval)
		})
		ginkgo.It("follows a rename, so a move does not hide an earlier change", func() {
			v := standard()
			change(v)
			v.git(laterAt, "mv", "24 Goals/Fast Board.md", "24 Goals/Quick Board.md")
			v.commit("2026-12-06T10:00:00+01:00")
			v.write("25 Tasks/Cache It.md", todoTask("goals:\n    - '[[Quick Board]]'"))
			decision := decideAs(v, managerapproval.TierGoal, "Quick Board", 1,
				rewordedRow(), candidate(func(c *managerapproval.Candidate) { c.Item = "DoD1: Released." }))
			gomega.Expect(decision.Refused).To(gomega.Equal([]managerapproval.Refusal{
				{Name: "Cache It", Reason: managerapproval.ReasonItemChanged}}))
			gomega.Expect(decision.Approve).To(gomega.HaveLen(1))
		})
	})

	ginkgo.Context("confirmation of changed items", func() {
		const reworded = "SC1: The board loads fast on every machine, so that nobody waits."
		const rewordedAgain = "SC1: The board loads fast on every device, so that nobody waits."
		const rewordedDoD = "DoD1: Shipped to every board."
		bodyWith := func(sc string) string { return strings.Replace(goalBody, sc1, sc, 1) }
		// changed is a goal whose SC1 was reworded after the operator approved it.
		changed := func() vault {
			v := standard()
			v.write("24 Goals/Fast Board.md", approvedPage()+bodyWith(reworded))
			v.commit(laterAt)
			return v
		}
		row := func(item string) managerapproval.Candidate {
			return candidate(func(c *managerapproval.Candidate) { c.Item = item })
		}
		const (
			cardA = "0123456789abcdef0123456789abcdef"
			cardB = "0123456789abcdef0123456789abcdee"
		)
		// stored is the criteria_confirm_card entry a posted card writes: key, item id and
		// the hashes the card asked about.
		stored := func(entry managerapproval.Confirmation, id string) string {
			return entry.Key + ":" + strings.Join(entry.Hashes, ",") + ":" + id
		}
		confirmedCard := func(entry managerapproval.Confirmation) managerapproval.Card {
			return managerapproval.Card{
				Answered: managerapproval.ConfirmOption, DedupKey: "criteria-confirm:" + entry.Key,
			}
		}

		ginkgo.It("approves a confirmed item, and refuses it again after the next rewording", func() {
			v := changed()
			first := asGoal(v, row(reworded))
			expectRefused(first, managerapproval.ReasonItemChanged)
			gomega.Expect(first.Confirm).To(gomega.HaveLen(1))
			entry := first.Confirm[0]
			gomega.Expect(entry.State).To(gomega.Equal(managerapproval.ConfirmPost))
			gomega.Expect(entry.Key).To(gomega.MatchRegexp(`^[0-9a-f]{12}$`))
			gomega.Expect(entry.DedupKey).To(gomega.Equal("criteria-confirm:" + entry.Key))
			gomega.Expect(entry.Items).To(gomega.Equal([]string{reworded}))
			gomega.Expect(entry.Append).To(gomega.Equal(entry.Key + ":" + entry.Hashes[0] + ":"))

			v.cards[cardA] = confirmedCard(entry)
			cardValue := stored(entry, cardA)
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+cardValue+`"`)+bodyWith(reworded))
			second := asGoal(v, row(reworded))
			gomega.Expect(second.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(second.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmConfirmed))
			gomega.Expect(second.Confirm[0].Record).To(gomega.Equal(entry.Hashes[0]))

			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+cardValue+`"`,
				`criteria_confirmed_items: "`+second.Confirm[0].Record+`"`)+bodyWith(reworded))
			third := asGoal(v, row(reworded))
			gomega.Expect(third.Refused).To(gomega.BeEmpty())
			gomega.Expect(third.Approve).To(gomega.HaveLen(1))
			gomega.Expect(third.Confirm).To(gomega.BeEmpty())

			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+cardValue+`"`,
				`criteria_confirmed_items: "`+second.Confirm[0].Record+`"`)+bodyWith(rewordedAgain))
			v.commit("2026-12-06T10:00:00+01:00")
			again := asGoal(v, row(rewordedAgain))
			expectRefused(again, managerapproval.ReasonItemChanged)
			gomega.Expect(again.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(again.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmPost))
			gomega.Expect(again.Confirm[0].Key).NotTo(gomega.Equal(entry.Key))
		})

		ginkgo.It("counts an operator answer given between two rounds", func() {
			v := changed()
			entry := asGoal(v, row(reworded)).Confirm[0]
			v.cards[cardA] = confirmedCard(entry)
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+stored(entry, cardA)+`"`)+bodyWith(reworded))
			round := asGoal(v, row(reworded))
			gomega.Expect(round.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmConfirmed))
			gomega.Expect(round.Confirm[0].Card).To(gomega.Equal(cardA))
		})

		ginkgo.It("keeps an earlier confirmation when a second item is confirmed", func() {
			v := changed()
			first := asGoal(v, row(reworded)).Confirm[0]
			v.cards[cardA] = confirmedCard(first)
			firstValue := stored(first, cardA)
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+firstValue+`"`)+bodyWith(reworded))
			confirmed := asGoal(v, row(reworded)).Confirm[0].Record
			gomega.Expect(confirmed).To(gomega.Equal(first.Hashes[0]))

			body2 := strings.Replace(bodyWith(reworded), "DoD1: Released.", rewordedDoD, 1)
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+firstValue+`"`,
				`criteria_confirmed_items: "`+confirmed+`"`)+body2)
			v.commit("2026-12-06T10:00:00+01:00")
			next := asGoal(v, row(rewordedDoD))
			expectRefused(next, managerapproval.ReasonItemChanged)
			gomega.Expect(next.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(next.Confirm[0].Hashes).To(gomega.HaveLen(1))
			gomega.Expect(next.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmPost))
			gomega.Expect(next.Confirm[0].Append).To(gomega.Equal(
				firstValue + ";" + next.Confirm[0].Key + ":" + next.Confirm[0].Hashes[0] + ":"))
			// the operator confirms the new list: the record keeps the earlier confirmation
			v.cards[cardB] = confirmedCard(next.Confirm[0])
			bothValue := firstValue + ";" + stored(next.Confirm[0], cardB)
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+bothValue+`"`,
				`criteria_confirmed_items: "`+confirmed+`"`)+body2)
			both := asGoal(v, row(rewordedDoD))
			gomega.Expect(both.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(both.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmConfirmed))
			wantRecord := []string{confirmed, next.Confirm[0].Hashes[0]}
			sort.Strings(wantRecord)
			gomega.Expect(both.Confirm[0].Record).To(gomega.Equal(strings.Join(wantRecord, ",")))
			// the earlier confirmation still approves its own item, even while the new card is open
			gomega.Expect(asGoal(v, row(reworded)).Approve).To(gomega.HaveLen(1))
			// and after the record is written both items approve
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+bothValue+`"`,
				`criteria_confirmed_items: "`+strings.Join(wantRecord, ",")+`"`)+body2)
			gomega.Expect(asGoal(v, row(reworded)).Approve).To(gomega.HaveLen(1))
			gomega.Expect(asGoal(v, row(rewordedDoD)).Approve).To(gomega.HaveLen(1))
		})

		ginkgo.It("confirms a multi-item list and approves both items after one card", func() {
			v := changed()
			body2 := strings.Replace(bodyWith(reworded), "DoD1: Released.", rewordedDoD, 1)
			v.write("24 Goals/Fast Board.md", approvedPage()+body2)
			v.commit("2026-12-06T10:00:00+01:00")
			post := asGoal(v, row(reworded))
			expectRefused(post, managerapproval.ReasonItemChanged)
			entry := post.Confirm[0]
			gomega.Expect(entry.State).To(gomega.Equal(managerapproval.ConfirmPost))
			gomega.Expect(entry.Hashes).To(gomega.HaveLen(2))
			cardValue := stored(entry, cardA)
			v.cards[cardA] = confirmedCard(entry)
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+cardValue+`"`)+body2)
			confirmed := asGoal(v, row(reworded))
			gomega.Expect(confirmed.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmConfirmed))
			want := append([]string{}, entry.Hashes...)
			sort.Strings(want)
			gomega.Expect(confirmed.Confirm[0].Record).To(gomega.Equal(strings.Join(want, ",")))
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+cardValue+`"`,
				`criteria_confirmed_items: "`+strings.Join(want, ",")+`"`)+body2)
			gomega.Expect(asGoal(v, row(reworded)).Approve).To(gomega.HaveLen(1))
			gomega.Expect(asGoal(v, row(rewordedDoD)).Approve).To(gomega.HaveLen(1))
		})

		ginkgo.It("replaces the expired entry when it asks again and consumes the new card", func() {
			v := changed()
			entry := asGoal(v, row(reworded)).Confirm[0]
			v.cards[cardA] = managerapproval.Card{Expired: true, DedupKey: "criteria-confirm:" + entry.Key}
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+stored(entry, cardA)+`"`)+bodyWith(reworded))
			again := asGoal(v, row(reworded))
			gomega.Expect(again.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmPost))
			gomega.Expect(again.Confirm[0].Append).To(gomega.Equal(entry.Key + ":" + entry.Hashes[0] + ":"))

			v.cards[cardB] = confirmedCard(entry)
			newValue := again.Confirm[0].Append + cardB
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+newValue+`"`)+bodyWith(reworded))
			round := asGoal(v, row(reworded))
			gomega.Expect(round.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmConfirmed))
			gomega.Expect(round.Confirm[0].Card).To(gomega.Equal(cardB))
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+newValue+`"`,
				`criteria_confirmed_items: "`+round.Confirm[0].Record+`"`)+bodyWith(reworded))
			gomega.Expect(asGoal(v, row(reworded)).Approve).To(gomega.HaveLen(1))
		})

		ginkgo.It("never counts a manager's answer as a confirmation", func() {
			v := changed()
			entry := asGoal(v, row(reworded)).Confirm[0]
			v.cards[cardA] = managerapproval.Card{ByManager: true, DedupKey: "criteria-confirm:" + entry.Key}
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+stored(entry, cardA)+`"`)+bodyWith(reworded))
			decision := asGoal(v, row(reworded))
			expectRefused(decision, managerapproval.ReasonItemChanged)
			gomega.Expect(decision.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(decision.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmPost))
			gomega.Expect(decision.Confirm[0].Record).To(gomega.BeEmpty())
		})

		ginkgo.It("never confirms from a card posted for another subject", func() {
			v := changed()
			v.write("24 Goals/Slow Board.md", approvedPage()+bodyWith(reworded))
			v.write("25 Tasks/Slow It.md", todoTask("goals:\n    - '[[Slow Board]]'"))
			slowRow := candidate(func(c *managerapproval.Candidate) { c.Name, c.Item = "Slow It", reworded })
			entryA := asGoal(v, row(reworded)).Confirm[0]
			keyB := decideAs(v, managerapproval.TierGoal, "Slow Board", 1, slowRow).Confirm[0].Key
			gomega.Expect(keyB).NotTo(gomega.Equal(entryA.Key))

			v.cards[cardA] = confirmedCard(entryA)
			v.write("24 Goals/Slow Board.md", approvedPage(
				`criteria_confirm_card: "`+stored(entryA, cardA)+`"`)+bodyWith(reworded))
			slow := decideAs(v, managerapproval.TierGoal, "Slow Board", 1, slowRow)
			expectRefused(slow, managerapproval.ReasonItemChanged)
			gomega.Expect(slow.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(slow.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmPost))
		})

		ginkgo.DescribeTable("asks again for a card that can no longer be answered",
			func(card managerapproval.Card, found bool) {
				v := changed()
				entry := asGoal(v, row(reworded)).Confirm[0]
				if found {
					v.cards[cardA] = card
				}
				v.write("24 Goals/Fast Board.md", approvedPage(
					`criteria_confirm_card: "`+stored(entry, cardA)+`"`)+bodyWith(reworded))
				decision := asGoal(v, row(reworded))
				expectRefused(decision, managerapproval.ReasonItemChanged)
				gomega.Expect(decision.Confirm).To(gomega.HaveLen(1))
				gomega.Expect(decision.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmPost))
				gomega.Expect(decision.Confirm[0].Record).To(gomega.BeEmpty())
			},
			ginkgo.Entry("expired unanswered", managerapproval.Card{Expired: true}, true),
			ginkgo.Entry("gone from the store", managerapproval.Card{}, false),
		)

		ginkgo.It("waits while the stored card is open", func() {
			v := changed()
			entry := asGoal(v, row(reworded)).Confirm[0]
			v.cards[cardA] = managerapproval.Card{}
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+stored(entry, cardA)+`"`)+bodyWith(reworded))
			decision := asGoal(v, row(reworded))
			expectRefused(decision, managerapproval.ReasonItemChanged)
			gomega.Expect(decision.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmWaiting))
			gomega.Expect(decision.Confirm[0].Card).To(gomega.Equal(cardA))
		})

		ginkgo.It("waits when the card store cannot be read", func() {
			v := changed()
			entry := asGoal(v, row(reworded)).Confirm[0]
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+stored(entry, cardA)+`"`)+bodyWith(reworded))
			v.cardErr = errors.New("store timeout")
			decision := asGoal(v, row(reworded))
			gomega.Expect(decision.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmWaiting))
			gomega.Expect(decision.Confirm[0].Card).To(gomega.Equal(cardA))
			gomega.Expect(decision.Confirm[0].Record).To(gomega.BeEmpty())
		})

		ginkgo.It("asks again when the stored card id is malformed or names another list", func() {
			v := changed()
			entry := asGoal(v, row(reworded)).Confirm[0]
			v.cards[cardA] = confirmedCard(entry)
			for _, value := range []string{
				entry.Key + ":" + entry.Hashes[0] + ":not-a-card-id",
				"000000000000:" + entry.Hashes[0] + ":" + cardA,
				entry.Key + ":" + cardA, // the old two-part shape carries no hashes
			} {
				v.write("24 Goals/Fast Board.md", approvedPage(
					`criteria_confirm_card: "`+value+`"`)+bodyWith(reworded))
				decision := asGoal(v, row(reworded))
				gomega.Expect(decision.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmPost), value)
				gomega.Expect(decision.Confirm[0].Record).To(gomega.BeEmpty(), value)
			}
		})

		ginkgo.It("stops asking after the operator declined the same list", func() {
			v := changed()
			entry := asGoal(v, row(reworded)).Confirm[0]
			v.cards[cardA] = managerapproval.Card{Declined: true}
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+stored(entry, cardA)+`"`)+bodyWith(reworded))
			decision := asGoal(v, row(reworded))
			gomega.Expect(decision.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(decision.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmDeclined))

			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_declined_key: "`+entry.Key+`"`)+bodyWith(reworded))
			quiet := asGoal(v, row(reworded))
			expectRefused(quiet, managerapproval.ReasonItemChanged)
			gomega.Expect(quiet.Confirm).To(gomega.BeEmpty())
		})

		ginkgo.It("refuses a forged confirmation the stored card did not cover", func() {
			v := changed()
			first := asGoal(v, row(reworded)).Confirm[0]
			v.cards[cardA] = confirmedCard(first)
			firstValue := stored(first, cardA)
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+firstValue+`"`,
				`criteria_confirmed_items: "`+first.Hashes[0]+`"`)+bodyWith(reworded))
			gomega.Expect(asGoal(v, row(reworded)).Approve).To(gomega.HaveLen(1))

			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+firstValue+`"`,
				`criteria_confirmed_items: "`+first.Hashes[0]+`"`)+bodyWith(rewordedAgain))
			v.commit("2026-12-06T10:00:00+01:00")
			post := asGoal(v, row(rewordedAgain))
			expectRefused(post, managerapproval.ReasonItemChanged)
			forged := post.Confirm[0].Hashes[0]
			forgedKey := post.Confirm[0].Key

			// the manager writes the new text's hash with a matching key, pointing at the
			// operator-answered card of the earlier list: its dedup key names another list,
			// so the answer is neither a confirmation nor a decline — the card is asked again
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+forgedKey+`:`+forged+`:`+cardA+`"`,
				`criteria_confirmed_items: "`+forged+`"`)+bodyWith(rewordedAgain))
			forgedDecision := asGoal(v, row(rewordedAgain))
			expectRefused(forgedDecision, managerapproval.ReasonItemChanged)
			gomega.Expect(forgedDecision.Approve).To(gomega.BeEmpty())
			gomega.Expect(forgedDecision.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(forgedDecision.Confirm[0].State).To(gomega.Equal(managerapproval.ConfirmPost))
			gomega.Expect(forgedDecision.Confirm[0].Record).To(gomega.BeEmpty())

			// and a token the stored card never listed is not trusted either
			v.write("24 Goals/Fast Board.md", approvedPage(
				`criteria_confirm_card: "`+firstValue+`"`,
				`criteria_confirmed_items: "`+forged+`"`)+bodyWith(rewordedAgain))
			uncovered := asGoal(v, row(rewordedAgain))
			expectRefused(uncovered, managerapproval.ReasonItemChanged)
			gomega.Expect(uncovered.Approve).To(gomega.BeEmpty())
		})

	})

	ginkgo.Context("confirmation card in the attention store", func() {
		now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
		read := func(item string) (managerapproval.Card, bool, error) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if item == "" {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte(item))
			}))
			defer server.Close()
			cards := managerapproval.StoreCards{
				Config: attentionaskpoll.Config{StoreURL: server.URL},
				Now:    func() time.Time { return now },
			}
			return cards.Card(context.Background(), "0123456789abcdef0123456789abcdef")
		}
		open := func(extra string) string {
			base := `"state":"open","created_at":"2026-12-29T10:00:00Z","expires_at":"2026-12-30T10:00:00Z"`
			if extra != "" {
				base += "," + extra
			}
			return "{" + base + "}"
		}
		answered := func(kind, value, answerer string) string {
			answer := `"kind":"` + kind + `"`
			if value != "" {
				answer += `,"value":"` + value + `"`
			}
			if answerer != "" {
				answer += `,"answerer":"` + answerer + `"`
			}
			return `{"state":"answered","answered_at":"2026-12-29T11:00:00Z","answer":{` + answer + `}}`
		}
		// answerWith is an answer carrying no `answerer` field, as `attention-answer` posts it.
		answerWith := func(kind, value, extra string) string {
			body := `"state":"answered","answered_at":"2026-12-29T11:00:00Z","answer":{"kind":"` + kind + `"`
			if value != "" {
				body += `,"value":"` + value + `"`
			}
			body += "}"
			if extra != "" {
				body += "," + extra
			}
			return "{" + body + "}"
		}
		board := `"answered_by":"operator","answered_client":{"automation":false,"user_agent":"Mozilla/5.0 (Macintosh) Chrome/159"}`

		ginkgo.It("treats a missing card as expired and gone", func() {
			_, found, err := read("")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(found).To(gomega.BeFalse())
		})
		ginkgo.DescribeTable("reads the card's state", func(item string, want managerapproval.Card) {
			card, found, err := read(item)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(found).To(gomega.BeTrue())
			gomega.Expect(card).To(gomega.Equal(want))
		},
			ginkgo.Entry("open card waits", open(""), managerapproval.Card{}),
			ginkgo.Entry("open card past its deadline expired",
				open(`"expires_at":"2026-12-29T11:59:59Z"`), managerapproval.Card{Expired: true}),
			ginkgo.Entry("open card with no deadline expires 24 h after creation",
				`{"state":"open","created_at":"2026-12-28T11:59:59Z"}`, managerapproval.Card{Expired: true}),
			ginkgo.Entry("open card with no deadline inside 24 h waits",
				`{"state":"open","created_at":"2026-12-28T12:00:01Z"}`, managerapproval.Card{}),
			ginkgo.Entry("reopened after a failed delivery waits",
				open(`"answer_delivery":"failed_returned","answered_at":"2026-12-29T11:00:00Z","answer":{"kind":"option","value":"confirm","answerer":"operator"}`),
				managerapproval.Card{}),
			ginkgo.Entry("self-asserted answerer operator is not a confirmation",
				answered("option", "confirm", "operator"), managerapproval.Card{ByManager: true}),
			ginkgo.Entry("self-asserted answerer manager is not a confirmation",
				answered("option", "confirm", "manager"), managerapproval.Card{ByManager: true}),
			ginkgo.Entry("operator board option answer is the operator's",
				answerWith("option", "confirm", board), managerapproval.Card{Answered: "confirm"}),
			ginkgo.Entry("attention-board arm answer is the operator's",
				answerWith("option", "confirm", `"answered_by":"attention-board","answered_client":{"automation":false,"user_agent":"Mozilla/5.0 (Macintosh) Chrome/159"}`),
				managerapproval.Card{Answered: "confirm"}),
			ginkgo.Entry("operator chooses another option", answerWith("option", "not now", board),
				managerapproval.Card{Answered: "not now"}),
			ginkgo.Entry("option answer from a manager arm is never a confirmation",
				answerWith("option", "confirm", `"answered_by":"manager","answered_client":{"automation":false,"user_agent":"Mozilla/5.0"}`),
				managerapproval.Card{ByManager: true}),
			ginkgo.Entry("option answer from the gate answerer is never a confirmation",
				answerWith("option", "confirm", `"answered_by":"supervisor:gate-answerer","answered_client":{"automation":false,"user_agent":"Mozilla/5.0"}`),
				managerapproval.Card{ByManager: true}),
			ginkgo.Entry("option answer with no client record is never a confirmation",
				answerWith("option", "confirm", `"answered_by":"operator"`),
				managerapproval.Card{ByManager: true}),
			ginkgo.Entry("scripted board answer is never a confirmation",
				answerWith("option", "confirm", `"answered_by":"operator","answered_client":{"automation":true,"user_agent":"Mozilla/5.0"}`),
				managerapproval.Card{ByManager: true}),
			ginkgo.Entry("command-line answer is never a confirmation",
				answerWith("option", "confirm", `"answered_by":"operator","answered_client":{"automation":false,"user_agent":"Go-http-client/1.1"}`),
				managerapproval.Card{ByManager: true}),
			ginkgo.Entry("board answer with no client user agent is never a confirmation",
				answerWith("option", "confirm", `"answered_by":"operator","answered_client":{"automation":false}`),
				managerapproval.Card{ByManager: true}),
			ginkgo.Entry("answer from the operator relay arm is never a confirmation",
				answerWith("option", "confirm", `"answered_by":"supervisor:attention-next","answered_client":{"automation":false,"user_agent":"Mozilla/5.0"}`),
				managerapproval.Card{ByManager: true}),
			ginkgo.Entry("answer resolved by a manager is never a confirmation",
				answerWith("option", "confirm", `"answered_by":"operator","resolved_by":"invocation:abc","answered_client":{"automation":false,"user_agent":"Mozilla/5.0"}`),
				managerapproval.Card{ByManager: true}),
			ginkgo.Entry("dismissed card declined", answerWith("skip", "", board),
				managerapproval.Card{Declined: true}),
			ginkgo.Entry("hidden card declined", answerWith("hidden", "", board),
				managerapproval.Card{Declined: true}),
			ginkgo.Entry("dismissed card without attribution is not the operator's",
				answerWith("skip", "", `"answered_by":"manager"`), managerapproval.Card{ByManager: true}),
			ginkgo.Entry("closed with no answer expired", `{"state":"closed"}`,
				managerapproval.Card{Expired: true}),
		)
	})

	ginkgo.Context("command", func() {
		run := func(v vault, input string, args ...string) (string, string, int) {
			var out, errOut bytes.Buffer
			code := managerapproval.Run(
				context.Background(), args, v, v.answers, v.cards, strings.NewReader(input), &out, &errOut)
			return out.String(), errOut.String(), code
		}
		ginkgo.It("prints the decision as JSON", func() {
			v := standard()
			payload, err := json.Marshal(map[string]any{
				"cap":        map[string]int{"live": 1, "soft": 3},
				"candidates": []managerapproval.Candidate{candidate(nil)},
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			out, errOut, code := run(v, string(payload),
				"decide", "--vault", "test", "--vault-root", v.root, "--tier", "goal", "--subject", "Fast Board")
			gomega.Expect(code).To(gomega.Equal(0), errOut)
			var decision managerapproval.Decision
			gomega.Expect(json.Unmarshal([]byte(out), &decision)).To(gomega.Succeed())
			gomega.Expect(decision.Approve).To(gomega.HaveLen(1))
		})
		ginkgo.DescribeTable("exits 2 with nothing on stdout", func(input string, args ...string) {
			out, errOut, code := run(vault{}, input, args...)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(out).To(gomega.BeEmpty())
			gomega.Expect(errOut).NotTo(gomega.BeEmpty())
		},
			ginkgo.Entry("no verb", ""),
			ginkgo.Entry("unknown tier", "{}", "decide", "--vault", "t", "--vault-root", "/x", "--subject", "A", "--tier", "fleet"),
			ginkgo.Entry("text after the request", `{"cap":{"live":1,"soft":2},"candidates":[]} more`,
				"decide", "--vault", "t", "--vault-root", "/x", "--subject", "A", "--tier", "goal"),
			ginkgo.Entry("not JSON", "nope", "decide", "--vault", "t", "--vault-root", "/x", "--subject", "A", "--tier", "goal"),
			ginkgo.Entry("no capacity", `{"candidates":[]}`,
				"decide", "--vault", "t", "--vault-root", "/x", "--subject", "A", "--tier", "goal"),
			ginkgo.Entry("a misspelt field", `{"cap":{"live":1,"soft":2},"candidates":[{"coverd_by":""}]}`,
				"decide", "--vault", "t", "--vault-root", "/x", "--subject", "A", "--tier", "goal"),
		)
	})
})

// twins is a vault holding two tasks with one title.
type twins struct{ vault }

func (twins) ListVaultFields(
	context.Context, string, string, []string,
) ([]pkg.VaultAPIRow, error) {
	return []pkg.VaultAPIRow{{ID: "1", Title: "Twin"}, {ID: "2", Title: "Twin"}}, nil
}

// coldStart is a vault whose first list read times out.
type coldStart struct {
	vault
	calls int
}

func (c *coldStart) ListVaultFields(
	ctx context.Context, kind, vaultName string, fields []string,
) ([]pkg.VaultAPIRow, error) {
	if c.calls++; c.calls == 1 {
		return nil, errors.New("timeout")
	}
	return c.vault.ListVaultFields(ctx, kind, vaultName, fields)
}

// unreadable is a vault in which one record cannot be read.
type unreadable struct {
	vault
	id string
}

func (u unreadable) Page(ctx context.Context, kind, id, vaultName string) (pkg.VaultAPIPage, error) {
	if id == u.id {
		return pkg.VaultAPIPage{}, errors.New("timeout")
	}
	return u.vault.Page(ctx, kind, id, vaultName)
}

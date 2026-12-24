// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerapproval_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"go.yaml.in/yaml/v3"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerapproval"
)

const (
	filedAt    = "2026-12-01T09:00:00+01:00"
	approvedAt = "2026-12-01T10:00:00+01:00"
	commitAt   = "2026-12-01T10:01:00+01:00"
	laterAt    = "2026-12-05T10:00:00+01:00"
)

// vault is a throwaway vault in its own git repository.
type vault struct{ root string }

func newVault() vault {
	v := vault{root: ginkgo.GinkgoT().TempDir()}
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
	return pkg.VaultAPIPage{Body: body, Members: members(body), Approval: pkg.VaultAPIApproval{
		At: word("approved_at"), By: word("approved_by"),
		For: word("approved_for"), ForItem: word("approved_for_item"),
		CriteriaConfirmedItems: word("criteria_confirmed_items"),
	}}, nil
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
	return managerapproval.Decider{
		Pages:   &managerapproval.VaultPages{Reader: v, Vault: "test"},
		History: managerapproval.GitHistory{Root: v.root},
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

	ginkgo.DescribeTable("refuses, and leaves the row in the inbox",
		func(change func(*managerapproval.Candidate), reason string) {
			expectRefused(asGoal(standard(), candidate(change)), reason)
		},
		ginkgo.Entry("a one-way step", func(c *managerapproval.Candidate) {
			c.Door = "one-way-self-contained"
		}, managerapproval.ReasonOneWay),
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
		expectRefused(asGoal(v, candidate(nil)), managerapproval.ReasonUnconfirmed)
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
			managerapproval.ReasonUnconfirmed)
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

	ginkgo.It("asks for confirmation when a topic's own item changed, for a goal in its Goals section", func() {
		v := newVault()
		v.write("23 Topics/Speed.md", approvedPage()+"# Success Criteria\n\n- [ ] SC1: The fleet is quick.\n\n## Goals\n\n- [[Next Goal]] — SC1\n\n# Completion Gate\n\n- [ ] G1 — Every goal is closed.\n")
		v.write("24 Goals/Next Goal.md", frontmatter("status: next", "phase: todo")+goalBody)
		v.settle()
		v.write("23 Topics/Speed.md", approvedPage()+"# Success Criteria\n\n- [ ] SC1: The fleet is quick everywhere.\n\n## Goals\n\n- [[Next Goal]] — SC1\n\n# Completion Gate\n\n- [ ] G1 — Every goal is closed.\n")
		v.commit(laterAt)
		decision := asTopic(v, candidate(func(c *managerapproval.Candidate) {
			c.Name, c.Kind, c.Item = "Next Goal", "goal", "SC1: The fleet is quick everywhere."
		}))
		expectRefused(decision, managerapproval.ReasonUnconfirmed)
		gomega.Expect(decision.Confirm).To(gomega.HaveLen(1))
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

		ginkgo.It("asks for an edit made between the approval and the next sync commit", func() {
			v := newVault()
			v.write("24 Goals/Fast Board.md", frontmatter("status: in_progress", "phase: planning")+goalBody)
			v.write("25 Tasks/Cache It.md", todoTask(underGoal))
			v.commit(filedAt)
			change(v)
			expectRefused(asGoal(v, rewordedRow()), managerapproval.ReasonUnconfirmed)
			gomega.Expect(asGoal(v, candidate(func(c *managerapproval.Candidate) {
				c.Item = "DoD1: Released."
			})).Approve).To(gomega.HaveLen(1))
		})
		ginkgo.It("asks once per subject and lists only the changed items", func() {
			v := standard()
			change(v)
			decision := asGoal(v, rewordedRow(), candidate(func(c *managerapproval.Candidate) {
				c.Name, c.Item = "Second", reworded
			}))
			gomega.Expect(decision.Approve).To(gomega.BeEmpty())
			gomega.Expect(decision.Refused).To(gomega.HaveLen(2))
			gomega.Expect(decision.Refused[0].Reason).To(gomega.Equal(managerapproval.ReasonUnconfirmed))
			gomega.Expect(decision.Confirm).To(gomega.HaveLen(1))
			gomega.Expect(decision.Confirm[0].Subject).To(gomega.Equal("Fast Board"))
			gomega.Expect(decision.Confirm[0].Kind).To(gomega.Equal("goal"))
			gomega.Expect(decision.Confirm[0].Items).To(gomega.Equal([]string{reworded}))
			gomega.Expect(decision.Confirm[0].Hashes).To(gomega.HaveLen(1))
			gomega.Expect(decision.Confirm[0].Hashes[0]).To(gomega.MatchRegexp(`^[0-9a-f]{12}$`))
		})
		ginkgo.It("gives one hash per changed item, the same hash on every read", func() {
			v := standard()
			change(v)
			first := asGoal(v, rewordedRow()).Confirm[0]
			again := asGoal(v, rewordedRow()).Confirm[0]
			gomega.Expect(again.Hashes).To(gomega.Equal(first.Hashes))
			gomega.Expect(again.Key).To(gomega.Equal(first.Key))
			gomega.Expect(first.Key).To(gomega.MatchRegexp(`^[0-9a-f]{12}$`))
			v.write("24 Goals/Fast Board.md", approvedPage()+strings.Replace(
				strings.Replace(goalBody, sc1, reworded, 1), "DoD1: Released.", "DoD1: Live.", 1))
			gomega.Expect(asGoal(v, rewordedRow()).Confirm[0].Key).NotTo(gomega.Equal(first.Key))
			gomega.Expect(first.Hashes[0]).NotTo(gomega.Equal("000000000000"))
		})
		ginkgo.It("still approves for the unchanged items of the same goal", func() {
			v := standard()
			change(v)
			decision := asGoal(v, candidate(func(c *managerapproval.Candidate) { c.Item = "DoD1: Released." }))
			gomega.Expect(decision.Approve).To(gomega.HaveLen(1))
			gomega.Expect(decision.Confirm).To(gomega.BeEmpty())
		})
		ginkgo.It("approves after the operator confirmed the item's hash, until the text changes again", func() {
			v := standard()
			change(v)
			hashes := asGoal(v, rewordedRow()).Confirm[0].Hashes
			confirmed := []string{"criteria_confirmed_items: " + strings.Join(hashes, ",")}
			v.write("24 Goals/Fast Board.md", approvedPage(confirmed...)+
				strings.Replace(goalBody, sc1, reworded, 1))
			gomega.Expect(asGoal(v, rewordedRow()).Approve).To(gomega.HaveLen(1))

			again := strings.Replace(reworded, "every machine", "every phone", 1)
			v.write("24 Goals/Fast Board.md", approvedPage(confirmed...)+strings.Replace(goalBody, sc1, again, 1))
			expectRefused(asGoal(v, candidate(func(c *managerapproval.Candidate) { c.Item = again })),
				managerapproval.ReasonUnconfirmed)
		})
		ginkgo.It("keeps an earlier confirmation when another item is confirmed", func() {
			v := standard()
			change(v)
			first := asGoal(v, rewordedRow()).Confirm[0].Record
			const dod = "DoD1: Released and installed."
			body := strings.Replace(strings.Replace(goalBody, sc1, reworded, 1), "DoD1: Released.", dod, 1)
			v.write("24 Goals/Fast Board.md",
				approvedPage("criteria_confirmed_items: "+first+",0123456789ab")+body)
			dodRow := candidate(func(c *managerapproval.Candidate) { c.Item = dod })
			second := asGoal(v, dodRow).Confirm[0]
			gomega.Expect(second.Items).To(gomega.Equal([]string{dod}))
			gomega.Expect(second.Record).To(gomega.Equal(first + "," + second.Hashes[0]))

			v.write("24 Goals/Fast Board.md", approvedPage("criteria_confirmed_items: "+second.Record)+body)
			gomega.Expect(asGoal(v, rewordedRow()).Approve).To(gomega.HaveLen(1))
			gomega.Expect(asGoal(v, dodRow).Approve).To(gomega.HaveLen(1))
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
				managerapproval.ReasonUnconfirmed)
		})
		ginkgo.It("does not accept a hash that matches no item, nor a bare timestamp", func() {
			v := standard()
			change(v, "criteria_confirmed_items: 0123456789ab",
				"criteria_confirmed_by: operator", "criteria_confirmed_at: "+laterAt)
			expectRefused(asGoal(v, rewordedRow()), managerapproval.ReasonUnconfirmed)
		})
		ginkgo.It("does not let a commit that batches an edit with the confirmation bless it", func() {
			v := standard()
			change(v)
			hashes := asGoal(v, rewordedRow()).Confirm[0].Hashes
			sneaked := reworded + " And nobody reviewed it."
			v.write("24 Goals/Fast Board.md", approvedPage("criteria_confirmed_items: "+hashes[0])+
				strings.Replace(goalBody, sc1, sneaked, 1))
			v.commit(laterAt)
			expectRefused(asGoal(v, candidate(func(c *managerapproval.Candidate) { c.Item = sneaked })),
				managerapproval.ReasonUnconfirmed)
		})
		ginkgo.It("counts a change in an item's indented lines", func() {
			v := standard()
			v.write("24 Goals/Fast Board.md", approvedPage()+strings.Replace(goalBody, sc1, sc1+"\n  Also phones.", 1))
			expectRefused(asGoal(v, candidate(func(c *managerapproval.Candidate) { c.Item = sc1 + " Also phones." })),
				managerapproval.ReasonUnconfirmed)
		})
		ginkgo.It("needs a confirmation when the goal has no approval date", func() {
			v := standard()
			v.write("24 Goals/Fast Board.md", frontmatter("status: in_progress", "phase: execution")+goalBody)
			decision := asGoal(v, candidate(nil))
			expectRefused(decision, managerapproval.ReasonUnconfirmed)
			gomega.Expect(decision.Confirm[0].Items).To(gomega.HaveLen(2))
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
				{Name: "Cache It", Reason: managerapproval.ReasonUnconfirmed}}))
			gomega.Expect(decision.Approve).To(gomega.HaveLen(1))
		})
	})

	ginkgo.Context("command", func() {
		run := func(v vault, input string, args ...string) (string, string, int) {
			var out, errOut bytes.Buffer
			code := managerapproval.Run(
				context.Background(), args, v, strings.NewReader(input), &out, &errOut)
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

// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionscope_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionscope"
)

func TestSessionScope(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "session-scope suite")
}

const (
	me           = "49b471f1-a8a6-48b0-b2b2-14b9cb2437e3"
	ownSession   = "aaaaaaaa-1111-4111-8111-111111111111"
	foreignSess  = "bbbbbbbb-2222-4222-8222-222222222222"
	noGoalSess   = "cccccccc-3333-4333-8333-333333333333"
	metricsSess  = "dddddddd-4444-4444-8444-444444444444"
	topicMe      = "51515151-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	fleetMe      = "81818181-dddd-4ddd-8ddd-dddddddddddd"
	workerMe     = "91919191-eeee-4eee-8eee-eeeeeeeeeeee"
	selfGoal     = "Managers Unblock Their Own Workers and Approve Routine Permissions Within Policy"
	memberGoal   = "A Member Goal"
	otherGoal    = "Some Other Goal"
	ownerVerdict = pkg.OwnershipOwner
)

func write(root, rel, content string) {
	path := filepath.Join(root, rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
}

func goalPage(front string, links []string) string {
	body := "\n# Impact\n\nstub\n\n# Tasks\n\n"
	for _, link := range links {
		body += "- [ ] [[" + link + "]] (→ SC1)\n"
	}
	return "---\n" + front + "page_type: task\n---\nTags: [[Task]]\n\n---\n" + body + "\n# Progress\n\nnothing\n"
}

func taskPage(front string) string {
	return "---\n" + front + "page_type: task\n---\nTags: [[Task]]\n\n---\n\n# Impact\n\nstub\n"
}

func ownerVerdictOf(verdict, reason string) *pkg.Ownership {
	return &pkg.Ownership{Verdict: verdict, Reason: reason, Session: "LIVE", Loop: "OK"}
}

// fixtureVaultAPI serves a temp vault tree through the vault-api row and page
// shapes the scope reads, and an outage on demand. It is test code: the fixture
// pages are parsed here, in a _test.go file.
type fixtureVaultAPI struct {
	roots   map[string]string // vault name -> root path
	listErr error
	extra   []pkg.VaultAPIRow
}

var (
	fixtureFrontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
	fixtureGoalsSection  = regexp.MustCompile(`(?ms)^## Goals\s*\n(.*?)(?:\n## |\n# |\z)`)
	fixtureGoalsItem     = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)
	fixtureSessionRe     = regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)
)

func fixtureKindDirs(kind string) []string {
	switch kind {
	case "task":
		return []string{"25 Tasks", "24 Tasks", "tasks"}
	case "goal":
		return []string{"24 Goals", "23 Goals", "goals"}
	default:
		return []string{"23 Topics", "topics"}
	}
}

func (f *fixtureVaultAPI) ListFields(
	_ context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	names := make([]string, 0, len(f.roots))
	for name := range f.roots {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := []pkg.VaultAPIRow{}
	for _, vault := range names {
		root := f.roots[vault]
		for _, dir := range fixtureKindDirs(kind) {
			entries, err := os.ReadDir(filepath.Join(root, dir))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				raw, readErr := os.ReadFile(filepath.Join(root, dir, entry.Name()))
				if readErr != nil {
					continue
				}
				fm, _ := fixtureSplit(string(raw))
				stem := strings.TrimSuffix(entry.Name(), ".md")
				rows = append(rows, pkg.VaultAPIRow{
					ID:              stem,
					Title:           stem,
					Path:            dir + "/" + entry.Name(),
					Vault:           vault,
					Status:          fixtureScalar(fm, "status"),
					SessionID:       fixtureScalar(fm, "claude_session_id"),
					Goals:           fixtureList(fm, "goals"),
					MetricsSessions: fixtureMetricsSessions(fm),
				})
			}
		}
	}
	rows = append(rows, f.extra...)
	return rows, nil
}

func (f *fixtureVaultAPI) Page(
	_ context.Context, kind, id, vault string,
) (pkg.VaultAPIPage, error) {
	root, ok := f.roots[vault]
	if !ok {
		return pkg.VaultAPIPage{}, errors.New("no such vault")
	}
	for _, row := range f.extra {
		if row.ID != id || row.Vault != vault {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(row.Path)))
		if err != nil {
			continue
		}
		_, body := fixtureSplit(string(raw))
		page := pkg.VaultAPIPage{Body: body}
		if kind == "topic" {
			page.Members = fixtureMembers(body)
		}
		return page, nil
	}
	for _, dir := range fixtureKindDirs(kind) {
		raw, err := os.ReadFile(filepath.Join(root, dir, id+".md"))
		if err != nil {
			continue
		}
		_, body := fixtureSplit(string(raw))
		page := pkg.VaultAPIPage{Body: body}
		if kind == "topic" {
			page.Members = fixtureMembers(body)
		}
		return page, nil
	}
	return pkg.VaultAPIPage{}, errors.New("no such page")
}

type fixtureVaultLister struct{ vaults []pkg.Vault }

func (l fixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return l.vaults, nil
}

type errorVaultLister struct{}

func (errorVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return nil, errors.New("vault list unavailable")
}

func fixtureSplit(text string) (string, string) {
	match := fixtureFrontmatterRe.FindStringSubmatchIndex(text)
	if match == nil {
		return "", text
	}
	return text[match[2]:match[3]], text[match[1]:]
}

func fixtureScalar(block, key string) string {
	match := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`).FindStringSubmatch(block)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

func fixtureList(block, key string) []string {
	out := []string{}
	collecting := false
	heading := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `:\s*$`)
	item := regexp.MustCompile(`^\s+-\s+(.*)$`)
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if heading.MatchString(line) {
			collecting = true
			continue
		}
		if collecting {
			if match := item.FindStringSubmatch(line); match != nil {
				value := strings.TrimSpace(match[1])
				value = strings.Trim(value, `"`)
				value = strings.Trim(value, `'`)
				out = append(out, value)
			} else if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") {
				break
			}
		}
	}
	return out
}

func fixtureMetricsSessions(block string) []string {
	start := strings.Index(block, "metrics_sessions:")
	if start < 0 {
		return nil
	}
	rest := block[start:]
	out := []string{}
	for _, match := range fixtureSessionRe.FindAllStringSubmatch(rest, -1) {
		sid := strings.Trim(match[1], `'"`)
		if sid != "" {
			out = append(out, sid)
		}
	}
	return out
}

func fixtureMembers(body string) []string {
	match := fixtureGoalsSection.FindStringSubmatch(body)
	if match == nil {
		return []string{}
	}
	members := []string{}
	for _, line := range strings.Split(match[1], "\n") {
		if hit := fixtureGoalsItem.FindStringSubmatch(line); hit != nil {
			members = append(members, strings.TrimSpace(hit[1]))
		}
	}
	return members
}

// opts wires the fixture client and lister for one vault root.
func opts(root, vaultName string, ownership *pkg.Ownership) sessionscope.LoadOptions {
	return sessionscope.LoadOptions{
		Ownership: ownership,
		VaultAPI:  &fixtureVaultAPI{roots: map[string]string{vaultName: root}},
		Vaults:    fixtureVaultLister{vaults: []pkg.Vault{{Name: vaultName, Path: root}}},
	}
}

var _ = ginkgo.Describe("session-scope", func() {
	ginkgo.It("scopes a goal manager to its tasks list and excludes foreign rows", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(root, "24 Goals/"+selfGoal+".md", goalPage("claude_session_id: "+me+"\n", []string{"Own Task"}))
		write(root, "25 Tasks/Own Task.md", taskPage("claude_session_id: "+ownSession+"\n"))
		write(root, "25 Tasks/Foreign Task.md", taskPage("claude_session_id: "+foreignSess+"\ngoals:\n    - '[[Some Other Goal]]'\n"))
		write(root, "25 Tasks/No Goal Task.md", taskPage("claude_session_id: "+noGoalSess+"\n"))
		write(root, "25 Tasks/Metrics Task.md", taskPage("claude_session_id: 99999999-9999-4999-8999-999999999999\ngoals:\n    - '[[Third Goal]]'\nmetrics_sessions:\n    - session_id: "+metricsSess+"\n"))
		scope := sessionscope.Load(context.Background(), me, []string{root},
			opts(root, "v", ownerVerdictOf(ownerVerdict, "live-armed")))
		gomega.Expect(scope.Resolved()).To(gomega.BeTrue())
		gomega.Expect(scope.SelfGoals).To(gomega.Equal([]string{selfGoal}))
		gomega.Expect(scope.OwnTitles).To(gomega.HaveKey("Own Task"))
		excluded, reason := scope.Exclusion(ownSession, me)
		gomega.Expect(excluded).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.Equal(""))
		excluded, reason = scope.Exclusion(foreignSess, me)
		gomega.Expect(excluded).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal("foreign-goal:Some Other Goal"))
		excluded, reason = scope.Exclusion(noGoalSess, me)
		gomega.Expect(excluded).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal("owner-unknown"))
		excluded, reason = scope.Exclusion(metricsSess, me)
		gomega.Expect(excluded).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal("foreign-goal:Third Goal"))
	})

	ginkgo.It("unions a topic manager's member goals and keeps its topic title", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(root, "23 Topics/The Topic.md", "---\nclaude_session_id: "+topicMe+"\n---\n\n# Impact\n\nstub\n\n## Goals\n\n- [[A Member Goal]] — supports G1\n")
		write(root, "24 Goals/"+memberGoal+".md", goalPage("claude_session_id: 12121212-1212-4212-8212-121212121212\n", []string{"Member Task"}))
		write(root, "25 Tasks/Member Task.md", taskPage("claude_session_id: "+ownSession+"\n"))
		scope := sessionscope.Load(context.Background(), topicMe, []string{root},
			opts(root, "v", ownerVerdictOf(ownerVerdict, "live-armed")))
		gomega.Expect(scope.Resolved()).To(gomega.BeTrue())
		gomega.Expect(scope.SelfTopics).To(gomega.Equal([]string{"The Topic"}))
		gomega.Expect(scope.SelfGoals).To(gomega.Equal([]string{memberGoal}))
		gomega.Expect(scope.OwnTitles).To(gomega.HaveKey("The Topic"))
		gomega.Expect(scope.OwnTitles).To(gomega.HaveKey("Member Task"))
	})

	ginkgo.It("reads rows from a nested configured tasks_dir and a configured topics_dir", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(root, "meta/tasks/Nested Task.md", taskPage("claude_session_id: "+ownSession+"\ngoals:\n    - '[["+selfGoal+"]]'\n"))
		write(root, "meta/topics/The Topic.md", "---\nclaude_session_id: "+topicMe+"\n---\n\n# Impact\n\nstub\n\n## Goals\n\n- [["+memberGoal+"]]\n")
		write(root, "24 Goals/"+selfGoal+".md", goalPage("claude_session_id: 12121212-1212-4212-8212-121212121212\n", []string{"Nested Task"}))
		write(root, "24 Goals/"+memberGoal+".md", goalPage("claude_session_id: 13131313-1313-4313-8313-131313131313\n", []string{"Nested Task"}))
		scope := sessionscope.Load(context.Background(), topicMe, []string{root}, sessionscope.LoadOptions{
			Ownership: ownerVerdictOf(ownerVerdict, "live-armed"),
			VaultAPI: &fixtureVaultAPI{
				roots: map[string]string{"v": root},
				extra: []pkg.VaultAPIRow{
					{ID: "Nested Task", Title: "Nested Task", Path: "meta/tasks/Nested Task.md", Vault: "v",
						Status: "in_progress", SessionID: ownSession, Goals: []string{"[[" + selfGoal + "]]"}},
					{ID: "The Topic", Title: "The Topic", Path: "meta/topics/The Topic.md", Vault: "v",
						SessionID: topicMe},
				},
			},
			Vaults: fixtureVaultLister{vaults: []pkg.Vault{{
				Name: "v", Path: root, TasksDir: "meta/tasks", GoalsDir: "24 Goals", TopicsDir: "meta/topics",
			}}},
		})
		gomega.Expect(scope.Resolved()).To(gomega.BeTrue())
		gomega.Expect(scope.SelfTopics).To(gomega.Equal([]string{"The Topic"}))
		gomega.Expect(scope.OwnTitles).To(gomega.HaveKey("Nested Task"))
	})

	ginkgo.It("gives the fleet manager every goal", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(root, "wm/"+fleetMe+".json", `{"branch":"fleet","resolved_at":"2026-12-17T10:00:00Z"}`)
		write(root, "24 Goals/"+selfGoal+".md", goalPage("claude_session_id: 12121212-1212-4212-8212-121212121212\n", []string{"Own Task"}))
		write(root, "25 Tasks/Own Task.md", taskPage("claude_session_id: "+ownSession+"\n"))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WORKER_MANAGER_DIR", filepath.Join(root, "wm"))
		scope := sessionscope.Load(context.Background(), fleetMe, []string{root},
			opts(root, "v", ownerVerdictOf(ownerVerdict, "live-armed")))
		gomega.Expect(scope.IsFleetManager).To(gomega.BeTrue())
		gomega.Expect(scope.ManagerScope).To(gomega.BeTrue())
		gomega.Expect(scope.SelfGoals).To(gomega.Equal([]string{selfGoal}))
	})

	ginkgo.It("leaves a not-owner manager stamp unresolved", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(root, "24 Goals/"+selfGoal+".md", goalPage("claude_session_id: "+me+"\n", []string{"Own Task"}))
		write(root, "25 Tasks/Own Task.md", taskPage("claude_session_id: "+ownSession+"\n"))
		scope := sessionscope.Load(context.Background(), me, []string{root},
			opts(root, "v", ownerVerdictOf(pkg.OwnershipNotOwner, "session DEAD, loop NONE")))
		gomega.Expect(scope.Resolved()).To(gomega.BeFalse())
		gomega.Expect(scope.Reason).To(gomega.ContainSubstring("is not an owner (session DEAD, loop NONE)"))
	})

	ginkgo.It("resolves a task-stamped worker to its own task and declared goals", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(root, "24 Goals/"+memberGoal+".md", goalPage("claude_session_id: 12121212-1212-4212-8212-121212121212\n", []string{"My Task"}))
		write(root, "25 Tasks/My Task.md", taskPage("claude_session_id: "+workerMe+"\ngoals:\n    - '[[A Member Goal]]'\n"))
		scope := sessionscope.Load(context.Background(), workerMe, []string{root},
			opts(root, "v", ownerVerdictOf(ownerVerdict, "live-armed")))
		gomega.Expect(scope.Resolved()).To(gomega.BeTrue())
		gomega.Expect(scope.SelfGoals).To(gomega.Equal([]string{memberGoal}))
		gomega.Expect(scope.OwnTitles).To(gomega.HaveKey("My Task"))
		gomega.Expect(scope.ManagerScope).To(gomega.BeFalse())
	})

	ginkgo.It("admits only own subjects and the fleet target, never self-approval", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(root, "24 Goals/"+selfGoal+".md", goalPage("claude_session_id: "+me+"\n", []string{"Own Task"}))
		write(root, "25 Tasks/Own Task.md", taskPage("claude_session_id: "+ownSession+"\n"))
		write(root, "25 Tasks/Foreign Task.md", taskPage("claude_session_id: "+foreignSess+"\ngoals:\n    - '[[Some Other Goal]]'\n"))
		scope := sessionscope.Load(context.Background(), me, []string{root},
			opts(root, "v", ownerVerdictOf(ownerVerdict, "live-armed")))
		admit, _ := scope.Admission(ownSession, me, "")
		gomega.Expect(admit).To(gomega.BeTrue())
		admit, reason := scope.Admission(me, me, "")
		gomega.Expect(admit).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.ContainSubstring("self-approval"))
		admit, reason = scope.Admission(foreignSess, me, "")
		gomega.Expect(admit).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.Equal("foreign-goal:Some Other Goal"))
		admit, _ = scope.Admission("00000000-0000-4000-8000-000000000000", me, "goal:"+selfGoal)
		gomega.Expect(admit).To(gomega.BeTrue())
	})

	ginkgo.It("reports a missing explicit vault path and falls back to probing the vaults root", func() {
		missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "missing")
		scope := sessionscope.Load(context.Background(), me, []string{missing},
			opts(missing, "v", ownerVerdictOf(ownerVerdict, "live-armed")))
		gomega.Expect(scope.Resolved()).To(gomega.BeFalse())
		gomega.Expect(scope.Reason).To(gomega.Equal("vault path does not exist: " + missing))
		cancelCtx, cancel := context.WithCancel(context.Background())
		cancel()
		cancelledDir := ginkgo.GinkgoT().TempDir()
		cancelled := sessionscope.Load(cancelCtx, me, []string{cancelledDir},
			opts(cancelledDir, "v", ownerVerdictOf(ownerVerdict, "live-armed")))
		gomega.Expect(cancelled.Resolved()).To(gomega.BeFalse())
		gomega.Expect(cancelled.Reason).To(gomega.ContainSubstring("vault walk cancelled"))

		root := ginkgo.GinkgoT().TempDir()
		write(root, "vault/24 Goals/"+selfGoal+".md", goalPage("claude_session_id: "+me+"\n", []string{"Own Task"}))
		write(root, "vault/25 Tasks/Own Task.md", taskPage("claude_session_id: "+ownSession+"\n"))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_VAULTS_ROOT", root)
		probed := sessionscope.Load(context.Background(), me, nil, sessionscope.LoadOptions{
			Ownership: ownerVerdictOf(ownerVerdict, "live-armed"),
			VaultAPI:  &fixtureVaultAPI{roots: map[string]string{"vault": filepath.Join(root, "vault")}},
			Vaults:    errorVaultLister{},
		})
		gomega.Expect(probed.Resolved()).To(gomega.BeTrue())
		gomega.Expect(probed.OwnTitles).To(gomega.HaveKey("Own Task"))
	})

	ginkgo.It("matches probed vault rows when the registered name differs from the directory name", func() {
		root := ginkgo.GinkgoT().TempDir()
		write(root, "VaultDir/24 Goals/"+selfGoal+".md", goalPage("claude_session_id: "+me+"\n", []string{"Own Task"}))
		write(root, "VaultDir/25 Tasks/Own Task.md", taskPage("claude_session_id: "+ownSession+"\n"))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_VAULTS_ROOT", root)
		probed := sessionscope.Load(context.Background(), me, nil, sessionscope.LoadOptions{
			Ownership: ownerVerdictOf(ownerVerdict, "live-armed"),
			VaultAPI:  &fixtureVaultAPI{roots: map[string]string{"registered-name": filepath.Join(root, "VaultDir")}},
			Vaults:    errorVaultLister{},
		})
		gomega.Expect(probed.Resolved()).To(gomega.BeTrue())
		gomega.Expect(probed.OwnTitles).To(gomega.HaveKey("Own Task"))
	})
	ginkgo.It("fails closed on a vault-api outage", func() {
		root := ginkgo.GinkgoT().TempDir()
		scope := sessionscope.Load(context.Background(), me, []string{root}, sessionscope.LoadOptions{
			Ownership: ownerVerdictOf(ownerVerdict, "live-armed"),
			VaultAPI:  &fixtureVaultAPI{roots: map[string]string{"v": root}, listErr: pkg.ErrVaultAPIUnavailable},
			Vaults:    fixtureVaultLister{vaults: []pkg.Vault{{Name: "v", Path: root}}},
		})
		gomega.Expect(scope.Resolved()).To(gomega.BeFalse())
		gomega.Expect(scope.Reason).To(gomega.ContainSubstring("vault-api"))
	})

	ginkgo.It("resolves the keeper through the ownership probes and caches it", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		write(vault, "24 Goals/"+memberGoal+".md", goalPage("claude_session_id: 12121212-1212-4212-8212-121212121212\n", []string{"My Task"}))
		write(vault, "25 Tasks/My Task.md", taskPage("claude_session_id: "+ownSession+"\ngoals:\n    - '[[A Member Goal]]'\n"))
		scope := sessionscope.Load(context.Background(), me, []string{vault},
			opts(vault, "v", ownerVerdictOf(ownerVerdict, "live-armed")))
		probes := pkg.OwnershipProbes{
			SessionVerdict: func(ctx context.Context, sessionID string) (string, error) {
				return pkg.SessionVerdictLive, nil
			},
			LoopState: func(ctx context.Context, subject, branch, vault string) (string, string, error) {
				return pkg.LoopStateOK, "", nil
			},
			PageLister: keeperLister{rows: []pkg.VaultAPIRow{{
				Vault: "vault", Path: "24 Goals/" + memberGoal + ".md",
				SessionID: "12121212-1212-4212-8212-121212121212",
			}}},
		}
		tier, own := scope.KeeperOf(context.Background(), probes, ownSession, time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
		gomega.Expect(tier).To(gomega.Equal("goal"))
		gomega.Expect(own).NotTo(gomega.BeNil())
		gomega.Expect(own.IsOwner()).To(gomega.BeTrue())
		tier, own = scope.KeeperOf(context.Background(), probes, "00000000-0000-4000-8000-000000000000", time.Now())
		gomega.Expect(tier).To(gomega.Equal(""))
		gomega.Expect(own).To(gomega.BeNil())
	})
})

type keeperLister struct {
	rows []pkg.VaultAPIRow
}

func (k keeperLister) ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return k.rows, nil
}

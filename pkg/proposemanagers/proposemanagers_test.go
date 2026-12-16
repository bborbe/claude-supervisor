// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/proposemanagers"
)

func TestProposeManagers(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Propose Managers Suite")
}

type parityCap struct {
	Soft       *int   `json:"soft"`
	Hard       *int   `json:"hard"`
	Source     string `json:"source"`
	HardSource string `json:"hardSource"`
}

type parityLive struct {
	Labels        []string   `json:"labels"`
	Registrations [][]string `json:"registrations"`
}

type parityStep struct {
	Args       []string               `json:"args"`
	Stdout     string                 `json:"stdout"`
	Stderr     string                 `json:"stderr"`
	Exit       int                    `json:"exit"`
	Posted     []proposemanagers.Card `json:"posted"`
	StateFiles map[string]string      `json:"state_files"`
}

type parityCase struct {
	Name     string          `json:"name"`
	Cap      *parityCap      `json:"cap"`
	Live     *parityLive     `json:"live"`
	Liveness map[string]bool `json:"liveness"`
	Steps    []parityStep    `json:"steps"`
}

type parityPure struct {
	KeySlugs map[string]string `json:"key_slugs"`
	Classify []struct {
		Phase *string `json:"phase"`
		Token string  `json:"token"`
	} `json:"classify"`
	GoalNames []struct {
		Link string `json:"link"`
		Goal string `json:"goal"`
	} `json:"goal_names"`
	CardFor []struct {
		Candidate proposemanagers.Candidate `json:"candidate"`
		Free      *int                      `json:"free"`
		Cap       *int                      `json:"cap"`
		Card      proposemanagers.Card      `json:"card"`
	} `json:"card_for"`
	Verdict []struct {
		Name         string            `json:"name"`
		Snapshot     map[string]any    `json:"snapshot"`
		Rows         []string          `json:"rows"`
		Startability map[string]string `json:"startability"`
		Token        string            `json:"token"`
		Reason       string            `json:"reason"`
	} `json:"verdict"`
	Managed []struct {
		Name          string          `json:"name"`
		Titles        []string        `json:"titles"`
		Labels        []string        `json:"labels"`
		Registrations [][]string      `json:"registrations"`
		Vault         *string         `json:"vault"`
		Liveness      map[string]bool `json:"liveness"`
		Managed       bool            `json:"managed"`
	} `json:"managed"`
	CapCards []struct {
		Free  *int     `json:"free"`
		Goals []string `json:"goals"`
	} `json:"cap_cards"`
	KeyCollisions []struct {
		Name       string                      `json:"name"`
		Candidates []proposemanagers.Candidate `json:"candidates"`
		Collisions map[string][]string         `json:"collisions"`
	} `json:"key_collisions"`
	Scan []struct {
		Goal         string  `json:"goal"`
		Title        string  `json:"title"`
		Phase        *string `json:"phase"`
		Startability string  `json:"startability"`
		Vault        string  `json:"vault"`
	} `json:"scan"`
	Topics            map[string][]string `json:"topics"`
	LiveManagerLabels []struct {
		Name   string   `json:"name"`
		Board  string   `json:"board"`
		Labels []string `json:"labels"`
		OK     bool     `json:"ok"`
	} `json:"live_manager_labels"`
	LiveRegistrations []struct {
		Name          string     `json:"name"`
		Board         string     `json:"board"`
		Registrations [][]string `json:"registrations"`
	} `json:"live_registrations"`
	RegistrationByID []struct {
		SessionID    any      `json:"session_id"`
		Registration []string `json:"registration"`
	} `json:"registration_by_id"`
}

type parityFile struct {
	Now   string       `json:"now"`
	Cases []parityCase `json:"cases"`
	Pure  parityPure   `json:"pure"`
}

func loadParity() parityFile {
	ginkgo.GinkgoHelper()
	body, err := os.ReadFile(filepath.Join("testdata", "python_parity.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var parity parityFile
	gomega.Expect(json.Unmarshal(body, &parity)).To(gomega.Succeed())
	return parity
}

// resolveToken maps a captured argument token to the fixture's absolute path.
func resolveToken(arg string) string {
	ginkgo.GinkgoHelper()
	tokens := map[string]string{
		"$VAULT_TASKS":       filepath.Join("testdata", "vault", "25 Tasks"),
		"$REPOST_TASKS":      filepath.Join("testdata", "repost", "vault", "25 Tasks"),
		"$COLLISION_A_TASKS": filepath.Join("testdata", "collision", "vault-a", "25 Tasks"),
		"$COLLISION_B_TASKS": filepath.Join("testdata", "collision", "vault-b", "25 Tasks"),
	}
	if path, ok := tokens[arg]; ok {
		absolute, err := filepath.Abs(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return absolute
	}
	return arg
}

func resolveArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, arg := range args {
		out = append(out, resolveToken(arg))
	}
	return out
}

func registrationsFrom(raw [][]string) []proposemanagers.Registration {
	out := make([]proposemanagers.Registration, 0, len(raw))
	for _, entry := range raw {
		registration := proposemanagers.Registration{}
		if len(entry) > 0 {
			registration.Subject = entry[0]
		}
		if len(entry) > 1 {
			registration.Branch = entry[1]
		}
		if len(entry) > 2 {
			registration.Vault = entry[2]
		}
		out = append(out, registration)
	}
	return out
}

// snapshotStateFiles reads the state dir into filename -> content.
func snapshotStateFiles(dir string) map[string]string {
	ginkgo.GinkgoHelper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		out[entry.Name()] = string(data)
	}
	return out
}

var _ = ginkgo.Describe("propose-managers parity with the Python oracle", func() {
	var parity parityFile

	ginkgo.BeforeEach(func() {
		parity = loadParity()
	})

	ginkgo.It("main matches the Python stdout, stderr, exit code, posted cards and state files", func() {
		gomega.Expect(parity.Cases).NotTo(gomega.BeEmpty())
		for _, testCase := range parity.Cases {
			stateDir := ginkgo.GinkgoT().TempDir()
			for index, step := range testCase.Steps {
				posted := []proposemanagers.Card{}
				inputs := proposemanagers.Inputs{
					ResolveCap: func() (*proposemanagers.Cap, bool) {
						if testCase.Cap == nil {
							return nil, false
						}
						return &proposemanagers.Cap{
							Soft:       testCase.Cap.Soft,
							Hard:       testCase.Cap.Hard,
							Source:     testCase.Cap.Source,
							HardSource: testCase.Cap.HardSource,
						}, true
					},
					LiveManagers: func() (*proposemanagers.LiveManagers, bool) {
						if testCase.Live == nil {
							return nil, false
						}
						return &proposemanagers.LiveManagers{
							Labels:        testCase.Live.Labels,
							Registrations: registrationsFrom(testCase.Live.Registrations),
						}, true
					},
					LivenessOk: func(subject, _ string) bool {
						return testCase.Liveness[subject]
					},
					Post: func(card proposemanagers.Card) (string, bool) {
						posted = append(posted, card)
						return fmt.Sprintf("id-%d", len(posted)), true
					},
					StateDir: stateDir,
				}
				var stdout, stderr bytes.Buffer
				exit := proposemanagers.Main(resolveArgs(step.Args), proposemanagers.MainDeps{
					Stdout: &stdout,
					Stderr: &stderr,
					Inputs: inputs,
				})
				label := testCase.Name + " step " + fmt.Sprintf("%d", index)
				gomega.Expect(exit).To(gomega.Equal(step.Exit), label)
				gomega.Expect(stdout.String()).To(gomega.Equal(step.Stdout), label)
				gomega.Expect(stderr.String()).To(gomega.Equal(step.Stderr), label)
				gomega.Expect(posted).To(gomega.Equal(step.Posted), label)
				gomega.Expect(snapshotStateFiles(stateDir)).To(gomega.Equal(step.StateFiles), label)
			}
		}
	})

	ginkgo.It("key slugs match", func() {
		for key, slug := range parity.Pure.KeySlugs {
			gomega.Expect(proposemanagers.KeySlug(key)).To(gomega.Equal(slug), key)
		}
	})

	ginkgo.It("classify matches", func() {
		for _, entry := range parity.Pure.Classify {
			gomega.Expect(proposemanagers.Classify(entry.Phase)).To(gomega.Equal(entry.Token), fmt.Sprint(entry.Phase))
		}
	})

	ginkgo.It("goal names match", func() {
		for _, entry := range parity.Pure.GoalNames {
			gomega.Expect(proposemanagers.GoalName(entry.Link)).To(gomega.Equal(entry.Goal), entry.Link)
		}
	})

	ginkgo.It("card_for matches", func() {
		for _, entry := range parity.Pure.CardFor {
			card := proposemanagers.CardFor(entry.Candidate, entry.Free, entry.Cap)
			gomega.Expect(card).To(gomega.Equal(entry.Card), entry.Candidate.Goal)
		}
	})

	ginkgo.It("verdict matches every arm", func() {
		for _, entry := range parity.Pure.Verdict {
			token, reason := proposemanagers.Verdict(entry.Snapshot, entry.Rows, entry.Startability)
			gomega.Expect(token).To(gomega.Equal(entry.Token), entry.Name)
			gomega.Expect(reason).To(gomega.Equal(entry.Reason), entry.Name)
		}
	})

	ginkgo.It("managed matches every name and registration rule", func() {
		for _, entry := range parity.Pure.Managed {
			vault := ""
			if entry.Vault != nil {
				vault = *entry.Vault
			}
			got := proposemanagers.Managed(
				entry.Titles, entry.Labels, registrationsFrom(entry.Registrations),
				vault,
				func(subject, _ string) bool { return entry.Liveness[subject] },
			)
			gomega.Expect(got).To(gomega.Equal(entry.Managed), entry.Name)
		}
	})

	ginkgo.It("cap_cards matches", func() {
		candidates := make([]proposemanagers.Candidate, 0, 5)
		for n := 0; n < 5; n++ {
			priority := n
			candidates = append(candidates, proposemanagers.Candidate{
				Goal: fmt.Sprintf("G%d", n), Vault: "v", Approved: 2, Tasks: []string{},
				Priority: &priority,
			})
		}
		for _, entry := range parity.Pure.CapCards {
			got := proposemanagers.CapCards(candidates, entry.Free)
			goals := make([]string, 0, len(got))
			for _, candidate := range got {
				goals = append(goals, candidate.Goal)
			}
			gomega.Expect(goals).To(gomega.Equal(entry.Goals), fmt.Sprint(entry.Free))
		}
	})

	ginkgo.It("key_collisions matches", func() {
		for _, entry := range parity.Pure.KeyCollisions {
			got := proposemanagers.KeyCollisions(entry.Candidates)
			gomega.Expect(got).To(gomega.Equal(entry.Collisions), entry.Name)
		}
	})

	ginkgo.It("scan matches the Python rows", func() {
		vault := proposemanagers.Vault{
			Name:      "vault",
			TasksDir:  resolveToken("$VAULT_TASKS"),
			GoalsDir:  absPath("testdata", "vault", "24 Goals"),
			TopicsDir: absPath("testdata", "vault", "23 Topics"),
		}
		rows := proposemanagers.Scan([]proposemanagers.Vault{vault})
		type scanRow struct {
			Goal         string
			Title        string
			Phase        *string
			Startability string
			Vault        string
		}
		got := make([]scanRow, 0, len(rows))
		for _, row := range rows {
			got = append(got, scanRow{
				Goal: row.Goal, Title: row.Title, Phase: row.Phase,
				Startability: row.Startability, Vault: row.Vault.Name,
			})
		}
		expected := make([]scanRow, 0, len(parity.Pure.Scan))
		for _, entry := range parity.Pure.Scan {
			expected = append(expected, scanRow{
				Goal: entry.Goal, Title: entry.Title, Phase: entry.Phase,
				Startability: entry.Startability, Vault: entry.Vault,
			})
		}
		gomega.Expect(got).To(gomega.Equal(expected))
	})

	ginkgo.It("topics match the Python map", func() {
		vault := proposemanagers.Vault{
			Name:      "vault",
			TasksDir:  resolveToken("$VAULT_TASKS"),
			GoalsDir:  absPath("testdata", "vault", "24 Goals"),
			TopicsDir: absPath("testdata", "vault", "23 Topics"),
		}
		raw := proposemanagers.TopicsByGoal(vault)
		got := map[string][]string{}
		for goal, names := range raw {
			list := make([]string, 0, len(names))
			for name := range names {
				list = append(list, name)
			}
			sort.Strings(list)
			got[goal] = list
		}
		gomega.Expect(got).To(gomega.Equal(parity.Pure.Topics))
	})

	ginkgo.It("live_manager_labels matches", func() {
		for _, entry := range parity.Pure.LiveManagerLabels {
			labels, ok := proposemanagers.LiveManagerLabels(entry.Board)
			gomega.Expect(ok).To(gomega.Equal(entry.OK), entry.Name)
			gomega.Expect(labels).To(gomega.Equal(entry.Labels), entry.Name)
		}
	})

	ginkgo.It("live_registrations matches", func() {
		workerDir := ginkgo.GinkgoT().TempDir()
		writeFile(workerDir, "sid-1.json", `{"subject":"A Goal","branch":"goal","vault":"private-personal"}`)
		writeFile(workerDir, "root.json", `{"subject":"Fleet Manager","branch":"fleet"}`)
		writeFile(workerDir, "typed.json", `{"subject":123,"branch":"goal"}`)
		writeFile(workerDir, "odd.json", "null")
		for _, entry := range parity.Pure.LiveRegistrations {
			got := proposemanagers.LiveRegistrations(entry.Board, workerDir)
			expected := registrationsFrom(entry.Registrations)
			gomega.Expect(got).To(gomega.Equal(expected), entry.Name)
		}
	})

	ginkgo.It("registration_by_id matches", func() {
		workerDir := ginkgo.GinkgoT().TempDir()
		writeFile(workerDir, "sid-1.json", `{"subject":"A Goal","branch":"goal","vault":"private-personal"}`)
		writeFile(workerDir, "root.json", `{"subject":"Fleet Manager","branch":"fleet"}`)
		writeFile(workerDir, "typed.json", `{"subject":123,"branch":"goal"}`)
		writeFile(workerDir, "odd.json", "null")
		for _, entry := range parity.Pure.RegistrationByID {
			sessionID, ok := entry.SessionID.(string)
			if !ok {
				gomega.Expect(entry.Registration).To(gomega.BeNil())
				continue
			}
			registration, found := proposemanagers.RegistrationFromID(workerDir, sessionID)
			if entry.Registration == nil {
				gomega.Expect(found).To(gomega.BeFalse(), sessionID)
				continue
			}
			gomega.Expect(found).To(gomega.BeTrue(), sessionID)
			gomega.Expect([]string{
				registration.Subject, registration.Branch, registration.Vault,
			}).To(gomega.Equal(entry.Registration), sessionID)
		}
	})
})

func absPath(parts ...string) string {
	path := filepath.Join(parts...)
	absolute, err := filepath.Abs(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return absolute
}

func writeFile(dir, name, content string) {
	gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("propose-managers refusals and state", func() {
	ginkgo.It("refuses a missing tasks dir", func() {
		var stdout, stderr bytes.Buffer
		exit := proposemanagers.Main(
			[]string{"--tasks-dir", filepath.Join("testdata", "missing", "25 Tasks")},
			proposemanagers.MainDeps{Stdout: &stdout, Stderr: &stderr},
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("UNKNOWN — tasks dir not found: "))
		gomega.Expect(stdout.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses --clear without --goal", func() {
		var stdout, stderr bytes.Buffer
		exit := proposemanagers.Main(
			[]string{"--clear"},
			proposemanagers.MainDeps{Stdout: &stdout, Stderr: &stderr},
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.Equal("UNKNOWN — --clear needs --goal\n"))
	})

	ginkgo.It("refuses a corrupt state file with a reason", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(stateDir, proposemanagers.KeySlug("fleet-propose-manager:G")+".json")
		gomega.Expect(os.WriteFile(path, []byte("{]"), 0o644)).To(gomega.Succeed())
		snapshot, reason, refused := proposemanagers.LoadState(stateDir, "fleet-propose-manager:G")
		gomega.Expect(refused).To(gomega.BeTrue())
		gomega.Expect(snapshot).To(gomega.BeNil())
		gomega.Expect(reason).To(gomega.ContainSubstring("is unreadable"))
	})

	ginkgo.It("refuses a state whose row_set is not a list", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(stateDir, proposemanagers.KeySlug("fleet-propose-manager:G")+".json")
		gomega.Expect(os.WriteFile(path, []byte(`{"row_set":"a"}`), 0o644)).To(gomega.Succeed())
		_, reason, refused := proposemanagers.LoadState(stateDir, "fleet-propose-manager:G")
		gomega.Expect(refused).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.ContainSubstring("has a str `row_set`; the file is corrupt"))
	})

	ginkgo.It("refuses a state with a non-string startability value", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(stateDir, proposemanagers.KeySlug("fleet-propose-manager:G")+".json")
		gomega.Expect(os.WriteFile(path, []byte(`{"startability":{"a":1}}`), 0o644)).To(gomega.Succeed())
		_, reason, refused := proposemanagers.LoadState(stateDir, "fleet-propose-manager:G")
		gomega.Expect(refused).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.ContainSubstring("non-string startability value"))
	})

	ginkgo.It("writes and reads a snapshot round-trip", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		candidate := proposemanagers.Candidate{
			Goal: "G", Vault: "vault", Rows: []string{"a", "b"},
			Startability: map[string]string{"a": "startable", "b": "unstartable"},
		}
		path, err := proposemanagers.WriteState(stateDir, candidate, "id-9", "2026-12-16T10:00:00+00:00")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(path).To(gomega.Equal(
			filepath.Join(stateDir, proposemanagers.KeySlug("fleet-propose-manager:G")+".json")))
		snapshot, reason, refused := proposemanagers.LoadState(stateDir, "fleet-propose-manager:G")
		gomega.Expect(refused).To(gomega.BeFalse(), reason)
		gomega.Expect(snapshot["card_item_id"]).To(gomega.Equal("id-9"))
	})

	ginkgo.It("clear removes both of a goal's snapshots", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		candidate := proposemanagers.Candidate{
			Goal: "G", Vault: "vault", Rows: []string{"a"},
			Startability: map[string]string{"a": "startable"},
		}
		_, err := proposemanagers.WriteState(stateDir, candidate, "id-1", "2026-12-16T10:00:00+00:00")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(proposemanagers.ClearState(stateDir, "G")).To(gomega.BeTrue())
		gomega.Expect(proposemanagers.ClearState(stateDir, "G")).To(gomega.BeFalse())
	})

	ginkgo.It("vaults_from_entries names a skipped vault", func() {
		var stderr bytes.Buffer
		vaults := proposemanagers.VaultsFromEntries([]proposemanagers.VaultEntry{
			{Name: "missing", Path: filepath.Join("testdata", "does-not-exist"), TasksDir: "25 Tasks"},
		}, &stderr)
		gomega.Expect(vaults).To(gomega.BeEmpty())
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring(
			"⚠️ skipped vault with no tasks dir: missing ("))
	})

	ginkgo.It("slug refuses an unknown branch", func() {
		_, err := proposemanagers.Slug("A Goal", "not-a-branch")
		gomega.Expect(err).To(gomega.HaveOccurred())
		slug, err := proposemanagers.Slug("A Goal", "goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(slug).To(gomega.Equal("goal--a-goal"))
	})

	ginkgo.It("post failure exits 2", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		var stdout, stderr bytes.Buffer
		exit := proposemanagers.Main(
			[]string{"--tasks-dir", resolveToken("$VAULT_TASKS"), "--post", "--now", "2026-12-16T10:00:00+00:00"},
			proposemanagers.MainDeps{
				Stdout: &stdout, Stderr: &stderr,
				Inputs: proposemanagers.Inputs{
					ResolveCap: func() (*proposemanagers.Cap, bool) {
						soft, hard := 4, 6
						return &proposemanagers.Cap{Soft: &soft, Hard: &hard, Source: "config", HardSource: "config"}, true
					},
					LiveManagers: func() (*proposemanagers.LiveManagers, bool) {
						return &proposemanagers.LiveManagers{Labels: []string{}, Registrations: []proposemanagers.Registration{}}, true
					},
					LivenessOk: func(string, string) bool { return false },
					Post:       func(proposemanagers.Card) (string, bool) { return "", false },
					StateDir:   stateDir,
				},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("card:"))
		gomega.Expect(stderr.String()).To(gomega.BeEmpty())
	})
})

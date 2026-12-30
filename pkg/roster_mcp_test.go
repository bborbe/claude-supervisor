// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/a2a"
)

// rosterForServer builds a server over one own row and one rehydrated row.
func rosterForServer() *RosterToolServer {
	supervisor := &rosterSupervisor{sessions: []Session{
		{ID: "own-session", Cwd: "/tmp", StartedAt: time.Now()},
	}}
	ledger := &rosterLedger{rows: []LedgerRow{
		{SessionID: "foreignsession01", AgentID: "agent_1", Label: "elsewhere"},
	}}
	liveness := &rosterLiveness{live: map[string]struct{}{"foreignsession01": {}}}
	return &RosterToolServer{
		Roster:     NewRoster(supervisor, ledger, liveness, nil, nil),
		Supervisor: supervisor,
	}
}

// compactTranscripts is a TranscriptReader returning one fixed state for every
// session — enough to give a roster row a last_message.
type compactTranscripts struct {
	state *TranscriptState
}

func (c *compactTranscripts) State(
	context.Context,
	string,
	*string,
) (*TranscriptState, error) {
	return c.state, nil
}

func (c *compactTranscripts) Answered(
	context.Context,
	string,
	*string,
	string,
) (bool, error) {
	return false, nil
}

// compactRegistry is a SessionRegistry listing the entries it was given.
type compactRegistry struct {
	entries []RegistryEntry
}

func (c *compactRegistry) Status(context.Context, string) (*string, error) { return nil, nil }

func (c *compactRegistry) Cwd(context.Context, string) (*string, error) { return nil, nil }

func (c *compactRegistry) Live(context.Context) ([]RegistryEntry, error) {
	return c.entries, nil
}

func (c *compactRegistry) Entries(context.Context) ([]RegistryEntry, error) {
	return c.entries, nil
}

func (c *compactRegistry) Named(context.Context, string) ([]string, error) { return nil, nil }

func (c *compactRegistry) NamesForSession(
	context.Context,
	string,
) ([]string, error) {
	return nil, nil
}

func (c *compactRegistry) Location(context.Context, string) (string, error) {
	return "", nil
}

// postRPC sends one JSON-RPC body, with the session header when given.
func postRPC(
	server *RosterToolServer,
	body string,
	sessionID string,
) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/supervisor/mcp", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Host = "localhost"
	if sessionID != "" {
		request.Header.Set(SessionHeader, sessionID)
	}
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	return recorder
}

var _ = ginkgo.Describe("RosterToolServer", func() {
	ginkgo.It("serves the handshake and tools/list with no session header", func() {
		server := rosterForServer()

		handshake := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
			"",
		)
		gomega.Expect(handshake.Code).To(gomega.Equal(http.StatusOK))

		listing := postRPC(server, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "")
		gomega.Expect(listing.Code).To(gomega.Equal(http.StatusOK))
		var body struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		gomega.Expect(json.Unmarshal(listing.Body.Bytes(), &body)).To(gomega.Succeed())
		// A missing attribution header must not cost the session its tools: the
		// handshake and the listing need no session at all.
		gomega.Expect(body.Result.Tools).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("refuses only the call that records its caller, naming the refusal", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call",`+
				`"params":{"name":"answer_permission","arguments":{"agent_id":"nobody"}}}`,
			"",
		)

		// A failed tool is a successful call carrying isError: the refusal is
		// attributed to this one call, and the handshake is untouched.
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		var body struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		gomega.Expect(json.Unmarshal(recorder.Body.Bytes(), &body)).To(gomega.Succeed())
		gomega.Expect(body.Result.IsError).To(gomega.BeTrue())
		gomega.Expect(body.Result.Content).NotTo(gomega.BeEmpty())
		// A named code, never a defaulted session: an unattributed call would be
		// recorded against a session that does not exist.
		gomega.Expect(body.Result.Content[0].Text).To(gomega.ContainSubstring("missing_session_header"))
	})

	ginkgo.It("lists exactly the twenty roster tools", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var body struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		gomega.Expect(json.Unmarshal(recorder.Body.Bytes(), &body)).To(gomega.Succeed())
		names := make([]string, 0, len(body.Result.Tools))
		for _, tool := range body.Result.Tools {
			names = append(names, tool.Name)
		}
		gomega.Expect(names).To(gomega.ConsistOf(
			"list_agents", "agent_status", "stop_agent",
			"spawn_agent", "send_agent_message", "set_agent_permission_mode",
			"answer_permission", "await_permission", "pending_permissions",
			"read_push_config", "run_slash_command", "set_goal", "open_rows", "reload_fleet",
			"fleet_slash_command", "fleet_set_goal", "manager_census", "manager_drive",
			"manager_park", "restart_session",
		))
	})

	ginkgo.It("refuses manager_park by name when no parker is wired", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"manager_park","arguments":{"session_id":"s1"}}}`,
			"",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring(`"isError":true`))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("manager_park is not wired"))
	})

	ginkgo.It("refuses manager_drive by name when no driver is wired", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"manager_drive","arguments":{"session_id":"s1"}}}`,
			"",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring(`"isError":true`))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("manager_drive is not wired"))
	})

	ginkgo.It("refuses manager_census by name when no census is wired", func() {
		// Read-only, so it needs no session header — and a daemon that did not wire
		// the census refuses the tool rather than answering an empty fleet.
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"manager_census","arguments":{}}}`,
			"",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring(`"isError":true`))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("manager_census is not wired"))
	})

	ginkgo.It("requires rows in the open_rows schema", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var body struct {
			Result struct {
				Tools []struct {
					Name        string `json:"name"`
					InputSchema struct {
						Required []string `json:"required"`
					} `json:"inputSchema"`
				} `json:"tools"`
			} `json:"result"`
		}
		gomega.Expect(json.Unmarshal(recorder.Body.Bytes(), &body)).To(gomega.Succeed())
		found := false
		for _, tool := range body.Result.Tools {
			if tool.Name != "open_rows" {
				continue
			}
			found = true
			gomega.Expect(tool.InputSchema.Required).To(gomega.ContainElement("rows"))
		}
		gomega.Expect(found).To(gomega.BeTrue(), "tools/list carries no open_rows definition")
	})

	ginkgo.It("refuses open_rows by name when no surface is wired", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"open_rows","arguments":{"rows":[]}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring(`"isError":true`))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("not wired"))
	})

	ginkgo.It("refuses read_push_config by name when no A2A controller is wired", func() {
		// A daemon started without a controller serves the tool and refuses it:
		// an empty list here would read as "the worker holds nothing".
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"read_push_config","arguments":{"agent_id":"agent_1"}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("not wired"))
	})

	ginkgo.It("routes read_push_config to the A2A manager, which refuses an unknown agent", func() {
		server := rosterForServer()
		server.A2A = a2a.NewManager(nil, nil, a2a.Config{})
		recorder := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+
				`{"name":"read_push_config","arguments":{"agent_id":"agent_1"}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("unknown agent"))
	})

	ginkgo.It("returns a foreign worker alongside its own", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_agents","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("foreignsession01"))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring(`\"rehydrated\":true`))
	})

	ginkgo.It("omits last_message in compact mode and keeps the ownership fields", func() {
		server := rosterForServer()
		lastMessage := "a full closer panel that no ownership join reads"
		// A registry entry gives the row its cwd, and the transcript reader gives
		// it a last_message — without one the field is null and the assertions
		// below could not tell an omitted field from an absent value.
		server.Roster = NewRoster(
			server.Supervisor,
			&rosterLedger{rows: []LedgerRow{
				{SessionID: "foreignsession01", AgentID: "agent_1", Label: "elsewhere"},
			}},
			&rosterLiveness{live: map[string]struct{}{"foreignsession01": {}}},
			&compactTranscripts{state: &TranscriptState{LastMessage: &lastMessage}},
			&compactRegistry{entries: []RegistryEntry{
				{SessionID: "own-session", Status: "busy", Cwd: "/tmp"},
			}},
		)

		full := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_agents","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(full.Body.String()).To(gomega.ContainSubstring(`\"last_message\":\"` + lastMessage))
		gomega.Expect(full.Body.String()).To(gomega.ContainSubstring(`\"session_id\":\"own-session\"`))

		compact := postRPC(
			server,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_agents","arguments":{"compact":true}}}`,
			"caller-session",
		)
		gomega.Expect(compact.Body.String()).NotTo(gomega.ContainSubstring("last_message"))
		// The fields the step-9 ownership guardrail joins on are carried: the
		// session id, the label and the registry status.
		gomega.Expect(compact.Body.String()).To(gomega.ContainSubstring(`\"session_id\":\"own-session\"`))
		gomega.Expect(compact.Body.String()).To(gomega.ContainSubstring(`\"label\"`))
		gomega.Expect(compact.Body.String()).To(gomega.ContainSubstring(`\"session_status\":\"busy\"`))
	})

	ginkgo.It("refuses stop_agent on a session this wrapper did not spawn", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"stop_agent","arguments":{"agent_id":"agent_1~foreigns"}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var body struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		gomega.Expect(json.Unmarshal(recorder.Body.Bytes(), &body)).To(gomega.Succeed())
		gomega.Expect(body.Result.IsError).To(gomega.BeTrue())
		gomega.Expect(body.Result.Content[0].Text).
			To(gomega.ContainSubstring("acts only on a session this wrapper spawned"))
	})

	ginkgo.It("reports an unknown agent id as a tool error, not a transport fault", func() {
		recorder := postRPC(
			rosterForServer(),
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agent_status","arguments":{"agent_id":"nobody"}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		// isError is a field of the RESULT, so it is not escaped the way the
		// nested row JSON is.
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring(`"isError":true`))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("unknown agent"))
	})

	ginkgo.It("carries the command of a Bash park so a manager answers without a second read", func() {
		server := rosterForServer()
		server.Supervisor = &rosterSupervisor{sessions: []Session{
			{ID: "w-bash", Cwd: "/tmp", Question: &Question{
				RequestID: "r1", Kind: AnswerKindPermission, ToolName: "Bash",
				Input: map[string]any{"command": "git push origin fix/x", "description": "push"},
			}},
			{ID: "w-write", Cwd: "/tmp", Question: &Question{
				RequestID: "r2", Kind: AnswerKindPermission, ToolName: "Write",
				Input: map[string]any{"file_path": "/tmp/scratch.py", "content": "SECRET"},
			}},
		}}
		recorder := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pending_permissions","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var body struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		gomega.Expect(json.Unmarshal(recorder.Body.Bytes(), &body)).To(gomega.Succeed())
		gomega.Expect(body.Result.Content).NotTo(gomega.BeEmpty())

		var rows []map[string]any
		gomega.Expect(json.Unmarshal([]byte(body.Result.Content[0].Text), &rows)).To(gomega.Succeed())
		gomega.Expect(rows).To(gomega.HaveLen(2))

		byAgent := map[string]map[string]any{}
		for _, row := range rows {
			id, ok := row["agent_id"].(string)
			gomega.Expect(ok).To(gomega.BeTrue(), "a pending row carries no string agent_id")
			byAgent[id] = row
		}
		gomega.Expect(byAgent["w-bash"]["command"]).To(gomega.Equal("git push origin fix/x"))
		gomega.Expect(byAgent["w-write"]["file_path"]).To(gomega.Equal("/tmp/scratch.py"))
		// Only the identifying path is surfaced — a Write's content must never
		// reach the pending list, or a manager could read the file's body.
		gomega.Expect(byAgent["w-write"]).NotTo(gomega.HaveKey("content"))
	})
})

// ⚠️ SC3 (2026-12-08): a task-bearing spawn with no `vault` must be refused BEFORE
// startHeadless. The pre-fix behaviour started the child and only then reported a
// failed bind, so the caller got a live worker whose task still read `next` and
// whose open PR read UNOWNED. The two cases below are the pair that makes the gate
// discriminating: the first proves nothing starts without a vault, the second
// proves the same call still starts a session once the vault is named.
var _ = ginkgo.Describe("RosterToolServer.spawnLocalAgent refuses a task-bearing spawn with no vault", func() {
	var (
		ctx    context.Context
		dir    string
		server *RosterToolServer
		runner *bindRunner
		super  *toolSupervisor
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		var err error
		dir, err = os.MkdirTemp("", "spawn-vault-refusal-*")
		gomega.Expect(err).To(gomega.BeNil())
		launcher := filepath.Join(dir, "cc-test")
		gomega.Expect(os.WriteFile(launcher, []byte("claude \"$@\"\n"), 0o600)).To(gomega.Succeed())
		runner = &bindRunner{}
		// Live channel required: startHeadless sends the opening turn and the fake
		// supervisor emits on `live` — a nil one blocks forever.
		super = &toolSupervisor{live: make(chan Event, 64)}
		server = withAnswerPath(&RosterToolServer{
			Supervisor: super,
			Spawner:    &fakeSpawner{},
			Vaults: &fakeVaults{vaults: []Vault{{
				Name: "test-vault", Path: dir, WorkerLauncher: launcher,
			}}},
			Runner: runner,
		})
	})

	ginkgo.AfterEach(func() { _ = os.RemoveAll(dir) })

	ginkgo.It("refuses before starting any session, naming the task and the fix", func() {
		_, err := server.spawnAgent(
			ctx,
			json.RawMessage(`{"interactive":false,"cwd":"`+dir+`","task":"Some Task"}`),
			"test-session",
		)

		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("Some Task"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("pass `vault`"))
		gomega.Expect(super.spawned).To(gomega.BeEmpty(), "no child process may start")
		gomega.Expect(runner.calls).To(gomega.BeEmpty(), "no vault means no vault-cli call")
	})

	ginkgo.It("starts the session when the same call names its vault", func() {
		runner.owner = ""
		_, err := server.spawnAgent(
			ctx,
			json.RawMessage(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`),
			"test-session",
		)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(super.spawned).To(gomega.HaveLen(1))
	})
})

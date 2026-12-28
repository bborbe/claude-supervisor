// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// rpcText returns the text of the first content block of a JSON-RPC result.
func rpcText(recorder *httptest.ResponseRecorder) string {
	var body struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &body)
	if len(body.Result.Content) == 0 {
		return ""
	}
	return body.Result.Content[0].Text
}

// fakeOpenCardList is an OpenCardReader that also lists the open cards, so a
// spec can exercise pending_permissions' per-request rows.
type fakeOpenCardList struct {
	fakeOpenCards
	cards []BoardItem
}

func (f *fakeOpenCardList) OpenCards(context.Context) ([]BoardItem, error) {
	return f.cards, f.err
}

var _ = ginkgo.Describe("RosterToolServer.pendingPermissions composes the attention store", func() {
	ginkgo.It("lists every open permission request of one worker with its request id", func() {
		const worker = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
		server := rosterForServer()
		server.Supervisor = &rosterSupervisor{sessions: []Session{
			{ID: "own-session", Cwd: "/tmp", StartedAt: time.Now()},
		}}
		server.OpenCards = &fakeOpenCardList{
			fakeOpenCards: fakeOpenCards{ids: map[string]struct{}{worker: {}}},
			cards: []BoardItem{
				{ItemID: "card-1", State: "open", AnswerMechanism: "permission", ProducerID: worker,
					RequestID: "r1", Payload: "Bash: git merge --no-edit"},
				{ItemID: "card-2", State: "open", AnswerMechanism: "permission", ProducerID: worker,
					RequestID: "r2", Payload: "Bash: kill 26323"},
			},
		}

		recorder := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pending_permissions","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var rows []map[string]any
		gomega.Expect(json.Unmarshal([]byte(rpcText(recorder)), &rows)).To(gomega.Succeed())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		byRequest := map[string]map[string]any{}
		for _, row := range rows {
			gomega.Expect(row["agent_id"]).To(gomega.Equal(worker))
			byRequest[row["request_id"].(string)] = row
		}
		gomega.Expect(byRequest).To(gomega.HaveKey("r1"))
		gomega.Expect(byRequest).To(gomega.HaveKey("r2"))
		gomega.Expect(byRequest["r1"]["item_id"]).To(gomega.Equal("card-1"))
		gomega.Expect(byRequest["r1"]["tool"]).To(gomega.Equal("Bash"))
		gomega.Expect(byRequest["r1"]["command"]).To(gomega.Equal("git merge --no-edit"))
		gomega.Expect(byRequest["r2"]["item_id"]).To(gomega.Equal("card-2"))
		gomega.Expect(byRequest["r2"]["command"]).To(gomega.Equal("kill 26323"))
	})

	ginkgo.It("lists the store card a worker holds beside its in-process park", func() {
		const worker = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
		server := rosterForServer()
		server.Supervisor = &rosterSupervisor{sessions: []Session{
			{ID: worker, Cwd: "/tmp", StartedAt: time.Now(), Question: &Question{
				RequestID: "r1", Kind: AnswerKindPermission, ToolName: "Bash",
				Input: map[string]any{"command": "git push origin fix/x"},
			}},
		}}
		server.OpenCards = &fakeOpenCardList{
			fakeOpenCards: fakeOpenCards{ids: map[string]struct{}{worker: {}}},
			cards: []BoardItem{
				{ItemID: "card-own", State: "open", AnswerMechanism: "permission", ProducerID: worker,
					RequestID: "r1", Payload: "Bash: git push origin fix/x"},
				{ItemID: "card-helper", State: "open", AnswerMechanism: "permission", ProducerID: worker,
					RequestID: "r2", Payload: "Bash: go test ./pkg/..."},
			},
		}

		recorder := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pending_permissions","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var rows []map[string]any
		gomega.Expect(json.Unmarshal([]byte(rpcText(recorder)), &rows)).To(gomega.Succeed())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		byRequest := map[string]map[string]any{}
		for _, row := range rows {
			byRequest[row["request_id"].(string)] = row
		}
		gomega.Expect(byRequest).To(gomega.HaveKey("r1"))
		gomega.Expect(byRequest).To(gomega.HaveKey("r2"))
		gomega.Expect(byRequest["r2"]["item_id"]).To(gomega.Equal("card-helper"))
	})

	ginkgo.It("lists a store-open card for a session this daemon does not hold", func() {
		server := rosterForServer()
		server.Supervisor = &rosterSupervisor{sessions: []Session{
			{ID: "own-session", Cwd: "/tmp", StartedAt: time.Now()},
		}}
		server.OpenCards = &fakeOpenCards{ids: map[string]struct{}{"1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d": {}}}

		recorder := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pending_permissions","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var rows []map[string]any
		gomega.Expect(json.Unmarshal([]byte(rpcText(recorder)), &rows)).To(gomega.Succeed())
		byAgent := map[string]map[string]any{}
		for _, row := range rows {
			id, ok := row["agent_id"].(string)
			gomega.Expect(ok).To(gomega.BeTrue(), "a pending row carries no string agent_id")
			byAgent[id] = row
		}
		gomega.Expect(byAgent).To(gomega.HaveKey("1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"))
		gomega.Expect(byAgent["1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"]["source"]).To(gomega.Equal("attention-store"))
	})

	ginkgo.It("does not duplicate a park the daemon already holds in-process", func() {
		server := rosterForServer()
		server.Supervisor = &rosterSupervisor{sessions: []Session{
			{ID: "own-session", Cwd: "/tmp", StartedAt: time.Now(), Question: &Question{
				RequestID: "r1", Kind: AnswerKindPermission, ToolName: "Bash",
				Input: map[string]any{"command": "git push origin fix/x"},
			}},
		}}
		server.OpenCards = &fakeOpenCards{ids: map[string]struct{}{"own-session": {}}}

		recorder := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pending_permissions","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var rows []map[string]any
		gomega.Expect(json.Unmarshal([]byte(rpcText(recorder)), &rows)).To(gomega.Succeed())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0]["agent_id"]).To(gomega.Equal("own-session"))
	})

	ginkgo.It("does not list a non-session producer id as a pending permission", func() {
		server := rosterForServer()
		server.Supervisor = &rosterSupervisor{sessions: []Session{
			{ID: "own-session", Cwd: "/tmp", StartedAt: time.Now()},
		}}
		// The store's open set carries ack/condition reports whose producer is a
		// static string, beside real session parks.
		server.OpenCards = &fakeOpenCards{ids: map[string]struct{}{
			"fleet-pusher-watch":                    {},
			"0b6f7c1e-2a3d-4e5f-8a9b-0c1d2e3f4a5b": {},
		}}

		recorder := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pending_permissions","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))

		var rows []map[string]any
		gomega.Expect(json.Unmarshal([]byte(rpcText(recorder)), &rows)).To(gomega.Succeed())
		byAgent := map[string]struct{}{}
		for _, row := range rows {
			byAgent[row["agent_id"].(string)] = struct{}{}
		}
		gomega.Expect(byAgent).NotTo(gomega.HaveKey("fleet-pusher-watch"))
		gomega.Expect(byAgent).To(gomega.HaveKey("0b6f7c1e-2a3d-4e5f-8a9b-0c1d2e3f4a5b"))
	})

	ginkgo.It("reports an unreadable store as an error, never as an empty gate list", func() {
		server := rosterForServer()
		server.Supervisor = &rosterSupervisor{sessions: []Session{
			{ID: "own-session", Cwd: "/tmp", StartedAt: time.Now()},
		}}
		server.OpenCards = &fakeOpenCards{err: context.Canceled}

		recorder := postRPC(
			server,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pending_permissions","arguments":{}}}`,
			"caller-session",
		)
		gomega.Expect(recorder.Code).To(gomega.Equal(http.StatusOK))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring(`"isError":true`))
		gomega.Expect(recorder.Body.String()).To(gomega.ContainSubstring("attention store unreadable"))
	})
})

var _ = ginkgo.Describe("CachedOpenCards", func() {
	ginkgo.It("serves a cached read inside the ttl and refetches after it", func() {
		inner := &fakeOpenCards{ids: map[string]struct{}{"a": {}}}
		now := time.Unix(0, 0)
		reader := NewCachedOpenCards(inner, time.Second, func() time.Time { return now })

		first, err := reader.OpenSessionIDs(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(first).To(gomega.HaveKey("a"))

		inner.ids = map[string]struct{}{"b": {}}
		now = now.Add(500 * time.Millisecond)
		cached, err := reader.OpenSessionIDs(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cached).To(gomega.HaveKey("a"), "a read inside the ttl must not refetch")

		now = now.Add(time.Second)
		fresh, err := reader.OpenSessionIDs(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(fresh).To(gomega.HaveKey("b"), "a read after the ttl must refetch")
	})

	ginkgo.It("forwards an error instead of caching it as empty", func() {
		inner := &fakeOpenCards{err: context.Canceled}
		reader := NewCachedOpenCards(inner, time.Second, nil)
		_, err := reader.OpenSessionIDs(context.Background())
		gomega.Expect(err).To(gomega.MatchError(context.Canceled))
	})

	ginkgo.It("serves OpenCards from the same cache entry OpenSessionIDs fills", func() {
		inner := &fakeOpenCardList{
			fakeOpenCards: fakeOpenCards{ids: map[string]struct{}{"a": {}}},
			cards: []BoardItem{{
				ItemID: "card-1", ProducerID: "a", AnswerMechanism: "permission",
			}},
		}
		now := time.Unix(0, 0)
		reader := NewCachedOpenCards(inner, time.Second, func() time.Time { return now })
		_, err := reader.OpenSessionIDs(context.Background())
		gomega.Expect(err).To(gomega.BeNil())

		inner.cards = nil
		lister, ok := reader.(interface {
			OpenCards(context.Context) ([]BoardItem, error)
		})
		gomega.Expect(ok).To(gomega.BeTrue())
		cached, err := lister.OpenCards(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(cached).To(gomega.HaveLen(1))
		gomega.Expect(cached[0].ItemID).To(gomega.Equal("card-1"))
	})

	ginkgo.It("returns nil for a nil inner", func() {
		gomega.Expect(NewCachedOpenCards(nil, time.Second, nil)).To(gomega.BeNil())
	})
})

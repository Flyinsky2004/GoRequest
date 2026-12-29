package desktop

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gorilla "github.com/gorilla/websocket"

	"gorequest/internal/core"
	"gorequest/internal/runner"
	gows "gorequest/internal/websocket"
)

func TestGR65SubscriptionSavedRunnerSnapshot(t *testing.T) {
	const ticket = "snapshot-ticket-2026"
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		up := gorilla.Upgrader{Subprotocols: []string{gows.GraphQLTransportWSSubprotocol}}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var init struct{ Type string }
		var start struct {
			Type, ID string
			Payload  struct{ Variables map[string]string }
		}
		if c.ReadJSON(&init) != nil || init.Type != "connection_init" || c.WriteJSON(map[string]string{"type": "connection_ack"}) != nil ||
			c.ReadJSON(&start) != nil || start.Type != "subscribe" || start.Payload.Variables["ticket"] != ticket {
			t.Error("subscription did not use sealed snapshot")
			return
		}
		if err := c.WriteJSON(map[string]any{"id": start.ID, "type": "next", "payload": map[string]any{"data": map[string]string{"tick": "ready"}}}); err != nil {
			t.Error(err)
			return
		}
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	_, ps := openTestProject(t, "Subscription")
	tab := openGraphQLTab(t, ps, "Watch tick")
	tab.URL = srv.URL + "/graphql"
	st := tab.ensureGQLState()
	st.document = "subscription Watch($ticket: String!) { tick(ticket: $ticket) }"
	st.variables = `{"ticket":"{{secret.ticket}}"}`
	st.operationName = "Watch"
	if err := ps.saveTab(tab); err != nil {
		t.Fatal(err)
	}
	const rel = "suites/watch.suite.yaml"
	if err := ps.project.Store.WriteAtomic(rel, []byte("schemaVersion: 1\nid: watch\nsteps:\n  - id: tick\n    request: "+tab.Entry.Request.ID+"\n    assert: [{jsonpath: $.data.tick, equals: ready}]\n")); err != nil {
		t.Fatal(err)
	}
	p, err := core.OpenProject(ps.root)
	if err != nil {
		t.Fatal(err)
	}
	suite, err := runner.LoadSuite(p, rel)
	if err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	net := core.ExecuteOptions{
		HasTargetPolicy: true, TargetPolicy: core.MergeTargetPolicy(nil, nil),
		TLS: core.TLSConfig{CustomCAPEM: ca}, Proxy: core.ProxyConfig{Mode: core.ProxyNone},
	}
	secrets := core.MapSecrets{"ticket": ticket}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, err := prepareDesktopRunner(ctx, p, suite, "", net, secrets, nil, desktopRunnerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Prepare(ctx); err != nil || calls.Load() != 0 {
		t.Fatalf("saved subscription rejected or sent during preflight: %v", err)
	}
	clear(ca)
	secrets["ticket"] = "changed"
	st.document = "query Read { current }"
	res, err := r.Run(ctx)
	if err != nil || res.Status != runner.StatusPassed || calls.Load() != 1 {
		t.Fatalf("saved subscription failed: %+v, %v", res, err)
	}
	attempt := res.Rows[0].Steps[0].Attempts[0]
	if attempt.Proto != gows.GraphQLTransportWSSubprotocol || attempt.HTTPStatus != 0 || len(attempt.Assertions) != 1 || !attempt.Assertions[0].Passed {
		t.Fatal("desktop snapshot lost subscription facts or assertions")
	}
	b, _, err := p.Store.Read(tab.Entry.RelPath)
	if err != nil || strings.Contains(string(b), ticket) || !strings.Contains(string(b), "{{secret.ticket}}") {
		t.Fatal("saved variable reference changed")
	}
}

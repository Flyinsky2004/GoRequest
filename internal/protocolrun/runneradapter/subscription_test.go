package runneradapter

import (
	"context"
	"encoding/json"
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

const subscriptionDocument = "query Read { current } subscription Watch($room: String!) { changed(room: $room) }"
const subscriptionSecret = "fixture-ticket-7013"

type subscriptionFrame struct {
	ID      string
	Type    string
	Payload struct {
		Query         string
		OperationName string
		Variables     map[string]json.RawMessage
	}
}

func subscriptionServer(t *testing.T, onSubscribe func(*gorilla.Conn, *http.Request, subscriptionFrame)) (string, <-chan bool) {
	t.Helper()
	done := make(chan bool, 1)
	up := gorilla.Upgrader{Subprotocols: []string{gows.GraphQLTransportWSSubprotocol}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		completed := false
		defer func() { done <- completed }()
		if !gorilla.IsWebSocketUpgrade(r) {
			t.Error("subscription reached regular HTTP")
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var init, start, end subscriptionFrame
		if c.ReadJSON(&init) != nil || init.Type != "connection_init" || c.WriteJSON(map[string]string{"type": "connection_ack"}) != nil {
			t.Error("missing connection_init or ack failed")
			return
		}
		if c.ReadJSON(&start) != nil || start.Type != "subscribe" || start.ID == "" {
			t.Error("missing subscribe")
			return
		}
		onSubscribe(c, r, start)
		if c.ReadJSON(&end) == nil {
			completed = end.Type == "complete" && end.ID == start.ID
			if _, _, err := c.ReadMessage(); !gorilla.IsCloseError(err, gorilla.CloseNormalClosure) {
				t.Errorf("expected normal close after complete, got %v", err)
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, done
}

func subscriptionFixture(t *testing.T, endpoint string) (*core.Project, *runner.Suite, *core.Request, runner.Options) {
	t.Helper()
	p, suite := fixture(t, core.ProtocolGraphQL, endpoint, "")
	req := p.Requests[suite.Steps[0].Request].Request
	req.GraphQL = &core.GraphQLDef{
		Document: subscriptionDocument, OperationName: "Watch",
		Variables: `{"room":"{{room}}","ticket":"prefix-{{secret.ticket}}","n":9007199254740993}`,
	}
	suite.Variables = map[string]string{"room": "blue"}
	opts := runner.Options{
		Protocol: New(), Secrets: core.MapSecrets{"ticket": subscriptionSecret},
		ExecuteOptions: core.ExecuteOptions{Proxy: core.ProxyConfig{Mode: core.ProxyNone}},
		PlanOptions:    core.PlanOptions{AllowGraphQL: true, ProjectRoot: p.Dir, ProjectFiles: core.NewDirFileOpener(p.Dir)},
	}
	return p, suite, req, opts
}

func TestGR65SubscriptionFirstNext(t *testing.T) {
	endpoint, done := subscriptionServer(t, func(c *gorilla.Conn, r *http.Request, start subscriptionFrame) {
		if r.URL.Query().Get("keep") != "yes" || r.URL.Query().Get("room") != "blue" || r.Header.Get("Authorization") != "Bearer "+subscriptionSecret {
			t.Error("missing saved query, header or auth")
		}
		v := start.Payload.Variables
		if start.Payload.OperationName != "Watch" || start.Payload.Query != subscriptionDocument || string(v["room"]) != `"blue"` ||
			string(v["ticket"]) != `"prefix-`+subscriptionSecret+`"` || string(v["n"]) != "9007199254740993" {
			t.Error("subscription payload changed")
		}
		if err := c.WriteJSON(map[string]any{"type": "next", "id": start.ID, "payload": map[string]any{
			"data":         map[string]any{"changed": "blue", "token": subscriptionSecret, "private": "not-in-report"},
			"subscription": "not-in-report",
		}}); err != nil {
			t.Error(err)
		}
	})
	p, s, req, opts := subscriptionFixture(t, endpoint+"/graphql?keep=yes")
	req.HTTP.Query = []core.KV{{Name: "room", Value: "{{room}}"}}
	req.Auth = &core.AuthRef{Mode: "inline", Inline: &core.AuthScheme{Type: "bearer", Token: "{{secret.ticket}}"}}
	suite, err := runner.ParseSuite([]byte(`schemaVersion: 1
id: events
variables: {room: blue}
steps:
  - id: watch
    request: ` + s.Steps[0].Request + `
    assert:
      - {jsonpath: $.data.changed, equals: blue}
      - {jsonpath: $.data.token, exists: true}
    extract:
      - {name: room, from: jsonpath, path: $.data.changed}
      - {name: ticket, from: jsonpath, path: $.data.token}
`))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	result, err := runner.New(p, suite, opts).Run(ctx)
	if err != nil || result.Status != runner.StatusPassed {
		t.Fatalf("subscription failed: %v, %+v", err, result)
	}
	select {
	case completed := <-done:
		if !completed {
			t.Fatal("missing client complete")
		}
	case <-ctx.Done():
		t.Fatal("connection not closed")
	}
	step := result.Rows[0].Steps[0]
	if len(step.Assertions) != 2 || len(step.Extractions) != 2 || step.Extractions[0].Value != "blue" ||
		!step.Extractions[1].Published || !step.Extractions[1].Sensitive || step.Extractions[1].Value != "***" {
		t.Fatal("expected assertions and masked extraction")
	}
	at := step.Attempts[0]
	var f subscriptionFacts
	if json.Unmarshal(at.ProtocolFacts, &f) != nil || f.Version != 1 || f.State != "next" || !f.Acked || !f.Next || f.Sent != 3 ||
		at.Proto != gows.GraphQLTransportWSSubprotocol || at.HTTPStatus != 0 || at.FinalURL != "" || len(at.Headers) != 0 {
		t.Fatalf("unexpected subscription metadata: %+v", f)
	}
	for _, marshal := range []func(*runner.RunResult) ([]byte, error){runner.MarshalJSONReport, runner.MarshalJUnitReport} {
		report, err := marshal(result)
		if err != nil || strings.Contains(string(report), subscriptionSecret) || strings.Contains(string(report), "not-in-report") {
			t.Fatal("report encoding failed or leaked response")
		}
	}
}

func TestGR65SubscriptionFailures(t *testing.T) {
	for _, tc := range []struct {
		state string
		kind  runner.FailureKind
	}{
		{"complete-before-next", runner.KindProtocol}, {"operation-error", runner.KindProtocol},
		{"graphql-errors", runner.KindProtocol}, {"invalid-next", runner.KindProtocol},
		{"limit", runner.KindProtocol}, {"timeout", runner.KindTimeout}, {"canceled", runner.KindOther},
	} {
		t.Run(tc.state, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			endpoint, done := subscriptionServer(t, func(c *gorilla.Conn, _ *http.Request, start subscriptionFrame) {
				msg := map[string]any{"id": start.ID, "type": "next"}
				errs := []map[string]string{{"message": subscriptionSecret}}
				switch tc.state {
				case "complete-before-next":
					msg["type"] = "complete"
				case "operation-error":
					msg["type"], msg["payload"] = "error", errs
				case "graphql-errors":
					msg["payload"] = map[string]any{"errors": errs, "data": map[string]string{"changed": "partial"}}
				case "invalid-next":
					msg["payload"] = map[string]string{"message": "no result"}
				case "limit":
					msg["payload"] = map[string]string{"data": strings.Repeat("x", int(gows.DefaultMaxMessageBytes)+1)}
				case "timeout":
					return
				case "canceled":
					cancel() // only after the server observed subscribe
					return
				}
				if err := c.WriteJSON(msg); err != nil && tc.state != "limit" {
					t.Error(err)
				}
			})
			p, s, req, opts := subscriptionFixture(t, "ws"+strings.TrimPrefix(endpoint, "http"))
			if tc.state == "timeout" {
				req.Timeout = "1s"
			}
			s.Steps[0].Extract = []runner.Extraction{{Name: "value", From: "jsonpath", Path: "$.data.changed"}}
			got, err := runner.New(p, s, opts).Run(ctx)
			want := runner.StatusFailed
			if tc.state == "canceled" {
				want = runner.StatusCanceled
			}
			if err != nil || got.Status != want {
				t.Fatalf("status: %+v, err: %v", got, err)
			}
			step := got.Rows[0].Steps[0]
			at := step.Attempts[0]
			var f subscriptionFacts
			if json.Unmarshal(at.ProtocolFacts, &f) != nil || f.State != tc.state || at.HTTPStatus != 0 ||
				at.Failure == nil || at.Failure.Kind != tc.kind || len(step.Extractions) != 0 || at.Truncated != (tc.state == "limit") {
				t.Fatalf("wrong failure facts: %+v, failure=%+v", f, at.Failure)
			}
			report, err := runner.MarshalJSONReport(got)
			if err != nil || strings.Contains(string(report), subscriptionSecret) {
				t.Fatal("failed report leaked business error or could not encode")
			}
			select {
			case completed := <-done:
				if f.Next && !completed {
					t.Error("missing client complete after next")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("failed subscription left a socket open")
			}
		})
	}
}

func TestGR65SubscriptionOfflinePreflight(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer server.Close()
	for _, tc := range []struct{ change, want string }{
		{"valid", ""}, {"operation", "operationName"}, {"variables", "JSON object"}, {"missing", "secret"},
		{"target", "confirmation"}, {"tls", "TLS verification"}, {"secret-over-ws", "confirmation"},
		{"schema", "changed since review"}, {"invalid-sdl-operation", "does not match the schema"},
		{"dependency", "unknown step"}, {"header", "reserved"}, {"expanded", "resolved subscription variables exceed"},
		{"wire", "WebSocket limit"}, {"body", "http.body"},
	} {
		t.Run(tc.change, func(t *testing.T) {
			p, s, req, opts := subscriptionFixture(t, server.URL)
			switch tc.change {
			case "operation":
				req.GraphQL.OperationName = ""
			case "variables":
				req.GraphQL.Variables = "[]"
			case "missing":
				opts.Secrets = nil
			case "target":
				opts.ExecuteOptions.HasTargetPolicy = true
				opts.ExecuteOptions.TargetPolicy = core.MergeTargetPolicy(&core.DeviceTargetPolicy{ProductionHosts: []string{"127.0.0.1"}}, nil)
			case "tls":
				opts.ExecuteOptions.TLS.InsecureSkipVerify = true
			case "secret-over-ws":
				req.HTTP.URL = "ws://example.invalid/events"
			case "schema", "invalid-sdl-operation":
				const sdl = "type Query { current: String } type Subscription { other: String }"
				if err := p.Store.WriteAtomic("schemas/events.graphql", []byte(sdl)); err != nil {
					t.Fatal(err)
				}
				digest := core.GraphQLSchemaDigest(sdl)
				if tc.change == "schema" {
					digest = "stale"
				}
				core.SetGraphQLSchemaRef(req, core.GraphQLSchemaRef{Path: "schemas/events.graphql", Digest: digest})
			case "expanded":
				s.Variables["room"] = strings.Repeat("x", core.MaxGraphQLVariablesBytes)
			case "wire":
				req.GraphQL.Document += " #" + strings.Repeat("<", 200000)
			case "body":
				req.HTTP.Body = &core.Body{Type: "text"}
			case "dependency":
				req.GraphQL.Variables = `{"room":"{{steps.missing.room}}"}`
			case "header":
				req.HTTP.Headers = []core.KV{{Name: "Sec-WebSocket-Protocol", Value: "other"}}
			}
			before, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			r := runner.New(p, s, opts)
			for range 2 {
				err = r.Prepare(t.Context())
				if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected %q, got %v", tc.want, err)
				}
			}
			after, err := json.Marshal(req)
			if err != nil || string(before) != string(after) || requests.Load() != 0 {
				t.Fatal("preflight modified request or sent traffic")
			}
		})
	}
}

func TestGR65SubscriptionSelectionKeepsHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || gorilla.IsWebSocketUpgrade(r) {
			t.Error("expected HTTP POST")
		}
		_, _ = w.Write([]byte(`{"data":{"current":"ok"}}`))
	}))
	defer server.Close()
	p, s, req, _ := subscriptionFixture(t, server.URL)
	req.GraphQL.Variables = "{}"
	req.GraphQL.Document += " mutation Save { save }"
	for _, name := range []string{"Read", "Save"} {
		req.GraphQL.OperationName = name
		got := runSuite(t, p, s)
		if got.Status != runner.StatusPassed || got.Rows[0].Steps[0].Attempts[0].HTTPStatus != 200 {
			t.Errorf("%s lost HTTP response", name)
		}
	}
	req.GraphQL.OperationName = "Watch"
	if _, _, err := core.BuildTrackedPlan(req, nil, nil, nil, nil); !core.IsConfig(err) {
		t.Fatal("manual HTTP plan accepted a subscription")
	}
}

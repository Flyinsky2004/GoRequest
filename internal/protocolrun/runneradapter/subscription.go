package runneradapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	gorilla "github.com/gorilla/websocket"

	"gorequest/internal/core"
	"gorequest/internal/runner"
	"gorequest/internal/stream"
	gows "gorequest/internal/websocket"
)

// Never let an inconsistent or hand-built protocol request turn a
// subscription into an HTTP request, even when invoked outside Runner.
func subscriptionSelected(req runner.ProtocolRequest) (bool, error) {
	g := req.Entry.Request.GraphQL
	if req.Plan == nil || g == nil {
		return false, &core.ConfigError{Err: errors.New("missing GraphQL plan or document")}
	}
	a, err := core.AnalyzeGraphQLDocument(g.Document, g.OperationName)
	if err != nil {
		return false, err
	}
	selected := a.Selected.Type == "subscription"
	if selected != (req.Plan.Method == core.WebSocketMethod) {
		return false, &core.ConfigError{Err: errors.New("GraphQL operation and transport do not match")}
	}
	return selected, nil
}

type subscriptionInput struct {
	options   gows.Options
	variables json.RawMessage
	timeout   time.Duration
}

// The same checks apply to placeholders and the final row, including
// credentials supplied by the non-interactive OAuth provider after preflight.
func prepareSubscription(req runner.ProtocolRequest) (*subscriptionInput, error) {
	p, net := req.Plan, req.ExecuteOptions
	g := req.Entry.Request.GraphQL
	red := req.Redactor
	if red == nil {
		red = core.NewRedactor()
	}
	if req.CheckTemplates != nil {
		normalized, err := core.GraphQLVariablesJSON(g.Variables)
		if err != nil {
			return nil, err
		}
		if err := req.CheckTemplates([]string{normalized}); err != nil {
			return nil, err
		}
	}
	variables, sensitive, err := core.ResolveSubscriptionVariables(g.Variables, req.Variables, net.Secrets, req.ResolveOptions, red)
	if err != nil {
		return nil, err
	}
	// A bounded source can still exceed the wire limit after JSON escaping.
	// This session always creates exactly one operation (id "1").
	payload := struct {
		Query         string          `json:"query"`
		OperationName string          `json:"operationName,omitempty"`
		Variables     json.RawMessage `json:"variables"`
	}{g.Document, strings.TrimSpace(g.OperationName), variables}
	wire, err := json.Marshal(map[string]any{"type": "subscribe", "id": "1", "payload": payload})
	if err != nil || int64(len(wire)) > gows.DefaultMaxMessageBytes {
		return nil, &core.ConfigError{Err: errors.New("GraphQL subscribe message exceeds the WebSocket limit")}
	}
	u, err := url.Parse(p.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, &core.ConfigError{Err: errors.New("invalid GraphQL subscription URL")}
	}
	switch u.Scheme {
	case "http", "ws":
		u.Scheme = "ws"
	case "https", "wss":
		u.Scheme = "wss"
	default:
		return nil, &core.ConfigError{Err: errors.New("GraphQL subscription requires http(s) or ws(s)")}
	}
	if len(p.Query) != 0 {
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return nil, &core.ConfigError{Err: errors.New("invalid subscription query parameters")}
		}
		for _, pair := range p.Query {
			q.Add(pair[0], pair[1])
		}
		u.RawQuery = q.Encode()
	}

	safe := red.SanitizePlan(p)
	creds := sensitive || red.RedactString(string(variables)) != string(variables) ||
		safe.URL != p.URL || !slices.Equal(safe.Headers, p.Headers) || !slices.Equal(safe.Query, p.Query)
	if net.AuthScheme != nil && !strings.EqualFold(net.AuthScheme.Type, "none") {
		creds = true
	}
	opts := gows.Options{
		URL:             u.String(),
		Headers:         p.Headers,
		HasCredentials:  creds,
		Proxy:           net.Proxy,
		TLS:             net.TLS,
		TargetPolicy:    net.TargetPolicy,
		HasTargetPolicy: net.HasTargetPolicy,
		EnvID:           net.EnvID,
		ProjectRoot:     net.ProjectRoot,
		ProjectFiles:    net.ProjectFiles,
		LocalFiles:      net.LocalFiles,
		Secrets:         net.Secrets,
		Deadlines: stream.DeadlinePolicy{
			Connect:   net.Timeouts.DialTimeout,
			Handshake: net.Timeouts.TLSHandshakeTimeout,
			Message:   gows.DefaultMessageTimeout,
		},
		InboundSensitive: true,
		InboxCapacity:    1,
		MaxStreamEvents:  8,
		MaxEventBytes:    1,
	}
	if !net.DisableCookies && net.CookieJar != nil {
		// The dialer uses the HTTP origin for cookies on the upgrade.
		origin := *u
		origin.Scheme = "http"
		if u.Scheme == "wss" {
			origin.Scheme = "https"
		}
		opts.HasCredentials = opts.HasCredentials || len(net.CookieJar.Cookies(&origin)) != 0
		net.CookieJar.RegisterSecrets(red)
		opts.CookieJar = net.CookieJar
	}
	if err := gows.Validate(&opts); err != nil {
		// A proxy validation error may contain raw URL userinfo.
		if strings.Contains(strings.ToLower(err.Error()), "proxy") {
			return nil, &core.ConfigError{Err: errors.New("invalid subscription proxy configuration")}
		}
		return nil, red.RedactError(err)
	}
	decision, err := gows.PromptRequiredBy(&opts)
	if err != nil {
		return nil, red.RedactError(err)
	}
	if decision.Outcome != core.DecisionAllow {
		return nil, &core.ConfigError{Err: errors.New("subscription target policy requires interactive confirmation")}
	}
	timeout := net.Timeouts.TotalTimeout
	if timeout <= 0 {
		timeout = p.Timeout
	}
	if timeout <= 0 {
		timeout = core.DefaultTimeout
	}
	opts.Redactor = red.SubscriptionRedactor()
	return &subscriptionInput{options: opts, variables: variables, timeout: timeout}, nil
}

// Only fixed classifications and transport counters are reportable.
// Never copy server-supplied messages, close reasons, names or URLs here.
type subscriptionFacts struct {
	Version   int            `json:"version"`
	State     string         `json:"state"`
	Acked     bool           `json:"acked"`
	Next      bool           `json:"next"`
	Errors    int            `json:"errors"`
	CloseCode int            `json:"closeCode"`
	End       gows.EndReason `json:"end"`
	Sent      uint64         `json:"sent"`
	Received  uint64         `json:"received"`
}

type subscriptionBody struct {
	Subscription subscriptionFacts `json:"subscription"`
	Data         json.RawMessage   `json:"data,omitempty"`
	Errors       json.RawMessage   `json:"errors,omitempty"`
	Extensions   json.RawMessage   `json:"extensions,omitempty"`
}

func executeSubscription(parent context.Context, req runner.ProtocolRequest) (*core.ExecResult, error) {
	in, err := prepareSubscription(req)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, in.timeout)
	defer cancel()
	g := req.Entry.Request.GraphQL
	var body subscriptionBody
	f := &body.Subscription
	f.Version = 1
	var msg gows.SubscriptionMessage
	sub, err := gows.ConnectSubscription(ctx, in.options, gows.SubscriptionConfig{
		QueueCapacity: 1, MaxMessages: 1,
	})
	if err == nil {
		var op *gows.SubscriptionOperation
		// Values are registered before Connect. Do not mutate the read
		// pump's redactor from Subscribe. The private event ring retains
		// only the opening byte of each JSON frame.
		op, err = sub.Subscribe(ctx, g.Document, g.OperationName, in.variables, false)
		if err == nil {
			msg, err = op.Next(ctx)
			if msg.Type == "next" {
				f.Next = true
				err = op.Cancel() // sends complete before closing the socket
				// Next prioritizes a buffered result over a concurrent
				// operation failure. After Cancel, the queue is empty and
				// Done is closed, so this checks the terminal error only.
				if err == nil {
					_, terminal := op.Next(ctx)
					if !errors.Is(terminal, gows.ErrSubscriptionComplete) {
						err = terminal
					}
				}
			}
		}
		if ctx.Err() == nil {
			closeErr := sub.Close(gorilla.CloseNormalClosure, "")
			if err == nil && closeErr != nil && !errors.Is(closeErr, gows.ErrSessionClosed) {
				err = closeErr
			}
		}
	}
	var sn gows.SubscriptionSnapshot
	if sub != nil {
		sub.Terminate()
		sn = sub.Snapshot()
		f.Acked = sn.Acked
		f.CloseCode, f.End = sn.Transport.CloseCode, sn.Transport.End
		f.Sent, f.Received = sn.Transport.SentCount, sn.Transport.ReceiveCount
	}

	f.State, err = classifySubscription(ctx, req, msg, err, sn, &body)
	raw, marshalErr := json.Marshal(body)
	if marshalErr != nil {
		return nil, &core.RunError{Err: errors.New("cannot encode subscription result")}
	}
	return &core.ExecResult{
		Proto: gows.GraphQLTransportWSSubprotocol, Duration: time.Since(started),
		Body: raw, BodySize: int64(len(msg.Payload)), ContentType: "application/json",
		Truncated: f.State == "limit",
	}, err
}

func classifySubscription(ctx context.Context, req runner.ProtocolRequest, msg gows.SubscriptionMessage, err error, sn gows.SubscriptionSnapshot, body *subscriptionBody) (string, error) {
	fail := func(state string) (string, error) {
		return state, &core.RunError{Err: fmt.Errorf("GraphQL subscription: %s", state)}
	}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return "canceled", context.Canceled
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) ||
		(err != nil && strings.HasPrefix(err.Error(), "graphql subscription connection was not acknowledged within ")):
		return "timeout", context.DeadlineExceeded
	case errors.Is(err, gows.ErrSubscriptionComplete):
		return fail("complete-before-next")
	case sn.Transport.LastErr == gorilla.ErrReadLimit.Error() || sn.Transport.CloseCode == gorilla.CloseMessageTooBig ||
		(err != nil && strings.HasSuffix(err.Error(), "exceeded the 1-message bound")) ||
		int64(len(msg.Payload)) > req.ExecuteOptions.EffectiveMaxResponseBytes():
		return fail("limit")
	case len(sn.ProtocolErrors) != 0:
		return fail("protocol-error")
	case msg.Type == "error":
		var items []json.RawMessage
		if json.Unmarshal(msg.Payload, &items) == nil {
			body.Subscription.Errors = len(items)
		}
		return fail("operation-error")
	case err != nil:
		if core.IsConfig(err) {
			return "configuration-error", &core.ConfigError{Err: errors.New("subscription connection configuration rejected")}
		}
		return fail("transport-error")
	}
	result := core.ClassifyGraphQLResult(&core.ExecResult{Body: msg.Payload})
	body.Subscription.Errors = len(result.Errors)
	allowErrors, _ := req.Entry.Request.Extensions["graphqlAllowErrors"].(bool)
	switch {
	case msg.Type != "next" || result.InvalidJSON || (!result.DataPresent && !result.HasErrors()):
		return fail("invalid-next")
	case result.HasErrors() && !allowErrors:
		return fail("graphql-errors")
	}
	// Rebuild the envelope from known keys, never accept a peer's
	// "subscription" field as report metadata.
	var payload struct {
		Errors json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		return fail("invalid-next")
	}
	body.Data, body.Errors, body.Extensions = result.Data, payload.Errors, result.Extensions
	return "next", nil
}

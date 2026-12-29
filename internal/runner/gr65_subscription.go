package runner

import (
	"context"
	"errors"
	"strings"

	"gorequest/internal/core"
)

// buildStepPlan is shared by dry builds and live attempts. For a selected
// subscription only the handshake goes through the tracked plan builder.
// Keep the original entry for the protocol port, including its SDL reference.
func (r *Runner) buildStepPlan(ctx context.Context, req *core.Request, vars map[string]string, auth *core.AuthScheme, opts *core.ResolveOptions) (*core.Plan, *core.Redactor, error) {
	if r.opts.PlanOptions.AllowGraphQL && req != nil && req.GraphQL != nil && req.HTTP != nil &&
		strings.EqualFold(strings.TrimSpace(req.Protocol), core.ProtocolGraphQL) {
		g := req.GraphQL
		analysis, err := core.AnalyzeGraphQLDocument(g.Document, g.OperationName)
		if err != nil {
			return nil, core.NewRedactor(), err
		}
		if analysis.Selected.Type == "subscription" {
			if req.HTTP.Body != nil {
				return nil, core.NewRedactor(), &core.ConfigError{Err: errors.New("GraphQL subscription cannot define http.body")}
			}
			handshake := *req
			handshake.Protocol = core.ProtocolWebSocket
			handshake.GraphQL = nil
			handshake.HTTP = &core.HTTPDef{
				Method: core.WebSocketMethod, URL: req.HTTP.URL,
				Headers: req.HTTP.Headers, Query: req.HTTP.Query,
			}
			req = &handshake
		}
	}
	return core.BuildTrackedPlanWithOptions(ctx, req, vars, r.opts.Secrets, auth, opts, r.opts.PlanOptions)
}

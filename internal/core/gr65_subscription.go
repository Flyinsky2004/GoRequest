package core

import (
	"encoding/json"
	"maps"
)

// ResolveSubscriptionVariables uses the same resolver as GraphQL over HTTP.
// The returned flag includes compound secrets and sensitive upstream outputs.
// Register both the raw components and the expanded values before dialing.
func ResolveSubscriptionVariables(raw string, vars map[string]string, secrets SecretProvider, opts *ResolveOptions, red *Redactor) (json.RawMessage, bool, error) {
	r := newGraphQLResolver(vars, secrets, opts, red)
	data, sensitive, err := ResolveGraphQLVariables(raw, r, red)
	if err != nil {
		return nil, false, red.RedactError(err)
	}
	if len(data) > MaxGraphQLVariablesBytes {
		return nil, false, configErrorf("resolved subscription variables exceed %d bytes", MaxGraphQLVariablesBytes)
	}
	return data, len(sensitive) > 0, nil
}

// SubscriptionRedactor isolates the socket's read pump from the Runner's
// later registrations during assertion and extraction. The compiled replacer
// is immutable and RegisterSecret replaces it on the receiving copy.
func (r *Redactor) SubscriptionRedactor() *Redactor {
	if r == nil {
		return NewRedactor()
	}
	cp := *r
	cp.rawSecrets = maps.Clone(r.rawSecrets)
	cp.variants = maps.Clone(r.variants)
	cp.sensitiveHdrs = maps.Clone(r.sensitiveHdrs)
	cp.sensitiveQuery = maps.Clone(r.sensitiveQuery)
	cp.sensitiveCks = maps.Clone(r.sensitiveCks)
	return &cp
}

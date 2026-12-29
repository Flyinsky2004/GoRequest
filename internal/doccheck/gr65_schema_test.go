package doccheck

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"gorequest/internal/core"
)

// GR65 publishes the v1 project YAML field schemas under docs/schemas. These
// tests keep the published files from drifting away from internal/core: field
// sets come from struct yaml tags, and body/protocol/OAuth tokens are checked
// against the exported helpers that actually parse or normalize them.
const gr65SchemaDir = "docs/schemas"

var gr65SchemaFiles = []string{
	"project.schema.json",
	"environment.schema.json",
	"collection.schema.json",
	"auth.schema.json",
	"request.schema.json",
}

func gr65LoadSchema(t *testing.T, name string) map[string]any {
	t.Helper()
	path := filepath.Join(repoRoot(t), gr65SchemaDir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return doc
}

func gr65Object(t *testing.T, doc map[string]any, path ...string) map[string]any {
	t.Helper()
	cur := doc
	for i, key := range path {
		next, ok := cur[key].(map[string]any)
		if !ok {
			t.Fatalf("%v: %q is not an object", path[:i+1], key)
		}
		cur = next
	}
	return cur
}

func gr65SortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func gr65Strings(t *testing.T, raw any) []string {
	t.Helper()
	items, ok := raw.([]any)
	if !ok {
		t.Fatalf("%T is not an array", raw)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("array item %v is not a string", item)
		}
		out = append(out, s)
	}
	return out
}

func gr65Numbers(t *testing.T, raw any) []int64 {
	t.Helper()
	items, ok := raw.([]any)
	if !ok {
		t.Fatalf("%T is not an array", raw)
	}
	out := make([]int64, 0, len(items))
	for _, item := range items {
		num, ok := item.(json.Number)
		if !ok {
			t.Fatalf("array item %v is not a number", item)
		}
		value, err := num.Int64()
		if err != nil {
			t.Fatalf("array item %v is not an integer: %v", item, err)
		}
		out = append(out, value)
	}
	return out
}

func gr65Enum(t *testing.T, obj map[string]any) []string {
	t.Helper()
	raw, ok := obj["enum"]
	if !ok {
		t.Fatal("object has no enum")
	}
	return gr65Strings(t, raw)
}

func gr65YAMLFields(t *testing.T, value any) []string {
	t.Helper()
	typ := reflect.TypeOf(value)
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		t.Fatalf("%s is not a struct", typ)
	}
	var out []string
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.PkgPath != "" {
			continue
		}
		name := strings.Split(field.Tag.Get("yaml"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func gr65Without(list []string, remove ...string) []string {
	drop := make(map[string]bool, len(remove))
	for _, name := range remove {
		drop[name] = true
	}
	out := make([]string, 0, len(list))
	for _, name := range list {
		if !drop[name] {
			out = append(out, name)
		}
	}
	return out
}

func gr65SameSet(t *testing.T, label string, got, want []string) {
	t.Helper()
	a := append([]string(nil), got...)
	b := append([]string(nil), want...)
	sort.Strings(a)
	sort.Strings(b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("%s = %v, want %v", label, a, b)
	}
}

func gr65HasAll(t *testing.T, label string, got, want []string) {
	t.Helper()
	have := make(map[string]bool, len(got))
	for _, value := range got {
		have[value] = true
	}
	for _, value := range want {
		if !have[value] {
			t.Errorf("%s is missing %q (have %v)", label, value, got)
		}
	}
}

func gr65HasNone(t *testing.T, label string, got []string, unwanted string) {
	t.Helper()
	for _, value := range got {
		if value == unwanted {
			t.Errorf("%s must not contain %q", label, unwanted)
		}
	}
}

func gr65Required(t *testing.T, node map[string]any) []string {
	t.Helper()
	raw, ok := node["required"]
	if !ok {
		return nil
	}
	return gr65Strings(t, raw)
}

// TestGR65SchemaFieldDrift compares every published property set with the yaml
// tags of the Go type that decodes it, so adding or renaming a model field
// fails here until the schema is updated (and vice versa).
func TestGR65SchemaFieldDrift(t *testing.T) {
	checks := []struct {
		file    string
		def     string
		typ     any
		omitted []string
	}{
		{file: "project.schema.json", typ: core.ProjectFile{}},
		{file: "project.schema.json", def: "defaults", typ: core.Defaults{}},
		{file: "environment.schema.json", typ: core.Environment{}},
		{file: "collection.schema.json", typ: core.CollectionIdentity{}},
		{file: "auth.schema.json", typ: core.AuthScheme{}},
		{file: "request.schema.json", typ: core.Request{}},
		{file: "request.schema.json", def: "http", typ: core.HTTPDef{}},
		{file: "request.schema.json", def: "kv", typ: core.KV{}},
		{file: "request.schema.json", def: "ws", typ: core.WSDef{}},
		{file: "request.schema.json", def: "graphql", typ: core.GraphQLDef{}},
		{file: "request.schema.json", def: "oauth", typ: core.OAuthConfig{}},
		{file: "collection.schema.json", def: "oauth", typ: core.OAuthConfig{}},
		{file: "auth.schema.json", def: "oauth", typ: core.OAuthConfig{}},
		// Inline auth schemes are audited without an extensions block
		// (auditAuthSchemeMapping rejects it), so the schema omits it too.
		{file: "request.schema.json", def: "authScheme", typ: core.AuthScheme{}, omitted: []string{"extensions"}},
		{file: "collection.schema.json", def: "authScheme", typ: core.AuthScheme{}, omitted: []string{"extensions"}},
	}
	docs := make(map[string]map[string]any, len(gr65SchemaFiles))
	for _, check := range checks {
		doc := docs[check.file]
		if doc == nil {
			doc = gr65LoadSchema(t, check.file)
			docs[check.file] = doc
		}
		node := doc
		if check.def != "" {
			node = gr65Object(t, doc, "$defs", check.def)
		}
		props, ok := node["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s $defs/%s: properties is not an object", check.file, check.def)
		}
		got := gr65SortedKeys(props)
		want := gr65Without(gr65YAMLFields(t, check.typ), check.omitted...)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s $defs/%s properties = %v, but %T yaml fields = %v", check.file, check.def, got, check.typ, want)
		}
	}
}

// TestGR65SchemaTokensMatchCore ties the protocol, body and auth enums to the
// exported core helpers, so an alias removed from CanonicalBodyType or a new
// protocol constant cannot stay undocumented in the schemas.
func TestGR65SchemaTokensMatchCore(t *testing.T) {
	req := gr65LoadSchema(t, "request.schema.json")
	authDoc := gr65LoadSchema(t, "auth.schema.json")

	gr65SameSet(t, "request protocol enum",
		gr65Enum(t, gr65Object(t, req, "properties", "protocol")),
		[]string{"", core.ProtocolHTTP, core.ProtocolWebSocket, core.ProtocolGraphQL})

	body := gr65Object(t, req, "$defs", "body")
	variants, ok := body["oneOf"].([]any)
	if !ok {
		t.Fatal("request $defs/body: oneOf is not an array")
	}
	var tokens []string
	for _, variant := range variants {
		obj, ok := variant.(map[string]any)
		if !ok {
			t.Fatalf("body variant %v is not an object", variant)
		}
		typeNode, ok := obj["properties"].(map[string]any)["type"].(map[string]any)
		if !ok {
			t.Fatal("body variant has no type schema")
		}
		if value, ok := typeNode["const"].(string); ok {
			tokens = append(tokens, value)
			continue
		}
		if raw, ok := typeNode["enum"]; ok {
			tokens = append(tokens, gr65Strings(t, raw)...)
			continue
		}
		t.Fatal("body variant type has neither const nor enum")
	}
	for _, token := range tokens {
		switch core.CanonicalBodyType(token) {
		case core.BodyNone, core.BodyJSON, core.BodyText, core.BodyXML,
			core.BodyURLEncoded, core.BodyFormData, core.BodyBinary:
		default:
			t.Errorf("body type %q canonicalizes to %q, which is not a supported body kind", token, core.CanonicalBodyType(token))
		}
	}
	gr65HasAll(t, "body type tokens", tokens, []string{
		core.BodyNone, core.BodyJSON, core.BodyText, core.BodyXML,
		core.BodyURLEncoded, core.BodyFormData, core.BodyBinary,
	})
	gr65HasNone(t, "body type tokens", tokens, core.BodyUnsupported)

	// Mirrors core.validateAuthScheme's accepted type/in switches.
	authTypes := []string{"", "none", "bearer", "basic", "apikey", "oauth2", "oidc"}
	gr65SameSet(t, "auth type enum",
		gr65Enum(t, gr65Object(t, authDoc, "properties", "type")), authTypes)
	gr65SameSet(t, "inline auth type enum",
		gr65Enum(t, gr65Object(t, req, "$defs", "authScheme", "properties", "type")), authTypes)
	gr65SameSet(t, "api key in enum",
		gr65Enum(t, gr65Object(t, authDoc, "properties", "in")),
		[]string{"", "header", "query", "cookie"})
}

// TestGR65SchemaOAuthEnumsMatchNormalizers checks that every OAuth enum value
// the schemas accept normalizes to a value the runtime accepts.
func TestGR65SchemaOAuthEnumsMatchNormalizers(t *testing.T) {
	documents := []string{"request.schema.json", "collection.schema.json", "auth.schema.json"}
	grants := map[string]bool{
		core.OAuthGrantAuthorizationCode: true,
		core.OAuthGrantClientCredentials: true,
		core.OAuthGrantDeviceCode:        true,
	}
	clientAuth := map[string]bool{
		core.OAuthClientAuthBasic: true,
		core.OAuthClientAuthPost:  true,
		core.OAuthClientAuthNone:  true,
	}
	useTokens := map[string]bool{
		core.OAuthUseAccessToken: true,
		core.OAuthUseIDToken:     true,
	}
	for _, file := range documents {
		oauth := gr65Object(t, gr65LoadSchema(t, file), "$defs", "oauth")
		grantEnum := gr65Enum(t, gr65Object(t, oauth, "properties", "grantType"))
		for _, value := range grantEnum {
			cfg := &core.OAuthConfig{GrantType: value}
			if got := cfg.NormalizedGrantType(); !grants[got] {
				t.Errorf("%s grantType %q normalizes to %q, which is not supported", file, value, got)
			}
		}
		gr65HasAll(t, file+" grantType enum", grantEnum,
			[]string{core.OAuthGrantAuthorizationCode, core.OAuthGrantClientCredentials, core.OAuthGrantDeviceCode})

		clientEnum := gr65Enum(t, gr65Object(t, oauth, "properties", "clientAuthMethod"))
		for _, value := range clientEnum {
			cfg := &core.OAuthConfig{ClientAuthMethod: value}
			if got := cfg.NormalizedClientAuthMethod(); !clientAuth[got] {
				t.Errorf("%s clientAuthMethod %q normalizes to %q, which is not supported", file, value, got)
			}
		}
		gr65HasAll(t, file+" clientAuthMethod enum", clientEnum,
			[]string{core.OAuthClientAuthBasic, core.OAuthClientAuthPost, core.OAuthClientAuthNone})

		useEnum := gr65Enum(t, gr65Object(t, oauth, "properties", "useToken"))
		for _, value := range useEnum {
			cfg := &core.OAuthConfig{UseToken: value}
			if got := cfg.NormalizedUseToken(); !useTokens[got] {
				t.Errorf("%s useToken %q normalizes to %q, which is not supported", file, value, got)
			}
		}
		gr65HasAll(t, file+" useToken enum", useEnum,
			[]string{core.OAuthUseAccessToken, core.OAuthUseIDToken})
	}
}

// TestGR65SchemaMetadataVersionAndRefs enforces the published metadata and the
// offline promise: every $ref stays inside its own file's $defs.
func TestGR65SchemaMetadataVersionAndRefs(t *testing.T) {
	for _, file := range gr65SchemaFiles {
		doc := gr65LoadSchema(t, file)
		if got, _ := doc["$schema"].(string); got != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("%s $schema = %q, want the 2020-12 dialect", file, got)
		}
		if id, _ := doc["$id"].(string); !strings.HasPrefix(id, "urn:gorequest:format:v1:") {
			t.Errorf("%s $id = %q, want the v1 urn prefix", file, id)
		}
		sv := gr65Object(t, doc, "properties", "schemaVersion")
		num, ok := sv["const"].(json.Number)
		if !ok {
			t.Fatalf("%s schemaVersion const is %T, want a number", file, sv["const"])
		}
		value, err := num.Int64()
		if err != nil || value != int64(core.SupportedSchemaVersion) {
			t.Errorf("%s schemaVersion const = %v, core.SupportedSchemaVersion = %d", file, sv["const"], core.SupportedSchemaVersion)
		}
		gr65CheckLocalRefs(t, file, doc)
	}

	// Inline auth schemes may omit schemaVersion or write 0, both meaning 1.
	inline := gr65Object(t, gr65LoadSchema(t, "request.schema.json"), "$defs", "authScheme", "properties", "schemaVersion")
	raw, ok := inline["enum"]
	if !ok {
		t.Fatal("inline authScheme.schemaVersion has no enum")
	}
	values := gr65Numbers(t, raw)
	found := map[int64]bool{}
	for _, value := range values {
		found[value] = true
	}
	if !found[0] || !found[int64(core.SupportedSchemaVersion)] {
		t.Errorf("inline authScheme.schemaVersion enum = %v, want 0 and %d", values, core.SupportedSchemaVersion)
	}
}

// TestGR65SchemaRequiredFields pins the required lists that the loader really
// enforces: schemaVersion for every entity (ValidateEntityYAML) and id/name/
// http/url for requests (validateRequest).
func TestGR65SchemaRequiredFields(t *testing.T) {
	req := gr65LoadSchema(t, "request.schema.json")
	gr65SameSet(t, "request required", gr65Required(t, req), []string{"schemaVersion", "id", "name", "http"})
	gr65SameSet(t, "http required", gr65Required(t, gr65Object(t, req, "$defs", "http")), []string{"url"})
	for _, file := range gr65SchemaFiles {
		gr65HasAll(t, file+" required", gr65Required(t, gr65LoadSchema(t, file)), []string{"schemaVersion"})
	}
}

// TestGR65SchemaSharedDefsStayInSync keeps the intentionally duplicated
// definitions identical across files; the schema README promises they move
// together.
func TestGR65SchemaSharedDefsStayInSync(t *testing.T) {
	req := gr65LoadSchema(t, "request.schema.json")
	col := gr65LoadSchema(t, "collection.schema.json")
	auth := gr65LoadSchema(t, "auth.schema.json")
	pairs := []struct {
		label string
		a, b  any
	}{
		{"request/collection oauth", gr65Object(t, req, "$defs", "oauth"), gr65Object(t, col, "$defs", "oauth")},
		{"request/auth oauth", gr65Object(t, req, "$defs", "oauth"), gr65Object(t, auth, "$defs", "oauth")},
		{"request/collection authScheme", gr65Object(t, req, "$defs", "authScheme"), gr65Object(t, col, "$defs", "authScheme")},
		{"request/collection authRef", gr65Object(t, req, "$defs", "authRef"), gr65Object(t, col, "$defs", "authRef")},
	}
	for _, pair := range pairs {
		if !reflect.DeepEqual(gr65StripMeta(pair.a), gr65StripMeta(pair.b)) {
			t.Errorf("%s: duplicated $defs drifted apart; update both files together", pair.label)
		}
	}
}

// TestGR65SchemaDurationPatternMatchesParseDuration checks the published
// duration regex against time.ParseDuration itself, including the rule that a
// sign may only appear once at the start.
func TestGR65SchemaDurationPatternMatchesParseDuration(t *testing.T) {
	project := gr65Object(t, gr65LoadSchema(t, "project.schema.json"), "$defs", "duration")
	request := gr65Object(t, gr65LoadSchema(t, "request.schema.json"), "$defs", "duration")
	projectPattern, _ := project["pattern"].(string)
	requestPattern, _ := request["pattern"].(string)
	if projectPattern == "" || projectPattern != requestPattern {
		t.Fatalf("project/request duration patterns differ: %q vs %q", projectPattern, requestPattern)
	}
	re, err := regexp.Compile(projectPattern)
	if err != nil {
		t.Fatalf("duration pattern does not compile: %v", err)
	}
	samples := []string{
		"10s", "1.5h", "2h45m", "500ms", ".5s", "1.s", "1h30m0.5s", "-3s", "+2m", "0", "0s", "-0",
		"", "abc", "10x", "1s-2s", "1", "s", " 1s", "1.2.3s", "--1s",
	}
	for _, sample := range samples {
		_, err := time.ParseDuration(sample)
		if got, want := re.MatchString(sample), err == nil; got != want {
			t.Errorf("duration pattern match(%q) = %v, time.ParseDuration valid = %v", sample, got, want)
		}
	}
}

func gr65CheckLocalRefs(t *testing.T, file string, doc map[string]any) {
	t.Helper()
	defs, _ := doc["$defs"].(map[string]any)
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			for key, value := range node {
				if key == "$ref" {
					ref, ok := value.(string)
					if !ok || !strings.HasPrefix(ref, "#/$defs/") {
						t.Errorf("%s: $ref %v is not a local $defs reference", file, value)
						continue
					}
					name := strings.TrimPrefix(ref, "#/$defs/")
					if _, exists := defs[name]; !exists {
						t.Errorf("%s: $ref %q does not resolve in this file", file, ref)
					}
					continue
				}
				walk(value)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(doc)
}

func gr65StripMeta(value any) any {
	switch node := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for key, item := range node {
			switch key {
			case "description", "title", "$comment":
				continue
			}
			out[key] = gr65StripMeta(item)
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i, item := range node {
			out[i] = gr65StripMeta(item)
		}
		return out
	default:
		return value
	}
}

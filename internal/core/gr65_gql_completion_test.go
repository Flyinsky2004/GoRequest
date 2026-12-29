package core

import (
	"fmt"
	"strings"
	"testing"
)

const gr65TestSDL = `type Query {
  user(id: ID!, note: String = "n"): User
  users(limit: Int = 10): [User!]!
  search(q: String!): [SearchResult!]!
  viewer: Node
  legacy: String @deprecated(reason: "Use user")
}

type Mutation {
  rename(id: ID!, name: String!): User!
}

type Subscription {
  userChanged(id: ID!): User!
}

interface Node {
  id: ID!
}

type User implements Node {
  id: ID!
  name: String
  NameAlias: String
  email: String
  role: Role
  friends(first: Int = 10): [User!]!
}

type Post implements Node {
  id: ID!
  title: String!
}

union SearchResult = User | Post

enum Role {
  ADMIN
  GUEST
}
`

func gr65ParseMarker(t *testing.T, marked string) (doc string, anchor, head int) {
	t.Helper()
	if strings.Contains(marked, "[") && strings.Contains(marked, "]") && strings.Count(marked, "|") == 0 {
		a := strings.IndexByte(marked, '[')
		withoutA := marked[:a] + marked[a+1:]
		b := strings.IndexByte(withoutA, ']')
		if b < a {
			t.Fatalf("invalid selection marker in %q", marked)
		}
		return withoutA[:b] + withoutA[b+1:], a, b
	}
	idx := strings.IndexByte(marked, '|')
	if idx < 0 || strings.Count(marked, "|") != 1 {
		t.Fatalf("expected exactly one '|' cursor marker in %q", marked)
	}
	return marked[:idx] + marked[idx+1:], idx, idx
}

func gr65MustModel(t *testing.T, sdl string) *GraphQLSchemaModel {
	t.Helper()
	m, err := ParseGraphQLSchemaSDL("gr65.graphql", sdl)
	if err != nil {
		t.Fatalf("ParseGraphQLSchemaSDL: %v", err)
	}
	return m
}

func gr65ItemNames(res GraphQLCompletionResult) []string {
	out := make([]string, len(res.Items))
	for i, it := range res.Items {
		out[i] = it.Name
	}
	return out
}

func gr65HasItem(res GraphQLCompletionResult, name string) bool {
	for _, it := range res.Items {
		if it.Name == name {
			return true
		}
	}
	return false
}

func TestGR65GqlCompletionOperationsAndNesting(t *testing.T) {
	model := gr65MustModel(t, gr65TestSDL)
	cases := []struct {
		name       string
		marked     string
		wantOp     string
		wantParent string
		wantPrefix string
		wantItems  []string
		wantMiss   []string
	}{
		{
			name:       "shorthand query root",
			marked:     "{ | }",
			wantOp:     "query",
			wantParent: "Query",
			wantItems:  []string{"legacy", "search", "user", "users", "viewer"},
		},
		{
			name:       "named query nested alias and args",
			marked:     `query GetUser($id: ID!) { myUser: user(id: $id, note: "x") @include(if: true) { na| } }`,
			wantOp:     "query",
			wantParent: "User",
			wantPrefix: "na",
			wantItems:  []string{"name"},
			wantMiss:   []string{"email", "id"},
		},
		{
			name:       "nested list non-null unwrap",
			marked:     `query { users(limit: 5) { friends(first: 2) { e| } } }`,
			wantOp:     "query",
			wantParent: "User",
			wantPrefix: "e",
			wantItems:  []string{"email"},
		},
		{
			name:       "mutation root and return object",
			marked:     `mutation { r| }`,
			wantOp:     "mutation",
			wantParent: "Mutation",
			wantPrefix: "r",
			wantItems:  []string{"rename"},
		},
		{
			name:       "mutation nested selection",
			marked:     `mutation { renamed: rename(id: "1", name: "a") { ro| } }`,
			wantOp:     "mutation",
			wantParent: "User",
			wantPrefix: "ro",
			wantItems:  []string{"role"},
		},
		{
			name:       "subscription root and nested selection",
			marked:     `subscription Watch { userChanged(id: "1") { id | } }`,
			wantOp:     "subscription",
			wantParent: "User",
			wantItems:  []string{"email", "friends", "id", "name", "role"},
		},
		{
			name:       "nested input object braces inside arguments do not shift parent",
			marked:     `query { aliasU: user(id: "1", note: "{not_a_selection}") @live { | } }`,
			wantOp:     "query",
			wantParent: "User",
			wantItems:  []string{"email", "friends", "id", "name", "role"},
		},
		{
			name:       "closing nested block pops back to Query",
			marked:     `query { user(id: "1") { id } | }`,
			wantOp:     "query",
			wantParent: "Query",
			wantItems:  []string{"legacy", "search", "user", "users", "viewer"},
		},
		{
			name:       "inline fragment on union",
			marked:     `query { search(q: "go") { ... on Post { t| } } }`,
			wantOp:     "query",
			wantParent: "Post",
			wantPrefix: "t",
			wantItems:  []string{"title"},
			wantMiss:   []string{"email"},
		},
		{
			name:       "fragment definition body",
			marked:     `fragment UserFields on User { fr| }`,
			wantOp:     "",
			wantParent: "User",
			wantPrefix: "fr",
			wantItems:  []string{"friends"},
		},
		{
			name:       "interface field completion",
			marked:     `query { viewer { | } }`,
			wantOp:     "query",
			wantParent: "Node",
			wantItems:  []string{"id"},
			wantMiss:   []string{"email"},
		},
		{
			name:       "directive without args before sibling field",
			marked:     "query {\n  user(id: \"1\") @live\n  l|\n}",
			wantOp:     "query",
			wantParent: "Query",
			wantPrefix: "l",
			wantItems:  []string{"legacy"},
		},
		{
			name:       "multiple operations keep isolated context",
			marked:     "query One { user(id: \"1\") { id } }\nmutation Two { rename(id: \"1\", name: \"n\") { e| } }",
			wantOp:     "mutation",
			wantParent: "User",
			wantPrefix: "e",
			wantItems:  []string{"email"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, a, h := gr65ParseMarker(t, tc.marked)
			res := CompleteGraphQLDocument(model, doc, a, h)
			if res.Status != GraphQLCompletionOK {
				t.Fatalf("status = %s reason=%s, want ok", res.Status, res.Reason)
			}
			if res.OperationType != tc.wantOp || res.ParentType != tc.wantParent || res.Prefix != tc.wantPrefix {
				t.Fatalf("got op=%q parent=%q prefix=%q, want op=%q parent=%q prefix=%q",
					res.OperationType, res.ParentType, res.Prefix, tc.wantOp, tc.wantParent, tc.wantPrefix)
			}
			for _, want := range tc.wantItems {
				if !gr65HasItem(res, want) {
					t.Fatalf("missing item %q in %v", want, gr65ItemNames(res))
				}
			}
			for _, miss := range tc.wantMiss {
				if gr65HasItem(res, miss) {
					t.Fatalf("unexpected item %q in %v", miss, gr65ItemNames(res))
				}
			}
		})
	}
}

func TestGR65GqlCompletionPartialDocuments(t *testing.T) {
	model := gr65MustModel(t, gr65TestSDL)

	doc, a, h := gr65ParseMarker(t, `query { user(id: "1") { friends(first: 5) { na|`)
	res := CompleteGraphQLDocument(model, doc, a, h)
	if res.Status != GraphQLCompletionOK || res.ParentType != "User" || res.Prefix != "na" {
		t.Fatalf("partial nested failed: %+v", res)
	}
	if doc[res.TokenStart:res.TokenEnd] != "na" {
		t.Fatalf("token span = %q, want %q", doc[res.TokenStart:res.TokenEnd], "na")
	}

	doc, a, h = gr65ParseMarker(t, `query { myUser: |`)
	res = CompleteGraphQLDocument(model, doc, a, h)
	if res.Status != GraphQLCompletionOK || res.ParentType != "Query" || res.Prefix != "" {
		t.Fatalf("trailing alias colon failed: %+v", res)
	}
	if res.TokenStart != a || res.TokenEnd != a {
		t.Fatalf("expected insert range at %d, got [%d,%d]", a, res.TokenStart, res.TokenEnd)
	}

	doc, a, h = gr65ParseMarker(t, `query { us|er }`)
	res = CompleteGraphQLDocument(model, doc, a, h)
	if res.Status != GraphQLCompletionOK || res.Prefix != "us" || doc[res.TokenStart:res.TokenEnd] != "user" {
		t.Fatalf("mid-token span failed: %+v token=%q", res, doc[res.TokenStart:res.TokenEnd])
	}

	doc, a, h = gr65ParseMarker(t, `query { |user }`)
	res = CompleteGraphQLDocument(model, doc, a, h)
	if res.Status != GraphQLCompletionOK || res.Prefix != "" || doc[res.TokenStart:res.TokenEnd] != "user" {
		t.Fatalf("token-start span failed: %+v token=%q", res, doc[res.TokenStart:res.TokenEnd])
	}
}

func TestGR65GqlCompletionNoGuessingAndBounds(t *testing.T) {
	model := gr65MustModel(t, gr65TestSDL)
	queryOnly := gr65MustModel(t, `type Query { ping: String }`)

	if res := CompleteGraphQLDocument(nil, "{ | }", 2, 2); res.Status != GraphQLCompletionNoSchema {
		t.Fatalf("nil schema status = %s, want no_schema", res.Status)
	}
	if res := CompleteGraphQLDocument(model, strings.Repeat(" ", MaxGraphQLDocumentBytes+1), 0, 0); res.Status != GraphQLCompletionTooLarge {
		t.Fatalf("oversized doc status = %s, want too_large", res.Status)
	}

	cases := []struct {
		name       string
		model      *GraphQLSchemaModel
		marked     string
		wantStatus GraphQLCompletionStatus
		wantReason string
	}{
		{"missing mutation root", queryOnly, `mutation { | }`, GraphQLCompletionNoContext, "root_type_missing"},
		{"unknown enclosing field", model, `query { nope { | } }`, GraphQLCompletionNoContext, "unknown_field"},
		{"scalar parent", model, `query { user(id: "1") { name { | } } }`, GraphQLCompletionNoContext, "scalar_parent"},
		{"union without fragment", model, `query { search(q: "x") { | } }`, GraphQLCompletionNoContext, "union_requires_fragment"},
		{"inside string", model, `query { user(id: "a|b") { id } }`, GraphQLCompletionInString, "in_string"},
		{"inside unterminated string", model, `query { user(id: "abc|`, GraphQLCompletionInString, "in_string"},
		{"inside block string", model, "query { user(note: \"\"\"line1\nli|ne2\"\"\") { id } }", GraphQLCompletionInString, "in_string"},
		{"inside comment", model, "query {\n  # hel|lo\n}", GraphQLCompletionInComment, "in_comment"},
		{"inside arguments", model, `query { user(i|) { id } }`, GraphQLCompletionNoContext, "inside_arguments"},
		{"inside var defs", model, `query Q($i|) { viewer { id } }`, GraphQLCompletionNoContext, "variable_definition"},
		{"inside directive name", model, `query { user(id: "1") @inc| { id } }`, GraphQLCompletionNoContext, "directive"},
		{"alias name before colon", model, `query { al|ias: user(id: "1") { id } }`, GraphQLCompletionNoContext, "alias_name"},
		{"outside empty doc", model, `|`, GraphQLCompletionNoContext, "outside_selection"},
		{"operation header name", model, `query Get|User { viewer { id } }`, GraphQLCompletionNoContext, "outside_selection"},
		{"fragment spread name", model, `query { ...Us| }`, GraphQLCompletionNoContext, "fragment_spread"},
		{"type condition", model, `query { search(q: "x") { ... on Us| { id } } }`, GraphQLCompletionNoContext, "type_condition"},
		{"fragment header", model, `fragment F on Us| { id }`, GraphQLCompletionNoContext, "fragment_header"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, a, h := gr65ParseMarker(t, tc.marked)
			res := CompleteGraphQLDocument(tc.model, doc, a, h)
			if res.Status != tc.wantStatus || (tc.wantReason != "" && res.Reason != tc.wantReason) {
				t.Fatalf("got status=%s reason=%s, want status=%s reason=%s", res.Status, res.Reason, tc.wantStatus, tc.wantReason)
			}
		})
	}

	// Caret immediately before '#' or on the line after a comment stays valid.
	for _, marked := range []string{"query {\n  |# comment\n}", "query {\n  # comment\n  |\n}"} {
		doc, a, h := gr65ParseMarker(t, marked)
		if res := CompleteGraphQLDocument(model, doc, a, h); res.Status != GraphQLCompletionOK || res.ParentType != "Query" {
			t.Fatalf("expected OK for %q, got %+v", marked, res)
		}
	}

	// Bounded output on a type with more than MaxGraphQLCompletionItems fields.
	var sb strings.Builder
	sb.WriteString("type Query {\n")
	totalFields := MaxGraphQLCompletionItems + 25
	for i := range totalFields {
		fmt.Fprintf(&sb, "  f%03d: String\n", i)
	}
	sb.WriteString("}\n")
	bigModel := gr65MustModel(t, sb.String())
	res := CompleteGraphQLDocument(bigModel, "{   }", 2, 2)
	if res.Status != GraphQLCompletionOK || len(res.Items) != MaxGraphQLCompletionItems || res.TotalMatches != totalFields || !res.Truncated {
		t.Fatalf("truncation wrong: status=%s len=%d total=%d truncated=%v", res.Status, len(res.Items), res.TotalMatches, res.Truncated)
	}
}

func TestGR65GqlCompletionUnicodeAndSelection(t *testing.T) {
	model := gr65MustModel(t, gr65TestSDL)

	// Multibyte comment and emoji string before the caret preserve byte offsets.
	doc, a, h := gr65ParseMarker(t, "# 中文注释\nquery {\n  user(id: \"你好🎉\") {\n    na|\n  }\n}")
	res := CompleteGraphQLDocument(model, doc, a, h)
	if res.Status != GraphQLCompletionOK || res.ParentType != "User" || doc[res.TokenStart:res.TokenEnd] != "na" {
		t.Fatalf("unicode offset failed: %+v", res)
	}

	// Selection inside Unicode string / comment is refused without guessing.
	doc, a, h = gr65ParseMarker(t, `query { user(id: "你好[🎉]世界") { id } }`)
	if res := CompleteGraphQLDocument(model, doc, a, h); res.Status != GraphQLCompletionInString {
		t.Fatalf("unicode string selection status = %s, want in_string", res.Status)
	}
	doc, a, h = gr65ParseMarker(t, "# [中文]注释\nquery { viewer { id } }")
	if res := CompleteGraphQLDocument(model, doc, a, h); res.Status != GraphQLCompletionInComment {
		t.Fatalf("unicode comment selection status = %s, want in_comment", res.Status)
	}

	// Non-empty selection inside one identifier replaces the whole token.
	doc, a, h = gr65ParseMarker(t, `query { us[er] }`)
	res = CompleteGraphQLDocument(model, doc, a, h)
	if res.Status != GraphQLCompletionOK || res.Prefix != "us" || doc[res.TokenStart:res.TokenEnd] != "user" {
		t.Fatalf("partial identifier selection failed: %+v", res)
	}

	// Selection spanning multiple tokens or braces is refused.
	doc, a, h = gr65ParseMarker(t, `query { [user { id }] }`)
	if res := CompleteGraphQLDocument(model, doc, a, h); res.Status != GraphQLCompletionNoContext || res.Reason != "selection_spans_context" {
		t.Fatalf("spanning selection got %+v", res)
	}

	// Invalid UTF-8 byte boundary and out-of-range offsets are rejected.
	utfDoc := `query { user(id: "你") { id } }`
	midRune := strings.Index(utfDoc, "你") + 1
	if res := CompleteGraphQLDocument(model, utfDoc, midRune, midRune); res.Status != GraphQLCompletionInvalidSelection {
		t.Fatalf("mid-rune offset got %+v", res)
	}
	if res := CompleteGraphQLDocument(model, utfDoc, -1, 0); res.Status != GraphQLCompletionInvalidSelection {
		t.Fatalf("negative offset got %+v", res)
	}
	if res := CompleteGraphQLDocument(model, utfDoc, 0, len(utfDoc)+1); res.Status != GraphQLCompletionInvalidSelection {
		t.Fatalf("past-EOF offset got %+v", res)
	}

	// Raw non-ASCII token outside a string/comment is rejected honestly.
	doc, a, h = gr65ParseMarker(t, `query { 用户| }`)
	if res := CompleteGraphQLDocument(model, doc, a, h); res.Status != GraphQLCompletionNoContext || res.Reason != "invalid_token" {
		t.Fatalf("invalid unicode token got %+v", res)
	}

	// Exact-case prefix ranks before case-insensitive prefix; no match stays empty.
	doc, a, h = gr65ParseMarker(t, `query { user(id: "1") { nam| } }`)
	res = CompleteGraphQLDocument(model, doc, a, h)
	if res.Status != GraphQLCompletionOK || len(res.Items) != 2 || res.Items[0].Name != "name" || res.Items[1].Name != "NameAlias" {
		t.Fatalf("prefix ranking wrong: %+v", gr65ItemNames(res))
	}
	doc, a, h = gr65ParseMarker(t, `query { zzzNotFound| }`)
	res = CompleteGraphQLDocument(model, doc, a, h)
	if res.Status != GraphQLCompletionOK || len(res.Items) != 0 || res.TotalMatches != 0 {
		t.Fatalf("zero match wrong: %+v", res)
	}
}

package core

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/vektah/gqlparser/v2/ast"
)

// GraphQL completion limits. The engine runs purely in memory on the already
// loaded local SDL model and never reads files or touches the network.
const (
	MaxGraphQLCompletionItems           = 100
	MaxGraphQLCompletionArgSummaryBytes = 120
)

// GraphQLCompletionStatus reports whether field completion succeeded or why
// the engine declined to guess candidates at the given cursor/selection.
type GraphQLCompletionStatus string

const (
	GraphQLCompletionOK               GraphQLCompletionStatus = "ok"
	GraphQLCompletionNoSchema         GraphQLCompletionStatus = "no_schema"
	GraphQLCompletionInString         GraphQLCompletionStatus = "in_string"
	GraphQLCompletionInComment        GraphQLCompletionStatus = "in_comment"
	GraphQLCompletionInvalidSelection GraphQLCompletionStatus = "invalid_selection"
	GraphQLCompletionTooLarge         GraphQLCompletionStatus = "too_large"
	GraphQLCompletionNoContext        GraphQLCompletionStatus = "no_context"
)

// GraphQLCompletionItem describes one schema-derived field candidate.
type GraphQLCompletionItem struct {
	Name              string
	Type              string
	ArgsSummary       string
	Description       string
	Deprecated        bool
	DeprecationReason string
	Field             GraphQLSchemaFieldInfo
}

// GraphQLCompletionResult is the bounded, deterministic result of a local
// schema-aware field completion lookup. TokenStart and TokenEnd are UTF-8 byte
// offsets into the input document.
type GraphQLCompletionResult struct {
	Status                GraphQLCompletionStatus
	Reason                string
	ParentType            string
	OperationType         string
	TokenStart            int
	TokenEnd              int
	Prefix                string
	Items                 []GraphQLCompletionItem
	TotalMatches          int
	Truncated             bool
	ParentFieldsTruncated bool
}

// CompleteGraphQLDocument returns bounded, schema-aware field completions for
// the GraphQL selection set enclosing anchor/head (UTF-8 byte offsets). It
// handles query, mutation, subscription, shorthand queries, fragment
// definitions, inline fragments, aliases, arguments (including nested input
// objects/lists), directives and partial documents without guessing inside
// strings, comments, argument lists, directives, headers or unknown types.
func CompleteGraphQLDocument(model *GraphQLSchemaModel, doc string, anchor, head int) GraphQLCompletionResult {
	if model == nil || model.schema == nil {
		return GraphQLCompletionResult{Status: GraphQLCompletionNoSchema, Reason: "no_schema"}
	}
	if len(doc) > MaxGraphQLDocumentBytes {
		return GraphQLCompletionResult{Status: GraphQLCompletionTooLarge, Reason: "document_too_large"}
	}
	selStart, selEnd := min(anchor, head), max(anchor, head)
	if selStart < 0 || selEnd > len(doc) {
		return GraphQLCompletionResult{Status: GraphQLCompletionInvalidSelection, Reason: "out_of_range"}
	}
	if !gr65GqlIsUTF8Boundary(doc, selStart) || !gr65GqlIsUTF8Boundary(doc, selEnd) {
		return GraphQLCompletionResult{Status: GraphQLCompletionInvalidSelection, Reason: "invalid_utf8_boundary"}
	}

	tokens, errReason := gr65GqlTokenize(doc)
	if errReason != "" {
		return GraphQLCompletionResult{Status: GraphQLCompletionTooLarge, Reason: errReason}
	}
	if status, reason := gr65GqlCheckLiteralAt(tokens, selStart, selEnd); status != "" {
		return GraphQLCompletionResult{Status: status, Reason: reason}
	}

	sig := make([]gr65GqlToken, 0, len(tokens))
	for _, tok := range tokens {
		if tok.Kind != gr65GqlTokComment {
			sig = append(sig, tok)
		}
	}

	loc, failReason := gr65GqlLocateToken(sig, doc, selStart, selEnd)
	if failReason != "" {
		return GraphQLCompletionResult{Status: GraphQLCompletionNoContext, Reason: failReason}
	}
	if loc.activeIdx >= 0 && loc.activeIdx+1 < len(sig) && sig[loc.activeIdx+1].Kind == gr65GqlTokColon {
		return GraphQLCompletionResult{Status: GraphQLCompletionNoContext, Reason: "alias_name"}
	}

	parentType, opType, reason := gr65GqlResolveContext(model, sig[:loc.stopIdx])
	if reason != "" || parentType == "" {
		if reason == "" {
			reason = "outside_selection"
		}
		return GraphQLCompletionResult{
			Status:        GraphQLCompletionNoContext,
			Reason:        reason,
			ParentType:    parentType,
			OperationType: opType,
		}
	}

	fields, fieldsTruncated := gr65GqlParentFields(model, parentType)
	if fields == nil {
		return GraphQLCompletionResult{
			Status:        GraphQLCompletionNoContext,
			Reason:        "unknown_type",
			ParentType:    parentType,
			OperationType: opType,
		}
	}

	items, total, truncated := gr65GqlFilterAndRankFields(fields, loc.prefix)
	return GraphQLCompletionResult{
		Status:                GraphQLCompletionOK,
		ParentType:            parentType,
		OperationType:         opType,
		TokenStart:            loc.start,
		TokenEnd:              loc.end,
		Prefix:                loc.prefix,
		Items:                 items,
		TotalMatches:          total,
		Truncated:             truncated,
		ParentFieldsTruncated: fieldsTruncated,
	}
}

func gr65GqlIsUTF8Boundary(s string, off int) bool {
	if off < 0 || off > len(s) {
		return false
	}
	if off == 0 || off == len(s) {
		return true
	}
	return isUTF8RuneStart(s[off])
}

type gr65GqlTokKind uint8

const (
	gr65GqlTokInvalid gr65GqlTokKind = iota
	gr65GqlTokComment
	gr65GqlTokString
	gr65GqlTokBlockString
	gr65GqlTokName
	gr65GqlTokNumber
	gr65GqlTokSpread
	gr65GqlTokBang
	gr65GqlTokDollar
	gr65GqlTokAmp
	gr65GqlTokParenL
	gr65GqlTokParenR
	gr65GqlTokColon
	gr65GqlTokEquals
	gr65GqlTokAt
	gr65GqlTokBracketL
	gr65GqlTokBracketR
	gr65GqlTokBraceL
	gr65GqlTokBraceR
	gr65GqlTokPipe
)

type gr65GqlToken struct {
	Kind         gr65GqlTokKind
	Start        int
	End          int
	Value        string
	Unterminated bool
}

// gr65GqlTokenize scans GraphQL source into UTF-8 byte-offset tokens while
// preserving comments and unterminated string literals so cursor context checks
// stay accurate on partial documents.
func gr65GqlTokenize(doc string) ([]gr65GqlToken, string) {
	var out []gr65GqlToken
	n := len(doc)
	i := 0
	for i < n {
		// Skip GraphQL ignored tokens (BOM, whitespace, comma).
		b := doc[i]
		if b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == ',' {
			i++
			continue
		}
		if b == 0xEF && i+2 < n && doc[i+1] == 0xBB && doc[i+2] == 0xBF {
			i += 3
			continue
		}
		if len(out) >= MaxGraphQLTokens {
			return nil, "too_many_tokens"
		}
		start := i
		switch {
		case b == '#':
			i++
			for i < n && doc[i] != '\n' && doc[i] != '\r' {
				i++
			}
			out = append(out, gr65GqlToken{Kind: gr65GqlTokComment, Start: start, End: i})
		case strings.HasPrefix(doc[i:], `"""`):
			end, unterminated := gr65GqlReadBlockString(doc, i)
			out = append(out, gr65GqlToken{Kind: gr65GqlTokBlockString, Start: start, End: end, Unterminated: unterminated})
			i = end
		case b == '"':
			end, unterminated := gr65GqlReadString(doc, i)
			out = append(out, gr65GqlToken{Kind: gr65GqlTokString, Start: start, End: end, Unterminated: unterminated})
			i = end
		case strings.HasPrefix(doc[i:], "..."):
			i += 3
			out = append(out, gr65GqlToken{Kind: gr65GqlTokSpread, Start: start, End: i, Value: "..."})
		case gr65GqlIsNameStart(b):
			i++
			for i < n && gr65GqlIsNameContinue(doc[i]) {
				i++
			}
			out = append(out, gr65GqlToken{Kind: gr65GqlTokName, Start: start, End: i, Value: doc[start:i]})
		case (b >= '0' && b <= '9') || (b == '-' && i+1 < n && doc[i+1] >= '0' && doc[i+1] <= '9'):
			end := gr65GqlReadNumber(doc, i)
			out = append(out, gr65GqlToken{Kind: gr65GqlTokNumber, Start: start, End: end, Value: doc[start:end]})
			i = end
		default:
			if kind, ok := gr65GqlSinglePunct(b); ok {
				i++
				out = append(out, gr65GqlToken{Kind: kind, Start: start, End: i, Value: doc[start:i]})
				continue
			}
			_, w := utf8.DecodeRuneInString(doc[i:])
			if w <= 0 {
				w = 1
			}
			i += w
			out = append(out, gr65GqlToken{Kind: gr65GqlTokInvalid, Start: start, End: i, Value: doc[start:i]})
		}
	}
	return out, ""
}

func gr65GqlReadString(doc string, start int) (int, bool) {
	i := start + 1
	n := len(doc)
	for i < n {
		b := doc[i]
		if b == '"' {
			return i + 1, false
		}
		if b == '\n' || b == '\r' {
			return i, true
		}
		if b == '\\' {
			i++
			if i < n && doc[i] != '\n' && doc[i] != '\r' {
				i++
			}
			continue
		}
		i++
	}
	return n, true
}

func gr65GqlReadBlockString(doc string, start int) (int, bool) {
	i := start + 3
	n := len(doc)
	for i < n {
		b := doc[i]
		if b == '\\' && i+4 <= n && doc[i+1:i+4] == `"""` {
			i += 4
			continue
		}
		if b == '"' {
			quotes := 1
			j := i + 1
			for j < n && doc[j] == '"' {
				quotes++
				j++
			}
			if quotes >= 3 {
				return j, false
			}
			i = j
			continue
		}
		i++
	}
	return n, true
}

func gr65GqlReadNumber(doc string, start int) int {
	i := start
	n := len(doc)
	if i < n && doc[i] == '-' {
		i++
	}
	for i < n && doc[i] >= '0' && doc[i] <= '9' {
		i++
	}
	if i < n && doc[i] == '.' && i+1 < n && doc[i+1] >= '0' && doc[i+1] <= '9' {
		i++
		for i < n && doc[i] >= '0' && doc[i] <= '9' {
			i++
		}
	}
	if i < n && (doc[i] == 'e' || doc[i] == 'E') {
		j := i + 1
		if j < n && (doc[j] == '+' || doc[j] == '-') {
			j++
		}
		if j < n && doc[j] >= '0' && doc[j] <= '9' {
			i = j
			for i < n && doc[i] >= '0' && doc[i] <= '9' {
				i++
			}
		}
	}
	return i
}

func gr65GqlSinglePunct(b byte) (gr65GqlTokKind, bool) {
	switch b {
	case '!':
		return gr65GqlTokBang, true
	case '$':
		return gr65GqlTokDollar, true
	case '&':
		return gr65GqlTokAmp, true
	case '(':
		return gr65GqlTokParenL, true
	case ')':
		return gr65GqlTokParenR, true
	case ':':
		return gr65GqlTokColon, true
	case '=':
		return gr65GqlTokEquals, true
	case '@':
		return gr65GqlTokAt, true
	case '[':
		return gr65GqlTokBracketL, true
	case ']':
		return gr65GqlTokBracketR, true
	case '{':
		return gr65GqlTokBraceL, true
	case '}':
		return gr65GqlTokBraceR, true
	case '|':
		return gr65GqlTokPipe, true
	default:
		return 0, false
	}
}

func gr65GqlIsNameStart(b byte) bool {
	return b == '_' || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func gr65GqlIsNameContinue(b byte) bool {
	return gr65GqlIsNameStart(b) || (b >= '0' && b <= '9')
}

func gr65GqlCheckLiteralAt(tokens []gr65GqlToken, selStart, selEnd int) (GraphQLCompletionStatus, string) {
	collapsed := selStart == selEnd
	for _, tok := range tokens {
		switch tok.Kind {
		case gr65GqlTokComment:
			if collapsed {
				if selStart > tok.Start && selStart <= tok.End {
					return GraphQLCompletionInComment, "in_comment"
				}
			} else if selStart < tok.End && selEnd > tok.Start {
				return GraphQLCompletionInComment, "in_comment"
			}
		case gr65GqlTokString, gr65GqlTokBlockString:
			if collapsed {
				if tok.Unterminated {
					if selStart > tok.Start && selStart <= tok.End {
						return GraphQLCompletionInString, "in_string"
					}
				} else if selStart > tok.Start && selStart < tok.End {
					return GraphQLCompletionInString, "in_string"
				}
			} else if selStart < tok.End && selEnd > tok.Start {
				return GraphQLCompletionInString, "in_string"
			}
		}
	}
	return "", ""
}

type gr65GqlTokenLoc struct {
	activeIdx int
	stopIdx   int
	start     int
	end       int
	prefix    string
}

func gr65GqlLocateToken(sig []gr65GqlToken, doc string, selStart, selEnd int) (gr65GqlTokenLoc, string) {
	if selStart < selEnd {
		var overlaps []int
		firstAfter := len(sig)
		for i, tok := range sig {
			if tok.Start >= selEnd && firstAfter == len(sig) {
				firstAfter = i
			}
			if tok.Start < selEnd && tok.End > selStart {
				overlaps = append(overlaps, i)
			}
		}
		if len(overlaps) == 0 {
			return gr65GqlTokenLoc{
				activeIdx: -1,
				stopIdx:   firstAfter,
				start:     selStart,
				end:       selEnd,
			}, ""
		}
		if len(overlaps) == 1 {
			idx := overlaps[0]
			tok := sig[idx]
			if tok.Kind == gr65GqlTokName && selStart >= tok.Start && selEnd <= tok.End {
				return gr65GqlTokenLoc{
					activeIdx: idx,
					stopIdx:   idx,
					start:     tok.Start,
					end:       tok.End,
					prefix:    doc[tok.Start:selStart],
				}, ""
			}
			if tok.Kind == gr65GqlTokInvalid {
				return gr65GqlTokenLoc{}, "invalid_token"
			}
		}
		return gr65GqlTokenLoc{}, "selection_spans_context"
	}

	caret := selStart
	invalidIdx := -1
	for i, tok := range sig {
		if tok.Start <= caret && caret <= tok.End {
			if tok.Kind == gr65GqlTokName {
				return gr65GqlTokenLoc{
					activeIdx: i,
					stopIdx:   i,
					start:     tok.Start,
					end:       tok.End,
					prefix:    doc[tok.Start:caret],
				}, ""
			}
			if tok.Kind == gr65GqlTokInvalid {
				invalidIdx = i
			}
		}
	}
	if invalidIdx >= 0 {
		return gr65GqlTokenLoc{}, "invalid_token"
	}

	stopIdx := len(sig)
	for i, tok := range sig {
		if tok.Start >= caret {
			stopIdx = i
			break
		}
	}
	return gr65GqlTokenLoc{
		activeIdx: -1,
		stopIdx:   stopIdx,
		start:     caret,
		end:       caret,
	}, ""
}

type gr65GqlScopeKind uint8

const (
	gr65GqlScopeRoot gr65GqlScopeKind = iota
	gr65GqlScopeSelection
	gr65GqlScopeArgs
	gr65GqlScopeVarDefs
	gr65GqlScopeInputVal
)

type gr65GqlRootStage uint8

const (
	gr65GqlRootExpectDef gr65GqlRootStage = iota
	gr65GqlRootAfterOpKeyword
	gr65GqlRootAfterOpHeader
	gr65GqlRootFragExpectName
	gr65GqlRootFragExpectOn
	gr65GqlRootFragExpectType
	gr65GqlRootFragAfterType
)

type gr65GqlSelStage uint8

const (
	gr65GqlSelExpectItem gr65GqlSelStage = iota
	gr65GqlSelAfterName
	gr65GqlSelAfterAliasColon
	gr65GqlSelAfterField
	gr65GqlSelAfterSpread
	gr65GqlSelAfterSpreadOn
	gr65GqlSelAfterSpreadType
)

type gr65GqlFrame struct {
	kind       gr65GqlScopeKind
	closeKind  gr65GqlTokKind // for input objects/lists inside args/var defs
	parentType string
	opType     string
	reason     string

	rootStage           gr65GqlRootStage
	pendingFragType     string
	selStage            gr65GqlSelStage
	pendingField        string
	pendingInlineType   string
	inDirective         bool
	directiveExpectName bool
	directiveAllowArgs  bool
	rootDirReturn       gr65GqlRootStage
	selDirReturn        gr65GqlSelStage
}

func gr65GqlResolveContext(model *GraphQLSchemaModel, before []gr65GqlToken) (parentType, opType, reason string) {
	stack := []gr65GqlFrame{{kind: gr65GqlScopeRoot, rootStage: gr65GqlRootExpectDef}}

	for _, tok := range before {
		top := &stack[len(stack)-1]
		switch top.kind {
		case gr65GqlScopeInputVal:
			switch tok.Kind {
			case gr65GqlTokBraceL:
				stack = append(stack, gr65GqlFrame{kind: gr65GqlScopeInputVal, closeKind: gr65GqlTokBraceR, reason: top.reason})
			case gr65GqlTokBracketL:
				stack = append(stack, gr65GqlFrame{kind: gr65GqlScopeInputVal, closeKind: gr65GqlTokBracketR, reason: top.reason})
			default:
				if tok.Kind == top.closeKind {
					stack = stack[:len(stack)-1]
				}
			}

		case gr65GqlScopeArgs, gr65GqlScopeVarDefs:
			switch tok.Kind {
			case gr65GqlTokBraceL:
				stack = append(stack, gr65GqlFrame{kind: gr65GqlScopeInputVal, closeKind: gr65GqlTokBraceR, reason: top.reason})
			case gr65GqlTokBracketL:
				stack = append(stack, gr65GqlFrame{kind: gr65GqlScopeInputVal, closeKind: gr65GqlTokBracketR, reason: top.reason})
			case gr65GqlTokParenL:
				stack = append(stack, gr65GqlFrame{kind: top.kind, closeKind: gr65GqlTokParenR, reason: top.reason})
			case gr65GqlTokParenR:
				stack = stack[:len(stack)-1]
			}

		case gr65GqlScopeRoot:
			if top.inDirective {
				if top.directiveExpectName {
					if tok.Kind == gr65GqlTokName {
						top.directiveExpectName = false
						top.directiveAllowArgs = true
						continue
					}
					top.inDirective = false
					top.directiveExpectName = false
					top.directiveAllowArgs = false
					top.rootStage = top.rootDirReturn
				} else if tok.Kind == gr65GqlTokParenL && top.directiveAllowArgs {
					top.inDirective = false
					top.directiveAllowArgs = false
					top.rootStage = top.rootDirReturn
					stack = append(stack, gr65GqlFrame{kind: gr65GqlScopeArgs, closeKind: gr65GqlTokParenR, reason: "inside_arguments"})
					continue
				} else {
					top.inDirective = false
					top.directiveAllowArgs = false
					top.rootStage = top.rootDirReturn
				}
			}
			gr65GqlStepRoot(model, &stack, tok)

		case gr65GqlScopeSelection:
			if top.inDirective {
				if top.directiveExpectName {
					if tok.Kind == gr65GqlTokName {
						top.directiveExpectName = false
						top.directiveAllowArgs = true
						continue
					}
					top.inDirective = false
					top.directiveExpectName = false
					top.directiveAllowArgs = false
					top.selStage = top.selDirReturn
				} else if tok.Kind == gr65GqlTokParenL && top.directiveAllowArgs {
					top.inDirective = false
					top.directiveAllowArgs = false
					top.selStage = top.selDirReturn
					stack = append(stack, gr65GqlFrame{kind: gr65GqlScopeArgs, closeKind: gr65GqlTokParenR, reason: "inside_arguments"})
					continue
				} else {
					top.inDirective = false
					top.directiveAllowArgs = false
					top.selStage = top.selDirReturn
				}
			}
			gr65GqlStepSelection(model, &stack, tok)
		}
	}

	top := &stack[len(stack)-1]
	switch top.kind {
	case gr65GqlScopeArgs, gr65GqlScopeInputVal:
		if top.reason != "" {
			return "", "", top.reason
		}
		return "", "", "inside_arguments"
	case gr65GqlScopeVarDefs:
		return "", "", "variable_definition"
	case gr65GqlScopeRoot:
		if top.inDirective && top.directiveExpectName {
			return "", "", "directive"
		}
		switch top.rootStage {
		case gr65GqlRootFragExpectName, gr65GqlRootFragExpectOn, gr65GqlRootFragExpectType, gr65GqlRootFragAfterType:
			return "", "", "fragment_header"
		default:
			return "", "", "outside_selection"
		}
	case gr65GqlScopeSelection:
		if top.inDirective && top.directiveExpectName {
			return top.parentType, top.opType, "directive"
		}
		switch top.selStage {
		case gr65GqlSelAfterSpread:
			return top.parentType, top.opType, "fragment_spread"
		case gr65GqlSelAfterSpreadOn:
			return top.parentType, top.opType, "type_condition"
		case gr65GqlSelAfterSpreadType:
			return top.parentType, top.opType, "fragment_header"
		}
		if top.reason != "" || top.parentType == "" {
			if top.reason == "" {
				return top.parentType, top.opType, "unknown_type"
			}
			return top.parentType, top.opType, top.reason
		}
		return top.parentType, top.opType, ""
	default:
		return "", "", "outside_selection"
	}
}

func gr65GqlStepRoot(model *GraphQLSchemaModel, stack *[]gr65GqlFrame, tok gr65GqlToken) {
	top := &(*stack)[len(*stack)-1]
	switch tok.Kind {
	case gr65GqlTokBraceL:
		switch top.rootStage {
		case gr65GqlRootExpectDef:
			pt, why := gr65GqlRootType(model, "query")
			*stack = append(*stack, gr65GqlFrame{
				kind:       gr65GqlScopeSelection,
				parentType: pt,
				opType:     "query",
				reason:     why,
				selStage:   gr65GqlSelExpectItem,
			})
			top.rootStage = gr65GqlRootExpectDef
			top.opType = ""
		case gr65GqlRootAfterOpKeyword, gr65GqlRootAfterOpHeader:
			op := top.opType
			if op == "" {
				op = "query"
			}
			pt, why := gr65GqlRootType(model, op)
			*stack = append(*stack, gr65GqlFrame{
				kind:       gr65GqlScopeSelection,
				parentType: pt,
				opType:     op,
				reason:     why,
				selStage:   gr65GqlSelExpectItem,
			})
			top.rootStage = gr65GqlRootExpectDef
			top.opType = ""
		case gr65GqlRootFragAfterType:
			pt, why := gr65GqlResolveCompositeType(model, top.pendingFragType)
			*stack = append(*stack, gr65GqlFrame{
				kind:       gr65GqlScopeSelection,
				parentType: pt,
				reason:     why,
				selStage:   gr65GqlSelExpectItem,
			})
			top.rootStage = gr65GqlRootExpectDef
			top.pendingFragType = ""
		default:
			*stack = append(*stack, gr65GqlFrame{
				kind:     gr65GqlScopeSelection,
				reason:   "fragment_header",
				selStage: gr65GqlSelExpectItem,
			})
			top.rootStage = gr65GqlRootExpectDef
			top.pendingFragType = ""
		}
		return
	case gr65GqlTokAt:
		if top.rootStage == gr65GqlRootAfterOpKeyword || top.rootStage == gr65GqlRootAfterOpHeader || top.rootStage == gr65GqlRootFragAfterType {
			top.inDirective = true
			top.directiveExpectName = true
			top.directiveAllowArgs = false
			if top.rootStage == gr65GqlRootFragAfterType {
				top.rootDirReturn = gr65GqlRootFragAfterType
			} else {
				top.rootDirReturn = gr65GqlRootAfterOpHeader
			}
		}
		return
	case gr65GqlTokParenL:
		if top.rootStage == gr65GqlRootAfterOpKeyword || top.rootStage == gr65GqlRootAfterOpHeader {
			top.rootStage = gr65GqlRootAfterOpHeader
			*stack = append(*stack, gr65GqlFrame{kind: gr65GqlScopeVarDefs, closeKind: gr65GqlTokParenR, reason: "variable_definition"})
		}
		return
	case gr65GqlTokName:
		switch top.rootStage {
		case gr65GqlRootExpectDef:
			switch tok.Value {
			case "query", "mutation", "subscription":
				top.opType = tok.Value
				top.rootStage = gr65GqlRootAfterOpKeyword
			case "fragment":
				top.opType = ""
				top.pendingFragType = ""
				top.rootStage = gr65GqlRootFragExpectName
			}
		case gr65GqlRootAfterOpKeyword:
			top.rootStage = gr65GqlRootAfterOpHeader
		case gr65GqlRootAfterOpHeader, gr65GqlRootFragAfterType:
			switch tok.Value {
			case "query", "mutation", "subscription":
				top.opType = tok.Value
				top.pendingFragType = ""
				top.rootStage = gr65GqlRootAfterOpKeyword
			case "fragment":
				top.opType = ""
				top.pendingFragType = ""
				top.rootStage = gr65GqlRootFragExpectName
			}
		case gr65GqlRootFragExpectName:
			if tok.Value != "on" {
				top.rootStage = gr65GqlRootFragExpectOn
			}
		case gr65GqlRootFragExpectOn:
			if tok.Value == "on" {
				top.rootStage = gr65GqlRootFragExpectType
			}
		case gr65GqlRootFragExpectType:
			top.pendingFragType = tok.Value
			top.rootStage = gr65GqlRootFragAfterType
		}
	}
}

func gr65GqlStepSelection(model *GraphQLSchemaModel, stack *[]gr65GqlFrame, tok gr65GqlToken) {
	top := &(*stack)[len(*stack)-1]
	switch tok.Kind {
	case gr65GqlTokBraceR:
		*stack = (*stack)[:len(*stack)-1]
		if len(*stack) == 0 {
			*stack = append(*stack, gr65GqlFrame{kind: gr65GqlScopeRoot, rootStage: gr65GqlRootExpectDef})
			return
		}
		parent := &(*stack)[len(*stack)-1]
		if parent.kind == gr65GqlScopeSelection {
			parent.selStage = gr65GqlSelExpectItem
			parent.pendingField = ""
			parent.pendingInlineType = ""
		}
		return

	case gr65GqlTokBraceL:
		switch top.selStage {
		case gr65GqlSelAfterName, gr65GqlSelAfterField:
			pt, why := "", "unknown_field"
			if top.parentType != "" && top.pendingField != "" {
				pt, why = gr65GqlResolveFieldParent(model, top.parentType, top.pendingField)
			} else if top.reason != "" {
				why = top.reason
			}
			op := top.opType
			top.selStage = gr65GqlSelExpectItem
			top.pendingField = ""
			*stack = append(*stack, gr65GqlFrame{
				kind:       gr65GqlScopeSelection,
				parentType: pt,
				opType:     op,
				reason:     why,
				selStage:   gr65GqlSelExpectItem,
			})
		case gr65GqlSelAfterSpread:
			pt, op, why := top.parentType, top.opType, top.reason
			top.selStage = gr65GqlSelExpectItem
			top.pendingField = ""
			top.pendingInlineType = ""
			*stack = append(*stack, gr65GqlFrame{
				kind:       gr65GqlScopeSelection,
				parentType: pt,
				opType:     op,
				reason:     why,
				selStage:   gr65GqlSelExpectItem,
			})
		case gr65GqlSelAfterSpreadType:
			pt, why := gr65GqlResolveCompositeType(model, top.pendingInlineType)
			op := top.opType
			top.selStage = gr65GqlSelExpectItem
			top.pendingField = ""
			top.pendingInlineType = ""
			*stack = append(*stack, gr65GqlFrame{
				kind:       gr65GqlScopeSelection,
				parentType: pt,
				opType:     op,
				reason:     why,
				selStage:   gr65GqlSelExpectItem,
			})
		default:
			op := top.opType
			top.selStage = gr65GqlSelExpectItem
			top.pendingField = ""
			top.pendingInlineType = ""
			*stack = append(*stack, gr65GqlFrame{
				kind:     gr65GqlScopeSelection,
				opType:   op,
				reason:   "outside_selection",
				selStage: gr65GqlSelExpectItem,
			})
		}
		return

	case gr65GqlTokParenL:
		if top.selStage == gr65GqlSelAfterName || top.selStage == gr65GqlSelAfterField {
			top.selStage = gr65GqlSelAfterField
		}
		*stack = append(*stack, gr65GqlFrame{kind: gr65GqlScopeArgs, closeKind: gr65GqlTokParenR, reason: "inside_arguments"})
		return

	case gr65GqlTokColon:
		if top.selStage == gr65GqlSelAfterName {
			top.pendingField = ""
			top.selStage = gr65GqlSelAfterAliasColon
		}
		return

	case gr65GqlTokAt:
		switch top.selStage {
		case gr65GqlSelAfterName, gr65GqlSelAfterField:
			top.selDirReturn = gr65GqlSelAfterField
		case gr65GqlSelAfterSpreadType:
			top.selDirReturn = gr65GqlSelAfterSpreadType
		default:
			top.selDirReturn = gr65GqlSelExpectItem
		}
		top.inDirective = true
		top.directiveExpectName = true
		top.directiveAllowArgs = false
		return

	case gr65GqlTokSpread:
		top.pendingField = ""
		top.pendingInlineType = ""
		top.selStage = gr65GqlSelAfterSpread
		return

	case gr65GqlTokName:
		switch top.selStage {
		case gr65GqlSelAfterSpread:
			if tok.Value == "on" {
				top.selStage = gr65GqlSelAfterSpreadOn
			} else {
				// Named fragment spread ends here; next token is a sibling item.
				top.pendingField = ""
				top.selStage = gr65GqlSelExpectItem
			}
		case gr65GqlSelAfterSpreadOn:
			top.pendingInlineType = tok.Value
			top.selStage = gr65GqlSelAfterSpreadType
		default:
			top.pendingField = tok.Value
			top.pendingInlineType = ""
			top.selStage = gr65GqlSelAfterName
		}
		return

	default:
		// Unexpected punctuator/number/literal resets pending field binding so
		// a later '{' is never attached to the wrong field.
		top.pendingField = ""
		top.pendingInlineType = ""
		top.selStage = gr65GqlSelExpectItem
	}
}

func gr65GqlRootType(model *GraphQLSchemaModel, opType string) (string, string) {
	if model == nil || model.schema == nil {
		return "", "no_schema"
	}
	var def *ast.Definition
	switch opType {
	case "query":
		def = model.schema.Query
	case "mutation":
		def = model.schema.Mutation
	case "subscription":
		def = model.schema.Subscription
	default:
		return "", "root_type_missing"
	}
	if def == nil {
		return "", "root_type_missing"
	}
	return gr65GqlCompositeDef(def)
}

func gr65GqlResolveCompositeType(model *GraphQLSchemaModel, typeName string) (string, string) {
	if model == nil || model.schema == nil || typeName == "" {
		return "", "unknown_type"
	}
	def := model.schema.Types[typeName]
	if def == nil {
		return "", "unknown_type"
	}
	return gr65GqlCompositeDef(def)
}

func gr65GqlResolveFieldParent(model *GraphQLSchemaModel, parentType, fieldName string) (string, string) {
	if model == nil || model.schema == nil {
		return "", "unknown_type"
	}
	parentDef := model.schema.Types[parentType]
	if parentDef == nil {
		return "", "unknown_type"
	}
	field := parentDef.Fields.ForName(fieldName)
	if field == nil {
		return "", "unknown_field"
	}
	typ := field.Type
	for typ != nil && typ.Elem != nil {
		typ = typ.Elem
	}
	if typ == nil || typ.NamedType == "" {
		return "", "unknown_type"
	}
	target := model.schema.Types[typ.NamedType]
	if target == nil {
		return "", "unknown_type"
	}
	return gr65GqlCompositeDef(target)
}

func gr65GqlCompositeDef(def *ast.Definition) (string, string) {
	switch def.Kind {
	case ast.Object, ast.Interface:
		return def.Name, ""
	case ast.Union:
		return def.Name, "union_requires_fragment"
	case ast.Scalar, ast.Enum, ast.InputObject:
		return "", "scalar_parent"
	default:
		return "", "non_composite_parent"
	}
}

func gr65GqlParentFields(model *GraphQLSchemaModel, parentType string) ([]GraphQLSchemaFieldInfo, bool) {
	if model == nil || model.schema == nil {
		return nil, false
	}
	// Prefer model.Types so completion shares the exact explorer representation.
	idx := sort.Search(len(model.Types), func(i int) bool { return model.Types[i].Name >= parentType })
	if idx < len(model.Types) && model.Types[idx].Name == parentType {
		info := model.Types[idx]
		if info.Kind != "object" && info.Kind != "interface" {
			return nil, false
		}
		if info.Fields == nil {
			return []GraphQLSchemaFieldInfo{}, info.FieldsTruncated
		}
		return info.Fields, info.FieldsTruncated
	}

	// Fallback if model.Types was truncated at MaxGraphQLSchemaTypes.
	def := model.schema.Types[parentType]
	if def == nil || (def.Kind != ast.Object && def.Kind != ast.Interface) {
		return nil, false
	}
	raw := make(ast.FieldList, 0, len(def.Fields))
	for _, f := range def.Fields {
		if strings.HasPrefix(f.Name, graphQLIntrospectionTypePrefix) {
			continue
		}
		raw = append(raw, f)
	}
	sort.Slice(raw, func(i, j int) bool { return raw[i].Name < raw[j].Name })
	truncated := false
	if len(raw) > MaxGraphQLSchemaFieldsPerType {
		raw = raw[:MaxGraphQLSchemaFieldsPerType]
		truncated = true
	}
	out := make([]GraphQLSchemaFieldInfo, 0, len(raw))
	for _, f := range raw {
		out = append(out, buildFieldInfo(f))
	}
	return out, truncated
}

func gr65GqlFilterAndRankFields(fields []GraphQLSchemaFieldInfo, prefix string) ([]GraphQLCompletionItem, int, bool) {
	lowerPrefix := strings.ToLower(prefix)
	var exact []GraphQLSchemaFieldInfo
	var folded []GraphQLSchemaFieldInfo
	for _, f := range fields {
		if prefix == "" || strings.HasPrefix(f.Name, prefix) {
			exact = append(exact, f)
		} else if strings.HasPrefix(strings.ToLower(f.Name), lowerPrefix) {
			folded = append(folded, f)
		}
	}
	sort.Slice(exact, func(i, j int) bool { return exact[i].Name < exact[j].Name })
	sort.Slice(folded, func(i, j int) bool { return folded[i].Name < folded[j].Name })

	total := len(exact) + len(folded)
	truncated := total > MaxGraphQLCompletionItems
	limit := min(total, MaxGraphQLCompletionItems)
	items := make([]GraphQLCompletionItem, 0, limit)
	appendSlice := func(src []GraphQLSchemaFieldInfo) {
		for _, f := range src {
			if len(items) >= MaxGraphQLCompletionItems {
				return
			}
			items = append(items, GraphQLCompletionItem{
				Name:              f.Name,
				Type:              f.Type,
				ArgsSummary:       gr65GqlFormatArgsSummary(f.Args),
				Description:       f.Description,
				Deprecated:        f.Deprecated,
				DeprecationReason: f.DeprecationReason,
				Field:             f,
			})
		}
	}
	appendSlice(exact)
	appendSlice(folded)
	return items, total, truncated
}

func gr65GqlFormatArgsSummary(args []GraphQLSchemaInputValue) string {
	if len(args) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('(')
	for i, arg := range args {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(arg.Name)
		b.WriteString(": ")
		b.WriteString(arg.Type)
		if arg.DefaultValue != "" {
			b.WriteString(" = ")
			b.WriteString(arg.DefaultValue)
		}
		if b.Len() > MaxGraphQLCompletionArgSummaryBytes {
			break
		}
	}
	b.WriteByte(')')
	s := b.String()
	if len(s) <= MaxGraphQLCompletionArgSummaryBytes {
		return s
	}
	cut := MaxGraphQLCompletionArgSummaryBytes
	for cut > 0 && !isUTF8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…)"
}

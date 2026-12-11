package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// MaxJSONTreeBytes is the maximum payload size (2 MiB) parsed into an
// interactive JSON tree; larger payloads degrade to plain-text mode.
const MaxJSONTreeBytes = 2 << 20

// MaxJSONTreeNodes bounds the number of tree nodes built for a single JSON
// response so deeply nested or huge arrays cannot exhaust memory or frame time.
const MaxJSONTreeNodes = 5000

// MaxResponseSearchMatches caps bounded search results in response views.
const MaxResponseSearchMatches = 10000

// JSONNodeKind identifies the JSON type of a JSONTreeNode.
type JSONNodeKind string

const (
	JSONNodeObject JSONNodeKind = "object"
	JSONNodeArray  JSONNodeKind = "array"
	JSONNodeString JSONNodeKind = "string"
	JSONNodeNumber JSONNodeKind = "number"
	JSONNodeBool   JSONNodeKind = "bool"
	JSONNodeNull   JSONNodeKind = "null"
)

// JSONTreeNode represents one node in an order-preserving parsed JSON response.
type JSONTreeNode struct {
	Path     string
	Key      string
	Kind     JSONNodeKind
	Value    string
	RawValue string
	Depth    int
	Children []*JSONTreeNode
}

// IsContainer reports whether n is an object or array with child elements.
func (n *JSONTreeNode) IsContainer() bool {
	return n != nil && (n.Kind == JSONNodeObject || n.Kind == JSONNodeArray) && len(n.Children) > 0
}

// FlatJSONRow is one visible row in a flattened JSON tree view.
type FlatJSONRow struct {
	Node       *JSONTreeNode
	Expanded   bool
	Matched    bool
	MatchIndex int // 0-based index among matched nodes, or -1 if not matched
}

// ParseJSONTree parses raw JSON bytes into an order-preserving JSONTreeNode
// hierarchy, bounded by MaxJSONTreeBytes and maxNodes (defaulting to
// MaxJSONTreeNodes). It returns (root, truncatedNodes, error).
func ParseJSONTree(data []byte, maxNodes int) (*JSONTreeNode, bool, error) {
	if len(data) == 0 {
		return nil, false, fmt.Errorf("empty JSON payload")
	}
	if len(data) > MaxJSONTreeBytes {
		return nil, true, fmt.Errorf("JSON payload exceeds %d bytes tree budget", MaxJSONTreeBytes)
	}
	if maxNodes <= 0 {
		maxNodes = MaxJSONTreeNodes
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	count := 0
	truncated := false
	root, err := parseJSONValue(dec, "$", "", 0, &count, maxNodes, &truncated)
	if err != nil {
		return nil, truncated, err
	}
	return root, truncated, nil
}

func parseJSONValue(
	dec *json.Decoder,
	pathStr, key string,
	depth int,
	count *int,
	maxNodes int,
	truncated *bool,
) (*JSONTreeNode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return parseJSONToken(dec, tok, pathStr, key, depth, count, maxNodes, truncated)
}

func parseJSONToken(
	dec *json.Decoder,
	tok json.Token,
	pathStr, key string,
	depth int,
	count *int,
	maxNodes int,
	truncated *bool,
) (*JSONTreeNode, error) {
	*count++
	node := &JSONTreeNode{
		Path:  pathStr,
		Key:   key,
		Depth: depth,
	}

	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			node.Kind = JSONNodeObject
			totalKeys := 0
			for dec.More() {
				kTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				kStr, ok := kTok.(string)
				if !ok {
					return nil, fmt.Errorf("expected object key string, got %T", kTok)
				}
				totalKeys++
				if *count >= maxNodes {
					*truncated = true
					if err := skipJSONValue(dec); err != nil {
						return nil, err
					}
					continue
				}
				childPath := appendJSONObjectPath(pathStr, kStr)
				child, err := parseJSONValue(dec, childPath, kStr, depth+1, count, maxNodes, truncated)
				if err != nil {
					return nil, err
				}
				node.Children = append(node.Children, child)
			}
			// Consume closing '}'
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			if totalKeys == 1 {
				node.Value = "{1 key}"
			} else {
				node.Value = "{" + strconv.Itoa(totalKeys) + " keys}"
			}
			node.RawValue = formatSubtreeJSON(node)
			return node, nil

		case '[':
			node.Kind = JSONNodeArray
			idx := 0
			for dec.More() {
				curIdx := idx
				idx++
				if *count >= maxNodes {
					*truncated = true
					if err := skipJSONValue(dec); err != nil {
						return nil, err
					}
					continue
				}
				idxKey := "[" + strconv.Itoa(curIdx) + "]"
				childPath := pathStr + idxKey
				child, err := parseJSONValue(dec, childPath, idxKey, depth+1, count, maxNodes, truncated)
				if err != nil {
					return nil, err
				}
				node.Children = append(node.Children, child)
			}
			// Consume closing ']'
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			if idx == 1 {
				node.Value = "[1 item]"
			} else {
				node.Value = "[" + strconv.Itoa(idx) + " items]"
			}
			node.RawValue = formatSubtreeJSON(node)
			return node, nil

		default:
			return nil, fmt.Errorf("unexpected delimiter %q", v)
		}

	case string:
		node.Kind = JSONNodeString
		node.Value = marshalJSONString(v)
		node.RawValue = v
		return node, nil

	case json.Number:
		node.Kind = JSONNodeNumber
		node.Value = v.String()
		node.RawValue = v.String()
		return node, nil

	case bool:
		node.Kind = JSONNodeBool
		if v {
			node.Value = "true"
		} else {
			node.Value = "false"
		}
		node.RawValue = node.Value
		return node, nil

	case nil:
		node.Kind = JSONNodeNull
		node.Value = "null"
		node.RawValue = "null"
		return node, nil

	default:
		return nil, fmt.Errorf("unexpected JSON token %T", tok)
	}
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		for dec.More() {
			if _, err := dec.Token(); err != nil {
				return err
			}
			if err := skipJSONValue(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	case '[':
		for dec.More() {
			if err := skipJSONValue(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	default:
		return io.EOF
	}
}

func appendJSONObjectPath(base, key string) string {
	if isSimpleJSONIdentifier(key) {
		return base + "." + key
	}
	return base + "[" + marshalJSONString(key) + "]"
}

func isSimpleJSONIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
				return false
			}
		} else {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
				return false
			}
		}
	}
	return true
}

// isPlainJSONASCII reports whether s can be JSON-quoted as `"`+s+`"` with
// byte-for-byte identical output to encoding/json.Marshal (which escapes
// control bytes, quotes, backslashes, HTML meta-characters, and non-ASCII
// edge cases such as U+2028/U+2029).
func isPlainJSONASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x7f || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return false
		}
	}
	return true
}

func marshalJSONString(s string) string {
	if isPlainJSONASCII(s) {
		var b strings.Builder
		b.Grow(len(s) + 2)
		b.WriteByte('"')
		b.WriteString(s)
		b.WriteByte('"')
		return b.String()
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func writeJSONString(b *strings.Builder, s string) {
	if isPlainJSONASCII(s) {
		b.WriteByte('"')
		b.WriteString(s)
		b.WriteByte('"')
		return
	}
	kb, _ := json.Marshal(s)
	b.Write(kb)
}

func nodeJSONRawValue(n *JSONTreeNode) string {
	if n == nil {
		return "null"
	}
	if n.Kind == JSONNodeString {
		return n.Value
	}
	return n.RawValue
}

func formatSubtreeJSON(n *JSONTreeNode) string {
	if n == nil {
		return "null"
	}
	switch n.Kind {
	case JSONNodeObject:
		if len(n.Children) == 0 {
			return "{}"
		}
		size := 2 + (len(n.Children)-1)*2
		for _, c := range n.Children {
			size += len(c.Key) + 4 + len(nodeJSONRawValue(c))
		}
		var b strings.Builder
		b.Grow(size)
		b.WriteByte('{')
		for i, c := range n.Children {
			if i > 0 {
				b.WriteString(", ")
			}
			writeJSONString(&b, c.Key)
			b.WriteString(": ")
			b.WriteString(nodeJSONRawValue(c))
		}
		b.WriteByte('}')
		return b.String()
	case JSONNodeArray:
		if len(n.Children) == 0 {
			return "[]"
		}
		size := 2 + (len(n.Children)-1)*2
		for _, c := range n.Children {
			size += len(nodeJSONRawValue(c))
		}
		var b strings.Builder
		b.Grow(size)
		b.WriteByte('[')
		for i, c := range n.Children {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(nodeJSONRawValue(c))
		}
		b.WriteByte(']')
		return b.String()
	case JSONNodeString:
		return n.Value
	default:
		return n.RawValue
	}
}

// FlattenJSONTree produces the ordered slice of visible rows for root, taking
// into account collapsed node paths and an optional search query. When query is
// non-empty, matching nodes and their ancestor chains are automatically shown,
// and match counting is bounded by maxMatches (default MaxResponseSearchMatches).
func FlattenJSONTree(
	root *JSONTreeNode,
	collapsed map[string]bool,
	query string,
	maxMatches int,
) (rows []FlatJSONRow, matchCount int, capped bool) {
	if root == nil {
		return nil, 0, false
	}
	if maxMatches <= 0 {
		maxMatches = MaxResponseSearchMatches
	}
	q := strings.ToLower(strings.TrimSpace(query))

	if q == "" {
		if len(collapsed) == 0 {
			rows = make([]FlatJSONRow, 0, countJSONNodes(root))
			return appendAllExpandedJSONRows(rows, root), 0, false
		}
		rows = make([]FlatJSONRow, 0, 1+len(root.Children))
		return appendCollapsedJSONRows(rows, root, collapsed), 0, false
	}

	asciiQ := isASCIIString(q)
	// vis maps each visible node path to its 0-based match index, or -1 when
	// visible only as an ancestor (or a match recorded after maxMatches).
	// Keying by n.Path preserves existing duplicate-object-key semantics.
	vis := make(map[string]int)
	scanJSONMatches(root, q, asciiQ, maxMatches, vis, &matchCount, &capped)
	if len(vis) == 0 {
		return nil, 0, false
	}
	rows = make([]FlatJSONRow, 0, len(vis))
	rows = appendFilteredJSONRows(rows, root, collapsed, vis)
	return rows, matchCount, capped
}

func countJSONNodes(n *JSONTreeNode) int {
	if n == nil {
		return 0
	}
	total := 1
	for _, c := range n.Children {
		total += countJSONNodes(c)
	}
	return total
}

func appendAllExpandedJSONRows(rows []FlatJSONRow, n *JSONTreeNode) []FlatJSONRow {
	if n == nil {
		return rows
	}
	rows = append(rows, FlatJSONRow{
		Node:       n,
		Expanded:   true,
		Matched:    false,
		MatchIndex: -1,
	})
	for _, c := range n.Children {
		rows = appendAllExpandedJSONRows(rows, c)
	}
	return rows
}

func appendCollapsedJSONRows(rows []FlatJSONRow, n *JSONTreeNode, collapsed map[string]bool) []FlatJSONRow {
	if n == nil {
		return rows
	}
	isCollapsed := collapsed[n.Path]
	rows = append(rows, FlatJSONRow{
		Node:       n,
		Expanded:   !isCollapsed,
		Matched:    false,
		MatchIndex: -1,
	})
	if !isCollapsed {
		for _, c := range n.Children {
			rows = appendCollapsedJSONRows(rows, c, collapsed)
		}
	}
	return rows
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// containsLowerASCII reports whether strings.Contains(strings.ToLower(s), lowerQ)
// is true, assuming lowerQ is non-empty, pure ASCII, and already lowercased.
// If no ASCII match is found and s contains any non-ASCII byte, it falls back
// to strings.ToLower so Unicode mappings such as U+212A ('K' -> 'k') remain exact.
func containsLowerASCII(s, lowerQ string) bool {
	qLen := len(lowerQ)
	if len(s) < qLen {
		return false
	}
	first := lowerQ[0]
	hasNonASCII := false
	limit := len(s) - qLen
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c >= 0x80 {
			hasNonASCII = true
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		matched := true
		for j := 1; j < qLen; j++ {
			cj := s[i+j]
			if cj >= 0x80 {
				hasNonASCII = true
				matched = false
				break
			}
			if cj >= 'A' && cj <= 'Z' {
				cj += 'a' - 'A'
			}
			if cj != lowerQ[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	if !hasNonASCII {
		for i := limit + 1; i < len(s); i++ {
			if s[i] >= 0x80 {
				hasNonASCII = true
				break
			}
		}
	}
	if hasNonASCII {
		return strings.Contains(strings.ToLower(s), lowerQ)
	}
	return false
}

func matchJSONNode(n *JSONTreeNode, q string, asciiQ bool) bool {
	if asciiQ {
		return containsLowerASCII(n.Key, q) ||
			containsLowerASCII(n.Value, q) ||
			containsLowerASCII(n.Path, q)
	}
	return strings.Contains(strings.ToLower(n.Key), q) ||
		strings.Contains(strings.ToLower(n.Value), q) ||
		strings.Contains(strings.ToLower(n.Path), q)
}

func scanJSONMatches(
	n *JSONTreeNode,
	q string,
	asciiQ bool,
	maxMatches int,
	vis map[string]int,
	matchCount *int,
	capped *bool,
) bool {
	if n == nil {
		return false
	}
	selfMatch := matchJSONNode(n, q, asciiQ)
	if selfMatch {
		if *matchCount < maxMatches {
			vis[n.Path] = *matchCount
			*matchCount++
		} else {
			*capped = true
			if _, exists := vis[n.Path]; !exists {
				vis[n.Path] = -1
			}
		}
	}
	anyChild := false
	for _, c := range n.Children {
		if scanJSONMatches(c, q, asciiQ, maxMatches, vis, matchCount, capped) {
			anyChild = true
		}
	}
	if selfMatch || anyChild {
		if _, exists := vis[n.Path]; !exists {
			vis[n.Path] = -1
		}
		return true
	}
	return false
}

func appendFilteredJSONRows(
	rows []FlatJSONRow,
	n *JSONTreeNode,
	collapsed map[string]bool,
	vis map[string]int,
) []FlatJSONRow {
	if n == nil {
		return rows
	}
	mIdx, ok := vis[n.Path]
	if !ok {
		return rows
	}
	isCollapsed := len(collapsed) > 0 && collapsed[n.Path]
	// When filtering by query, expand ancestor containers that lead to a match.
	if isCollapsed && len(n.Children) > 0 {
		for _, c := range n.Children {
			if _, childVis := vis[c.Path]; childVis {
				isCollapsed = false
				break
			}
		}
	}
	rows = append(rows, FlatJSONRow{
		Node:       n,
		Expanded:   !isCollapsed,
		Matched:    mIdx >= 0,
		MatchIndex: mIdx,
	})
	if !isCollapsed {
		for _, c := range n.Children {
			rows = appendFilteredJSONRows(rows, c, collapsed, vis)
		}
	}
	return rows
}

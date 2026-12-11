package core

import (
	"fmt"
	"strings"
	"testing"
)

var (
	benchJSONTreeRootSink  *JSONTreeNode
	benchJSONTreeRowsSink  []FlatJSONRow
	benchJSONTreeCountSink int
	benchJSONTreeCapSink   bool
)

// buildBenchJSONPayload builds a deterministic synthetic API JSON payload with
// 4,986 nodes (99.7% of MaxJSONTreeNodes = 5,000, untruncated) spanning depths
// 0..5 with objects, arrays, mixed-case strings, numbers, booleans, and nulls.
func buildBenchJSONPayload(variant string) []byte {
	const itemCount = 311
	var b strings.Builder
	b.Grow(96 << 10)
	fmt.Fprintf(&b, `{"service":"orders-api","version":"2026.12","variant":%q,"meta":{"page":1,"pageSize":%d,"hasMore":false,"cursor":null},"items":[`, variant, itemCount)
	for i := 0; i < itemCount; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		status := "Pending"
		if i%2 == 0 {
			status = "Active"
		}
		verified := "false"
		if i%3 == 0 {
			verified = "true"
		}
		vip := "false"
		if i%7 == 0 {
			vip = "true"
		}
		note := "null"
		if i%25 == 0 {
			note = fmt.Sprintf(`"NeedleToken-%04d"`, i)
		}
		fmt.Fprintf(&b,
			`{"id":"%s-ord-%04d","status":%q,"amount":%d.%02d,"verified":%s,"note":%s,"tags":["alpha","tier-%d"],"customer":{"name":"Customer-%04d","region":"us-west-%d","email":"user%04d@example.test","flags":{"vip":%s,"riskScore":%d}}}`,
			variant, i, status, 100+i, i%100, verified, note, i%5, i, i%10, i, vip, (i*17)%100,
		)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func countJSONTreeNodes(n *JSONTreeNode) int {
	if n == nil {
		return 0
	}
	total := 1
	for _, c := range n.Children {
		total += countJSONTreeNodes(c)
	}
	return total
}

func mustParseBenchTree(b *testing.B, variant string) ([]byte, *JSONTreeNode) {
	b.Helper()
	raw := buildBenchJSONPayload(variant)
	root, trunc, err := ParseJSONTree(raw, MaxJSONTreeNodes)
	if err != nil {
		b.Fatalf("ParseJSONTree failed: %v", err)
	}
	if trunc {
		b.Fatalf("fixture unexpectedly truncated at MaxJSONTreeNodes=%d", MaxJSONTreeNodes)
	}
	if got := countJSONTreeNodes(root); got != 4986 {
		b.Fatalf("fixture node count = %d, want 4986", got)
	}
	return raw, root
}

func BenchmarkCoreJSONTreeParse5k(b *testing.B) {
	raw, _ := mustParseBenchTree(b, "core")
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		root, trunc, err := ParseJSONTree(raw, MaxJSONTreeNodes)
		if err != nil || trunc || root == nil {
			b.Fatalf("ParseJSONTree unexpected result: root=%v trunc=%v err=%v", root != nil, trunc, err)
		}
		benchJSONTreeRootSink = root
	}
}

func BenchmarkCoreJSONTreeFlattenEmptyQuery5k(b *testing.B) {
	_, root := mustParseBenchTree(b, "core")
	rows, matches, capped := FlattenJSONTree(root, nil, "", MaxResponseSearchMatches)
	if len(rows) != 4986 || matches != 0 || capped {
		b.Fatalf("unexpected empty-query output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, m, c := FlattenJSONTree(root, nil, "", MaxResponseSearchMatches)
		benchJSONTreeRowsSink = r
		benchJSONTreeCountSink = m
		benchJSONTreeCapSink = c
	}
}

func BenchmarkCoreJSONTreeFlattenQuerySelective5k(b *testing.B) {
	_, root := mustParseBenchTree(b, "core")
	rows, matches, capped := FlattenJSONTree(root, nil, "NeedleToken", MaxResponseSearchMatches)
	if len(rows) != 28 || matches != 13 || capped {
		b.Fatalf("unexpected selective-query output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, m, c := FlattenJSONTree(root, nil, "NeedleToken", MaxResponseSearchMatches)
		benchJSONTreeRowsSink = r
		benchJSONTreeCountSink = m
		benchJSONTreeCapSink = c
	}
}

func BenchmarkCoreJSONTreeFlattenQueryBroad5k(b *testing.B) {
	_, root := mustParseBenchTree(b, "core")
	rows, matches, capped := FlattenJSONTree(root, nil, "Active", MaxResponseSearchMatches)
	if len(rows) != 314 || matches != 156 || capped {
		b.Fatalf("unexpected broad-query output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, m, c := FlattenJSONTree(root, nil, "Active", MaxResponseSearchMatches)
		benchJSONTreeRowsSink = r
		benchJSONTreeCountSink = m
		benchJSONTreeCapSink = c
	}
}

func BenchmarkCoreJSONTreeFlattenQueryNoMatch5k(b *testing.B) {
	_, root := mustParseBenchTree(b, "core")
	rows, matches, capped := FlattenJSONTree(root, nil, "zzz-no-match-999", MaxResponseSearchMatches)
	if len(rows) != 0 || matches != 0 || capped {
		b.Fatalf("unexpected no-match output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, m, c := FlattenJSONTree(root, nil, "zzz-no-match-999", MaxResponseSearchMatches)
		benchJSONTreeRowsSink = r
		benchJSONTreeCountSink = m
		benchJSONTreeCapSink = c
	}
}

func BenchmarkCoreJSONTreeFlattenCollapsedPartial5k(b *testing.B) {
	_, root := mustParseBenchTree(b, "core")
	collapsed := make(map[string]bool, 156)
	for i := 0; i < 311; i += 2 {
		collapsed[fmt.Sprintf("$.items[%d]", i)] = true
	}
	rows, matches, capped := FlattenJSONTree(root, collapsed, "", MaxResponseSearchMatches)
	if len(rows) != 2646 || matches != 0 || capped {
		b.Fatalf("unexpected partially-collapsed output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, m, c := FlattenJSONTree(root, collapsed, "", MaxResponseSearchMatches)
		benchJSONTreeRowsSink = r
		benchJSONTreeCountSink = m
		benchJSONTreeCapSink = c
	}
}

func BenchmarkCoreJSONTreeFlattenCollapsedAll5k(b *testing.B) {
	_, root := mustParseBenchTree(b, "core")
	collapsed := make(map[string]bool)
	var mark func(n *JSONTreeNode)
	mark = func(n *JSONTreeNode) {
		for _, c := range n.Children {
			if c.IsContainer() {
				collapsed[c.Path] = true
				mark(c)
			}
		}
	}
	mark(root)
	rows, matches, capped := FlattenJSONTree(root, collapsed, "", MaxResponseSearchMatches)
	if len(rows) != 6 || matches != 0 || capped {
		b.Fatalf("unexpected collapse-all output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, m, c := FlattenJSONTree(root, collapsed, "", MaxResponseSearchMatches)
		benchJSONTreeRowsSink = r
		benchJSONTreeCountSink = m
		benchJSONTreeCapSink = c
	}
}

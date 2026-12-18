package completion

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRenderDiagnosticsPrioritizesErrorsAndProximity(t *testing.T) {
	diags := []Diagnostic{
		{Line: 50, Severity: "warning", Source: "gopls", Message: "far warning"},
		{Line: 12, Severity: "error", Source: "gopls", Message: "undefined: userID"},
		{Line: 2, Severity: "error", Source: "gopls", Message: "farther error"},
		{Line: 11, Severity: "warning", Source: "gopls", Message: "near warning"},
	}
	rendered := RenderDiagnostics(diags, 10, 3, 500)
	lines := strings.Split(rendered, "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3:\n%s", len(lines), rendered)
	}
	if !strings.Contains(lines[0], "L13 [error]") || !strings.Contains(lines[0], "undefined: userID") {
		t.Fatalf("expected closest error first, got %q", lines[0])
	}
	if !strings.Contains(lines[1], "L3 [error]") {
		t.Fatalf("expected second error next, got %q", lines[1])
	}
	if !strings.Contains(lines[2], "L12 [warning]") {
		t.Fatalf("expected closest warning third, got %q", lines[2])
	}
}

func TestSelectRelatedSnippetsRanksByJaccardSimilarity(t *testing.T) {
	query := "func handleOrder(ctx context.Context, orderRepo *OrderRepository, invoiceID string) { orderRepo.FindInvoice(invoiceID) }"
	neighbors := []NeighborFile{
		{
			Path: "unrelated.go",
			Text: "package math\nfunc AddNumbers(alpha, beta int) int {\n\treturn alpha + beta\n}\n",
		},
		{
			Path: "repo.go",
			Text: "package store\ntype OrderRepository struct{}\nfunc (r *OrderRepository) FindInvoice(invoiceID string) (*Invoice, error) {\n\treturn nil, nil\n}\n",
		},
	}
	snippets := SelectRelatedSnippets(query, neighbors, 2, 1000)
	if len(snippets) != 1 {
		t.Fatalf("got %d snippets, want 1: %+v", len(snippets), snippets)
	}
	if snippets[0].Path != "repo.go" {
		t.Fatalf("top snippet = %q, want repo.go", snippets[0].Path)
	}
	comments := FormatRelatedComments("//", snippets, 600)
	if !strings.Contains(comments, "// Related file: repo.go") || !strings.Contains(comments, "OrderRepository") {
		t.Fatalf("unexpected related comments:\n%s", comments)
	}
}

func TestNESUserWithinContextTrimsByPriority(t *testing.T) {
	region := Region{
		Before: strings.Repeat("// before context line\n", 100),
		After:  strings.Repeat("// after context line\n", 100),
		Text:   "func f() {\n\treturn 1\n}",
		Cursor: 12,
	}
	ctx := NESContext{
		Diagnostics: "L2 [error]: cannot use 1 as string",
		History:     "--- a.go @@ line 1 @@\n-func f() int {\n+func f() string {",
		Related:     strings.Repeat("--- other.go (L1) ---\nfunc helper() {}\n", 40),
	}
	// Budget tight enough to drop file_context and related_files, but keep diagnostics & editable_region.
	out := NESUserWithinContext("a.go", "Go", region, ctx, 120)
	if !strings.Contains(out, "<diagnostics>") || !strings.Contains(out, "cannot use 1 as string") {
		t.Fatalf("diagnostics should be preserved under tight budget:\n%s", out)
	}
	if strings.Contains(out, "// before context line") {
		t.Fatalf("file_context should have been trimmed first:\n%s", out)
	}
	if strings.Contains(out, "<related_files>") {
		t.Fatalf("related_files should have been trimmed before diagnostics:\n%s", out)
	}
}

func TestNextWordPrefix(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"return err", "return"},
		{"  fooBar(x)", "  fooBar"},
		{"(arg1, arg2)", "("},
		{"\n\treturn nil", "\n\treturn"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NextWordPrefix(tc.in); got != tc.want {
			t.Errorf("NextWordPrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRenderDiagnosticsTruncatesUTF8Safely(t *testing.T) {
	msg := strings.Repeat("错误", 120)
	out := RenderDiagnostics([]Diagnostic{{Line: 1, Severity: "error", Message: msg}}, 1, 1, 1000)
	if !utf8.ValidString(out) {
		t.Fatalf("rendered diagnostics is not valid UTF-8: %q", out)
	}
	if !strings.Contains(out, "…") {
		t.Fatalf("expected an ellipsis after truncation: %q", out)
	}
}

func TestRelatedSnippetsTruncateOnRuneBoundary(t *testing.T) {
	chunk := strings.Repeat("订单处理 ", 100)
	snippets := SelectRelatedSnippets("订单处理", []NeighborFile{{Path: "orders.go", Text: chunk}}, 1, 121)
	if len(snippets) != 1 {
		t.Fatalf("got %d snippets, want 1", len(snippets))
	}
	if len(snippets[0].Text) > 121 || !utf8.ValidString(snippets[0].Text) || snippets[0].Text == "" {
		t.Fatalf("snippet was not truncated on a rune boundary: len=%d valid=%v", len(snippets[0].Text), utf8.ValidString(snippets[0].Text))
	}
}

func TestIdentifierSetKeepsUnicodeTokens(t *testing.T) {
	set := identifierSet("处理订单 orderHandler")
	if _, ok := set["处理订单"]; !ok {
		t.Fatalf("unicode identifier missing from %v", set)
	}
	if _, ok := set["orderHandler"]; !ok {
		t.Fatalf("ascii identifier missing from %v", set)
	}
}

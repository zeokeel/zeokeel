package mcpserver

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/search"
)

// recordingAnalyzer 记录索引与查询两种分词各被调用的文本。
type recordingAnalyzer struct {
	mu           sync.Mutex
	index, query []string
}

func (a *recordingAnalyzer) IndexTokens(text string) []string {
	a.mu.Lock()
	a.index = append(a.index, text)
	a.mu.Unlock()
	return strings.Fields(strings.ToLower(text))
}

func (a *recordingAnalyzer) QueryTokens(text string) []string {
	a.mu.Lock()
	a.query = append(a.query, text)
	a.mu.Unlock()
	return strings.Fields(strings.ToLower(text))
}

func searchNames(t *testing.T, cs *mcp.ClientSession, q string) []string {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_search", Arguments: map[string]any{"query": q}})
	if err != nil || res.IsError {
		t.Fatalf("search: %v %s", err, textOf(res))
	}
	sc, _ := json.Marshal(res.StructuredContent)
	var sr struct{ Tools []struct{ Name string } }
	_ = json.Unmarshal(sc, &sr)
	var out []string
	for _, x := range sr.Tools {
		out = append(out, x.Name)
	}
	return out
}

func TestCatalogSearch_AnalyzerUsesIndexAndQueryTokens(t *testing.T) {
	a := &recordingAnalyzer{}
	e := newEnv(t, func(o *Options) { o.Analyzer = a })
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, nil)
	got := searchNames(t, cs, "opportunity_history")
	if len(got) == 0 || got[0] != "opportunity_history" {
		t.Fatalf("hits = %v", got)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.query) != 1 || a.query[0] != "opportunity_history" {
		t.Fatalf("query tokens called with %v", a.query)
	}
	if len(a.index) == 0 || !strings.Contains(strings.Join(a.index, "|"), "查看商机的修改历史") {
		t.Fatalf("index tokens called with %v", a.index)
	}
}

func TestCatalogSearch_GSESegmenter(t *testing.T) {
	if testing.Short() {
		t.Skip("加载完整 jieba 词典较慢")
	}
	_, file, _, _ := runtime.Caller(0)
	seg, err := search.NewSegmenter(filepath.Join(filepath.Dir(file), "..", "..", "dict", "dict.txt"))
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.Analyzer = seg })
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, nil)
	if got := searchNames(t, cs, "修改历史"); len(got) == 0 || got[0] != "opportunity_history" {
		t.Fatalf("hits = %v", got)
	}
	if got := searchNames(t, cs, "删除商机"); len(got) == 0 || got[0] != "opportunity_delete" {
		t.Fatalf("hits = %v", got)
	}
}

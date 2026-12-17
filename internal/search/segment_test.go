package search

import (
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
)

var (
	segOnce sync.Once
	segVal  *Segmenter
	segErr  error
)

// dictPath 返回仓库 dict/dict.txt 的路径。
func dictPath() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "dict", "dict.txt")
}

// testSegmenter 在测试进程内只加载一次词典（约 35 万词）。
func testSegmenter(t testing.TB) *Segmenter {
	t.Helper()
	segOnce.Do(func() { segVal, segErr = NewSegmenter(dictPath()) })
	if segErr != nil {
		t.Fatal(segErr)
	}
	return segVal
}

func TestNewSegmenterMissingDict(t *testing.T) {
	if _, err := NewSegmenter(filepath.Join(t.TempDir(), "none.txt")); err == nil {
		t.Fatal("词典不存在应报错")
	}
}

func TestQueryTokens(t *testing.T) {
	s := testSegmenter(t)
	cases := map[string][]string{
		"合同审批流程":           {"合同", "审批", "流程"},
		"  采购合同，金额！ ":      {"采购", "合同", "金额"},
		"Hello World 订单":   {"hello", "world", "订单"},
		"合同 & | ! : ( ) '": {"合同"},
		"":                 nil,
		"，。！？":             nil,
	}
	for in, want := range cases {
		if got := s.QueryTokens(in); !slices.Equal(got, want) {
			t.Errorf("%q → %q，期望 %q", in, got, want)
		}
	}
}

func TestIndexTokensSearchMode(t *testing.T) {
	s := testSegmenter(t)
	got := s.IndexTokens("中华人民共和国成立")
	for _, w := range []string{"中华", "人民", "共和国", "中华人民共和国", "成立"} {
		if !slices.Contains(got, w) {
			t.Errorf("索引分词应包含 %q: %q", w, got)
		}
	}
	if got := s.IndexTokens("ABC-123 订单"); !slices.Contains(got, "abc") || !slices.Contains(got, "订单") {
		t.Errorf("英文小写化: %q", got)
	}
}

func TestCustomWords(t *testing.T) {
	s, err := NewSegmenter(dictPath())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.QueryTokens("泽珂科技"); len(got) == 1 {
		t.Skipf("词典中已有该词: %q", got)
	}
	if err := s.AddWords([]string{"泽珂科技", "  ", "#注释"}); err != nil {
		t.Fatal(err)
	}
	if got := s.QueryTokens("泽珂科技的合同"); !slices.Equal(got, []string{"泽珂科技", "的", "合同"}) {
		t.Errorf("自定义词典: %q", got)
	}
}

func TestJoin(t *testing.T) {
	if got := Join([]string{"采购", "合同"}); got != "采购 合同" {
		t.Error(got)
	}
}

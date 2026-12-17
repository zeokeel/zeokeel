package search

import (
	"slices"
	"strings"
	"sync"
	"testing"
)

// 企业自定义词典与业务词（第 13.2.1 节、ADR-057）。
func TestSetWordsAddsReplacesAndSkipsKnownWords(t *testing.T) {
	s, err := NewSegmenter(dictPath())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.QueryTokens("智链云平台"); slices.Contains(got, "智链云") {
		t.Skipf("词典中已有该词: %q", got)
	}
	added, err := s.SetWords([]string{" 智链云 ", "合同", "智链云", "华东大区", "含 空格", "", strings.Repeat("长", 33)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(added, []string{"华东大区", "智链云"}) {
		t.Errorf("新加入的词（jieba 已有的 合同、含空白与超长的词不加入）: %q", added)
	}
	if got := s.Words(); !slices.Equal(got, []string{"华东大区", "智链云"}) {
		t.Errorf("Words: %q", got)
	}
	if got := s.QueryTokens("智链云的合同"); !slices.Equal(got, []string{"智链云", "的", "合同"}) {
		t.Errorf("自定义词参与分词: %q", got)
	}
	if got := s.IndexTokens("华东大区销售"); !slices.Contains(got, "华东大区") {
		t.Errorf("索引分词包含自定义词: %q", got)
	}

	// 同一词集：不变
	added, err = s.SetWords([]string{"智链云", "华东大区"})
	if err != nil || len(added) != 0 {
		t.Errorf("词集不变时不加入: %q %v", added, err)
	}

	// 删除词：重建后不再成词
	added, err = s.SetWords([]string{"华东大区"})
	if err != nil || len(added) != 0 {
		t.Fatal(added, err)
	}
	if got := s.QueryTokens("智链云的合同"); slices.Contains(got, "智链云") {
		t.Errorf("删除后不再成词: %q", got)
	}
	if got := s.QueryTokens("华东大区"); !slices.Equal(got, []string{"华东大区"}) {
		t.Errorf("保留的词仍成词: %q", got)
	}
	if got := s.Words(); !slices.Equal(got, []string{"华东大区"}) {
		t.Errorf("Words: %q", got)
	}
}

func TestSetWordsConcurrentWithQueries(t *testing.T) {
	s, err := NewSegmenter(dictPath())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() { // 测试中的并发读取
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = s.QueryTokens("智链云的合同")
			}
		}
	}()
	if _, err := s.SetWords([]string{"智链云"}); err != nil {
		t.Error(err)
	}
	close(stop)
	wg.Wait()
}

func TestValidCustomWord(t *testing.T) {
	for w, ok := range map[string]bool{"智链云": true, "a": true, "": false, "含 空格": false, "制表\t符": false, strings.Repeat("词", 32): true, strings.Repeat("词", 33): false} {
		if got := ValidCustomWord(w); got != ok {
			t.Errorf("ValidCustomWord(%q) = %v", w, got)
		}
	}
}

// 新建另一个分词器（例如另一个实例或重新加载）与已有分词器的查询并发：gse 的 HMM 模型是包级共享的，不能被重复写入。
func TestNewSegmenterConcurrentWithQueries(t *testing.T) {
	s, err := NewSegmenter(dictPath())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() { // 测试中的并发读取
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = s.IndexTokens("智链云的合同审批")
			}
		}
	}()
	if _, err := NewSegmenter(dictPath()); err != nil {
		t.Error(err)
	}
	close(stop)
	wg.Wait()
}

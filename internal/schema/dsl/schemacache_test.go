package dsl

import (
	"fmt"
	"testing"
)

// TestCompileJSONSchemaCached：相同内容的 Schema 只编译一次（按内容哈希缓存，第 3.8 节构建预算）。
func TestCompileJSONSchemaCached(t *testing.T) {
	raw := []byte(`{"type":"object","properties":{"a":{"type":"string","maxLength":3}}}`)
	s1, err := CompileJSONSchema(raw)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := CompileJSONSchema(append([]byte(nil), raw...))
	if err != nil {
		t.Fatal(err)
	}
	if s1 != s2 {
		t.Error("相同内容应命中缓存")
	}
	if err := s1.Validate(map[string]any{"a": "abcd"}); err == nil {
		t.Error("缓存的 Schema 必须仍然校验")
	}
	other, err := CompileJSONSchema([]byte(`{"type":"object"}`))
	if err != nil || other == s1 {
		t.Errorf("不同内容不能共用: %v", err)
	}
	if _, err := CompileJSONSchema([]byte(`{"type":"nope"}`)); err == nil {
		t.Error("非法 Schema 必须报错（错误不缓存）")
	}
	if _, err := CompileJSONSchema([]byte(`{"type":"nope"}`)); err == nil {
		t.Error("非法 Schema 第二次也必须报错")
	}
}

// TestSchemaCacheBounded：缓存有上限，超出后清空重来，不无限增长。
func TestSchemaCacheBounded(t *testing.T) {
	for i := 0; i < schemaCacheMax+10; i++ {
		if _, err := CompileJSONSchema([]byte(fmt.Sprintf(`{"type":"object","maxProperties":%d}`, i))); err != nil {
			t.Fatal(err)
		}
	}
	if n := schemaCacheLen(); n > schemaCacheMax {
		t.Errorf("缓存条目 = %d，上限 %d", n, schemaCacheMax)
	}
}

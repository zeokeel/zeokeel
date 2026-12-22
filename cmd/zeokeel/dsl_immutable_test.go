package main

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// 解析缓存按文本共享类型化资源与通用值（ADR-511）：校验与按服务端链路编译都不得改写它们。
func TestCompileDoesNotMutateResources(t *testing.T) {
	for _, seed := range fuzzSeeds(t) {
		src := seed.src
		if out, ds := dsl.RewriteAppKey(src, "im"); !ds.HasErrors() {
			src = out
		}
		src, _, _ = dsl.AssignIDs(src)
		docs, _ := dsl.Parse(src)
		before := make([]string, len(docs))
		for i, d := range docs {
			b, _ := json.Marshal([]any{d.Resource, d.Value})
			before[i] = string(b)
		}
		if _, err := loadLikeRuntime("im", src); err != nil {
			t.Fatalf("%s: %v", seed.name, err)
		}
		for i, d := range docs {
			b, _ := json.Marshal([]any{d.Resource, d.Value})
			if string(b) != before[i] {
				t.Fatalf("%s：%s/%s 在校验或编译中被改写", seed.name, d.Kind(), d.Name())
			}
		}
	}
}

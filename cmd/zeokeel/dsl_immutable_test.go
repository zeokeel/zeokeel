package main

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// 解析缓存按文本共享类型化资源与通用值（ADR-511）：校验（含第 8 步运行时编译）与按服务端链路编译都不得改写它们。
// 强制所有输入走缓存，跑完全部种子后再解析一次，取到的共享对象必须与第一次一致。
func TestCompileDoesNotMutateResources(t *testing.T) {
	defer dsl.SetCacheMinBytes(0)()
	opts := soundOptions("im")
	opts.Runtime = runtimeCheck(soundEngine)
	for _, seed := range fuzzSeeds(t) {
		src := seed.src
		if out, ds := dsl.RewriteAppKey(src, "im"); !ds.HasErrors() {
			src = out
		}
		src, _, _ = dsl.AssignIDs(src)
		docs, _ := dsl.Parse(src)
		snap := func(docs []*dsl.Document) []string {
			out := make([]string, len(docs))
			for i, d := range docs {
				b, _ := json.Marshal([]any{d.Resource, d.Value})
				out[i] = string(b)
			}
			return out
		}
		before := snap(docs)
		if _, err := loadLikeRuntime("im", src); err != nil {
			t.Fatalf("%s: %v", seed.name, err)
		}
		dsl.ValidateDocuments(docs, nil, opts)
		again, _ := dsl.Parse(src)
		for i, s := range snap(again) {
			if s != before[i] {
				t.Fatalf("%s：%s/%s 在校验或编译中被改写", seed.name, again[i].Kind(), again[i].Name())
			}
		}
	}
}

package dsl

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
)

// 解析缓存按真实内存限量、检查缓存的键只存哈希（ADR-511）：反复校验不同的输入后，堆增长不超过解析缓存上限的 3 倍。
func TestCachesBounded(t *testing.T) {
	src, err := os.ReadFile("../../../cmd/zeokeel/testdata/dslcorpus/valid/kitchen.yaml")
	if err != nil {
		t.Fatal(err)
	}
	const limit = 8 << 20
	defer setParseCacheLimit(limit)()
	defer setCacheMinBytes(0)()
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	for i := 0; i < 300; i++ {
		s := strings.ReplaceAll(string(src), "title: ", fmt.Sprintf("title: v%d", i))
		ValidateSource([]byte(s), Options{})
	}
	runtime.GC()
	runtime.ReadMemStats(&m1)
	if grow := int64(m1.HeapAlloc) - int64(m0.HeapAlloc); grow > 3*limit {
		t.Fatalf("缓存填满后堆增长 %d MB，超过上限", grow>>20)
	}
}

// 小应用不进缓存（ADR-511）：缓存只为大应用的反复保存服务，小应用解析校验本来就快；
// 也避免原生 fuzz 的每个工作进程各自攒满缓存。
func TestCachesSkipSmallApps(t *testing.T) {
	src, err := os.ReadFile("../../../cmd/zeokeel/testdata/dslcorpus/valid/kitchen.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer setParseCacheLimit(maxParseCacheBytes)()
	resetMemos()
	ValidateSource(src, Options{})
	if n := len(parseCache.m); n != 0 {
		t.Errorf("小应用不应进解析缓存：%d 条", n)
	}
	for name, n := range map[string]int{"struct": structMemo.len(), "sdk": sdkMemo.len(), "input": inputMemo.len(), "embed": embedDiagMemo.len()} {
		if n != 0 {
			t.Errorf("小应用不应进 %s 缓存：%d 条", name, n)
		}
	}
}

// Options.NoIncremental（发布时完整检查，ADR-512）：大应用也不读写增量检查的缓存。
func TestNoIncrementalSkipsCaches(t *testing.T) {
	src, err := os.ReadFile("../../../cmd/zeokeel/testdata/dslcorpus/valid/kitchen.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer setCacheMinBytes(0)()
	resetMemos()
	r := ValidateSource(src, Options{APIGroup: ExampleAPIGroup, Features: FeaturesAll, NoIncremental: true})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	if n := checkMemo.len() + structMemo.len() + mentionMemo.len(); n != 0 {
		t.Fatalf("NoIncremental 时不应写缓存：%d 条", n)
	}
	ValidateSource(src, Options{APIGroup: ExampleAPIGroup, Features: FeaturesAll})
	if checkMemo.len() == 0 {
		t.Fatal("默认应写增量缓存")
	}
}

package main

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// TestIncrementalMatchesFull：增量检查（按资源缓存诊断，ADR-512）必须与关闭缓存的全量检查逐条一致。
// 每个种子先检查一次原样（预热缓存），再做 1–3 处随机语义修改后检查：开缓存与关缓存的诊断（含顺序、行号）完全相同。
// 每个种子 ZK_DSL_INC_N 组：夜间全量（ZK_TEST_FULL=1）缺省 30，其余缺省 5。
func TestIncrementalMatchesFull(t *testing.T) {
	n := 5
	if fullTests() && !testing.Short() {
		n = 30
	}
	if v, err := strconv.Atoi(os.Getenv("ZK_DSL_INC_N")); err == nil {
		n = v
	}
	opts := soundOptions("im")
	opts.Runtime = runtimeCheck(soundEngine)
	// 增量一侧按对象生成本应用能力参数（OwnObjectCapabilities），全量一侧整应用生成（OwnCapabilities）：两条生成路径也在比较之列。
	inc := opts
	inc.OwnCapabilities, inc.OwnObjectCapabilities = nil, adapt.DraftObjectInputSchemas
	check := func(src []byte, cached bool) string {
		o := opts
		if cached {
			o = inc
			defer dsl.SetCacheMinBytes(0)()
		} else {
			defer dsl.SetCacheMinBytes(1 << 62)()
		}
		r := dsl.ValidateSource(src, o)
		b, _ := json.Marshal(r.Diagnostics)
		return string(b)
	}
	for _, sd := range fuzzSeeds(t) {
		for i := range n {
			seed := uint64(i)*7919 + 17
			m, err := newMutator(sd.src, seed)
			if err != nil {
				t.Fatal(err)
			}
			base, err := m.source()
			if err != nil {
				t.Fatal(err)
			}
			base = keyed(base)
			log := m.mutate(1 + int(seed%3))
			out, err := m.source()
			if err != nil {
				continue
			}
			out = keyed(out)
			check(base, true)
			if inc, full := check(out, true), check(out, false); inc != full {
				t.Fatalf("%s 种子 %d（%v）：增量与全量不一致\n增量：%s\n全量：%s", sd.name, seed, log, inc, full)
			}
		}
	}
}

func keyed(src []byte) []byte {
	if out, ds := dsl.RewriteAppKey(src, "im"); !ds.HasErrors() {
		return out
	}
	return src
}

package main

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// 大应用改一个资源后，按生产选项（表达式检查、本应用能力参数、第 8 步运行时编译）的保存前处理加校验用时（ADR-504、ADR-512）。
// 首次校验建立缓存；之后每次只改一个对象的标题，增量检查只重查受影响的资源、只为受影响的对象重新生成能力。
func TestLargeAppProdEditBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("规模预算测试较慢，-short 时跳过")
	}
	withIDs, _, _ := dsl.AssignIDs([]byte(st.RichApp(2000)))
	src := string(withIDs)
	eng := expr.NewEngine(expr.EngineOptions{})
	opts := dsl.Options{AppKey: st.Key, APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll, Expr: adapt.NewExprChecker(eng),
		OwnObjectCapabilities: adapt.DraftObjectInputSchemas, Runtime: runtimeCheck(eng)}
	docs, pd := dsl.Parse([]byte(src))
	if r := dsl.ValidateDocuments(docs, pd, opts); !r.OK() {
		t.Fatal(r.Diagnostics.Errors()[0])
	}
	best := time.Duration(1<<63 - 1)
	rounds := 3
	if raceEnabled && !fullTests() {
		rounds = 1 // -race 下不检查用时预算，只验证结果；非夜间运行只做 1 次
	}
	for i := 0; i < rounds; i++ {
		edited := strings.Replace(src, "title: 对象1000}", "title: 对象1000改"+strconv.Itoa(i)+"}", 1)
		if edited == src {
			t.Fatal("测试替换未命中")
		}
		start := time.Now()
		b, _ := dsl.RewriteAPIGroup([]byte(edited), dsl.ExampleAPIGroup)
		b, _, _ = dsl.AssignIDs(b)
		docs, pd := dsl.Parse(b)
		r := dsl.ValidateDocuments(docs, pd, opts)
		took := time.Since(start)
		if !r.OK() {
			t.Fatal(r.Diagnostics.Errors()[0])
		}
		t.Logf("第 %d 次：改一个资源后处理加校验（含第 8 步）用时 %v", i+1, took)
		best = min(best, took)
	}
	if best > 3*time.Second && !raceEnabled {
		t.Fatalf("改一个资源后处理加校验（3 次最小值）%v，超过 3 秒", best)
	}
}

package schema_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// TestLargeAppValidateBudget：约 5 MB 的应用解析加完整校验（保存时的第 1–6 步）须在 3 秒内完成，
// 校验不得随资源数平方增长（大应用，ADR-504）。取 3 次最小值，避免并行测试时偶发超时。
func TestLargeAppValidateBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("规模预算测试较慢，-short 时跳过")
	}
	src := st.RichApp(2000)
	best := time.Duration(1<<63 - 1)
	for attempt := 0; attempt < 3; attempt++ {
		start := time.Now()
		docs, pd := dsl.Parse([]byte(src))
		r := dsl.ValidateDocuments(docs, pd, dsl.Options{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
		took := time.Since(start)
		if !r.OK() {
			t.Fatalf("生成的大应用应当有效：%v", r.Diagnostics.Errors()[:min(3, len(r.Diagnostics.Errors()))])
		}
		t.Logf("第 %d 次：%d 字节解析加校验用时 %v", attempt+1, len(src), took)
		best = min(best, took)
		if best <= 3*time.Second {
			break
		}
	}
	if best > 3*time.Second && !raceEnabled {
		t.Fatalf("约 5 MB 应用解析加校验用时（3 次最小值）%v，超过 3 秒", best)
	}
}

var stableIDRe = regexp.MustCompile(`, (x-zeokeel-)?id: (obj|fld|idx)_[0-9A-Z]+`)

// TestLargeAppAssignIDsBudget：约 5 MB、全部缺少稳定 ID 的应用（如从外部导入）分配 ID 须在 3 秒内完成（ADR-504）。
func TestLargeAppAssignIDsBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("规模预算测试较慢，-short 时跳过")
	}
	src := []byte(stableIDRe.ReplaceAllString(st.RichApp(2000), ""))
	best := time.Duration(1<<63 - 1)
	for attempt := 0; attempt < 3; attempt++ {
		start := time.Now()
		_, assigned, ds := dsl.AssignIDs(src)
		took := time.Since(start)
		if ds.HasErrors() {
			t.Fatal(ds.Error())
		}
		if len(assigned) < 2000*11 {
			t.Fatalf("分配了 %d 个 ID", len(assigned))
		}
		t.Logf("第 %d 次：%d 字节分配 %d 个 ID 用时 %v", attempt+1, len(src), len(assigned), took)
		best = min(best, took)
		if best <= 3*time.Second {
			break
		}
	}
	if best > 3*time.Second && !raceEnabled {
		t.Fatalf("约 5 MB 应用分配稳定 ID 用时（3 次最小值）%v，超过 3 秒", best)
	}
}

// TestLargeAppEditBudget：约 5 MB 应用改一个资源后的保存前处理（组名改写、分配 ID、解析、第 1–7 步校验）。
// 未改动的资源命中解析缓存与按原文的检查缓存（ADR-511），实测约 1.2 秒（48 核）；预算 2 秒。
func TestLargeAppEditBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("规模预算测试较慢，-short 时跳过")
	}
	// 已保存的草稿都已有稳定 ID：先补齐，否则每次都在 6000 个视图、表单与流程上生成新 ID，测的就不是改一个资源了。
	withIDs, _, _ := dsl.AssignIDs([]byte(st.RichApp(2000)))
	src := string(withIDs)
	opts := dsl.Options{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll}
	docs, pd := dsl.Parse([]byte(src))
	if r := dsl.ValidateDocuments(docs, pd, opts); !r.OK() {
		t.Fatal(r.Diagnostics.Errors()[0])
	}
	best := time.Duration(1<<63 - 1)
	for i := 0; i < 3; i++ {
		edited := strings.Replace(src, "title: ", "title: 改"+strconv.Itoa(i), 1)
		start := time.Now()
		b, _ := dsl.RewriteAPIGroup([]byte(edited), dsl.ExampleAPIGroup)
		b, _, _ = dsl.AssignIDs(b)
		docs, pd := dsl.Parse(b)
		r := dsl.ValidateDocuments(docs, pd, opts)
		took := time.Since(start)
		if !r.OK() {
			t.Fatal(r.Diagnostics.Errors()[0])
		}
		t.Logf("第 %d 次：改一个资源后处理加校验用时 %v", i+1, took)
		best = min(best, took)
	}
	if best > 2*time.Second && !raceEnabled {
		t.Fatalf("改一个资源后处理加校验用时（3 次最小值）%v，超过 2 秒", best)
	}
}

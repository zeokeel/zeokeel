package schema_test

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// richApp 生成 n 组 "对象 + 表格视图 + 表单 + 定时流程" 的应用（每组约 2.5 KB），用于大应用规模预算。
func richApp(n int) string {
	docs := []string{st.Application}
	for i := 0; i < n; i++ {
		var b strings.Builder
		fmt.Fprintf(&b, "apiVersion: zeokeel.com/v1\nkind: Object\nmetadata: {name: o%d, id: obj_01JF8Z6X3T8ZK4MNT9Q2W%05d, title: 对象%d}\n", i, i, i)
		b.WriteString("spec:\n  titleField: name\n  schema:\n    type: object\n    required: [name]\n    properties:\n")
		fmt.Fprintf(&b, "      name: {type: string, title: 名称, maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d00}\n", i)
		for f := 1; f < 10; f++ {
			fmt.Fprintf(&b, "      f%d: {type: integer, title: 字段%d, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d%02d}\n", f, f, i, f)
		}
		if i > 0 {
			fmt.Fprintf(&b, "      parent: {type: string, format: uuid, title: 上级, x-zeokeel-ref: {object: o%d}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d99}\n", i-1, i)
		}
		docs = append(docs, b.String())
		docs = append(docs, fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: View
metadata: {name: o%[1]d_table, title: 对象%[1]d}
spec:
  object: o%[1]d
  type: table
  table:
    columns: [name, f1, f2, f3, f4, f5]
    quickFilters: [f1]
  sort:
    - {field: created_at, dir: desc}
`, i))
		docs = append(docs, fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: o%[1]d_default, title: 对象%[1]d表单}
spec:
  object: o%[1]d
  purpose: [create, edit]
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: "#/properties/name"}
      - {type: Control, scope: "#/properties/f1"}
      - {type: Control, scope: "#/properties/f2"}
`, i))
		docs = append(docs, fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: o%[1]d_daily, title: 对象%[1]d日检}
spec:
  document: {dsl: '1.1.0', namespace: %[2]s, name: o%[1]d-daily, version: '1.0.0'}
  evaluate: {language: cel}
  schedule: {cron: '0 2 * * *'}
  do:
    - find:
        call: zeokeel:1.0.0@default
        with:
          capability: %[2]s.o%[1]d.query
          args:
            filter: {field: f1, op: gt, value: 0}
            fields: [id]
            limit: 100
`, i, st.Key))
	}
	return st.Join(docs...)
}

// TestLargeAppValidateBudget：约 5 MB 的应用解析加完整校验（保存时的第 1–6 步）须在 3 秒内完成，
// 校验不得随资源数平方增长（大应用，ADR-504）。取 3 次最小值，避免并行测试时偶发超时。
func TestLargeAppValidateBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("规模预算测试较慢，-short 时跳过")
	}
	src := richApp(2000)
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
	src := []byte(stableIDRe.ReplaceAllString(richApp(2000), ""))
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
	src := richApp(2000)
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

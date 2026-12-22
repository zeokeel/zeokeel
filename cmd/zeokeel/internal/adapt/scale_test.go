package adapt

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// largeApp 生成 n 个对象（每个 20 个字段、引用上一个对象）的应用，n=2000 时约 4 MB。
func largeApp(n int) []byte {
	var b strings.Builder
	b.WriteString("apiVersion: zeokeel.com/v1\nkind: Application\nmetadata: {name: big, title: 大应用}\nspec: {timezone: Asia/Shanghai}\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "---\napiVersion: zeokeel.com/v1\nkind: Object\nmetadata: {name: o%d, title: 对象%d}\nspec:\n  titleField: name\n  schema:\n    type: object\n    required: [name]\n    properties:\n      name: {type: string, title: 名称, maxLength: 200}\n", i, i)
		for f := 1; f < 20; f++ {
			fmt.Fprintf(&b, "      f%d: {type: integer, title: 字段%d}\n", f, f)
		}
		if i > 0 {
			fmt.Fprintf(&b, "      parent: {type: string, format: uuid, title: 上级, x-zeokeel-ref: {object: o%d}}\n", i-1)
		}
	}
	return []byte(b.String())
}

// TestLargeAppPublishBudget：约 4 MB 的应用发布路径（物理模型编译、数据模型、生成能力）各自不随对象数平方增长
// （大应用，ADR-504）：物理模型编译 ≤ 5 秒（原先每个对象都对整份 content 求哈希，2000 个对象 30 秒），三步合计 ≤ 12 秒。
func TestLargeAppPublishBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("规模预算测试较慢，-short 时跳过")
	}
	src, _, ds := dsl.AssignIDs(largeApp(2000))
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: "big", Features: dsl.FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Errors().Error())
	}
	docs, _ := dsl.Parse(src)
	content := dsl.Content(docs)
	start := time.Now()
	m, err := physical.Compile(r.App, physical.Options{Key: "big", Content: content, Policies: &PolicyCompiler{Engine: newChecker().Engine}})
	if err != nil {
		t.Fatal(err)
	}
	phys := time.Since(start)
	app, err := DataModel(r.App, m, 1, dsl.ExampleAPIGroup, "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := data.New(data.Deps{}).AppCapabilities(app); err != nil {
		t.Fatal(err)
	}
	total := time.Since(start)
	t.Logf("%d 字节：物理模型 %v，合计 %v", len(src), phys, total)
	if raceEnabled {
		return
	}
	if phys > 5*time.Second || total > 12*time.Second {
		t.Fatalf("发布路径用时超出预算：物理模型 %v（≤ 5 秒），合计 %v（≤ 12 秒）", phys, total)
	}
}

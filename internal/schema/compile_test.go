package schema_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/snapshot"
)

// bigApp 生成 n 个对象的应用（每个对象 10 个字段、一个引用、一个索引）。
func bigApp(n int) string {
	docs := []string{st.Application}
	for i := 0; i < n; i++ {
		var b strings.Builder
		fmt.Fprintf(&b, "apiVersion: paas.example.com/v1\nkind: Object\nmetadata: {name: o%d, id: obj_01JF8Z6X3T8ZK4MNT9Q2W%05d, title: 对象%d}\n", i, i, i)
		fmt.Fprintf(&b, "spec:\n  titleField: name\n  indexes:\n    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W%05d, fields: [name, f1]}\n", i)
		b.WriteString("  schema:\n    type: object\n    required: [name]\n    properties:\n")
		fmt.Fprintf(&b, "      name: {type: string, title: 名称, maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d00}\n", i)
		for f := 1; f < 10; f++ {
			fmt.Fprintf(&b, "      f%d: {type: integer, title: 字段%d, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d%02d}\n", f, f, i, f)
		}
		if i > 0 {
			fmt.Fprintf(&b, "      parent: {type: string, format: uuid, title: 上级, x-zeokeel-ref: {object: o%d}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d99}\n", i-1, i)
		}
		docs = append(docs, b.String())
	}
	return st.Join(docs...)
}

func bigBase(t testing.TB, n int) snapshot.Base {
	src := bigApp(n)
	app := st.App(t, src)
	docs, _ := dsl.Parse([]byte(src))
	content := dsl.Content(docs)
	sources, err := dsl.Sources(docs)
	if err != nil {
		t.Fatal(err)
	}
	m, err := physical.Compile(app, physical.Options{Key: st.Key, Content: content, Policies: st.RolePolicies{}})
	if err != nil {
		t.Fatal(err)
	}
	mj, _ := json.Marshal(m)
	return snapshot.Base{App: st.Key, No: 1, DSLVersion: 1, Content: content, Sources: sources, Model: mj}
}

// TestSnapshotBuildBudget：200 个对象的应用构建快照必须在 1 秒内完成（第 3.8 节）。
// TestSnapshotBuildBudget：第 3 章 "构建快照必须在 1 秒内完成（200 个对象的应用）"。
// 并行跑全量测试时 CPU 被其他包占用，单次计时会偶发超时：最多测 3 次、取最小值判定
// （每次用新的 Service，不复用已编译的校验器缓存，测的是冷构建）。
func TestSnapshotBuildBudget(t *testing.T) {
	base := bigBase(t, 200)
	best := time.Duration(1<<63 - 1)
	for attempt := 0; attempt < 3; attempt++ {
		svc := schema.New(schema.Deps{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
		start := time.Now()
		s, err := snapshot.Compile(context.Background(), base, svc.Compilers()...)
		took := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		vals, _ := snapshot.ArtifactOf[schema.Validators](s, schema.ArtifactValidators)
		if len(vals) != 200 {
			t.Fatalf("校验器 = %d", len(vals))
		}
		t.Logf("第 %d 次：200 个对象构建快照用时 %v", attempt+1, took)
		best = min(best, took)
		if best <= time.Second {
			break
		}
	}
	if best > time.Second && !testing.Short() && !raceEnabled {
		t.Fatalf("构建快照用时（3 次最小值）%v，超过 1 秒", best)
	}
}

func BenchmarkSnapshotBuild200(b *testing.B) {
	base := bigBase(b, 200)
	svc := schema.New(schema.Deps{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
	for b.Loop() {
		if _, err := snapshot.Compile(context.Background(), base, svc.Compilers()...); err != nil {
			b.Fatal(err)
		}
	}
}

// TestValidatorsReused：快照重建时内容未变的对象复用已编译的输入校验器（按 Schema 内容缓存）。
func TestValidatorsReused(t *testing.T) {
	base := bigBase(t, 2)
	svc := schema.New(schema.Deps{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
	var got [2]schema.Validators
	for i := range got {
		s, err := snapshot.Compile(context.Background(), base, svc.Compilers()...)
		if err != nil {
			t.Fatal(err)
		}
		got[i], _ = snapshot.ArtifactOf[schema.Validators](s, schema.ArtifactValidators)
	}
	if got[0]["o1"].Create != got[1]["o1"].Create || got[0]["o1"].Update != got[1]["o1"].Update {
		t.Error("内容未变的对象应复用已编译的校验器")
	}
	if got[0]["o1"].Create == got[0]["o1"].Update {
		t.Error("create 与 update Schema 不同，不能共用")
	}
}

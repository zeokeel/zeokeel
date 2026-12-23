package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// inherentConflict 是改名本身无法自动完成的位置：一条权限的 when 同时用于多个对象（只改其中一个对象的字段名后，
// 同一表达式无法同时适配）、仪表盘多来源按同名字段 join。Rename 把它们作为残留返回，由人决定怎么拆。
var inherentConflict = regexp.MustCompile(`^/spec/permissions/\d+/when$|^/spec/dashboard/widgets/\d+/(join|sources/)`)

// 重构操作的完备性（ADR-511）：对全部官方模板与正向用例库中的每个资源、每个对象字段改名，
// 引用处必须全部改写（没有残留错误），改名后的 DSL 必须按服务端链路编译、加载。
func TestRenameEverything(t *testing.T) {
	const key = "rn"
	for _, seed := range fuzzSeeds(t) {
		if (testing.Short() || !fullTests()) && !strings.HasPrefix(seed.name, "corpus/") {
			continue // 短测试与非夜间运行只跑正向用例库；官方模板的全量改名在夜间定时任务中运行（ZK_TEST_FULL=1）
		}
		t.Run(seed.name, func(t *testing.T) {
			t.Parallel()
			src := seed.src
			if out, ds := dsl.RewriteAppKey(src, key); !ds.HasErrors() {
				src = out
			}
			src, _, _ = dsl.AssignIDs(src)
			check := func(b []byte) dsl.Diagnostics { return dsl.ValidateSource(b, soundOptions(key)).Diagnostics }
			if ds := check(src); ds.HasErrors() {
				t.Fatalf("种子应有效：%s", ds.Error())
			}
			docs, _ := dsl.Parse(src)
			var targets []string
			for _, d := range docs {
				if d.Kind() == dsl.KindApplication || d.Kind() == dsl.KindNavigation {
					continue
				}
				if !strings.HasPrefix(d.Name(), "capability_") { // 能力审批的名字由 Action 决定
					targets = append(targets, string(d.Kind())+"/"+d.Name())
				}
				if o, ok := d.Resource.(*dsl.Object); ok && o.Spec.Schema != nil {
					for _, f := range o.Spec.Schema.Properties.Names() {
						targets = append(targets, "Object/"+d.Name()+"#"+f)
					}
				}
			}
			for _, tg := range targets {
				out, left, err := dsl.Rename(src, tg, "zz_renamed", check)
				if err != nil {
					if strings.Contains(err.Error(), "长度") {
						continue
					}
					t.Fatalf("%s：%v", tg, err)
				}
				n := len(left)
				left = slices.DeleteFunc(left, func(s dsl.RefSite) bool { return inherentConflict.MatchString(s.Path) })
				if len(left) > 0 {
					t.Errorf("%s 改名后残留 %d 处：%+v", tg, len(left), left[0])
					continue
				}
				if n > 0 {
					continue // 有需要人工处理的位置，不期望能加载
				}
				if _, err := loadLikeRuntime(key, out); err != nil {
					t.Errorf("%s 改名后不能按运行时链路加载：%v", tg, err)
				}
			}
			t.Logf("%d 个目标", len(targets))
		})
	}
}

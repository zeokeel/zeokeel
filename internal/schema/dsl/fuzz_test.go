package dsl

import (
	"bytes"
	"fmt"
	"testing"
)

// FuzzValidateSource：任意输入下解析与校验不崩溃、结果确定（同一输入两次校验的诊断相同）；
// 检查通过的 DSL 补稳定 ID 是幂等的（ADR-508）。运行：go test -tags ne -run '^$' -fuzz FuzzValidateSource ./internal/schema/dsl/
func FuzzValidateSource(f *testing.F) {
	for _, s := range []string{m1App, fullApp(), fullApp() + extraKinds, wfApp(wfValid), "", "---\n", "kind: [", "apiVersion: zeokeel.com/v1\nkind: Application\n"} {
		f.Add([]byte(s))
	}
	opts := Options{Features: FeaturesAll, Expr: fakeExpr{}}
	var last string
	onGuardedPanic = func(p any, stack []byte) { last = fmt.Sprintf("%v\n%s", p, stack) }
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 1<<16 {
			return
		}
		before := guardedPanics.Load()
		a := ValidateSource(src, opts)
		b := ValidateSource(src, opts)
		if guardedPanics.Load() != before {
			t.Fatalf("前面有错误时后面的步骤崩溃（被兜底吞掉）：后面的步骤必须容忍出错资源之外的任何输入\n%s", last)
		}
		if a.Diagnostics.Error() != b.Diagnostics.Error() || a.OK() != b.OK() {
			t.Fatalf("同一输入两次校验结果不同：\n%s\n----\n%s", a.Diagnostics.Error(), b.Diagnostics.Error())
		}
		if !a.OK() {
			return
		}
		once, _, ds := AssignIDs(src)
		if ds.HasErrors() {
			t.Fatalf("检查通过的 DSL 补稳定 ID 失败：%s", ds.Error())
		}
		twice, added, ds := AssignIDs(once)
		if ds.HasErrors() || len(added) != 0 || !bytes.Equal(once, twice) {
			t.Fatalf("补稳定 ID 不幂等：又补了 %d 个", len(added))
		}
		if r := ValidateSource(once, opts); !r.OK() {
			t.Fatalf("补稳定 ID 后校验失败：%s", r.Diagnostics.Error())
		}
	})
}

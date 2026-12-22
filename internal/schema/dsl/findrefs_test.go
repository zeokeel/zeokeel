package dsl

import (
	"strings"
	"testing"
)

func refCheck(src []byte) Diagnostics {
	return ValidateSource(src, Options{Features: FeaturesAll, Expr: fakeExpr{}}).Diagnostics
}

// 查引用与重构（ADR-511）：引用由检查器判定（把目标改成新名字后新增的诊断就是引用处），与 "过了检查就能运行" 同一标准。
func TestFindReferencesAndRename(t *testing.T) {
	src := fullApp() + extraKinds
	if ds := refCheck([]byte(src)); ds.HasErrors() {
		t.Fatalf("夹具应有效：%s", ds.Error())
	}
	sites, err := FindReferences([]byte(src), "Object/opportunity#amount", refCheck)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, s := range sites {
		paths[string(s.Kind)+"/"+s.Name+s.Path] = true
		if s.Line <= 0 || s.Message == "" {
			t.Fatalf("引用缺行号或说明：%+v", s)
		}
	}
	for _, want := range []string{"View/pipeline/spec/kanban/card/1", "Form/opp_form/spec/uischema/elements/1/scope"} {
		if !paths[want] {
			t.Fatalf("缺少引用 %s；得到 %v", want, paths)
		}
	}
	if _, err := FindReferences([]byte(src), "Object/opportunity#nope", refCheck); err == nil {
		t.Fatal("字段不存在应报错")
	}

	// 字段改名：引用处一并改写，结果通过检查。
	out, left, err := Rename([]byte(src), "Object/opportunity#amount", "total", refCheck)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) > 0 {
		t.Fatalf("有改不了的引用：%+v", left)
	}
	if ds := refCheck(out); ds.HasErrors() {
		t.Fatalf("改名后应有效：%s\n%s", ds.Error(), out)
	}
	if !strings.Contains(string(out), "card: [name, total, owner_id]") {
		t.Fatalf("看板卡片应改写：\n%s", out)
	}

	// 资源改名。
	out, left, err = Rename([]byte(src), "Object/customer", "client", refCheck)
	if err != nil || len(left) > 0 {
		t.Fatalf("对象改名：%v %+v", err, left)
	}
	if ds := refCheck(out); ds.HasErrors() {
		t.Fatalf("对象改名后应有效：%s", ds.Error())
	}
	if _, _, err := Rename([]byte(src), "Object/customer", "Bad Name", refCheck); err == nil {
		t.Fatal("非法新名字应报错")
	}
	if _, _, err := Rename([]byte(src), "Object/customer", "opportunity", refCheck); err == nil {
		t.Fatal("与已有资源重名应报错")
	}
}

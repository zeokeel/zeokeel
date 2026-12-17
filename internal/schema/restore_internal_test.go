package schema

import (
	"strings"
	"testing"

	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// insertField 把回收站登记中的字段定义（JSON Schema 片段）插回对象源文本的 spec.schema.properties，保留其他内容与注释。
func TestInsertField(t *testing.T) {
	src := "# 注释\n" + st.Customer
	out, err := insertField(src, "phone", map[string]any{"type": "string", "title": "电话", "x-zeokeel-id": st.CustPhoneID})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# 注释", "level:", "phone:", "title: 电话", "x-zeokeel-id: " + st.CustPhoneID} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q:\n%s", want, out)
		}
	}
	app := st.App(t, st.Join(st.Application, out))
	if app.Object("customer").Spec.Schema.Properties.Get("phone") == nil {
		t.Fatalf("插入后解析不到字段:\n%s", out)
	}
	if _, err := insertField("kind: Object\nspec: {}\n", "x", map[string]any{}); err == nil {
		t.Fatal("没有 properties 时应报错")
	}
}

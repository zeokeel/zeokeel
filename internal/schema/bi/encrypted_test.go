package bi_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/bi"
)

// 加密字段（第 5.5.10 节）一律不出现在 BI 视图中（即使列入 includeSensitive），盲索引列也不出现。
func TestViewsExcludeEncrypted(t *testing.T) {
	src := strings.Replace(biSource(), "phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true,",
		"phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true,", 1)
	app, m := compileModel(t, src)
	// 绕过 DSL 校验（校验禁止 includeSensitive 列出加密字段），验证视图生成本身也排除。
	cust := app.Object("customer")
	cust.Spec.BI.IncludeSensitive = append(cust.Spec.BI.IncludeSensitive, "phone")
	vs, err := bi.Views(app, m)
	if err != nil {
		t.Fatal(err)
	}
	cols := strings.Join(viewByName(vs, "customer").Columns, ",")
	if strings.Contains(cols, "phone") || strings.Contains(cols, "_bidx_") {
		t.Fatalf("加密字段与盲索引列不得出现：%s", cols)
	}
	if !strings.Contains(cols, "secret_note") {
		t.Fatalf("includeSensitive 的普通敏感字段应保留：%s", cols)
	}
}

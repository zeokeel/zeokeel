package templates

import (
	"regexp"
	"testing"
)

// internalIdent 匹配说明文字中的内部标识：资源名（snake_case，如 big_deal_approval）与 "对象 的 流转" 式的英文程序名。
var internalIdent = regexp.MustCompile(`\b[a-z][a-z0-9]*_[a-z0-9_]+\b|\b[a-z]+ 的 [a-z]+\b`)

// TestTemplateWording：模板库展示给业务人员的标题、摘要与说明只用业务语言，不出现资源程序名（ADR-132，第 12.10.5 节）。
func TestTemplateWording(t *testing.T) {
	for _, n := range Names() {
		m, err := MetaOf(n)
		if err != nil {
			t.Fatal(err)
		}
		for field, s := range map[string]string{"title": m.Title, "summary": m.Summary, "description": m.Description} {
			if hit := internalIdent.FindString(s); hit != "" {
				t.Errorf("%s 的 %s 含内部标识 %q，应改为显示名", n, field, hit)
			}
		}
	}
}

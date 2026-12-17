package adapt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/data/printtpl"
)

// 内置模板的打印模板都能编译，并能用空值与典型值渲染（单号未生成、明细为空、金额为空时不报错）；
// 设置 ZEOKEEL_PRINT_DUMP=<目录> 时把渲染结果写成 HTML 便于人工查看版式。
func TestTemplatePrintTemplatesRender(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 30, 0, 0, time.UTC)
	full := printtpl.Record{
		"id": "01900000-0000-7000-8000-000000000001", "code": "PO-20261212-001", "title": "差旅报销", "subject": "办公电脑采购",
		"order_date": "2026-12-10", "expected_date": "2026-12-20", "apply_date": "2026-12-10", "status": "approved",
		"amount": "12345.60", "total_amount": "2580.50", "advance_amount": "500.00", "payable": "2080.50",
		"payee_name": "张三", "payee_bank": "招商银行上海分行", "payee_account": "6225 8801 2345 6789",
		"supplier":   map[string]any{"id": "s1", "title": "华东办公设备有限公司", "contact_name": "李经理", "phone": "021-12345678", "address": "上海市浦东新区张江路 1 号"},
		"request":    map[string]any{"id": "r1", "title": "PR-20261201-003"},
		"created_by": map[string]any{"id": "u1", "name": "张三"},
		"department": map[string]any{"id": "d1", "name": "研发部"},
		"category":   map[string]any{"id": "c1", "title": "笔记本电脑"},
		"name":       "ThinkPad X1 Carbon",
	}
	line := printtpl.Record{
		"item_name": "笔记本电脑", "spec_model": "ThinkPad X1 i7/32G/1T", "quantity": "2", "unit_price": "6172.80", "subtotal": "12345.60",
		"occurred_on": "2026-12-05", "category": map[string]any{"id": "c1", "title": "差旅费"}, "summary": "北京出差往返高铁",
		"city": "北京", "invoice_no": "24312000000012345678", "tax_amount": "58.40", "amount": "1080.50",
	}
	dump := os.Getenv("ZEOKEEL_PRINT_DUMP")
	n := 0
	for _, name := range templates.Names() {
		app := templateDataModel(t, name)
		for _, pt := range app.PrintTemplates {
			n++
			c, err := printtpl.Compile(printtpl.Template{Name: pt.Name, Title: pt.Title, Mode: pt.Mode,
				Paper: printtpl.Paper{Size: pt.PaperSize, Orientation: pt.Orientation, Margin: pt.Margin},
				CSS:   pt.CSS, Body: pt.Body, Watermark: pt.Watermark})
			if err != nil {
				t.Fatalf("%s/%s 编译：%v", name, pt.Name, err)
			}
			opts := printtpl.Options{TimeZone: time.UTC, BaseURL: "https://erp.example.com", App: name, Object: pt.Object, Labels: pt.Labels}
			lines := map[string][]printtpl.Record{}
			for _, l := range pt.Lines {
				lines[l] = []printtpl.Record{line, line}
			}
			user := map[string]any{"id": "u1", "name": "王五"}
			// 空记录：只有 id
			if _, err := c.Render(printtpl.Input{Records: []printtpl.Record{{"id": "x"}}, Lines: []map[string][]printtpl.Record{{}}, User: user, Now: now}, opts); err != nil {
				t.Errorf("%s/%s 空值渲染：%v", name, pt.Name, err)
			}
			out, err := c.Render(printtpl.Input{Records: []printtpl.Record{full, full}, Lines: []map[string][]printtpl.Record{lines, lines},
				User: user, Company: "示例科技有限公司", Now: now}, opts)
			if err != nil {
				t.Fatalf("%s/%s 渲染：%v", name, pt.Name, err)
			}
			if pt.Mode == "record" && !strings.Contains(out, "示例科技有限公司") {
				t.Errorf("%s/%s：单据应显示公司名", name, pt.Name)
			}
			if dump != "" {
				if err := os.WriteFile(filepath.Join(dump, name+"-"+pt.Name+".html"), []byte(out), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if n < 3 {
		t.Fatalf("内置打印模板只有 %d 个", n)
	}
}

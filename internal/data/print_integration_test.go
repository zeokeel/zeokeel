package data

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/printtpl"
)

// 打印（<obj>.print，ADR-087）：按调用者权限读取记录、关联标题（套用目标行级谓词）与组成明细，
// 不可读字段在模板中为空；PDF 仅在配置转换服务时可用。

const poPrintBody = `<h1>采购单 {{.record.title}}</h1>
<p>状态：{{label "state" .record.state}}　负责人：{{.record.owner_id.name}}</p>
<table>{{range $i, $l := .lines.lines}}<tr><td>{{seq $i}}</td><td>[{{$l.product.title}}]</td><td>{{$l.qty}}</td><td>{{money $l.subtotal}}</td><td>({{$l.secret}})</td></tr>{{end}}</table>
<p>合计 {{money .record.total}}（{{rmb .record.total}}）</p><script>alert(1)</script>`

func newPrintEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newCompositeEnv(t)
	e.app.PrintTemplates = []*model.PrintTemplate{{Name: "po_print", Title: "采购单", Object: "po", Mode: "record", Lines: []string{"lines"},
		Body: poPrintBody, Labels: map[string]map[string]string{"state": {"draft": "草稿"}}}}
	e.svc.d.Directory = printDirectory{}
	return e
}

// printDirectory 只实现 UserLabels。
type printDirectory struct{ Directory }

func (printDirectory) UserLabels(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	for _, id := range ids {
		if id == salesA {
			out[id] = "张三"
		}
	}
	return out, nil
}

func (printDirectory) DepartmentLabels(context.Context, []uuid.UUID) (map[uuid.UUID]string, error) {
	return map[uuid.UUID]string{}, nil
}

func TestPrintRecord(t *testing.T) {
	e := newPrintEnv(t)
	own := e.mustInvoke(t, salesA, "product", "create", `{"name":"签字笔","list_price":"2.50"}`)["id"].(string)
	other := e.mustInvoke(t, adminUser, "product", "create", `{"name":"机密","list_price":"10.00"}`)["id"].(string)
	id := e.mustInvoke(t, salesA, "po", "create", `{"title":"办公用品","lines":[{"product":"`+own+`","qty":"4","price":"2.50"},{"product":"`+own+`","qty":"1","price":"10.00"}]}`)["id"].(string)

	// 第二行改为指向 salesA 不可读的产品（调用者自己不能这样填，ADR-523；这里模拟有权限的人填写）
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE app_`+e.key+`.po_line SET secret = '内部价'`)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE app_`+e.key+`.po_line SET product = $2 WHERE po = $1 AND qty = 1`, id, other)
		}
		return err
	})
	out := e.mustInvoke(t, salesA, "po", "print", `{"template":"po_print","ids":["`+id+`","`+id+`"]}`)
	html, _ := out["html"].(string)
	for _, want := range []string{"<!DOCTYPE html>", "采购单 办公用品", "状态：草稿", "负责人：张三", "[签字笔]", "合计 20.00", "贰拾元整", "()"} {
		if !strings.Contains(html, want) {
			t.Errorf("缺少 %q：\n%s", want, html)
		}
	}
	// 关联标题套用目标行级谓词：别人的产品标题为空；明细上被拒绝读取的字段为空；脚本被清洗
	for _, bad := range []string{"机密", "内部价", "<script"} {
		if strings.Contains(html, bad) {
			t.Errorf("不应出现 %q", bad)
		}
	}
	if out["count"] != 1.0 {
		t.Fatalf("重复 ID 应去重：%v", out["count"])
	}

	// 别人看不到这张单据：not_found
	if _, err := e.invoke(t, salesB, "po", "print", `{"template":"po_print","ids":["`+id+`"]}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("越权打印：%v", err)
	}
	// 模板不存在
	if _, err := e.invoke(t, salesA, "po", "print", `{"template":"nope","ids":["`+id+`"]}`); err == nil {
		t.Fatal("模板不存在应报错")
	}
}

func TestPrintNoReadPermission(t *testing.T) {
	e := newPrintEnv(t)
	id := e.mustInvoke(t, salesA, "po", "create", `{"title":"t","lines":`+linesJSON("1")+`}`)["id"].(string)
	e.svc.d.Decider = compDecider{fakeDecider{noRead: map[string]bool{salesB.String(): true}}}
	_, err := e.invoke(t, salesB, "po", "print", `{"template":"po_print","ids":["`+id+`"]}`)
	if c := codeOf(err); c != contract.CodeForbidden && c != contract.CodeNotFound {
		t.Fatalf("无读权限：%v", err)
	}
}

type fakePDF struct {
	got   string
	paper printtpl.Paper
}

func (f *fakePDF) convert(_ context.Context, html string, paper printtpl.Paper) ([]byte, error) {
	f.got, f.paper = html, paper
	return []byte("%PDF-1.7 fake"), nil
}

func TestPrintPDF(t *testing.T) {
	e := newPrintEnv(t)
	e.app.PrintTemplates[0].PaperSize = "A5"
	id := e.mustInvoke(t, salesA, "po", "create", `{"title":"t","lines":`+linesJSON("1")+`}`)["id"].(string)
	args := `{"template":"po_print","ids":["` + id + `"],"format":"pdf"}`
	// 未配置转换服务：unavailable
	if _, err := e.invoke(t, salesA, "po", "print", args); codeOf(err) != contract.CodeUnavailable || !strings.Contains(err.Error(), "PDF") {
		t.Fatalf("未配置：%v", err)
	}
	e.svc.d.Print.PDF = func(context.Context, string, printtpl.Paper) ([]byte, error) { return nil, ErrPDFNotConfigured }
	if _, err := e.invoke(t, salesA, "po", "print", args); codeOf(err) != contract.CodeUnavailable {
		t.Fatalf("设置为空：%v", err)
	}
	files := &memFiles{}
	conv := &fakePDF{}
	e.svc.d.Files = files
	e.svc.d.Print.PDF = conv.convert
	out := e.mustInvoke(t, salesA, "po", "print", args)
	fid, err := uuid.Parse(out["fileId"].(string))
	if err != nil || !strings.HasSuffix(out["name"].(string), ".pdf") || conv.paper.Size != "A5" || !strings.Contains(conv.got, "采购单 t") {
		t.Fatalf("out = %v paper = %+v", out, conv.paper)
	}
	// 只有生成者可以打开
	if _, _, err := files.Open(context.Background(), e.key, fid, salesB); err == nil {
		t.Fatal("别人不应能打开")
	}
	rc, info, err := files.Open(context.Background(), e.key, fid, salesA)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	if string(b) != "%PDF-1.7 fake" || info.MIME != "application/pdf" {
		t.Fatalf("文件 = %q %+v", b, info)
	}
	// 转换服务出错：unavailable，消息可读
	e.svc.d.Print.PDF = func(context.Context, string, printtpl.Paper) ([]byte, error) {
		return nil, errors.New("连接被拒绝")
	}
	if _, err := e.invoke(t, salesA, "po", "print", args); codeOf(err) != contract.CodeUnavailable {
		t.Fatalf("转换失败：%v", err)
	}
}

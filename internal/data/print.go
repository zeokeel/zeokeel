package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"text/template/parse"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/printtpl"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// 打印（<obj>.print，第 5.22 节，ADR-087）：按调用者权限读取记录（行范围、字段 deny、关联展开套用目标行级谓词、
// 组成明细），以 PrintTemplate 渲染为 HTML（经清洗）；配置了 PDF 转换服务时可生成 PDF 文件（导出类文件，只有生成者可读）。

// PrintDeps 是打印的可选依赖（cmd/zeokeel 注入，wire_print.go）。
type PrintDeps struct {
	// PDF 把 HTML 转为 PDF（Gotenberg 兼容的外部服务）；为空或返回 ErrPDFNotConfigured 时 format: pdf 返回 unavailable。
	PDF func(ctx context.Context, html string, paper printtpl.Paper) ([]byte, error)
	// BaseURL 是站点地址（模板 link 函数生成记录的绝对地址）。
	BaseURL string
	// Company 返回单据抬头的公司名称（.company），可选。
	Company func(ctx context.Context) string
}

// ErrPDFNotConfigured 表示没有配置 PDF 转换服务（设置 print.pdf_converter_url）。
var ErrPDFNotConfigured = errors.New("未配置 PDF 转换服务")

const (
	maxPrintIDs   = 200
	printBatch    = 50
	printLineCap  = 200 // 明细查询每页行数
	maxPrintLines = 20000
)

type printArgs struct {
	Template string   `json:"template"`
	IDs      []string `json:"ids"`
	Format   string   `json:"format,omitempty"`
}

// printIDs 去重并检查记录 ID（1–200 条）。
func printIDs(ids []string) ([]string, error) {
	if len(ids) > maxPrintIDs {
		return nil, contract.Errorf(contract.CodeInvalidInput, "一次至多打印 %d 条记录，当前 %d 条", maxPrintIDs, len(ids))
	}
	var out []string
	for _, id := range ids {
		if _, err := uuid.Parse(id); err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "记录 ID 格式错误：%s", id)
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 || len(out) > maxPrintIDs {
		return nil, contract.Errorf(contract.CodeInvalidInput, "一次打印 1–%d 条记录，当前 %d 条", maxPrintIDs, len(out))
	}
	return out, nil
}

func printInputSchema(app *model.App, o *model.Object) json.RawMessage {
	names := []any{}
	for _, t := range app.PrintTemplatesOf(o.Name) {
		names = append(names, t.Name)
	}
	return mustJSON(obj{"type": "object", "additionalProperties": false, "required": []string{"template", "ids"},
		"properties": obj{
			"template": obj{"type": "string", "enum": names, "description": "打印模板名"},
			"ids": obj{"type": "array", "minItems": 1, "maxItems": maxPrintIDs, "uniqueItems": false,
				"items": obj{"type": "string", "format": "uuid"}, "description": "要打印的记录 ID（按此顺序输出）"},
			"format": obj{"type": "string", "enum": []string{"html", "pdf"}, "default": "html",
				"description": "html 返回可直接打印的页面；pdf 需要管理员配置 PDF 转换服务"},
		}})
}

func printOutputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{
		"html":    obj{"type": "string", "description": "完整的 HTML 文档（format 为 html 时）"},
		"fileId":  obj{"type": "string", "format": "uuid", "description": "PDF 文件 ID（format 为 pdf 时），只有本人可以下载"},
		"name":    obj{"type": "string"},
		"title":   obj{"type": "string"},
		"count":   obj{"type": "integer", "description": "实际打印的记录数（无权读取的记录不打印）"},
		"skipped": obj{"type": "integer", "description": "不存在或无权读取而未打印的记录数"},
	}})
}

// printSpec 返回对象的 print 能力；对象没有打印模板时返回 false。
func (s *Service) printSpec(app *model.App, o *model.Object) (verb contract.Verb, title, desc string, in, out json.RawMessage, h handler, ok bool) {
	if len(app.PrintTemplatesOf(o.Name)) == 0 {
		return
	}
	name := o.Title
	if name == "" {
		name = o.Name
	}
	return contract.VerbPrint, "打印" + name,
		fmt.Sprintf("按打印模板把%s渲染为可打印的单据（HTML，可选 PDF）；一次至多 %d 条，只打印有权读取的记录与字段。", name, maxPrintIDs),
		printInputSchema(app, o), printOutputSchema(), s.handlePrint(app, o), true
}

// pdfUnavailable 是 PDF 不可用的错误：可预期的部署状态而非平台缺陷，标记为可重试，
// 界面据此显示原因并引导改用浏览器打印（不可重试的 unavailable 会被显示为内部错误，ADR-041）。
func pdfUnavailable(msg string, cause error) *contract.Error {
	e := contract.Wrap(contract.CodeUnavailable, cause, msg)
	e.Retryable = true
	return e
}

// printExamples 是 <obj>.print 的能力示例：对象的第一个模板、一条示例记录。
func printExamples(app *model.App, o *model.Object) []contract.Example {
	ts := app.PrintTemplatesOf(o.Name)
	if len(ts) == 0 {
		return nil
	}
	t := ts[0]
	title := t.Title
	if title == "" {
		title = t.Name
	}
	in, _ := json.Marshal(map[string]any{"template": t.Name, "ids": []string{exampleRecordID(o)}})
	return []contract.Example{{Title: "打印" + title, Input: in}}
}

func (s *Service) handlePrint(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var in printArgs
		if err := decodeArgs(call, &in); err != nil {
			return nil, err
		}
		t := app.PrintTemplate(o.Name, in.Template)
		if t == nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "打印模板 %q 不存在", in.Template)
		}
		ids, err := printIDs(in.IDs)
		if err != nil {
			return nil, err
		}
		pdf := in.Format == "pdf"
		if pdf && s.d.Print.PDF == nil {
			return nil, pdfUnavailable("未配置 PDF 转换服务，请使用浏览器打印（可另存为 PDF）", nil)
		}
		paper := printtpl.Paper{Size: t.PaperSize, Orientation: t.Orientation, Margin: t.Margin}
		c, err := printtpl.Compile(printtpl.Template{Name: t.Name, Title: t.Title, Mode: t.Mode, Paper: paper, CSS: t.CSS, Body: t.Body,
			Watermark: t.Watermark})
		if err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "打印模板有误："+err.Error())
		}
		records, lines, err := s.printData(ctx, app, o, t, call, ids)
		if err != nil {
			return nil, err
		}
		if len(records) == 0 {
			return nil, contract.Errorf(contract.CodeNotFound, "记录不存在或无权读取")
		}
		user := map[string]any{"id": call.Principal.UserID.String(), "name": ""}
		if s.d.Directory != nil {
			if l, err := s.d.Directory.UserLabels(ctx, []uuid.UUID{call.Principal.UserID}); err == nil {
				user["name"] = l[call.Principal.UserID]
			}
		}
		company := ""
		if s.d.Print.Company != nil {
			company = s.d.Print.Company(ctx)
		}
		html, err := c.Render(printtpl.Input{Records: records, Lines: lines, User: user, Company: company, Now: s.d.Now()},
			printtpl.Options{Locale: "zh-CN", TimeZone: app.Location(), BaseURL: s.d.Print.BaseURL, App: app.Key, Object: o.Name, Labels: t.Labels})
		if err != nil {
			if errors.Is(err, printtpl.ErrTooLarge) {
				return nil, contract.Errorf(contract.CodeInvalidInput, "%v", err)
			}
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "打印模板渲染失败："+err.Error())
		}
		out := map[string]any{"title": t.Title, "count": len(records), "skipped": len(ids) - len(records)}
		if !pdf {
			out["html"] = html
			return &contract.Result{Value: out}, nil
		}
		b, err := s.d.Print.PDF(ctx, html, paper)
		if err != nil {
			if errors.Is(err, ErrPDFNotConfigured) {
				return nil, pdfUnavailable("未配置 PDF 转换服务，请使用浏览器打印（可另存为 PDF）", nil)
			}
			return nil, pdfUnavailable("PDF 转换服务暂不可用，请使用浏览器打印", err)
		}
		if s.d.Files == nil {
			return nil, pdfUnavailable("文件服务未启用，无法保存 PDF，请使用浏览器打印", nil)
		}
		title := t.Title
		if title == "" {
			title = t.Name
		}
		name := fmt.Sprintf("%s-%s.pdf", title, s.d.Now().In(app.Location()).Format("20060102-150405"))
		fid, err := s.d.Files.SaveExport(ctx, app.Ref(), call.Principal.UserID, name, "application/pdf", bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("保存 PDF: %w", err)
		}
		out["fileId"], out["name"] = fid.String(), name
		return &contract.Result{Value: out}, nil
	}
}

// subCall 以同一调用者身份构造内部读取调用（参数为 args）。
func subCall(call *contract.Call, args any) (*contract.Call, error) {
	b, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("构造查询参数: %w", err)
	}
	c := *call
	c.Args = b
	return &c, nil
}

// queryAll 以调用者身份分页执行对象 o 的 query，至多读取 limit 行。
func (s *Service) queryAll(ctx context.Context, app *model.App, o *model.Object, call *contract.Call, args map[string]any, limit int) ([]map[string]any, error) {
	h := s.handleQuery(app, o)
	var out []map[string]any
	for {
		c, err := subCall(call, args)
		if err != nil {
			return nil, err
		}
		res, err := h(ctx, c)
		if err != nil {
			return nil, err
		}
		page := res.Value.(*query.Page)
		out = append(out, page.Items...)
		if !page.HasMore || page.NextCursor == "" || len(out) >= limit {
			return out, nil
		}
		args["cursor"] = page.NextCursor
	}
}

// printData 读取记录（按 ids 顺序）与各记录的明细。
func (s *Service) printData(ctx context.Context, app *model.App, o *model.Object, t *model.PrintTemplate, call *contract.Call,
	ids []string) ([]printtpl.Record, []map[string][]printtpl.Record, error) {
	byID := map[string]map[string]any{}
	projs := printRefProjections(app, o, t)
	for start := 0; start < len(ids); start += printBatch {
		batch := ids[start:min(start+printBatch, len(ids))]
		filter := map[string]any{"field": "id", "op": "in", "value": batch}
		args := map[string]any{"filter": filter, "limit": len(batch)}
		if len(t.Expand) > 0 {
			args["expand"] = t.Expand
		}
		items, err := s.queryAll(ctx, app, o, call, args, len(batch))
		if err != nil {
			return nil, nil, err
		}
		for _, it := range items {
			if tr, ok := it["_truncated"]; ok && tr != nil {
				// 列表查询截断了长文本：逐条 get 取全文
				if full, err := s.printGet(ctx, app, o, call, it["id"], t.Expand); err == nil {
					it = full
				}
			}
			delete(it, "_truncated")
			byID[fmt.Sprint(it["id"])] = it
		}
		if len(projs) > 0 && len(items) > 0 {
			// 关联对象的其他字段（.record.<ref>.<字段>）：一级投影，套用目标对象的读权限；无权时留空
			extra, err := s.queryAll(ctx, app, o, call, map[string]any{"filter": filter, "fields": projs, "limit": len(batch)}, len(batch))
			if err == nil {
				for _, x := range extra {
					mergeProjections(byID[fmt.Sprint(x["id"])], x, projs)
				}
			}
		}
	}
	var records []printtpl.Record
	for _, id := range ids {
		if r, ok := byID[id]; ok {
			records = append(records, r)
		}
	}
	lines := make([]map[string][]printtpl.Record, len(records))
	for i := range lines {
		lines[i] = map[string][]printtpl.Record{}
	}
	var childObjs []*model.Object
	for _, rn := range t.Lines {
		rel := o.Composition(rn)
		if rel == nil || rel.Child == nil || len(records) == 0 {
			continue
		}
		byParent, err := s.printLines(ctx, app, rel, call, records)
		if err != nil {
			if ce := contract.AsError(err); ce != nil && ce.Code == contract.CodeForbidden {
				continue // 无权读取明细：省略
			}
			return nil, nil, err
		}
		for i, r := range records {
			lines[i][rn] = byParent[fmt.Sprint(r["id"])]
		}
		childObjs = append(childObjs, rel.Child)
	}
	if err := s.printNames(ctx, o, records, childObjs, lines); err != nil {
		return nil, nil, err
	}
	return records, lines, nil
}

func (s *Service) printGet(ctx context.Context, app *model.App, o *model.Object, call *contract.Call, id any, expand []string) (map[string]any, error) {
	args := map[string]any{"id": id}
	if len(expand) > 0 {
		args["expand"] = expand
	}
	c, err := subCall(call, args)
	if err != nil {
		return nil, err
	}
	res, err := s.handleGet(app, o)(ctx, c)
	if err != nil {
		return nil, err
	}
	m, _ := res.Value.(map[string]any)
	return m, nil
}

// printLines 读取组成明细：以调用者身份查询明细对象（明细读谓词派生自父），关联字段展开标题。
func (s *Service) printLines(ctx context.Context, app *model.App, rel *model.Composition, call *contract.Call,
	records []printtpl.Record) (map[string][]printtpl.Record, error) {
	child := rel.Child
	var parents []string
	for _, r := range records {
		parents = append(parents, fmt.Sprint(r["id"]))
	}
	var expand []string
	for _, f := range child.Fields {
		if f.Type == model.TypeRef && f.Ref != nil && !f.Ref.CrossApp() && f.Name != rel.FK && len(expand) < 5 {
			if to := app.Object(f.Ref.Object); to != nil && to.External == nil {
				expand = append(expand, f.Name)
			}
		}
	}
	var sort []map[string]any
	for _, n := range rel.OrderBy {
		if f := child.Field(n); f != nil && f.Type.HasColumn() && len(sort) < 3 {
			sort = append(sort, map[string]any{"field": n, "dir": "asc"})
		}
	}
	if len(sort) == 0 {
		sort = append(sort, map[string]any{"field": "created_at", "dir": "asc"})
	}
	out := map[string][]printtpl.Record{}
	for start := 0; start < len(parents); start += printBatch {
		batch := parents[start:min(start+printBatch, len(parents))]
		args := map[string]any{"filter": map[string]any{"field": rel.FK, "op": "in", "value": batch}, "sort": sort, "limit": printLineCap}
		if len(expand) > 0 {
			args["expand"] = expand
		}
		items, err := s.queryAll(ctx, app, child, call, args, maxPrintLines)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			delete(it, "_truncated")
			p := fmt.Sprint(it[rel.FK])
			out[p] = append(out[p], it)
		}
	}
	return out, nil
}

// printNames 把人员、部门字段改写为 {id, name}（多选为数组），便于模板写 .record.owner_id.name。
func (s *Service) printNames(ctx context.Context, o *model.Object, records []printtpl.Record, childObjs []*model.Object,
	lines []map[string][]printtpl.Record) error {
	users, depts := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
	type target struct {
		o    *model.Object
		rows []printtpl.Record
	}
	targets := []target{{o, records}}
	for _, c := range childObjs {
		var rows []printtpl.Record
		for _, l := range lines {
			for _, rs := range l {
				for _, r := range rs {
					rows = append(rows, r)
				}
			}
		}
		targets = append(targets, target{c, rows})
	}
	ids := func(v any) []uuid.UUID {
		var out []uuid.UUID
		switch x := v.(type) {
		case string:
			if id, err := uuid.Parse(x); err == nil {
				out = append(out, id)
			}
		case []any:
			for _, e := range x {
				if s, ok := e.(string); ok {
					if id, err := uuid.Parse(s); err == nil {
						out = append(out, id)
					}
				}
			}
		}
		return out
	}
	for _, tg := range targets {
		for _, f := range tg.o.AllFields() {
			set := users
			switch f.Type {
			case model.TypeUser, model.TypeMultiuser:
			case model.TypeDepartment:
				set = depts
			default:
				continue
			}
			for _, r := range tg.rows {
				for _, id := range ids(r[f.Name]) {
					set[id] = true
				}
			}
		}
	}
	userNames, deptNames := map[uuid.UUID]string{}, map[uuid.UUID]string{}
	if s.d.Directory != nil {
		var err error
		if len(users) > 0 {
			if userNames, err = s.d.Directory.UserLabels(ctx, slices.Collect(maps.Keys(users))); err != nil {
				return fmt.Errorf("读取人员名称: %w", err)
			}
		}
		if len(depts) > 0 {
			if deptNames, err = s.d.Directory.DepartmentLabels(ctx, slices.Collect(maps.Keys(depts))); err != nil {
				return fmt.Errorf("读取部门名称: %w", err)
			}
		}
	}
	named := func(id uuid.UUID, names map[uuid.UUID]string) map[string]any {
		return map[string]any{"id": id.String(), "name": names[id], "title": names[id]}
	}
	for _, tg := range targets {
		for _, f := range tg.o.AllFields() {
			names := userNames
			switch f.Type {
			case model.TypeUser, model.TypeMultiuser:
			case model.TypeDepartment:
				names = deptNames
			default:
				continue
			}
			for _, r := range tg.rows {
				v, ok := r[f.Name]
				if !ok || v == nil {
					continue
				}
				if f.Type == model.TypeMultiuser {
					var list []any
					for _, id := range ids(v) {
						list = append(list, named(id, names))
					}
					r[f.Name] = list
				} else if l := ids(v); len(l) == 1 {
					r[f.Name] = named(l[0], names)
				}
			}
		}
	}
	return nil
}

// mergeProjections 把一级投影 "<ref>.<字段>" 合并到展开后的关联对象 {id, title} 中。
func mergeProjections(rec, extra map[string]any, projs []string) {
	if rec == nil {
		return
	}
	for _, p := range projs {
		v, ok := extra[p]
		if !ok {
			continue
		}
		ref, field := splitProj(p)
		m, _ := rec[ref].(map[string]any)
		if m == nil {
			continue
		}
		m[field] = v
	}
}

func splitProj(p string) (string, string) {
	for i := range len(p) {
		if p[i] == '.' {
			return p[:i], p[i+1:]
		}
	}
	return p, ""
}

// printRefProjections 找出模板中 .record.<ref>.<字段>（list 模式为 .<ref>.<字段>）引用的关联对象字段：
// ref 在 expand 中、字段存在于目标对象且不是 id / title 时需要额外的一级投影。结果排序去重。
func printRefProjections(app *model.App, o *model.Object, t *model.PrintTemplate) []string {
	if len(t.Expand) == 0 {
		return nil
	}
	trees, err := parse.Parse("body", t.Body, "", "", printParseFuncs())
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	consider := func(ref, field string) {
		if !slices.Contains(t.Expand, ref) || field == "id" || field == "title" {
			return
		}
		f := o.Field(ref)
		if f == nil || f.Ref == nil {
			return
		}
		to := app.Object(f.Ref.Object)
		if to == nil || to.Field(field) == nil {
			return
		}
		seen[ref+"."+field] = true
	}
	var walk func(n parse.Node)
	walk = func(n parse.Node) {
		switch x := n.(type) {
		case *parse.ListNode:
			if x == nil {
				return
			}
			for _, c := range x.Nodes {
				walk(c)
			}
		case *parse.ActionNode:
			walk(x.Pipe)
		case *parse.PipeNode:
			if x == nil {
				return
			}
			for _, c := range x.Cmds {
				walk(c)
			}
		case *parse.CommandNode:
			for _, a := range x.Args {
				walk(a)
			}
		case *parse.FieldNode:
			if len(x.Ident) >= 3 && x.Ident[0] == "record" {
				consider(x.Ident[1], x.Ident[2])
			} else if len(x.Ident) >= 2 {
				consider(x.Ident[0], x.Ident[1])
			}
		case *parse.IfNode:
			walk(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.WithNode:
			walk(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.RangeNode:
			walk(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		}
	}
	for _, tr := range trees {
		walk(tr.Root)
	}
	return slices.Sorted(maps.Keys(seen))
}

// printParseFuncs 是解析模板所用的函数表（只需名字）。
func printParseFuncs() map[string]any {
	m := map[string]any{}
	for _, n := range printtpl.FuncNames() {
		m[n] = true
	}
	for _, n := range []string{"and", "or", "not", "len", "index", "slice", "print", "printf", "println",
		"eq", "ne", "lt", "le", "gt", "ge", "html", "js", "urlquery", "call"} {
		m[n] = true
	}
	return m
}

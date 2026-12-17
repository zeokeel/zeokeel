package data

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xuri/excelize/v2"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 导入导出（第 7.12 节，P1）。

// FileStore 由 files 提供（cmd/zeokeel 适配 *files.Service）：导入读取用户上传的文件，导出保存生成的文件。
type FileStore interface {
	// Open 打开用户 user 上传的文件（只能打开本人上传的文件）；文件不存在或不属于该用户时返回 not_found。
	Open(ctx context.Context, app string, id, user uuid.UUID) (io.ReadCloser, *FileInfo, error)
	// SaveExport 保存导出文件，归属 user（下载按 files 的规则鉴权），返回文件 ID。
	SaveExport(ctx context.Context, app string, user uuid.UUID, name, mime string, r io.Reader) (uuid.UUID, error)
}

// FileInfo 是 FileStore.Open 返回的文件信息。
type FileInfo struct {
	Name string
	MIME string
	Size int64
}

const (
	maxImportRows  = 100000
	maxImportBytes = 50 << 20
	mimeCSV        = "text/csv"
	mimeXLSX       = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

func (s *Service) requireFiles() error {
	if s.d.Files == nil {
		return contract.Errorf(contract.CodeUnavailable, "文件服务未启用，无法导入导出")
	}
	return nil
}

// ---- 导出 ----

type exportReq struct {
	Filter json.RawMessage  `json:"filter"`
	Sort   []query.SortItem `json:"sort"`
	Fields []string         `json:"fields"`
	Format string           `json:"format"`
	RawIDs bool             `json:"raw_ids"`
}

func (s *Service) handleExport(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req exportReq
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		if err := s.requireFiles(); err != nil {
			return nil, err
		}
		if req.Format == "" {
			req.Format = "csv"
		}
		if req.Format != "csv" && req.Format != "xlsx" {
			return nil, contract.Errorf(contract.CodeInvalidInput, "format 只能是 csv 或 xlsx")
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			if _, err := s.requireAction(ctx, w, "export"); err != nil {
				return nil, err
			}
			if len(req.Fields) == 0 {
				req.Fields = exportFields(w.o)
			}
			// 用查询编译器校验字段与排序（不执行）
			qr, err := exportQuery(&req, nil)
			if err != nil {
				return nil, err
			}
			if _, err := query.CompileQuery(ctx, w.env, w.o, qr); err != nil {
				return nil, err
			}
			n, err := s.countMatching(ctx, w, req.Filter)
			if err != nil {
				return nil, err
			}
			// 额度预扣（第 4.5.6、8.12 节）：与入队、幂等行、审计在同一事务中
			day := w.now.In(w.app.Location()).Format(time.DateOnly)
			limit := s.exportLimit(w.app.Key, w.subj.RoleNames) // 按角色覆盖（quota.go）
			var used int64
			err = w.tx.QueryRow(ctx, `INSERT INTO platform.quota_usage (user_id, kind, day, used)
SELECT $1::uuid, $2::text, $3::date, $4::bigint
 WHERE $4::bigint <= $5::bigint
ON CONFLICT (user_id, kind, day) DO UPDATE
   SET used = platform.quota_usage.used + EXCLUDED.used
 WHERE platform.quota_usage.used + EXCLUDED.used <= $5::bigint
RETURNING used`, w.user, "export_rows", day, n, limit).Scan(&used)
			if errors.Is(err, pgx.ErrNoRows) {
				e := contract.Errorf(contract.CodeRateLimited, "今日导出额度不足（每人每天 %d 行），本次需要 %d 行", limit, n)
				e.RetryAfterMs = untilNextMidnight(w.now, w.app.Location())
				return nil, e
			}
			if err != nil {
				return nil, fmt.Errorf("预扣导出额度: %w", err)
			}
			id, err := s.enqueue(ctx, w, KindExport, "default", &jobPayload{Filter: req.Filter, Sort: req.Sort, Fields: req.Fields,
				Format: req.Format, QuotaDay: day, Reserved: n, RawIDs: req.RawIDs})
			if err != nil {
				return nil, err
			}
			return &jobOut{JobID: id.String(), Matched: n}, nil
		})
	}
}

// exportFields 是缺省导出的字段：全部可返回的非系统字段。
func exportFields(o *model.Object) []string {
	var out []string
	for _, f := range o.Fields {
		if !f.System {
			out = append(out, f.Name)
		}
	}
	return out
}

func exportQuery(req *exportReq, cursor *string) (*query.Request, error) {
	qr := &query.Request{Sort: req.Sort, Fields: req.Fields, Limit: 200, Cursor: cursor}
	if len(req.Filter) > 0 && string(req.Filter) != "null" {
		qr.Filter = &query.Filter{}
		if err := json.Unmarshal(req.Filter, qr.Filter); err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "filter 格式错误")
		}
	}
	return qr, nil
}

// cellText 把查询结果中的值转为单元格文本：多值以 ";" 连接，展开的引用取 id。
func cellText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = cellText(e)
		}
		return strings.Join(parts, ";")
	case []string:
		return strings.Join(x, ";")
	case map[string]any:
		if id, ok := x["id"]; ok {
			return cellText(id)
		}
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	if b, err := json.Marshal(v); err == nil && (bytes.HasPrefix(b, []byte("{")) || bytes.HasPrefix(b, []byte("["))) {
		return string(b)
	}
	return fmt.Sprint(v)
}

// runExport 以提交人的当前权限经查询编译器读取（第 7.12 节），生成文件并按实际行数退回多扣的额度。
func (s *Service) runExport(ctx context.Context, app *model.App, o *model.Object, j Job, p *jobPayload) (out map[string]any, err error) {
	written := int64(0)
	defer func() {
		// 退回未使用的额度（任务失败时全部退回）
		refund := p.Reserved - written
		if err != nil {
			refund = p.Reserved
		}
		if refund > 0 && p.QuotaDay != "" {
			if rerr := s.refundExport(ctx, app, p, refund); rerr != nil && err == nil {
				err = rerr
			}
		}
	}()
	if err := s.requireFiles(); err != nil {
		return nil, err
	}
	rc, err := s.newReqCtx(ctx, app, &contract.Call{Principal: p.principal(), CapabilityID: p.Capability, RequestID: "job:" + j.ID.String()})
	if err != nil {
		return nil, err
	}
	header := make([]string, len(p.Fields))
	for i, name := range p.Fields {
		header[i] = name
		if f := o.Field(name); f != nil && f.Title != "" {
			header[i] = f.Title
		}
	}
	rows := [][]string{header}
	req := &exportReq{Filter: p.Filter, Sort: p.Sort, Fields: p.Fields}
	labels := map[string]map[string]string{} // 可读名称缓存（第 7.12.2 节）
	var cursor *string
	for written < p.Reserved {
		qr, err := exportQuery(req, cursor)
		if err != nil {
			return nil, err
		}
		plan, err := query.CompileQuery(ctx, rc.env, o, qr)
		if err != nil {
			return nil, err
		}
		var page *query.Page
		if err := s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
			r, err := tx.Query(ctx, plan.SQL, plan.Args...)
			if err != nil {
				return err
			}
			page, err = plan.Collect(r)
			return err
		}); err != nil {
			return nil, err
		}
		if !p.RawIDs {
			if err := s.exportLabels(ctx, rc, o, p.Fields, page.Items, labels); err != nil {
				return nil, err
			}
		}
		for _, it := range page.Items {
			if written >= p.Reserved {
				break
			}
			row := make([]string, len(p.Fields))
			for i, name := range p.Fields {
				row[i] = cellText(it[name])
			}
			rows = append(rows, row)
			written++
		}
		if j.Progress != nil {
			ok, err := j.Progress(ctx, written, p.Reserved)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, ErrJobCancelled
			}
		}
		if !page.HasMore {
			break
		}
		next := page.NextCursor
		cursor = &next
	}
	var buf bytes.Buffer
	mime := mimeCSV
	if p.Format == "xlsx" {
		mime = mimeXLSX
		if err := writeXLSX(&buf, rows); err != nil {
			return nil, err
		}
	} else if err := writeCSV(&buf, rows); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%s-%s.%s", o.Name, s.d.Now().In(app.Location()).Format("20060102-150405"), p.Format)
	fid, err := s.d.Files.SaveExport(ctx, app.Ref(), p.UserID, name, mime, &buf)
	if err != nil {
		return nil, fmt.Errorf("保存导出文件: %w", err)
	}
	return map[string]any{"fileId": fid.String(), "name": name, "rows": written, "format": p.Format}, nil
}

func (s *Service) refundExport(ctx context.Context, app *model.App, p *jobPayload, n int64) error {
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: app.RWRole()}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.quota_usage SET used = greatest(used - $4, 0) WHERE user_id = $1 AND kind = $2 AND day = $3::date`,
			p.UserID, "export_rows", p.QuotaDay, n)
		if err != nil {
			return fmt.Errorf("退回导出额度: %w", err)
		}
		return nil
	})
}

func writeCSV(w io.Writer, rows [][]string) error {
	if _, err := io.WriteString(w, "\uFEFF"); err != nil { // 带 BOM，Excel 正确识别 UTF-8
		return err
	}
	cw := csv.NewWriter(w)
	if err := cw.WriteAll(rows); err != nil {
		return fmt.Errorf("生成 CSV: %w", err)
	}
	return nil
}

func writeXLSX(w io.Writer, rows [][]string) error {
	f := excelize.NewFile()
	defer f.Close()
	sheet := f.GetSheetName(0)
	sw, err := f.NewStreamWriter(sheet)
	if err != nil {
		return err
	}
	for i, r := range rows {
		cells := make([]any, len(r))
		for k, v := range r {
			cells[k] = v
		}
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := sw.SetRow(cell, cells); err != nil {
			return fmt.Errorf("生成 XLSX: %w", err)
		}
	}
	if err := sw.Flush(); err != nil {
		return fmt.Errorf("生成 XLSX: %w", err)
	}
	return f.Write(w)
}

// ---- 导入 ----

type importReq struct {
	FileID            string            `json:"file_id"`
	Mode              string            `json:"mode"`
	Mapping           map[string]string `json:"mapping"`
	UpsertKey         string            `json:"upsert_key"`
	TriggerAutomation *bool             `json:"trigger_automation"`
}

func (s *Service) handleImport(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req importReq
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		if err := s.requireFiles(); err != nil {
			return nil, err
		}
		if req.Mode == "" {
			req.Mode = "precheck"
		}
		if req.Mode != "precheck" && req.Mode != "execute" && req.Mode != "template" {
			return nil, contract.Errorf(contract.CodeInvalidInput, "mode 只能是 precheck、execute 或 template")
		}
		if _, err := uuid.Parse(req.FileID); err != nil && req.Mode != "template" {
			return nil, contract.Errorf(contract.CodeInvalidInput, "file_id 不是合法的 UUID")
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			if _, err := s.requireAction(ctx, w, "create"); err != nil {
				return nil, err
			}
			if req.Mode == "template" {
				id, err := s.enqueue(ctx, w, KindImport, "default", &jobPayload{Mode: req.Mode})
				if err != nil {
					return nil, err
				}
				return &jobOut{JobID: id.String()}, nil
			}
			if req.UpsertKey != "" {
				f := w.o.Field(req.UpsertKey)
				if f == nil || !f.Type.HasColumn() || f.System && f.Name != "id" {
					return nil, contract.Errorf(contract.CodeInvalidInput, "upsert_key %s 不是可用于匹配的字段", req.UpsertKey)
				}
				req.UpsertKey = f.Name
				if _, err := s.requireAction(ctx, w, "update"); err != nil {
					return nil, err
				}
			}
			for h, name := range req.Mapping {
				if name != "" && w.o.Field(name) == nil {
					return nil, contract.Errorf(contract.CodeInvalidInput, "映射 %s → %s：字段不存在", h, name)
				}
			}
			id, err := s.enqueue(ctx, w, KindImport, "default", &jobPayload{FileID: req.FileID, Mode: req.Mode, Mapping: req.Mapping,
				UpsertKey: req.UpsertKey, NoAutomation: req.TriggerAutomation != nil && !*req.TriggerAutomation})
			if err != nil {
				return nil, err
			}
			return &jobOut{JobID: id.String()}, nil
		})
	}
}

// readTable 读取导入文件的全部行（CSV 或 XLSX 第一个工作表）。
func readTable(r io.Reader, info *FileInfo) ([][]string, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxImportBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取导入文件: %w", err)
	}
	if len(b) > maxImportBytes {
		return nil, contract.Errorf(contract.CodeInvalidInput, "导入文件不能超过 50 MB")
	}
	isXLSX := strings.EqualFold(path.Ext(info.Name), ".xlsx") || info.MIME == mimeXLSX || bytes.HasPrefix(b, []byte("PK\x03\x04"))
	if isXLSX {
		f, err := excelize.OpenReader(bytes.NewReader(b))
		if err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "无法解析 XLSX 文件")
		}
		defer f.Close()
		rows, err := f.GetRows(f.GetSheetName(0))
		if err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "无法解析 XLSX 文件")
		}
		return rows, nil
	}
	b = bytes.TrimPrefix(b, []byte("\uFEFF"))
	cr := csv.NewReader(bytes.NewReader(b))
	cr.FieldsPerRecord = -1
	rows, err := cr.ReadAll()
	if err != nil {
		return nil, contract.Wrap(contract.CodeInvalidInput, err, "无法解析 CSV 文件："+err.Error())
	}
	return rows, nil
}

// mapHeaders 把表头映射为字段名：显式映射优先，其次字段名、别名、标题（第 7.12 节字段映射）。
// 返回每列的字段名（"" 表示忽略该列）。
func mapHeaders(o *model.Object, headers []string, explicit map[string]string) ([]string, map[string]string) {
	out := make([]string, len(headers))
	used := map[string]string{}
	for i, h := range headers {
		h = strings.TrimSpace(h)
		name := ""
		if m, ok := explicit[h]; ok {
			name = m
		} else if f := o.Field(h); f != nil {
			name = f.Name
		} else {
			for _, f := range o.Fields {
				if f.Title == h {
					name = f.Name
					break
				}
			}
		}
		if f := o.Field(name); f == nil || f.System || f.Computed() {
			name = ""
		} else {
			name = f.Name
		}
		if _, dup := used[name]; name != "" && dup {
			name = ""
		}
		if name != "" {
			used[name] = h
		}
		out[i] = name
	}
	return out, used
}

// cellValue 把单元格文本转为字段值；空单元格返回 ok=false（不写入）。类型不符时保留原文，由 inputSchema 校验报错。
func cellValue(f *model.Field, s string) (any, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	switch f.Type {
	case model.TypeInteger:
		if _, err := strconv.ParseInt(s, 10, 64); err == nil {
			return json.Number(s), true
		}
	case model.TypePercent:
		if _, err := strconv.ParseFloat(s, 64); err == nil {
			return json.Number(s), true
		}
	case model.TypeBoolean:
		switch strings.ToLower(s) {
		case "true", "1", "是", "yes", "y":
			return true, true
		case "false", "0", "否", "no", "n":
			return false, true
		}
	case model.TypeMultienum, model.TypeMultiuser, model.TypeMultiref, model.TypeMultifile:
		var out []any
		for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == ',' || r == '；' || r == '，' }) {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out, true
	case model.TypeJSON:
		var v any
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		if d.Decode(&v) == nil {
			return v, true
		}
	}
	return s, true
}

func (s *Service) runImport(ctx context.Context, app *model.App, o *model.Object, j Job, p *jobPayload) (*jobResult, error) {
	if err := s.requireFiles(); err != nil {
		return nil, err
	}
	fid, err := uuid.Parse(p.FileID)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "file_id 不是合法的 UUID")
	}
	r, info, err := s.d.Files.Open(ctx, app.Ref(), fid, p.UserID)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	table, err := readTable(r, info)
	if err != nil {
		return nil, err
	}
	if len(table) == 0 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "导入文件为空")
	}
	if len(table)-1 > maxImportRows {
		return nil, contract.Errorf(contract.CodeInvalidInput, "一次最多导入 %d 行", maxImportRows)
	}
	cols, used := mapHeaders(o, table[0], p.Mapping)
	mapping := map[string]string{}
	for name, h := range used {
		mapping[h] = name
	}
	var items []jobItem
	for i, row := range table[1:] {
		vals := map[string]any{}
		for c, name := range cols {
			if name == "" || c >= len(row) {
				continue
			}
			if v, ok := cellValue(o.Field(name), row[c]); ok {
				vals[name] = v
			}
		}
		if len(vals) == 0 {
			continue // 空行
		}
		items = append(items, jobItem{key: strconv.Itoa(i + 2), row: i + 2, values: vals})
	}
	if err := s.resolveNames(ctx, app, o, p, cols, items); err != nil {
		return nil, err
	}
	res := &jobResult{Mode: p.Mode, Total: int64(len(items)), Failed: []failure{}, Headers: table[0], Mapping: mapping}
	err = s.runItems(ctx, app, o, j, p, items, p.Mode != "execute", res, func(ctx context.Context, w *wctx, it jobItem) (string, error) {
		if len(it.errs) > 0 {
			return "", namesFailed(w.o, it.errs)
		}
		vals := copyRec(it.values)
		if p.UpsertKey != "" {
			if key, ok := vals[p.UpsertKey]; ok {
				id, err := s.findByKey(ctx, w, p.UpsertKey, key)
				if err != nil {
					return "", err
				}
				if id != uuid.Nil {
					doc := copyRec(vals)
					doc["id"], doc["row_version"] = id.String(), 1
					if err := s.validateDoc(&w.o.UpdateInput, "urn:zeokeel:update:"+w.o.ID, w.o.UpdateInput, doc, "第 "+it.key+" 行"); err != nil {
						return "", err
					}
					_, err := s.opUpdate(ctx, w, id, nil, vals)
					return "updated", err
				}
			}
		}
		if len(w.o.CreateInput) > 0 {
			if err := s.validateDoc(&w.o.CreateInput, "urn:zeokeel:create:"+w.o.ID, w.o.CreateInput, vals, "第 "+it.key+" 行"); err != nil {
				return "", err
			}
		}
		_, err := s.opCreate(ctx, w, vals)
		return "created", err
	}, func(it jobItem, f failure) failure { f.Row = it.row; return f })
	return res, err
}

// findByKey 按 upsert 字段查找当前用户可见的未删除记录（RLS 生效）；匹配多条时报错。
func (s *Service) findByKey(ctx context.Context, w *wctx, field string, v any) (uuid.UUID, error) {
	rows, err := w.tx.Query(ctx, "SELECT id FROM "+query.Ident(w.app.Schema(), w.o.Name)+" WHERE "+query.Ident(field)+"::text = $1 AND deleted_at IS NULL LIMIT 2", cellText(v))
	if err != nil {
		return uuid.Nil, fmt.Errorf("按 %s 匹配记录: %w", field, err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return uuid.Nil, err
	}
	switch len(ids) {
	case 0:
		return uuid.Nil, nil
	case 1:
		return ids[0], nil
	}
	return uuid.Nil, contract.Errorf(contract.CodeConflict, "%s = %s 匹配到多条记录", field, cellText(v))
}

// ---- inputSchema ----

func exportInputSchema(o *model.Object) json.RawMessage {
	fields := returnableFields(o)
	return mustJSON(obj{"type": "object", "$defs": obj{"node": filterNodeSchema(filterFieldSchema(o), query.Ops, "node")},
		"properties": obj{
			"filter": obj{"$ref": "#/$defs/node", "description": "过滤条件（同 query）"},
			"sort": obj{"type": "array", "maxItems": 3, "items": obj{"type": "object", "properties": obj{
				"field": obj{"type": "string"}, "dir": obj{"type": "string", "enum": []string{"asc", "desc"}}},
				"required": []string{"field"}, "additionalProperties": false}},
			"fields":          obj{"type": "array", "items": obj{"type": "string", "enum": fields}, "uniqueItems": true, "description": "导出的列（缺省为全部可读字段）"},
			"format":          obj{"type": "string", "enum": []string{"csv", "xlsx"}, "default": "csv"},
			"raw_ids":         obj{"type": "boolean", "default": false, "description": "人员、部门、关联列输出 ID（缺省输出可读名称，可原样导入）"},
			"idempotency_key": idempotencyProp,
		}, "additionalProperties": false})
}

func importInputSchema(o *model.Object) json.RawMessage {
	var names []string
	for _, f := range o.Fields {
		if !f.System && !f.Computed() {
			names = append(names, f.Name)
		}
	}
	keys := append([]string{"id"}, names...)
	slices.Sort(keys[1:])
	return mustJSON(obj{"type": "object", "properties": obj{
		"file_id":            obj{"type": "string", "format": "uuid", "description": "已上传的 CSV 或 XLSX 文件（≤ 10 万行、50 MB；file.upload 的 purpose 为 import）；mode 为 template 时不需要"},
		"mode":               obj{"type": "string", "enum": []string{"precheck", "execute", "template"}, "default": "precheck", "description": "precheck 逐行校验但不写入；execute 写入；template 生成只有表头的 XLSX 导入模板（结果 fileId）"},
		"mapping":            obj{"type": "object", "additionalProperties": obj{"type": "string", "enum": append(names, "")}, "description": "表头 → 字段名（缺省按字段名、标题自动匹配；\"\" 表示忽略该列）"},
		"upsert_key":         obj{"type": "string", "enum": keys, "description": "按该字段匹配已有记录并更新"},
		"trigger_automation": obj{"type": "boolean", "default": true, "description": "是否触发自动化"},
		"idempotency_key":    idempotencyProp,
	}, "additionalProperties": false,
		"if":   obj{"properties": obj{"mode": obj{"const": "template"}}, "required": []string{"mode"}},
		"else": obj{"required": []string{"file_id"}}})
}

// templateFields 是导入模板的列（ADR-054）：可写的业务字段，不含系统字段、计算 / 只读字段、状态字段与附件。
func templateFields(o *model.Object) []*model.Field {
	var out []*model.Field
	for _, f := range o.Fields {
		if f.System || f.Computed() || f.ReadOnly || f.Type == model.TypeFile || f.Type == model.TypeMultifile ||
			(o.StateMachine != nil && o.StateMachine.Field == f.Name) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// runImportTemplate 生成只有表头的 XLSX 导入模板，归属提交人（与导出文件一样只有本人可下载）。
func (s *Service) runImportTemplate(ctx context.Context, app *model.App, o *model.Object, p *jobPayload) (map[string]any, error) {
	if err := s.requireFiles(); err != nil {
		return nil, err
	}
	var header []string
	for _, f := range templateFields(o) {
		header = append(header, fieldTitle(f))
	}
	var buf bytes.Buffer
	if err := writeXLSX(&buf, [][]string{header}); err != nil {
		return nil, err
	}
	name := objectTitle(o) + "-导入模板.xlsx"
	fid, err := s.d.Files.SaveExport(ctx, app.Ref(), p.UserID, name, mimeXLSX, &buf)
	if err != nil {
		return nil, fmt.Errorf("保存导入模板: %w", err)
	}
	return map[string]any{"fileId": fid.String(), "name": name}, nil
}

// untilNextMidnight 返回 now 到应用时区 loc 次日 0 点的毫秒数（导出额度按应用时区的天重置，第 4.5.6、8.12 节）。
func untilNextMidnight(now time.Time, loc *time.Location) int64 {
	l := now.In(loc)
	next := time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, loc)
	return next.Sub(now).Milliseconds()
}

// namesFailed 是一行中人员、部门、关联解析失败的错误（第 7.12.1 节）：validation_failed，message 为 "字段：原因" 的汇总。
func namesFailed(o *model.Object, errs []contract.FieldError) error {
	parts := make([]string, len(errs))
	for i, fe := range errs {
		title := fe.Field
		if f := o.Field(fe.Field); f != nil {
			title = fieldTitle(f)
		}
		parts[i] = title + "：" + fe.Message
	}
	e := contract.Errorf(contract.CodeValidationFailed, "%s", strings.Join(parts, "；"))
	e.FieldErrors = errs
	return e
}

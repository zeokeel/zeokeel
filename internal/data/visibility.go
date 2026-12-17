package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// files.Visibility 与 search.Visibility 的实现（第 3.3 节注入边 files → data、search → data）。data 不能 import
// files / search，因此使用 data 自己的类型，由 cmd/zeokeel 的适配器逐字段转换（字段与 files.Target、files.Link、
// search.Scope、search.Document、search.FieldText 一一对应）。

// FileTarget 对应 files.Target。
type FileTarget struct {
	ObjectID string
	FieldID  string
	MaxSize  int64
	Accept   []string
}

// FileLink 对应 files.Link。
type FileLink struct {
	FileID   uuid.UUID
	ObjectID string
	RecordID uuid.UUID
	FieldID  string
}

// SearchScope 对应 search.Scope。
type SearchScope struct {
	Object   string
	ObjectID string
	Fields   []string // 字段稳定 ID
}

// SearchFieldText 对应 search.FieldText。
type SearchFieldText struct {
	FieldID string
	Text    string
}

// SearchDocument 对应 search.Document。
type SearchDocument struct {
	ObjectID   string
	RecordID   uuid.UUID
	Title      string
	OwnerID    *uuid.UUID
	RowVersion int64
	Deleted    bool
	Fields     []SearchFieldText
	FileFields []string
}

func (s *Service) snapshot(ctx context.Context, app string) (*model.App, error) {
	get := s.d.Snapshot
	if get == nil {
		get = s.d.Reload
	}
	if get == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "未配置应用快照来源")
	}
	a, err := get(ctx, app)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在", app)
	}
	return a, nil
}

func visCall(p *contract.Principal, id string) *contract.Call {
	return &contract.Call{Principal: p, CapabilityID: id}
}

// UploadTarget 实现 files.Visibility.UploadTarget（第 8.11 节、第 13.1.3 节第 1 步）。field 为空时是导入文件的目标。
func (s *Service) UploadTarget(ctx context.Context, app string, p *contract.Principal, object, field string) (*FileTarget, error) {
	a, err := s.snapshot(ctx, app)
	if err != nil {
		return nil, err
	}
	o := a.Object(object)
	if o == nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "对象 %s 不存在", object)
	}
	if field == "" {
		return s.importUploadTarget(ctx, a, o, p)
	}
	f := o.Field(field)
	if f == nil || !isFileField(f) {
		return nil, contract.Errorf(contract.CodeInvalidInput, "%s.%s 不是附件字段", object, field)
	}
	subj, err := s.d.Decider.Subject(ctx, a.Ref(), p)
	if err != nil {
		return nil, err
	}
	ok, err := s.d.Decider.FileUploadAllowed(ctx, a.Ref(), subj, o.Name, f.Name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, contract.Errorf(contract.CodeForbidden, "无权向%s的%s上传附件", o.Title, f.Title)
	}
	return &FileTarget{ObjectID: o.ID, FieldID: f.ID, MaxSize: f.MaxSize, Accept: f.Accept}, nil
}

// LinksReadable 实现 files.Visibility.LinksReadable（第 13.1.4 节第 1 步）：至少一条关联的记录可读（行级，含共享）
// 且该关联字段对调用者可读。
func (s *Service) LinksReadable(ctx context.Context, app string, p *contract.Principal, links []FileLink) (bool, error) {
	if len(links) == 0 {
		return false, nil
	}
	a, err := s.snapshot(ctx, app)
	if err != nil {
		return false, err
	}
	found := false
	_, err = s.readW(ctx, a, nil, visCall(p, a.Key+".file.get"), func(ctx context.Context, w *wctx) (any, error) {
		for _, l := range links {
			o := a.ObjectByID(l.ObjectID)
			if o == nil {
				continue
			}
			f := fieldByID(o, l.FieldID)
			if f == nil {
				continue
			}
			ok, err := s.readableBy(ctx, w.tx, a, w.subj, o, l.RecordID)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			w.o = o
			vis, err := s.readableFields(ctx, w, l.RecordID)
			if err != nil {
				return nil, err
			}
			if vis[f.Name] {
				found = true
				return nil, nil
			}
		}
		return nil, nil
	})
	return found, err
}

// Searchable 实现 search.Visibility.Searchable（第 13.2.3 节第 1 步、第 8.8 节读规则第 4 条）。
func (s *Service) Searchable(ctx context.Context, app string, p *contract.Principal, objects []string) ([]SearchScope, error) {
	a, err := s.snapshot(ctx, app)
	if err != nil {
		return nil, err
	}
	var list []*model.Object
	if len(objects) == 0 {
		for _, o := range a.Objects {
			if len(o.SearchFields) > 0 {
				list = append(list, o)
			}
		}
	} else {
		for _, name := range objects {
			o := a.Object(name)
			if o == nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "对象 %s 不存在", name)
			}
			if len(o.SearchFields) > 0 {
				list = append(list, o)
			}
		}
	}
	subj, err := s.d.Decider.Subject(ctx, a.Ref(), p)
	if err != nil {
		return nil, err
	}
	out := []SearchScope{}
	for _, o := range list {
		es, err := s.d.Decider.Entries(ctx, a.Ref(), subj, o.Name, "read", "t")
		if err != nil {
			return nil, err
		}
		if len(es) == 0 {
			continue
		}
		sc := SearchScope{Object: o.Name, ObjectID: o.ID, Fields: []string{}}
		for _, name := range o.SearchFields {
			f := o.Field(name)
			if f == nil {
				continue
			}
			denied := false
			for _, e := range es {
				if slices.Contains(e.Deny, f.Name) {
					denied = true
					break
				}
			}
			if !denied {
				sc.Fields = append(sc.Fields, f.ID)
			}
		}
		out = append(out, sc)
	}
	return out, nil
}

// Visible 实现 search.Visibility.Visible（第 13.2.3 节第 3、4 步）：经查询编译器过滤 ids（行级谓词，含共享），
// 返回 titleField 的值（对当前用户不可读时为空串）。
func (s *Service) Visible(ctx context.Context, app string, p *contract.Principal, object string, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	a, err := s.snapshot(ctx, app)
	if err != nil {
		return nil, err
	}
	o := a.Object(object)
	if o == nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "对象 %s 不存在", object)
	}
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rc, err := s.newReqCtx(ctx, a, visCall(p, a.Key+".search"))
	if err != nil {
		return nil, err
	}
	reads, err := s.d.Decider.Entries(ctx, a.Ref(), rc.subj, o.Name, "read", "t")
	if err != nil || len(reads) == 0 {
		return out, err
	}
	fields := []string{"id"}
	if tf := o.Field(o.TitleField); tf != nil {
		for _, e := range reads {
			if !slices.Contains(e.Deny, tf.Name) {
				fields = append(fields, tf.Name)
				break
			}
		}
	}
	for start := 0; start < len(ids); start += 200 {
		chunk := ids[start:min(start+200, len(ids))]
		strs := make([]string, len(chunk))
		for i, id := range chunk {
			strs[i] = id.String()
		}
		v, _ := json.Marshal(strs)
		plan, err := query.CompileQuery(ctx, rc.env, o, &query.Request{Filter: &query.Filter{Field: "id", Op: "in", Value: v}, Fields: fields, Limit: 200})
		if err != nil {
			return nil, err
		}
		var page *query.Page
		if err := s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
			if err != nil {
				return err
			}
			page, err = plan.Collect(rows)
			return err
		}); err != nil {
			return nil, err
		}
		for _, it := range page.Items {
			id, err := uuid.Parse(fmt.Sprint(it["id"]))
			if err != nil {
				continue
			}
			title := ""
			if len(fields) > 1 {
				if t, ok := it[fields[1]]; ok && t != nil {
					title = cellText(t)
				}
			}
			out[id] = title
		}
	}
	return out, nil
}

// Document 实现 search.Visibility.Document：以系统上下文读取记录当前值；已物理删除时返回 nil。
func (s *Service) Document(ctx context.Context, app, objectID string, id uuid.UUID) (*SearchDocument, error) {
	a, err := s.snapshot(ctx, app)
	if err != nil {
		return nil, err
	}
	o := a.ObjectByID(objectID)
	if o == nil {
		return nil, nil // 对象已删除：按物理删除处理
	}
	rc := s.systemReqCtx(a, visCall(&contract.Principal{UserID: contract.SystemUserID, ClientID: "system", Channel: contract.ChannelWorkflow}, a.Key+".search.index"))
	var raw []byte
	err = s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT to_jsonb(t) FROM "+query.Ident(a.Schema(), o.Name)+" t WHERE t.id = $1", id).Scan(&raw)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	doc := &SearchDocument{ObjectID: o.ID, RecordID: id, Deleted: rec["deleted_at"] != nil, Fields: []SearchFieldText{}, FileFields: []string{}}
	if t, ok := rec[o.TitleField]; ok && t != nil {
		doc.Title = cellText(t)
	}
	if v, ok := rec["owner_id"].(string); ok {
		if u, err := uuid.Parse(v); err == nil {
			doc.OwnerID = &u
		}
	}
	if v, ok := rec["row_version"].(float64); ok {
		doc.RowVersion = int64(v)
	}
	for _, name := range o.SearchFields {
		f := o.Field(name)
		if f == nil {
			continue
		}
		if isFileField(f) {
			doc.FileFields = append(doc.FileFields, f.ID)
			continue
		}
		if v, ok := rec[f.Name]; ok && v != nil {
			if text := cellText(v); text != "" {
				doc.Fields = append(doc.Fields, SearchFieldText{FieldID: f.ID, Text: text})
			}
		}
	}
	return doc, nil
}

// importUploadTarget 是导入文件的上传目标（purpose: import，第 13.1.3 节，ADR-054）：要求对象有授予 create 的条目；
// 只接受 CSV / XLSX、≤ 50 MB；不关联字段（ObjectID、FieldID 为空），只有上传者可读。
func (s *Service) importUploadTarget(ctx context.Context, a *model.App, o *model.Object, p *contract.Principal) (*FileTarget, error) {
	subj, err := s.d.Decider.Subject(ctx, a.Ref(), p)
	if err != nil {
		return nil, err
	}
	es, err := s.d.Decider.Entries(ctx, a.Ref(), subj, o.Name, "create", "t")
	if err != nil {
		return nil, err
	}
	if len(es) == 0 {
		return nil, contract.Errorf(contract.CodeForbidden, "无权向%s导入数据", objectTitle(o))
	}
	return &FileTarget{MaxSize: maxImportBytes, Accept: []string{mimeCSV, mimeXLSX}}, nil
}

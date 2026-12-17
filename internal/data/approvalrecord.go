package data

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// RecordView 是审批关联记录摘要的可见范围（第 11.5.2 节第 10 条）；取值与 workflow.RecordView 相同，
// 由 cmd/zeokeel 的适配器转换（data 不 import workflow）。
type RecordView string

const (
	RecordViewAssignee RecordView = "assignee" // 待办审批人：除敏感字段外全部字段，不经过行级与字段级权限
	RecordViewTitle    RecordView = "title"    // 只返回 id 与 titleField
	RecordViewSelf     RecordView = "self"     // 按查看者自身的读权限（同 <obj>.get）
	RecordViewAdmin    RecordView = "admin"    // 应用 admin：全部字段
)

// ApprovalRecord 读取审批关联记录的摘要（approval.get，第 11.5.2 节第 10 条）：对象按稳定 ID 定位；
// 记录不存在、已删除或（self 时）对查看者不可读返回 not_found。每次成功读取写一条读审计。
func (s *Service) ApprovalRecord(ctx context.Context, p *contract.Principal, app, objectID string, recordID uuid.UUID, view RecordView) (map[string]any, error) {
	if p == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "缺少调用者身份")
	}
	switch view {
	case RecordViewAssignee, RecordViewTitle, RecordViewSelf, RecordViewAdmin:
	default:
		return nil, fmt.Errorf("未知的记录可见范围 %q", view)
	}
	if s.d.Snapshot == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用快照不可用")
	}
	m, err := s.d.Snapshot(ctx, app)
	if err != nil {
		return nil, err
	}
	o := m.ObjectByID(objectID)
	if o == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "对象 %s 不存在", objectID)
	}
	call := &contract.Call{CapabilityID: app + ".approval.get", Principal: p}
	var rc *reqCtx
	if view == RecordViewSelf {
		if rc, err = s.newReqCtx(ctx, m, call); err != nil {
			return nil, err
		}
	} else {
		rc = s.systemReqCtx(m, call)
	}
	req := &query.GetRequest{ID: recordID.String()}
	plan, err := query.CompileGet(ctx, rc.env, o, req)
	if err != nil {
		return nil, err
	}
	var page *query.Page
	err = s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
		if err != nil {
			return fmt.Errorf("读取审批关联记录: %w", err)
		}
		if page, err = plan.Collect(rows); err != nil || len(page.Items) == 0 {
			return err
		}
		if view == RecordViewTitle {
			return nil
		}
		if err := s.backfillGet(ctx, rc, tx, o, nil, page.Items[0]); err != nil {
			return err
		}
		return s.summaryLines(ctx, rc, tx, o, recordID, page.Items[0])
	})
	if err != nil {
		return nil, err
	}
	if len(page.Items) == 0 {
		return nil, contract.Errorf(contract.CodeNotFound, "记录不存在或无权读取")
	}
	item := page.Items[0]
	switch view {
	case RecordViewTitle:
		out := map[string]any{"id": item["id"]}
		if v, ok := item[o.TitleField]; ok {
			out[o.TitleField] = v
		}
		item = out
	case RecordViewAssignee:
		for _, f := range o.AllFields() {
			if f.Sensitive {
				delete(item, f.Name)
			}
		}
		for _, c := range o.Compositions {
			lines, _ := item[c.Name].([]map[string]any)
			for _, l := range lines {
				for _, f := range compChild(m, c).AllFields() {
					if f.Sensitive {
						delete(l, f.Name)
					}
				}
			}
		}
	}
	// 读审计：每次读取都写（第 11.5.2 节第 10 条），FieldReads 为实际返回的敏感字段。
	if s.d.ReadAudit != nil {
		var reads []string
		for _, f := range o.AllFields() {
			if _, ok := item[f.Name]; ok && f.Sensitive {
				reads = append(reads, f.ID)
			}
		}
		for _, c := range o.Compositions { // 明细中实际返回的敏感字段
			lines, _ := item[c.Name].([]map[string]any)
			for _, f := range compChild(m, c).AllFields() {
				for _, l := range lines {
					if _, ok := l[f.Name]; ok && f.Sensitive {
						reads = append(reads, f.ID)
						break
					}
				}
			}
		}
		s.d.ReadAudit.Record(ReadAudit{App: app, At: s.d.Now(), UserID: p.UserID, ClientID: p.ClientID, Channel: p.Channel,
			CapabilityID: call.CapabilityID, ObjectID: o.ID, RecordIDs: []uuid.UUID{recordID}, FieldReads: reads, TraceID: call.RequestID})
	}
	return item, nil
}

// summaryLines 把组成明细加入审批摘要（第 11.5.2 节第 10 条，ADR-060）：键为关系名，按 orderBy（缺省 created_at、id）排序，
// 最多 maxItems 行；按与表头相同的读上下文查询（self 为查看者的读权限，其余为系统上下文），字段裁剪由调用方按可见范围处理。
func (s *Service) summaryLines(ctx context.Context, rc *reqCtx, tx pgx.Tx, o *model.Object, id uuid.UUID, item map[string]any) error {
	for _, c := range o.Compositions {
		child := compChild(rc.app, c)
		if child == nil {
			continue
		}
		max := c.Max
		if max <= 0 {
			max = 200
		}
		val, _ := json.Marshal(id.String())
		req := &query.Request{Filter: &query.Filter{Field: c.FK, Op: "eq", Value: val}, Limit: min(max, 200)}
		for _, f := range c.OrderBy {
			req.Sort = append(req.Sort, query.SortItem{Field: f})
		}
		if len(req.Sort) == 0 {
			req.Sort = []query.SortItem{{Field: "created_at"}}
		}
		lines := []map[string]any{}
		for len(lines) < max {
			plan, err := query.CompileQuery(ctx, rc.env, child, req)
			if err != nil {
				return fmt.Errorf("审批摘要明细 %s: %w", c.Name, err)
			}
			rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
			if err != nil {
				return fmt.Errorf("读取审批摘要明细 %s: %w", c.Name, err)
			}
			page, err := plan.Collect(rows)
			if err != nil {
				return err
			}
			lines = append(lines, page.Items...)
			if !page.HasMore || page.NextCursor == "" {
				break
			}
			next := page.NextCursor
			req.Cursor = &next
		}
		if len(lines) > max {
			lines = lines[:max]
		}
		item[c.Name] = lines
	}
	return nil
}

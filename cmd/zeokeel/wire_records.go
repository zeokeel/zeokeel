package main

import (
	"context"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// approvalRecorder 是 data.Service 中读取审批关联记录摘要的部分。
type approvalRecorder interface {
	ApprovalRecord(ctx context.Context, p *contract.Principal, app, objectID string, recordID uuid.UUID, view data.RecordView) (map[string]any, error)
}

// wfRecords 实现 workflow.RecordSummaries（注入边 workflow → data，第 3.3 节）：workflow 先于 data 构造，
// 调用时再取 data 服务；可见范围的取值两边相同，原样转换。
type wfRecords struct {
	get   func() approvalRecorder
	model func(ctx context.Context, app string) (*model.App, error)
}

// fieldSchemaSource 是 data.Service 中给出审批人可填字段 schema 的部分（ADR-073）。
type fieldSchemaSource interface {
	ApproverFieldSchema(app *model.App, objectID string, fields, required []string) (map[string]any, error)
}

// ApproverFieldSchema 实现 workflow.ApproverFieldSchemas；数据服务不支持时返回 nil。
func (r wfRecords) ApproverFieldSchema(ctx context.Context, app, objectID string, fields, required []string) (map[string]any, error) {
	var rec approvalRecorder
	if r.get != nil {
		rec = r.get()
	}
	fs, ok := rec.(fieldSchemaSource)
	if !ok || r.model == nil {
		return nil, nil
	}
	m, err := r.model(ctx, app)
	if err != nil {
		return nil, err
	}
	return fs.ApproverFieldSchema(m, objectID, fields, required)
}

func (r wfRecords) ApprovalRecord(ctx context.Context, p *contract.Principal, app, objectID string, recordID uuid.UUID, view workflow.RecordView) (map[string]any, error) {
	var rec approvalRecorder
	if r.get != nil {
		rec = r.get()
	}
	if rec == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "数据服务尚未就绪")
	}
	return rec.ApprovalRecord(ctx, p, app, objectID, recordID, data.RecordView(view))
}

// approvalRecords 返回注入 workflow 的记录摘要来源。
func (w *wiring) approvalRecords() wfRecords {
	return wfRecords{get: func() approvalRecorder {
		if w.data == nil {
			return nil
		}
		return w.data
	}, model: w.dataModel}
}

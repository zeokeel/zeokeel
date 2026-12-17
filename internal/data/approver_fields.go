package data

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// ApproverFields 是审批人同意时填写的字段（ADR-073，workflow.ApproverFields 的数据层形式）。
type ApproverFields struct {
	App      *model.App
	ObjectID string
	RecordID uuid.UUID
	Actor    uuid.UUID // 审批人：updated_by 与历史操作人
	Values   map[string]any
	// Claim 在写入事务中、修改记录之前调用（审批决定）；返回错误时整体回滚，返回 false 时不修改。
	Claim func(ctx context.Context, tx pgx.Tx) (bool, error)
}

// ApplyApproverFields 以审批写入身份经写入管道修改记录（第 7 章 update 路径）：系统上下文执行，跳过功能权限、行范围、
// 字段权限与审批锁（第 3–6 步），只写 Values 中的字段，仍执行可写性检查（只读、公式、汇总、状态字段不可写）、
// 公式、校验、汇总与事件；updated_by 与历史操作人为审批人，审计记录 approverFields。
func (s *Service) ApplyApproverFields(ctx context.Context, f ApproverFields) error {
	o := f.App.ObjectByID(f.ObjectID)
	if o == nil || o.IsExternal() {
		return contract.Errorf(contract.CodeNotFound, "对象已不存在")
	}
	vals := copyRec(f.Values)
	args := copyRec(f.Values)
	args["id"] = f.RecordID.String()
	raw, _ := json.Marshal(args)
	call := &contract.Call{CapabilityID: f.App.Key + "." + o.Name + ".update", Args: raw,
		Principal: &contract.Principal{UserID: contract.SystemUserID, ClientID: "system", Channel: contract.ChannelWorkflow, Env: f.App.Env}}
	sys := &sysRun{initiator: f.Actor, claim: f.Claim, skipLock: true, audit: map[string]any{"approverFields": true, "approver": f.Actor.String()}}
	_, err := s.writeWith(ctx, f.App, o, call, sys, func(ctx context.Context, w *wctx) (any, error) {
		return s.opUpdate(ctx, w, f.RecordID, nil, vals)
	})
	return err
}

// ApproverFieldSchema 返回对象中可填字段的局部 JSON Schema（approval.get 的 fieldSchema）：属性取自 update 输入 schema，
// required 为 approverRequired。对象中不存在的字段忽略。
func (s *Service) ApproverFieldSchema(app *model.App, objectID string, fields, required []string) (map[string]any, error) {
	o := app.ObjectByID(objectID)
	if o == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "对象已不存在")
	}
	var in struct {
		Properties map[string]any `json:"properties"`
	}
	_ = json.Unmarshal(o.UpdateInput, &in)
	props := map[string]any{}
	for _, f := range fields {
		if p, ok := in.Properties[f]; ok && o.Field(f) != nil {
			props[f] = p
		}
	}
	req := []string{}
	for _, f := range required {
		if _, ok := props[f]; ok && !slices.Contains(req, f) {
			req = append(req, f)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": req}, nil
}

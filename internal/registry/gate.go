package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ReplayText 是幂等重放结果的提示（规格第 10.7 节）。
const ReplayText = contract.ReplayText

// maxGateAttempts 是写入 confirming 幂等行的最多尝试次数（并发请求不断删除重建时退出）。
const maxGateAttempts = 3

// gate 是调用管道第 ⑦ 步（规格第 10.6 节）。返回 (nil, nil) 表示不需要确认，继续执行。
func (r *Registry) gate(ctx context.Context, c *Capability, p *contract.Principal, call *contract.Call,
	args *NormalizedArgs, stage MCPStage, decideHuman bool) (*contract.Result, error) {
	if !NeedsConfirmationForPrincipal(c, p, stage, decideHuman) {
		return nil, nil
	}
	if err := r.checkCanConfirm(ctx, p); err != nil {
		return nil, err
	}
	var key IdempotencyKey
	if call.IdempotencyKey != "" {
		key = IdempotencyKey{PrincipalID: p.UserID, ClientID: p.ClientID, CapabilityID: c.ID, Key: call.IdempotencyKey}
		row, err := r.deps.Confirmations.GetIdempotency(ctx, appRef(c.App, c.Env), key) // 测试环境的幂等行在测试系统表中（第 6.20.3 节）
		if err != nil {
			return nil, fmt.Errorf("读取幂等行: %w", err)
		}
		if row != nil {
			if res, handled, err := r.fromExistingRow(ctx, appRef(c.App, c.Env), key, row, args.Hash, nil); handled {
				return res, err
			}
		}
	}
	if len(c.SecretInput) > 0 { // 一次性输入在待确认记录中加密保存（第 10.1.1 节）
		if r.deps.Sealer == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "密钥加密不可用，无法创建确认")
		}
		sealed, err := sealArgs(r.deps.Sealer, args.Frozen, c.SecretInput)
		if err != nil {
			return nil, err
		}
		cp := *args
		cp.Frozen = sealed
		args = &cp
	}
	conf, err := r.createConfirmation(ctx, c, p, call, args)
	if err != nil {
		return nil, err
	}
	if call.IdempotencyKey == "" {
		return nil, r.confirmationRequired(conf)
	}
	row := IdempotencyRow{IdempotencyKey: key, ArgsHash: args.Hash, Status: IdempotencyConfirming, ConfirmationID: &conf.ID}
	for range maxGateAttempts {
		existing, err := r.deps.Confirmations.InsertConfirmingIdempotency(ctx, appRef(c.App, c.Env), row)
		if err != nil {
			return nil, fmt.Errorf("写入幂等行: %w", err)
		}
		if existing == nil {
			return nil, r.confirmationRequired(conf)
		}
		if res, handled, err := r.fromExistingRow(ctx, appRef(c.App, c.Env), key, existing, args.Hash, &conf.ID); handled {
			return res, err
		}
	}
	r.expire(ctx, conf.ID)
	return nil, conflictInFlight()
}

// checkCanConfirm：流程、system 与服务账号无法完成人工确认（规格第 10.6.1 节）。
func (r *Registry) checkCanConfirm(ctx context.Context, p *contract.Principal) error {
	unavailable := contract.Errorf(contract.CodeConfirmationUnavailable, "该调用需要人工确认，流程或服务账号无法完成确认")
	if p.Channel == contract.ChannelWorkflow || p.IsSystem() {
		return unavailable
	}
	if r.deps.ServiceAccounts != nil {
		svc, err := r.deps.ServiceAccounts.IsServiceAccount(ctx, p.UserID)
		if err != nil {
			return fmt.Errorf("判断服务账号: %w", err)
		}
		if svc {
			return unavailable
		}
	}
	return nil
}

// fromExistingRow 按第 10.6.3 节第 1 步、第 10.7 节 "确认中" 处理已有幂等行。
// handled = false 表示已有行已删除（或可忽略），按新请求继续。newConf 非空时为本次刚创建的确认：返回已有结果前把它置为 expired。
func (r *Registry) fromExistingRow(ctx context.Context, app string, key IdempotencyKey, row *IdempotencyRow, hash string,
	newConf *uuid.UUID) (res *contract.Result, handled bool, err error) {
	finish := func(res *contract.Result, err error) (*contract.Result, bool, error) {
		if newConf != nil {
			r.expire(ctx, *newConf)
		}
		return res, true, err
	}
	if row.ArgsHash != hash {
		return finish(nil, contract.Errorf(contract.CodeInvalidInput, "相同的 idempotency_key 用于不同参数"))
	}
	switch row.Status {
	case IdempotencyDone:
		return finish(replay(row.Result))
	case IdempotencyPending:
		if newConf == nil {
			// 已提交的 pending 行不应出现（占位与置 done 在同一事务）；按新请求处理，由插入时的冲突决定。
			return nil, false, nil
		}
		return finish(nil, conflictInFlight())
	}
	// confirming
	var conf *PendingConfirmation
	if row.ConfirmationID != nil {
		if conf, err = r.deps.Confirmations.GetConfirmation(ctx, *row.ConfirmationID); err != nil {
			return finish(nil, fmt.Errorf("读取确认: %w", err))
		}
	}
	status := ConfirmationExpired
	if conf != nil {
		status = conf.Status
		if status == ConfirmationPending && !r.deps.Now().Before(conf.ExpiresAt) {
			status = ConfirmationExpired // 读取时判定过期
		}
	}
	switch status {
	case ConfirmationPending:
		return finish(nil, r.confirmationRequired(conf))
	case ConfirmationApproved:
		e := contract.Errorf(contract.CodeConfirmationPending, "确认已通过，正在执行")
		e.Retryable = true
		e.Details = map[string]any{"confirmationId": conf.ID.String()}
		return finish(nil, e)
	case ConfirmationExecuted:
		return finish(replay(conf.Result))
	}
	// rejected / expired / failed：删除该行后按新请求处理
	if row.ConfirmationID != nil {
		if err := r.deps.Confirmations.DeleteIdempotency(ctx, app, key, *row.ConfirmationID); err != nil {
			return finish(nil, fmt.Errorf("删除幂等行: %w", err))
		}
	}
	return nil, false, nil
}

func conflictInFlight() *contract.Error {
	e := contract.Errorf(contract.CodeConflict, "相同 idempotency_key 的请求正在处理")
	e.Retryable = true
	return e
}

func (r *Registry) expire(ctx context.Context, id uuid.UUID) {
	if err := r.deps.Confirmations.ExpireConfirmation(ctx, id); err != nil {
		// 失败无害：确认会按有效期自然过期。
		r.deps.Logger.Warn("置确认为 expired 失败", "confirmation_id", id, "error", err)
	}
}

func replay(result json.RawMessage) (*contract.Result, error) {
	var v any
	if len(result) > 0 {
		if err := json.Unmarshal(result, &v); err != nil {
			return nil, fmt.Errorf("解析保存的结果: %w", err)
		}
	}
	return &contract.Result{Value: v, Text: ReplayText, Replayed: true}, nil
}

func (r *Registry) createConfirmation(ctx context.Context, c *Capability, p *contract.Principal, call *contract.Call,
	args *NormalizedArgs) (*PendingConfirmation, error) {
	now := r.deps.Now().UTC()
	ttl := r.opts.ConfirmationTTL
	if p.Channel == contract.ChannelAgent {
		ttl = r.opts.AgentConfirmationTTL
	}
	conf := &PendingConfirmation{
		ID: r.deps.NewID(), UserID: p.UserID, ClientID: p.ClientID, Scopes: append([]string(nil), p.Scopes...), Channel: p.Channel, Env: c.Env,
		AllowedCaps: append([]string(nil), p.AllowedCaps...), AgentOrigin: p.AgentOrigin,
		CapabilityID: c.ID, Args: args.Frozen, ArgsHash: args.Hash, SnapshotNo: call.SnapshotNo,
		Risk: c.Risk, Status: ConfirmationPending, RequiresReauth: c.Reauth,
		CreatedAt: now, ExpiresAt: now.Add(ttl),
	}
	if r.deps.Risk != nil {
		risk, err := r.deps.Risk.EffectiveRisk(ctx, call)
		if err != nil {
			return nil, fmt.Errorf("评估调用的实际风险: %w", err)
		}
		if risk != 0 {
			conf.Risk = risk
			conf.RequiresReauth = conf.RequiresReauth || risk == contract.RiskCritical
		}
	}
	if c.DryRun != nil {
		preview, err := c.DryRun(ctx, call)
		if err != nil {
			r.deps.Logger.Warn("确认预览失败", "capability", c.ID, "error", err)
		} else {
			conf.Preview = preview
		}
	}
	if err := r.deps.Confirmations.CreateConfirmation(ctx, conf); err != nil {
		return nil, fmt.Errorf("创建确认: %w", err)
	}
	return conf, nil
}

// confirmationRequired 构造确认指引（规格第 10.6.3 节第 2 步）。
func (r *Registry) confirmationRequired(conf *PendingConfirmation) *contract.Error {
	e := contract.Errorf(contract.CodeConfirmationRequired, "该操作需要人工确认，请在浏览器中打开链接确认")
	e.Hint = "请在浏览器中打开 confirmUrl 完成确认"
	e.Details = map[string]any{
		"confirmUrl":     r.opts.PublicURL + "/confirm/" + conf.ID.String(),
		"confirmationId": conf.ID.String(),
		"expiresAt":      conf.ExpiresAt.UTC().Format(time.RFC3339),
	}
	return e
}

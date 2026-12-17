package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
)

// FrozenCall 是能力型审批冻结的调用（approval_instance.frozen_call）。
type FrozenCall struct {
	Capability string          `json:"capability"`
	Args       json.RawMessage `json:"args"`
	ArgsHash   string          `json:"argsHash"`
	Principal  FrozenPrincipal `json:"principal"`
}

// FrozenPrincipal 是冻结的发起人身份。
type FrozenPrincipal struct {
	UserID   uuid.UUID        `json:"user_id"`
	ClientID string           `json:"client_id"`
	Scopes   []string         `json:"scopes"`
	Channel  contract.Channel `json:"channel"`
	// AllowedCaps / AgentOrigin：仅 ChannelAgent；审批通过后重跑管道时保留 ①′ 范围与来源判定。
	AllowedCaps []string `json:"allowed_caps,omitempty"`
	AgentOrigin string   `json:"agent_origin,omitempty"`
}

type approvalRow struct {
	ID          uuid.UUID
	ApprovalID  string
	DSLVersion  int64
	ObjectID    *string
	RecordID    *uuid.UUID
	Purpose     approvalPurpose
	FrozenCall  *FrozenCall
	InitiatorID uuid.UUID
	Status      string
	CurrentStep *string
	CreatedAt   time.Time
	FinishedAt  *time.Time
	ExecutedAt  *time.Time
	// reentry 是本次因退回而重新进入的步骤：进入时不按 dedupe 跳过（不持久化）。
	reentry string
}

func scanApproval(row pgx.Row) (*approvalRow, error) {
	var r approvalRow
	var purpose, frozen []byte
	if err := row.Scan(&r.ID, &r.ApprovalID, &r.DSLVersion, &r.ObjectID, &r.RecordID, &purpose, &frozen, &r.InitiatorID, &r.Status,
		&r.CurrentStep, &r.CreatedAt, &r.FinishedAt, &r.ExecutedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(purpose, &r.Purpose)
	if len(frozen) > 0 {
		r.FrozenCall = &FrozenCall{}
		_ = json.Unmarshal(frozen, r.FrozenCall)
	}
	return &r, nil
}

func lockApproval(ctx context.Context, tx pgx.Tx, n store.AppNames, id uuid.UUID) (*approvalRow, error) {
	r, err := scanApproval(tx.QueryRow(ctx, sqlq("approval_lock", n), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeNotFound, "审批实例不存在")
	}
	return r, err
}

func userSession(p *contract.Principal) store.Session {
	s := store.Session{RoleIDs: []string{}, DeptIDs: []string{}}
	if p != nil {
		s.UserID = p.UserID.String()
	}
	return s
}

// appTxAs 以 zeokeel_app_<key>_rw 执行事务（系统表没有 RLS，会话变量只用于审计关联）。
func appTxAs(ctx context.Context, db store.Beginner, app string, p *contract.Principal, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) error {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	return store.InTx(ctx, db, store.TxOptions{Role: n.RWRole, Session: userSession(p)},
		func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, n) })
}

// CapabilityApprovalName 返回能力型审批使用的 Approval 名（第 5.8 节）。
func CapabilityApprovalName(app, capabilityID string) string {
	return "capability_" + strings.ReplaceAll(strings.TrimPrefix(capabilityID, appKey(app)+"."), ".", "_")
}

// defaultCapabilityApproval 是未定义 capability_<…> 时的 "应用管理员任一人审批"（第 10.6.4 节）。
func defaultCapabilityApproval(name string) *ApprovalDef {
	return &ApprovalDef{ID: "builtin:" + name, Name: name, Title: "应用负责人审批", OnReject: "back_to_initiator", AllowWithdraw: true,
		LockRecord: false, Steps: []ApprovalStepDef{{Name: "admin", Title: "应用负责人", Mode: "any", Assignees: []AssigneeSpec{{Role: "admin"}}}}}
}

func (e *Engine) approvalDef(defs *AppDefs, r *approvalRow) *ApprovalDef {
	if a := defs.ApprovalByID(r.ApprovalID); a != nil {
		return a
	}
	if name, ok := strings.CutPrefix(r.ApprovalID, "builtin:"); ok {
		return defaultCapabilityApproval(name)
	}
	return nil
}

func (e *Engine) approvalDefsFor(ctx context.Context, app string, r *approvalRow) (*ApprovalDef, error) {
	defs, err := e.d.Defs.Version(ctx, app, r.DSLVersion)
	if err != nil {
		return nil, err
	}
	a := e.approvalDef(defs, r)
	if a == nil {
		return nil, fmt.Errorf("审批定义 %s 在版本 %d 中不存在", r.ApprovalID, r.DSLVersion)
	}
	return a, nil
}

// ---- 审批人解析 ----

// approvalActivation 是审批条件与审批人表达式的变量（self 为记录快照，input 为流转输入）。
// 有字段类型时 self 按类型转换（第 5.15.1 节，与写入管道的 condition 一致），否则为去掉 NULL 的原始快照。
func (e *Engine) approvalActivation(ctx context.Context, app string, defs *AppDefs, r *approvalRow) expr.Activation {
	a := expr.Activation{Input: r.Purpose.Input, Now: e.d.Now()}
	if r.Purpose.Record != nil {
		if sr := r.Purpose.selfRecord(); sr != nil {
			a.Self = typedSelf(sr, r.Purpose.Record, defs.Loc)
		} else {
			a.Self = dropNil(r.Purpose.Record)
		}
	}
	if u, err := e.userInfo(ctx, app, r.InitiatorID); err == nil {
		a.User = u
	}
	return a
}

func dropNil(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = v
		}
	}
	return out
}

// approvalEnv 返回审批条件与审批人表达式的环境：有字段类型时 self 为对象记录（expr.ConditionDecls），否则为 dyn。
func (e *Engine) approvalEnv(defs *AppDefs, r *approvalRow) (*expr.Env, error) {
	if sr := r.Purpose.selfRecord(); sr != nil {
		return e.d.Expr.Env(expr.ConditionDecls(sr), defs.Loc)
	}
	return e.d.Expr.Env(expr.Decls{DynSelf: true, Input: true}, defs.Loc)
}

// stepApplies 求值步骤的 when；出错时视为 true（第 5.15.1 节）。
func (e *Engine) stepApplies(ctx context.Context, env *expr.Env, s ApprovalStepDef, act expr.Activation) bool {
	if s.When == "" {
		return true
	}
	p, err := env.Compile(s.When, expr.BoolResult)
	if err != nil {
		return true
	}
	ok, err := p.EvalBool(ctx, act)
	return err != nil || ok
}

// resolveAssignees 按第 5.8 节解析审批人；求值出错的项解析为空。结果去重并去掉发起人。
func (e *Engine) resolveAssignees(ctx context.Context, app string, env *expr.Env, s ApprovalStepDef, act expr.Activation, initiator uuid.UUID) ([]uuid.UUID, error) {
	seen := map[uuid.UUID]bool{}
	var out []uuid.UUID
	add := func(ids ...uuid.UUID) {
		for _, id := range ids {
			if id != uuid.Nil && id != initiator && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	evalID := func(src string) (uuid.UUID, bool) {
		p, err := env.Compile(src, expr.StringResult)
		if err != nil {
			return uuid.Nil, false
		}
		s, err := p.EvalString(ctx, act)
		if err != nil {
			return uuid.Nil, false
		}
		id, err := uuid.Parse(s)
		return id, err == nil
	}
	for _, a := range s.Assignees {
		switch {
		case a.User != "":
			if id, err := uuid.Parse(a.User); err == nil {
				add(id)
			}
		case a.Role != "":
			if e.d.Directory == nil {
				continue
			}
			ids, err := e.d.Directory.RoleMembers(ctx, app, a.Role)
			if err != nil {
				return nil, err
			}
			add(ids...)
		case a.ManagerOf != "":
			if id, ok := evalID(a.ManagerOf); ok && e.d.Directory != nil {
				m, ok, err := e.d.Directory.ManagerOf(ctx, id)
				if err != nil {
					return nil, err
				}
				if ok {
					add(m)
				}
			}
		case a.DepartmentLeaderOf != "":
			if id, ok := evalID(a.DepartmentLeaderOf); ok && e.d.Directory != nil {
				l, ok, err := e.d.Directory.DepartmentLeaderOf(ctx, id)
				if err != nil {
					return nil, err
				}
				if ok {
					add(l)
				}
			}
		case a.Field != "":
			if rec, ok := act.Self.(map[string]any); ok {
				switch v := rec[a.Field].(type) {
				case []string: // 按类型转换后的 multiuser
					for _, x := range v {
						if id, err := uuid.Parse(x); err == nil {
							add(id)
						}
					}
				case string:
					if id, err := uuid.Parse(v); err == nil {
						add(id)
					}
				case []any:
					for _, x := range v {
						if s, ok := x.(string); ok {
							if id, err := uuid.Parse(s); err == nil {
								add(id)
							}
						}
					}
				}
			}
		case a.DepartmentLeader != nil || a.Position != nil || a.RoleInDepartment != nil:
			ids, err := e.resolveOrgAssignee(ctx, app, env, a, act)
			if err != nil {
				return nil, err
			}
			add(ids...)
		case a.ManagerChain != nil || a.LeaderChain != nil:
			// 并行分支与抄送中的链式审批人不展开为子步骤：各级审批人同时作为本项的审批人
			us, err := e.resolveChain(ctx, env, a, act, initiator)
			if err != nil {
				return nil, err
			}
			for _, u := range us {
				add(u.ID)
			}
		case a.Expr != "":
			p, err := env.Compile(a.Expr, expr.StringListResult)
			if err != nil {
				continue
			}
			v, err := p.Eval(ctx, act)
			if err != nil {
				continue
			}
			if list, ok := v.([]any); ok {
				for _, x := range list {
					if s, ok := x.(string); ok {
						if id, err := uuid.Parse(s); err == nil {
							add(id)
						}
					}
				}
			}
		}
	}
	return out, nil
}

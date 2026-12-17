package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/workflow/script"
)

// OuterCallID 返回动作的外层调用 ID（第 5.9.1 节）：带幂等键时为
// hex(sha256(principal_id ":" client_id ":" capability_id ":" idempotency_key))，否则为请求 ID。
func OuterCallID(c *contract.Call) string {
	if c.IdempotencyKey == "" {
		return c.RequestID
	}
	sum := sha256.Sum256([]byte(c.Principal.UserID.String() + ":" + c.Principal.ClientID + ":" + c.CapabilityID + ":" + c.IdempotencyKey))
	return hex.EncodeToString(sum[:])
}

// innerKey 是动作内部第 seq 次调用的幂等键 hex(sha256(<外层调用 ID> ":" <序号>))。
func innerKey(outer string, seq int) string {
	sum := sha256.Sum256([]byte(outer + ":" + strconv.Itoa(seq)))
	return hex.EncodeToString(sum[:])
}

func (e *Engine) requireQuery(capability string) error {
	if e.d.Capabilities == nil {
		return contract.Errorf(contract.CodeForbidden, "无法确认 %s 是 query 能力", capability)
	}
	kind, _, ok := e.d.Capabilities.CapabilityKind(capability)
	if !ok || kind != contract.KindQuery {
		return contract.Errorf(contract.CodeForbidden, "query 动作只能调用 query 能力（%s 不是）", capability)
	}
	return nil
}

// RunAction 执行 Action 的执行体（第 5.9.1 节），作为 DSL 生成的动作能力的 handler 由 registry 调用。
// call.Args 为已校验的参数（对象级动作含 id）；内部调用以调用者身份、ChannelWorkflow 执行。
// 动作自身的幂等行（pending / done）由调用管道（第 10.7 节）处理。
func (e *Engine) RunAction(ctx context.Context, app, action string, call *contract.Call) (*contract.Result, error) {
	defs, err := e.d.Defs.Current(ctx, app)
	if err != nil {
		return nil, err
	}
	a := defs.Actions[action]
	if a == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "动作 %s 不存在", action)
	}
	var args map[string]any
	if len(call.Args) > 0 {
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效")
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	delete(args, "idempotency_key")
	outer := OuterCallID(call)
	queryOnly := a.Kind == string(contract.KindQuery)
	if a.Run.Workflow != "" {
		out, err := e.RunSync(ctx, SyncRequest{App: app, WorkflowName: a.Run.Workflow, Input: args, Caller: call.Principal,
			OuterCallID: outer, QueryOnly: queryOnly})
		if err != nil {
			return nil, err
		}
		return e.actionResult(app, a, out)
	}
	s := defs.Scripts[a.Run.Script]
	if s == nil {
		return nil, contract.Errorf(contract.CodeInternal, "脚本 %s 不存在", a.Run.Script)
	}
	p := *call.Principal
	p.Channel, p.App = contract.ChannelWorkflow, app
	user, err := e.userInfo(ctx, app, p.UserID)
	if err != nil {
		return nil, err
	}
	recID := ""
	in := args
	if a.Object != "" {
		recID, _ = args["id"].(string)
		in = make(map[string]any, len(args))
		for k, v := range args {
			if k != "id" {
				in[k] = v
			}
		}
	}
	inJSON, _ := json.Marshal(in)
	res, err := e.d.Scripts.Run(ctx, script.Request{Source: s.Source, Timeout: time.Duration(s.TimeoutMs) * time.Millisecond, Input: inJSON,
		RecordID: recID, User: scriptUserOf(user),
		Now: e.d.Now(),
		Call: func(ctx context.Context, seq int, capID string, raw json.RawMessage) (json.RawMessage, error) {
			if queryOnly {
				if err := e.requireQuery(capID); err != nil {
					return nil, err
				}
			}
			var m any
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效")
			}
			v, err := e.invokeForFlow(contract.WithChainDepth(ctx, contract.ChainDepth(ctx)+1), &p, capID, m, innerKey(outer, seq))
			if err != nil {
				return nil, err
			}
			return json.Marshal(v)
		}})
	if err != nil {
		if res != nil && len(res.Logs) > 0 {
			e.d.Logger.Info("脚本日志", "app", app, "action", action, "logs", res.Logs)
		}
		return nil, err
	}
	if len(res.Logs) > 0 {
		e.d.Logger.Debug("脚本日志", "app", app, "action", action, "logs", res.Logs)
	}
	var out any
	if len(res.Output) > 0 {
		_ = json.Unmarshal(res.Output, &out)
	}
	return e.actionResult(app, a, out)
}

// actionResult 按 Action.spec.output 校验执行体的返回值（第 5.9.1 节）：不符合时返回 internal 并记录日志。
func (e *Engine) actionResult(app string, a *ActionDef, out any) (*contract.Result, error) {
	if err := a.validateOutput(out); err != nil {
		e.d.Logger.Error("动作返回值不符合 output", "app", app, "action", a.Name, "err", err)
		return nil, contract.Errorf(contract.CodeInternal, "动作 %s 的返回值不符合声明的 output", a.Name)
	}
	return &contract.Result{Value: out}, nil
}

// validateOutput 用 JSON Schema 2020-12 校验返回值；没有 output 时不校验。编译结果缓存在定义上。
func (a *ActionDef) validateOutput(out any) error {
	if len(a.Output) == 0 || string(a.Output) == "null" {
		return nil
	}
	a.outOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(a.Output))
		if err != nil {
			a.outErr = err
			return
		}
		c := jsonschema.NewCompiler()
		c.DefaultDraft(jsonschema.Draft2020)
		if err := c.AddResource("urn:zeokeel:action-output", doc); err != nil {
			a.outErr = err
			return
		}
		a.outSchema, a.outErr = c.Compile("urn:zeokeel:action-output")
	})
	if a.outErr != nil {
		return fmt.Errorf("output 定义无效: %w", a.outErr)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return err
	}
	return a.outSchema.Validate(v)
}

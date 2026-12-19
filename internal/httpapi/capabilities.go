package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/store"
)

type annotationsView struct {
	ReadOnly    bool `json:"readOnly"`
	Destructive bool `json:"destructive"`
	Idempotent  bool `json:"idempotent"`
	OpenWorld   bool `json:"openWorld"`
}

type exampleView struct {
	Title  string          `json:"title"`
	Input  json.RawMessage `json:"input"`
	Output json.RawMessage `json:"output,omitempty"`
}

// capabilityView 是 /api/capabilities 中的一个能力。
type capabilityView struct {
	ID           string          `json:"id"`
	App          string          `json:"app"`
	Kind         contract.Kind   `json:"kind"`
	Verb         contract.Verb   `json:"verb,omitempty"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	Examples     []exampleView   `json:"examples"`
	Annotations  annotationsView `json:"annotations"`
	Risk         string          `json:"risk"`
	Confirm      string          `json:"confirm"`
	Reauth       bool            `json:"reauth"`
	Idempotent   bool            `json:"idempotent"`
	Tier         contract.Tier   `json:"tier"`
}

func viewOf(c *registry.Capability) capabilityView {
	v := capabilityView{
		ID: c.ID, App: c.App, Kind: c.Kind, Verb: c.Verb, Title: c.Title, Description: c.Description,
		InputSchema: c.InputDoc, OutputSchema: c.OutputDoc,
		Annotations: annotationsView{c.Annotations.ReadOnly, c.Annotations.Destructive, c.Annotations.Idempotent, c.Annotations.OpenWorld},
		Risk:        c.Risk.String(), Confirm: string(c.Confirm), Reauth: c.Reauth, Idempotent: c.Idempotent, Tier: c.Tier,
		Examples: make([]exampleView, 0, len(c.Examples)),
	}
	for _, e := range c.Examples {
		v.Examples = append(v.Examples, exampleView{Title: e.Title, Input: e.Input, Output: e.Output})
	}
	return v
}

// handleCapabilities：当前用户可用的能力及其 Schema（按权限裁剪）；?app=crm 过滤（规格第 10.11 节）。
func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request, p *contract.Principal) {
	reqID := registry.RequestInfoFrom(r.Context()).RequestID
	env, ce := envOfQuery(r, p)
	if ce != nil {
		s.writeError(w, ce, reqID)
		return
	}
	app := r.URL.Query().Get("app")
	if env.IsTest() {
		p.Env = contract.EnvTest
		if app != "" {
			app = store.AppRef(app, env) // 注册表中测试环境的应用引用 "<key>@test"（第 3.9 节）
		}
	}
	caps, err := s.opts.Registry.ListFor(r.Context(), p, app)
	if err != nil {
		s.writeError(w, s.internal(r.Context(), err, reqID), reqID)
		return
	}
	out := make([]capabilityView, 0, len(caps))
	for _, c := range caps {
		out = append(out, viewOf(c))
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"capabilities": out}, reqID)
}

// internal 把内部错误转成对外错误并记录；客户端已取消请求时日志处理器自动降为 DEBUG（B15）。
func (s *Server) internal(ctx context.Context, err error, reqID string) *contract.Error {
	ce := contract.AsError(err)
	if ce.Code == contract.CodeInternal {
		s.opts.Logger.ErrorContext(ctx, "列出能力失败", "error", err) // request_id 由上下文日志字段带出
		cp := *ce
		cp.TraceID = reqID
		return &cp
	}
	return ce
}

package e2e

// M4（开放 API、入站、公开表单、打印、透视 / 甘特 / 树形视图）在真实二进制上的走查（ADR-080、081、086、087、088，
// 整合 ADR-089）：个人访问令牌 Bearer 调 /api/call；入站接口 HMAC 签名校验与 call 模式建单；公开表单提交（蜜罐、
// 最短填写时间）→ 进度链接；打印能力输出带明细与大写金额的 HTML；透视 / 甘特 / 树形视图在 manifest 中下发。

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const m4wDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: m4w, title: 集成走查}
spec:
  timezone: Asia/Shanghai
  mcp: {stage: write}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: order, title: 订单}
spec:
  titleField: title
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 订单标题, maxLength: 200}
      contact: {type: string, title: 联系人}
      total: {type: string, title: 合计, readOnly: true, x-zeokeel-type: money, x-zeokeel-precision: 18, x-zeokeel-scale: 2,
        x-zeokeel-rollup: {relation: lines, aggregate: sum, field: amount}}
  relations:
    lines: {object: order_line, field: order, title: 明细, composition: true, maxItems: 50}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: order_line, title: 订单明细}
spec:
  titleField: item
  schema:
    type: object
    required: [order, item, amount]
    properties:
      order: {type: string, format: uuid, title: 订单, x-zeokeel-ref: {object: order, onDelete: cascade}}
      item: {type: string, title: 品名}
      amount: {type: string, title: 金额, x-zeokeel-type: money, x-zeokeel-precision: 18, x-zeokeel-scale: 2}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: task, title: 任务}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称}
      kind: {type: string, title: 类型, oneOf: [{const: dev, title: 开发}, {const: ops, title: 运维}]}
      start_on: {type: string, format: date, title: 开始}
      end_on: {type: string, format: date, title: 结束}
      hours: {type: integer, title: 工时}
      parent: {type: string, format: uuid, title: 上级任务, x-zeokeel-ref: {object: task}}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: task_pivot, title: 工时透视}
spec:
  object: task
  type: pivot
  pivot:
    rows: [kind]
    metrics:
      - {fn: sum, field: hours, as: hours}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: task_gantt, title: 任务甘特图}
spec:
  object: task
  type: gantt
  gantt: {startField: start_on, endField: end_on, titleField: name, parentField: parent, scale: day}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: task_tree, title: 任务树}
spec:
  object: task
  type: tree
  tree: {parentField: parent, titleField: name, columns: [kind, hours]}
---
apiVersion: paas.example.com/v1
kind: PrintTemplate
metadata: {name: order_print, title: 订单打印}
spec:
  object: order
  lines: [lines]
  body: |
    <h1>{{.record.title}}</h1>
    <table>{{range $i, $l := .lines.lines}}<tr><td>{{seq $i}}</td><td>{{$l.item}}</td><td>{{money $l.amount}}</td></tr>{{end}}</table>
    <p>合计：{{money .record.total}}（{{rmb .record.total}}）</p>
---
apiVersion: paas.example.com/v1
kind: Inbound
metadata: {name: erp_order, title: ERP 订单}
spec:
  auth: {type: hmac, secretRef: erp_hook, header: X-Signature, prefix: "sha256="}
  accept: json
  runAs: system
  call:
    capability: m4w.order.create
    args: "{'title': request.body.title, 'contact': request.body.contact}"
  response: {body: "{'orderId': result.id}"}
---
apiVersion: paas.example.com/v1
kind: PublicForm
metadata: {name: order_request, title: 在线下单}
spec:
  object: order
  fields: [title, contact]
  runAs: system
  antiSpam: {proofOfWork: 0, honeypot: true, minSeconds: 1, perIpPerHour: 20, perDay: 100}
  success: 已收到订单 {title}
  status: {fields: [title, contact], days: 7}
`

// m4Post 发送不带会话的请求（入站、公开表单、Bearer），返回状态码、响应头与解码后的正文。
func (e *env) m4Post(method, path string, body []byte, hdr map[string]string) (int, http.Header, map[string]any) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.base+path, bytes.NewReader(body))
	require.NoError(e.t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		out["_raw"] = string(raw)
	}
	return resp.StatusCode, resp.Header, out
}

func TestV2M4IntegrationWalkthrough(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.createApp(e.admin, "m4w", "集成走查", m4wDSL)
	// 等发布后的能力进入注册表快照：迁移完成事件与快照加载是异步的，避免首调用撞上旧快照 404。
	e.waitCapability(e.admin, "m4w.order.create", map[string]any{})

	t.Run("个人访问令牌 Bearer 调 /api/call", func(t *testing.T) {
		e := e.forT(t)
		// 按人授权只收紧（ADR-198）：API 同属外部通道，无匹配 grant 时按应用 stage。
		tok := e.callOK(e.admin, "platform.token.create", map[string]any{"name": "走查", "scopes": []string{"app:m4w:write"}, "expiresInDays": 1})
		token, _ := tok["token"].(string)
		require.True(t, strings.HasPrefix(token, "zkp_"), "%v", tok)
		bearer := map[string]string{"Authorization": "Bearer " + token}
		code, _, out := e.m4Post("POST", "/api/call/m4w.order.create", []byte(`{"title":"令牌创建的订单"}`), bearer)
		require.Equal(t, http.StatusOK, code, "%v", out)
		code, _, out = e.m4Post("POST", "/api/call/m4w.order.query", []byte(`{"fields":["title"]}`), bearer)
		require.Equal(t, http.StatusOK, code, "%v", out)
		assert.Contains(t, mustJSON(out), "令牌创建的订单")
		// scope 之外（平台能力）被拒；错误令牌 401 带 WWW-Authenticate
		code, _, _ = e.m4Post("POST", "/api/call/platform.user.list", []byte(`{}`), bearer)
		assert.Equal(t, http.StatusForbidden, code)
		code, hdr, _ := e.m4Post("POST", "/api/call/m4w.order.query", []byte(`{}`), map[string]string{"Authorization": "Bearer " + token + "x"})
		assert.Equal(t, http.StatusUnauthorized, code)
		assert.Contains(t, hdr.Get("WWW-Authenticate"), "Bearer")
	})

	t.Run("入站接口：HMAC 签名校验与 call 模式建单", func(t *testing.T) {
		e := e.forT(t)
		secret := "erp-hook-secret-for-e2e"
		e.confirm(e.admin, "m4w.secret.set", map[string]any{"name": "erp_hook", "purpose": "inbound", "value": secret})
		body := []byte(`{"title":"ERP 推送的订单","contact":"王五"}`)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		code, _, out := e.m4Post("POST", "/hooks/m4w/erp_order", body, map[string]string{"X-Signature": "sha256=00" + sig[9:]})
		assert.Equal(t, http.StatusUnauthorized, code, "签名错误：%v", out)
		code, _, out = e.m4Post("POST", "/hooks/m4w/erp_order", body, map[string]string{"X-Signature": sig})
		require.Equal(t, http.StatusOK, code, "%v", out)
		id, _ := out["orderId"].(string)
		require.NotEmpty(t, id, "%v", out)
		rec := e.callOK(e.admin, "m4w.order.get", map[string]any{"id": id})
		assert.Equal(t, "ERP 推送的订单", rec["title"])
		assert.Equal(t, "王五", rec["contact"])
		logs := e.callOK(e.admin, "m4w.inbound.logs", map[string]any{})
		assert.Contains(t, mustJSON(logs), "erp_order")
	})

	t.Run("公开表单：蜜罐、最短填写时间、提交后进度链接", func(t *testing.T) {
		e := e.forT(t)
		code, _, info := e.m4Post("GET", "/api/public/forms/m4w/order_request", nil, nil)
		require.Equal(t, http.StatusOK, code, "%v", info)
		ft, _ := info["formToken"].(string)
		require.NotEmpty(t, ft, "%v", info)
		submit := func(extra map[string]any) (int, map[string]any) {
			in := map[string]any{"formToken": ft, "values": map[string]any{"title": "访客下单", "contact": "赵六"}}
			for k, v := range extra {
				in[k] = v
			}
			b, _ := json.Marshal(in)
			code, _, out := e.m4Post("POST", "/api/public/forms/m4w/order_request", b, nil)
			return code, out
		}
		code, out := submit(nil)
		assert.Equal(t, http.StatusUnprocessableEntity, code, "填写太快：%v", out)
		assert.Contains(t, mustJSON(out), "太快")
		time.Sleep(1100 * time.Millisecond)
		code, out = submit(map[string]any{"website": "http://spam.example"})
		assert.Equal(t, http.StatusUnprocessableEntity, code, "蜜罐：%v", out)
		code, out = submit(nil)
		require.Equal(t, http.StatusOK, code, "%v", out)
		assert.Equal(t, "已收到订单 访客下单", out["message"])
		st, _ := out["statusToken"].(string)
		require.NotEmpty(t, st, "%v", out)
		code, _, status := e.m4Post("GET", "/api/public/status/"+st, nil, nil)
		require.Equal(t, http.StatusOK, code, "%v", status)
		assert.Contains(t, mustJSON(status), "访客下单")
		assert.Contains(t, mustJSON(status), "赵六")
		// 页面入口由移动端产物提供
		resp := e.page("", "/p/m4w/order_request", mobileUA)
		resp.Body.Close()
		if resp.StatusCode == http.StatusServiceUnavailable {
			t.Skip("前端未构建；运行 cmake --build build --target web-build 后重试")
		}
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	})

	t.Run("打印：HTML 含明细与大写金额", func(t *testing.T) {
		e := e.forT(t)
		o := e.callOK(e.admin, "m4w.order.create", map[string]any{"title": "打印测试订单", "lines": []any{
			map[string]any{"item": "笔记本电脑", "amount": "5999.00"},
			map[string]any{"item": "显示器", "amount": "1200.50"},
		}})
		id, _ := o["id"].(string)
		out := e.callOK(e.admin, "m4w.order.print", map[string]any{"template": "order_print", "ids": []string{id}, "format": "html"})
		html, _ := out["html"].(string)
		require.NotEmpty(t, html, "%v", out)
		for _, s := range []string{"打印测试订单", "笔记本电脑", "显示器", "7,199.50", "柒仟壹佰玖拾玖元伍角"} {
			assert.Contains(t, html, s)
		}
		assert.NotContains(t, html, "<script")
		// 未配置 PDF 转换服务：可重试的 unavailable（界面提示改用浏览器打印）
		code, res := e.call(e.admin, "m4w.order.print", map[string]any{"template": "order_print", "ids": []string{id}, "format": "pdf"})
		assert.Equal(t, http.StatusServiceUnavailable, code, "%v", res)
		assert.Equal(t, true, res["retryable"])
	})

	t.Run("透视、甘特、树形视图与打印模板在 manifest 中下发", func(t *testing.T) {
		e := e.forT(t)
		man := e.mustCall(e.admin, "m4w.ui.manifest", map[string]any{})
		views, _ := man["views"].(map[string]any)
		for name, typ := range map[string]string{"task_pivot": "pivot", "task_gantt": "gantt", "task_tree": "tree"} {
			v, _ := views[name].(map[string]any)
			require.NotNil(t, v, "manifest 缺少视图 %s：%v", name, views)
			spec, _ := v["spec"].(map[string]any)
			assert.Equal(t, typ, spec["type"], name)
			assert.NotNil(t, spec[typ], "%s 的 %s 配置", name, typ)
		}
		pts, _ := man["printTemplates"].(map[string]any)
		assert.Contains(t, pts, "order_print")
	})
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

package e2e

// M3 验收（第 18 章）：内置 OA 模板可用（请假审批、记录锁、撤回、审批结果通知与事件触发的流程）；
// Agent 通过 MCP 修改应用结构（新增对象、流程、审批型动作、Webhook），用户确认后生效、不停机；
// 定时流程、Webhook 投递与审批通过后执行原能力（registry.InvokeApproved）。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// pendingTasks 返回用户在应用中的待办审批任务。
func (e *env) pendingTasks(sid, app string) []map[string]any {
	e.t.Helper()
	return items(e.t, e.callOK(sid, app+".approval.list_tasks", map[string]any{}))
}

// notificationTitles 返回用户的站内通知标题。
func (e *env) notificationTitles(sid string) []string {
	e.t.Helper()
	return names(items(e.t, e.callOK(sid, "platform.notification.list", map[string]any{})), "title")
}

// putAppSecret 写入应用密钥（app_<key>_sys.secret，dek_platform_secrets 加密，第 4.6.2 节）。
// <app>.secret.set 尚未实现，测试以平台的 KEK 直接加密写入（等同管理员在界面设置）。
func (e *env) putAppSecret(app, name string, value []byte) {
	e.t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.super)
	require.NoError(e.t, err)
	defer conn.Close(ctx)
	ring, err := crypto.LoadKEKRing([]crypto.KEKFile{{Version: 1, File: filepath.Join(e.dir, "kek")}})
	require.NoError(e.t, err)
	keys, err := store.ListDataKeys(ctx, conn)
	require.NoError(e.t, err)
	kr := crypto.NewKeyring()
	for _, k := range keys {
		dek, err := ring.OpenDataKey(crypto.DataKeyRecord{ID: k.ID, Purpose: k.Purpose, Ciphertext: k.Ciphertext, KEKVersion: k.KEKVersion})
		require.NoError(e.t, err)
		require.NoError(e.t, kr.Add(k.ID, dek))
	}
	ct, err := kr.Encrypt("dek_platform_secrets", value)
	require.NoError(e.t, err)
	_, err = conn.Exec(ctx, `INSERT INTO app_`+app+`_sys.secret (name, purpose, ciphertext, created_by, created_at, updated_at)
		VALUES ($1, 'webhook', $2, $3, now(), now())`, name, ct, store.SystemUserID)
	require.NoError(e.t, err)
}

// finDSL 是 Agent 经 MCP 为应用 fin 发布的结构：回款对象（状态机）、记录新建触发的流程、每分钟的定时流程、
// 审批型应用级动作（脚本执行体）与 Webhook。
const finDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: fin, id: APPID, title: 财务}
spec:
  timezone: Asia/Shanghai
  mcp: {stage: write}
  webhooks:
    - name: erp
      url: HOOKURL
      events: [com.example.paas.record.created]
      secretRef: erp_key
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: payment, title: 回款}
spec:
  titleField: title
  search: {fields: [title, receipt]}
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 摘要}
      receipt:
        type: string
        format: uuid
        title: 回单
        x-zeokeel-type: file
        x-zeokeel-file: {accept: [text/plain]}
      amount: {type: string, title: 金额, x-zeokeel-type: money}
      note: {type: string, title: 备注}
      status:
        type: string
        title: 状态
        oneOf:
          - {const: pending, title: 待确认}
          - {const: confirmed, title: 已确认}
  stateMachine:
    field: status
    initial: pending
    transitions:
      - {name: confirm, title: 确认到账, from: [pending], to: confirmed}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: tick, title: 定时记录}
spec:
  titleField: label
  schema:
    type: object
    required: [label]
    properties:
      label: {type: string, title: 标签}
---
apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: auto_note, title: 回款自动备注}
spec:
  document: {dsl: '1.1.0', namespace: fin, name: auto-note, version: '1.0.0'}
  evaluate: {language: cel}
  schedule:
    on:
      one:
        with:
          type: com.example.paas.record.created
          subject: fin/payment
  do:
    - note:
        call: zeokeel:1.0.0@default
        with:
          capability: fin.payment.update
          args:
            id: ${ event.data.record.id }
            row_version: ${ event.data.record.row_version }
            note: 流程已处理
---
apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: every_minute, title: 每分钟}
spec:
  document: {dsl: '1.1.0', namespace: fin, name: every-minute, version: '1.0.0'}
  evaluate: {language: cel}
  schedule:
    cron: '* * * * *'
  do:
    - add:
        call: zeokeel:1.0.0@default
        with:
          capability: fin.tick.create
          args: {label: 定时}
---
apiVersion: paas.example.com/v1
kind: Script
metadata: {name: close_script, title: 月结脚本}
spec:
  language: javascript
  source: |
    async function main(ctx, input) {
      await ctx.call("fin.tick.create", {label: "月结 " + input.month});
      return {done: true};
    }
---
apiVersion: paas.example.com/v1
kind: Action
metadata: {name: close_month, title: 月结, description: 执行月结（需要应用管理员审批）}
spec:
  kind: mutation
  confirm: approval
  input:
    type: object
    required: [month]
    properties:
      month: {type: string, title: 月份, maxLength: 7}
  output:
    type: object
    properties:
      done: {type: boolean}
  run: {script: close_script}
`

func TestM3Acceptance(t *testing.T) {
	// httptest 伪造的 Webhook 接收端在回环地址上：出站请求默认允许内网地址，不需要白名单（第 16.6 节、ADR-027）。
	e := setup(t)
	ctx := context.Background()
	t.Cleanup(func() {
		if t.Failed() {
			e.dumpQueues(ctx)
		}
	})
	admin := e.login("admin", adminPass)
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}
	// 通知渠道（企业微信机器人，平台设置 notify.channels）：审批待办与流程 notify 动作都推送到渠道。
	var chMu sync.Mutex
	var chBodies []string
	robot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		chMu.Lock()
		chBodies = append(chBodies, string(b))
		chMu.Unlock()
		_, _ = w.Write([]byte(`{"errcode":0}`))
	}))
	defer robot.Close()
	e.confirm(admin, "platform.settings.update", map[string]any{"key": "notify.channels",
		"value": []any{map[string]any{"name": "e2e", "type": "wecom", "url": robot.URL + "/cgi-bin/webhook/send?key=k"}}})
	channelGot := func(prefix string) bool {
		chMu.Lock()
		defer chMu.Unlock()
		for _, b := range chBodies {
			if strings.Contains(b, prefix) {
				return true
			}
		}
		return false
	}

	t.Run("OA 请假审批", func(t *testing.T) {
		boss := e.createUser(admin, "boss", "部门经理", salesPass, "")
		emp := e.createUser(admin, "emp", "员工", salesPass, boss)
		hr := e.createUser(admin, "hr1", "人事", salesPass, "")
		e.createFromTemplate(admin, "oa", "办公", "oa", "oa.leave_request.query")
		e.bindRole(admin, "oa", "employee", emp)
		e.bindRole(admin, "oa", "manager", boss)
		e.bindRole(admin, "oa", "hr", hr)
		sidE, sidB, sidH := e.login("emp", salesPass), e.login("boss", salesPass), e.login("hr1", salesPass)

		var leave map[string]any
		e.eventually(10*time.Second, "员工获得角色", func() bool {
			code, out := e.call(sidE, "oa.leave_request.create", map[string]any{"leave_type": "annual", "start_date": "2027-03-01",
				"end_date": "2027-03-02", "days": "2", "reason": "探亲", "handover_to": hr})
			leave = out
			return code == 200
		})
		leave = e.fetch(sidE, "oa", "leave_request", leave)
		assert.Equal(t, "draft", leave["status"])
		assert.True(t, strings.HasPrefix(leave["code"].(string), "LV-"), "%v", leave["code"])

		// 提交：创建审批实例，记录被锁定，状态仍为草稿。
		sub := e.callOK(sidE, "oa.leave_request.submit", map[string]any{"id": leave["id"], "row_version": rv(leave)})
		t.Logf("submit 结果：%v", sub)
		cur := e.callOK(sidE, "oa.leave_request.get", map[string]any{"id": leave["id"]})
		assert.Equal(t, "draft", cur["status"], "审批通过前不流转")
		code, out := e.call(sidE, "oa.leave_request.update", map[string]any{"id": leave["id"], "row_version": rv(cur), "reason": "改"})
		assert.NotEqual(t, 200, code, "审批中记录锁定：%v", out)

		// 直属上级在审批中心看到待办并同意。
		var tasks []map[string]any
		e.eventually(10*time.Second, "经理收到待办", func() bool {
			tasks = e.pendingTasks(sidB, "oa")
			return len(tasks) == 1
		})
		e.callOK(sidB, "oa.approval.decide", map[string]any{"taskId": tasks[0]["taskId"], "decision": "approve", "comment": "同意"})

		// 审批通过后执行流转（approval.execute），状态变为已批准。
		e.eventually(30*time.Second, "流转已执行", func() bool {
			return e.callOK(sidE, "oa.leave_request.get", map[string]any{"id": leave["id"]})["status"] == "approved"
		})
		inst := items(t, e.callOK(sidE, "oa.approval.list_instances", map[string]any{}))
		require.Len(t, inst, 1)
		assert.Equal(t, "approved", inst[0]["status"])

		// 事件触发的流程：审批结果通知申请人；请假批准抄送交接人与人事（platform.notification.send）。
		e.eventually(30*time.Second, "申请人收到审批结果通知", func() bool {
			return contains(e.notificationTitles(sidE), "你的申请已审批通过")
		})
		e.eventually(30*time.Second, "人事收到抄送", func() bool {
			for _, s := range e.notificationTitles(sidH) {
				if strings.HasPrefix(s, "请假已批准") {
					return true
				}
			}
			return false
		})
		// 审批人收到待办通知（站内）。
		assert.NotEmpty(t, e.notificationTitles(sidB))
		// 同样推送到通知渠道：审批待办（notify.deliver）与流程的 platform.notification.send。
		e.eventually(30*time.Second, "渠道收到待审批推送", func() bool { return channelGot("待审批") })
		e.eventually(30*time.Second, "渠道收到流程通知推送", func() bool { return channelGot("请假已批准") })

		// 撤回：第二张请假单提交后在审批前撤回，记录解锁、仍为草稿。
		l2 := e.callOK(sidE, "oa.leave_request.create", map[string]any{"leave_type": "personal", "start_date": "2027-04-01",
			"end_date": "2027-04-01", "days": "1", "reason": "办事"})
		e.callOK(sidE, "oa.leave_request.submit", map[string]any{"id": l2["id"], "row_version": rv(l2)})
		var running []map[string]any
		e.eventually(10*time.Second, "第二个审批实例", func() bool {
			running = items(t, e.callOK(sidE, "oa.approval.list_instances", map[string]any{"status": "running"}))
			return len(running) == 1
		})
		e.callOK(sidE, "oa.approval.withdraw", map[string]any{"id": running[0]["id"]})
		cur = e.callOK(sidE, "oa.leave_request.get", map[string]any{"id": l2["id"]})
		assert.Equal(t, "draft", cur["status"])
		e.callOK(sidE, "oa.leave_request.update", map[string]any{"id": l2["id"], "row_version": rv(cur), "reason": "撤回后修改"})

		// 驳回：经理拒绝第三张，实例 rejected，记录保持草稿。
		l3 := e.callOK(sidE, "oa.leave_request.create", map[string]any{"leave_type": "personal", "start_date": "2027-05-01",
			"end_date": "2027-05-01", "days": "1", "reason": "私事"})
		e.callOK(sidE, "oa.leave_request.submit", map[string]any{"id": l3["id"], "row_version": rv(l3)})
		e.eventually(10*time.Second, "经理收到第二个待办", func() bool {
			tasks = e.pendingTasks(sidB, "oa")
			return len(tasks) == 1
		})
		e.callOK(sidB, "oa.approval.decide", map[string]any{"taskId": tasks[0]["taskId"], "decision": "reject", "comment": "不同意"})
		e.eventually(30*time.Second, "申请人收到驳回通知", func() bool {
			return contains(e.notificationTitles(sidE), "你的申请被驳回")
		})
		assert.Equal(t, "draft", e.callOK(sidE, "oa.leave_request.get", map[string]any{"id": l3["id"]})["status"])
	})

	t.Run("Agent 经 MCP 修改应用结构；流程、定时、Webhook 与审批型动作", func(t *testing.T) {
		// Webhook 接收端：记录请求并校验签名头。
		var mu sync.Mutex
		var hooks []http.Header
		var bodies []string
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			hooks, bodies = append(hooks, r.Header.Clone()), append(bodies, string(b))
			mu.Unlock()
			w.WriteHeader(204)
		}))
		defer hook.Close()

		e.confirm(admin, "platform.app.create", map[string]any{"key": "fin", "name": "财务"})
		e.eventually(60*time.Second, "应用 fin 变为 active", func() bool {
			_, out := e.call(admin, "platform.app.get", map[string]any{"key": "fin"})
			return out["status"] == "active"
		})
		e.waitCapability(admin, "fin.dsl.get", map[string]any{})
		e.putAppSecret("fin", "erp_key", []byte("webhook-secret"))
		// 应用管理员在界面上开放 MCP 写入（新应用默认的接入阶段不允许写入）。
		e.republish(admin, "fin", func(src string) string {
			return strings.Replace(src, "  timezone: Asia/Shanghai\n", "  timezone: Asia/Shanghai\n  mcp: {stage: write}\n", 1)
		})
		appID := ""
		for _, r := range e.callOK(admin, "fin.dsl.get", map[string]any{})["content"].(map[string]any)["resources"].([]any) {
			r := r.(map[string]any)
			if r["kind"] == "Application" {
				appID = r["metadata"].(map[string]any)["id"].(string)
			}
		}
		src := strings.NewReplacer("APPID", appID, "HOOKURL", hook.URL+"/hook").Replace(finDSL)

		// Agent（应用管理员授权的 MCP 客户端）保存草稿并发布：发布需要用户在确认页确认。
		e.sql(`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at)
			VALUES ($1, 'registered', 'E2E Agent', $2, 'active', now()) ON CONFLICT DO NOTHING`, clientID, []string{redirectURI})
		resource := e.base + "/mcp/apps/fin"
		token := e.oauthToken(admin, resource, "app:fin:read app:fin:write app:fin:admin")
		s := e.mcpSession(ctx, resource, token)
		invoke := func(name string, args map[string]any) *mcp.CallToolResult {
			t.Helper()
			r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_invoke", Arguments: map[string]any{"name": name, "arguments": args}})
			require.NoError(t, err)
			return r
		}
		saved := structured(t, invoke("dsl_draft_save", map[string]any{"source": src}))
		require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
		r := invoke("dsl_publish", map[string]any{"contentHash": saved["contentHash"]})
		require.True(t, r.IsError, "发布需要确认")
		text := r.Content[0].(*mcp.TextContent).Text
		var pending map[string]any
		require.NoError(t, json.Unmarshal([]byte(text[:strings.LastIndex(text, "}")+1]), &pending), text)
		require.Equal(t, "confirmation_required", pending["code"], text)
		res := e.callOK(admin, "platform.confirmation.decide", map[string]any{"id": pending["confirmationId"], "decision": "approve"})
		require.Equal(t, "executed", res["status"], "%v", res)
		migs := items(t, e.callOK(admin, "fin.migration.list", map[string]any{"limit": 1}))
		require.Len(t, migs, 1)
		e.eventually(90*time.Second, "迁移完成", func() bool {
			_, m := e.call(admin, "fin.migration.get", map[string]any{"id": migs[0]["id"]})
			require.NotContains(t, []any{"failed", "aborted"}, m["status"], "%v", m)
			return m["status"] == "completed"
		})
		e.waitCapability(admin, "fin.payment.query", map[string]any{})
		e.waitCapability(admin, "fin.tick.query", map[string]any{})

		// 事件触发流程：新建回款后流程以 update 写入备注；Webhook 收到 record.created（带签名）。
		p := e.fetch(admin, "fin", "payment", e.callOK(admin, "fin.payment.create", map[string]any{"title": "一月回款", "amount": "1000.00"}))
		// 全文检索：search.index 订阅者异步建立索引（第 13.2.2 节）。
		e.eventually(30*time.Second, "检索到新回款", func() bool {
			code, out := e.call(admin, "fin.search", map[string]any{"query": "一月回款"})
			res, _ := out["results"].([]any)
			return code == 200 && len(res) == 1
		})
		assert.Equal(t, "pending", p["status"])
		e.eventually(30*time.Second, "流程已处理", func() bool {
			return e.callOK(admin, "fin.payment.get", map[string]any{"id": p["id"]})["note"] == "流程已处理"
		})
		flows := items(t, e.callOK(admin, "fin.flow.list", map[string]any{"workflow": "auto_note"}))
		require.NotEmpty(t, flows)
		assert.Equal(t, "completed", flows[0]["status"], "%v", flows[0])
		e.eventually(30*time.Second, "Webhook 已投递", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(hooks) > 0
		})
		mu.Lock()
		assert.Contains(t, hooks[0].Get("X-ZeoKeel-Signature"), "v1=")
		assert.Contains(t, bodies[0], "record.created")
		mu.Unlock()
		// 附件文本提取（第 13.1.6 节）：上传后入队提取任务，结果可经 extract_text 读取并进入检索（file: 行）。
		receipt := "银行回单流水号玖捌柒"
		up := e.callOK(admin, "fin.file.upload", map[string]any{"object": "payment", "field": "receipt", "name": "回单.txt",
			"size": len(receipt), "mime": "text/plain", "contentBase64": base64.StdEncoding.EncodeToString([]byte(receipt))})
		e.callOK(admin, "fin.payment.create", map[string]any{"title": "二月回款", "amount": "1.00", "receipt": up["fileId"]})
		e.eventually(30*time.Second, "附件文本已提取", func() bool {
			out := e.callOK(admin, "fin.file.extract_text", map[string]any{"fileId": up["fileId"]})
			return out["status"] == "done" && out["text"] == receipt
		})
		e.eventually(30*time.Second, "按附件文本检索到回款", func() bool {
			code, out := e.call(admin, "fin.search", map[string]any{"query": receipt})
			res, _ := out["results"].([]any)
			return code == 200 && len(res) == 1
		})

		// 审批型动作：调用返回 pending_approval；应用管理员（任一人）审批通过后以发起人身份执行脚本。
		// 发起人不能审批自己的申请：另设一名应用管理员。
		finAdm := e.createUser(admin, "finadm", "财务管理员", salesPass, "")
		e.bindRole(admin, "fin", "admin", finAdm)
		sidF := e.login("finadm", salesPass)
		out := e.callOK(admin, "fin.close_month", map[string]any{"month": "2027-01"})
		assert.Equal(t, "pending_approval", out["status"], "%v", out)
		var tasks []map[string]any
		e.eventually(10*time.Second, "管理员收到审批待办", func() bool {
			code, out := e.call(sidF, "fin.approval.list_tasks", map[string]any{})
			if code != 200 {
				return false
			}
			tasks = items(t, out)
			return len(tasks) == 1
		})
		e.callOK(sidF, "fin.approval.decide", map[string]any{"taskId": tasks[0]["taskId"], "decision": "approve"})
		e.eventually(30*time.Second, "审批通过后执行动作", func() bool {
			got := names(items(t, e.callOK(admin, "fin.tick.query", map[string]any{"limit": 50})), "label")
			return contains(got, "月结 2027-01")
		})

		// 定时流程（cron 每分钟）：调度器入队并执行。
		e.eventually(150*time.Second, "定时流程已执行", func() bool {
			got := names(items(t, e.callOK(admin, "fin.tick.query", map[string]any{"limit": 50})), "label")
			return contains(got, "定时")
		})
	})
}

// dumpQueues 在失败时输出任务队列与 outbox 的状态（排查用）。
func (e *env) dumpQueues(ctx context.Context) {
	conn, err := pgx.Connect(ctx, e.super)
	if err != nil {
		return
	}
	defer conn.Close(ctx)
	dump := func(q string) {
		rows, err := conn.Query(ctx, q)
		if err != nil {
			e.t.Logf("%s: %v", q, err)
			return
		}
		for rows.Next() {
			v, _ := rows.Values()
			e.t.Logf("%v", v)
		}
	}
	dump(`SELECT kind, queue, status, attempts, left(coalesce(last_error, ''), 300) FROM platform.job ORDER BY created_at`)
	for _, app := range []string{"oa", "fin"} {
		dump(`SELECT event->>'type', event->>'subject', dispatched_at IS NOT NULL FROM app_` + app + `_sys.outbox ORDER BY created_at`)
		dump(`SELECT id, status, current_step, finished_at, executed_at FROM app_` + app + `_sys.approval_instance`)
		dump(`SELECT * FROM app_` + app + `_sys.approval_task`)
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

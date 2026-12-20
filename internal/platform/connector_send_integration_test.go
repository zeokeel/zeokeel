package platform

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 对外发送闸门 connector_send（第 23.5.4 节，ADR-405～408）：用假 CLI（testdata/fakecli）走预演、名称反查、批量确认、
// 按冻结 argv 执行、会话内免确认、篡改复核、重试失败的、微信确认与过期。

type modelStep = func(context.Context, AgentModelRequest) (*AgentModelResponse, error)

func sendStep(id, input string) modelStep {
	return func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
		return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock(id, AgentToolConnectorSend, input)), nil
	}
}

func larkSendItem(target, text string) map[string]any {
	flag := "--user-id"
	if strings.HasPrefix(target, "oc_") {
		flag = "--chat-id"
	}
	return map[string]any{"argv": []string{"im", "+messages-send", flag, target, "--text", text}, "note": "通知改期"}
}

func sendInput(t *testing.T, connector string, items ...map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"connector": connector, "items": items})
	require.NoError(t, err)
	return string(b)
}

func newGateFixture(t *testing.T) *cliConnFixture {
	t.Helper()
	f := newCLIConnFixture(t)
	f.e.svc.EnableConnectorSend()
	return f
}

// commands 返回在宿主上执行过、包含 sub 的命令；dry 区分预演与真正执行。
func (f *cliConnFixture) commands(sub string, dry bool) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.hostEx {
		if strings.Contains(c, sub) && strings.Contains(c, " --dry-run") == dry {
			out = append(out, c)
		}
	}
	return out
}

// continueTask 让回灌后的任务继续跑（与调度器认领一致）。
func continueTask(t *testing.T, e *testEnv, id uuid.UUID) *Task {
	t.Helper()
	cur := waitTaskState(t, e, id, TaskRunning)
	require.Equal(t, TaskRunning, cur.State)
	lease := e.svc.d.Now().Add(2 * time.Minute)
	_, _ = e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: id, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease})
	res, err := e.svc.RunTask(context.Background(), id)
	require.NoError(t, err)
	return res.Task
}

func batchViewOf(t *testing.T, e *testEnv, user uuid.UUID, id string) (map[string]any, map[string]any) {
	t.Helper()
	v := e.mustInvoke(t, principal(user), "platform.confirmation.view", map[string]any{"id": id})
	return v, v["batch"].(map[string]any)
}

func batchTargets(b map[string]any) []string {
	var out []string
	for _, it := range b["items"].([]any) {
		out = append(out, it.(map[string]any)["target"].(string))
	}
	return out
}

func lastResultText(t *testing.T, m *agentFakeModel, callID string) (string, bool) {
	t.Helper()
	return connToolResultText(t, m.request(t, len(m.requests)-1), callID)
}

// ---- 飞书批量：预演、反查名称、一张确认卡、确认后按冻结 argv 执行、逐项结果回给助理、审计与使用记录 ----

func TestConnectorSendLarkBatch(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	ctx := context.Background()
	same := "各位好，周五 15:00 的评审会改到周六上午。"
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "lark", larkSendItem("ou_1", same), larkSendItem("ou_2", same), larkSendItem("oc_1", "评审群的各位："+same))),
		textStep("已经通知了 3 个对象"),
	}}
	task := connTask(t, f, model)
	user := task.UserID
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskWaitingApproval, res.Task.State)
	require.Equal(t, WaitingConfirmation, res.Task.WaitingFor.Type)
	id := res.Task.WaitingFor.ID

	// 工具与提示：有闸门时下发 connector_send，并教助理整批提交
	req0 := model.request(t, 0)
	assert.Contains(t, req0.System, "合成一次 connector_send")
	assert.Contains(t, req0.System, "不要逐条提交")
	var def *AgentToolDef
	for i := range req0.Tools {
		if req0.Tools[i].Name == AgentToolConnectorSend {
			def = &req0.Tools[i]
		}
	}
	require.NotNil(t, def)
	assert.Contains(t, def.Description, "不要逐条提交")

	// 预演 3 次（都带 --dry-run），查了 2 个人 1 个群；确认前没有真正发出任何一条
	assert.Len(t, f.commands("im +messages-send", true), 3)
	assert.Len(t, f.commands("contact +get-user", false), 2)
	assert.Len(t, f.commands("im chats get", false), 1)
	assert.Empty(t, f.commands("im +messages-send", false))

	// 对话里：这一步在等员工确认（前端据此显示确认卡）
	r := connToolResults(t, e, task.ID)["s1"]
	assert.Equal(t, "confirmation", r["pending"])
	assert.Equal(t, id, r["confirmationId"])
	assert.Equal(t, "通过飞书发送", connToolStarted(t, e, task.ID)["s1"])

	// 确认卡：标题、名单换成姓名与群名、正文与差异、身份；不暴露 ID 与命令
	v, b := batchViewOf(t, e, user, id)
	assert.Equal(t, "通过飞书发送 3 条消息", v["title"])
	assert.Equal(t, []string{"张三", "李四", "产品评审群"}, batchTargets(b))
	assert.Equal(t, same, b["mainContent"])
	assert.Equal(t, float64(1), b["differCount"])
	assert.Equal(t, "以你本人的名义发送", b["identity"])
	assert.Equal(t, "发送", b["action"])
	assert.Equal(t, true, b["ruleAvailable"])
	assert.Nil(t, b["note"], "飞书没有不能撤回的提示")
	vb, _ := json.Marshal(v)
	assert.NotContains(t, string(vb), "ou_1")
	assert.NotContains(t, string(vb), "+messages-send")

	// 待我处理里是同一张卡（业务化标题）
	pend := e.mustInvoke(t, principal(user), "platform.me.pending", nil)
	pb, _ := json.Marshal(pend)
	assert.Contains(t, string(pb), "通过飞书发送 3 条消息")

	// 员工确认一次 → 逐条按冻结的 argv 执行
	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
	st := waitBatchDone(t, e, uuid.MustParse(id))
	require.Equal(t, ConfirmationExecuted, st.Status)
	assert.Equal(t, 3, st.Succeeded)
	sent := f.commands("im +messages-send", false)
	require.Len(t, sent, 3)
	assert.True(t, strings.HasSuffix(sent[0], "im +messages-send --user-id ou_1 --text "+same), sent[0])

	// 结果回给助理：成功 3 条
	final := continueTask(t, e, task.ID)
	assert.Equal(t, TaskDone, final.State)
	txt, isErr := lastResultText(t, model, "s1")
	assert.False(t, isErr)
	assert.Contains(t, txt, `"succeeded":3`)

	// 审计：每条实际发出的对外动作一条，带连接器、目标、确认来源、结果；不含正文
	n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND user_id = $1
AND args->>'via' = 'ui' AND args->'detail'->>'connector' = 'lark' AND args->>'status' = 'done'`, user)
	assert.Equal(t, 3, n)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND user_id = $1 AND args->>'target' = '产品评审群'`, user))
	assert.Zero(t, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND user_id = $1 AND args::text LIKE '%评审会%'`, user))
	// 使用记录：对外发送
	d := e.mustInvoke(t, principal(user), "platform.connector.get", map[string]any{"name": "lark"})
	var sums []string
	for _, x := range d["recent"].([]any) {
		sums = append(sums, x.(map[string]any)["summary"].(string))
	}
	assert.Contains(t, sums, "通过飞书发消息：张三")
}

// ---- 单条 + 会话内免确认：子集直接执行，超集（有新目标）仍要确认；管理员关掉后不提供该选项 ----

func TestConnectorSendSessionRule(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "lark", larkSendItem("ou_1", "第一条"), larkSendItem("ou_2", "第一条"))),
		sendStep("s2", sendInput(t, "lark", larkSendItem("ou_1", "第二条"))),
		sendStep("s3", sendInput(t, "lark", larkSendItem("ou_1", "第三条"), larkSendItem("ou_3", "第三条"))),
		textStep("好"),
	}}
	task := connTask(t, f, model)
	user := task.UserID
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskWaitingApproval, res.Task.State)
	id1 := res.Task.WaitingFor.ID
	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": id1, "decision": "approve", "rememberRule": true})
	waitBatchDone(t, e, uuid.MustParse(id1))

	// 子集（只发张三）：不弹卡，直接执行，结果同步回给助理
	cur := continueTask(t, e, task.ID)
	require.Equal(t, TaskWaitingApproval, cur.State, "超集要确认")
	txt, isErr := connToolResultText(t, model.request(t, 2), "s2")
	require.False(t, isErr, txt)
	assert.Contains(t, txt, `"ruled":true`)
	assert.Contains(t, txt, `"succeeded":1`)
	assert.Len(t, f.commands("--text 第二条", false), 1)
	r2 := connToolResults(t, e, task.ID)["s2"]
	assert.Nil(t, r2["pending"])
	assert.Equal(t, true, r2["connector"].(map[string]any)["batch"].(map[string]any)["ruled"])
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND user_id = $1 AND args->>'via' = 'rule'`, user))

	// 超集（张三 + 新的王五）：仍要确认，第三条没有发出
	_, b := batchViewOf(t, e, user, cur.WaitingFor.ID)
	assert.Equal(t, []string{"张三", "王五"}, batchTargets(b))
	assert.Empty(t, f.commands("--text 第三条", false))

	// 管理员关掉"会话内免确认"：卡片上不再提供该选项
	e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "lark", "allowSessionRule": false})
	model2 := &agentFakeModel{steps: []modelStep{sendStep("t1", sendInput(t, "lark", larkSendItem("ou_1", "x")))}}
	task2 := connTask(t, f, model2)
	res, err = e.svc.RunTask(ctx, task2.ID)
	require.NoError(t, err)
	_, b = batchViewOf(t, e, task2.UserID, res.Task.WaitingFor.ID)
	assert.Equal(t, false, b["ruleAvailable"])
}

// ---- 钉钉：部分预演失败逐项返回、不进确认卡；修正后整批再提交；名称来自预演输出；执行时追加 --yes；不能撤回的提示 ----

func TestConnectorSendDingTalkPrecheck(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	ctx := context.Background()
	dm := func(to string) map[string]any {
		return map[string]any{"argv": []string{"chat", "+dm", "--to", to, "--content", "明早九点开会"}, "note": "通知开会"}
	}
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "dingtalk", dm("zhangsan"), dm("张"), dm("无此人"),
			map[string]any{"argv": []string{"chat", "+search-msg", "--query", "开会"}},
			map[string]any{"argv": []string{"auth", "logout"}})),
		sendStep("s2", sendInput(t, "dingtalk", dm("zhangsan"))),
		textStep("发好了"),
	}}
	task := connTask(t, f, model)
	user := task.UserID
	require.NoError(t, e.svc.ConnectorAccountEvent(ctx, user, "dingtalk", ConnectorEvent{Kind: ConnectorAuthorized, Mode: ConnectorModePersonal, Token: connectorWorkspaceMarker}))
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskWaitingApproval, res.Task.State)

	// 第一批：5 项里 4 项有问题 → 整批没有提交，逐项告诉助理原因
	txt, isErr := connToolResultText(t, model.request(t, 1), "s1")
	require.True(t, isErr)
	var out struct {
		Error struct{ Code, Message string }
		Items []map[string]any
	}
	require.NoError(t, json.Unmarshal([]byte(txt), &out))
	assert.Equal(t, "send_precheck_failed", out.Error.Code)
	assert.Contains(t, out.Error.Message, "4 项预演没通过")
	require.Len(t, out.Items, 5)
	assert.Equal(t, true, out.Items[0]["ok"])
	assert.Equal(t, "张三", out.Items[0]["target"])
	assert.Contains(t, out.Items[1]["error"], "张三丰")
	assert.Contains(t, out.Items[2]["error"], "通讯录里没有「无此人」")
	assert.Contains(t, out.Items[3]["error"], "connector_run")
	assert.Contains(t, out.Items[4]["error"], "登录")
	assert.Equal(t, float64(4), connToolResults(t, e, task.ID)["s1"]["connector"].(map[string]any)["precheckFailed"])

	// 修正后的第二批：一张卡，名称来自钉钉预演，带不能撤回的提示
	id := res.Task.WaitingFor.ID
	v, b := batchViewOf(t, e, user, id)
	assert.Equal(t, "通过钉钉发送 1 条消息", v["title"])
	assert.Equal(t, []string{"张三"}, batchTargets(b))
	assert.Equal(t, "以你本人的名义发送", b["identity"])
	assert.Equal(t, "钉钉以你本人身份发出的消息不能撤回，请确认无误再发送", b["note"])
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.pending_confirmation WHERE user_id = $1`, user), "预演失败的那批没有建确认")

	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
	st := waitBatchDone(t, e, uuid.MustParse(id))
	require.Equal(t, 1, st.Succeeded, st.Items)
	sent := f.commands("chat +dm", false)
	require.Len(t, sent, 1)
	assert.True(t, strings.HasSuffix(sent[0], "chat +dm --to zhangsan --content 明早九点开会 --yes"), "确认后平台追加钉钉的确认参数："+sent[0])
}

// ---- 不发送、修改、过期：都不执行；拒绝与修改的结果回给助理 ----

func TestConnectorSendRejectModifyExpire(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "lark", larkSendItem("ou_1", "甲"), larkSendItem("ou_2", "甲"))),
		sendStep("s2", sendInput(t, "lark", larkSendItem("ou_1", "乙"), larkSendItem("ou_2", "乙"))),
		sendStep("s3", sendInput(t, "lark", larkSendItem("ou_1", "丙"))),
		textStep("好的"),
	}}
	task := connTask(t, f, model)
	user := task.UserID
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": res.Task.WaitingFor.ID, "decision": "reject"})
	cur := continueTask(t, e, task.ID)
	txt, _ := connToolResultText(t, model.request(t, 1), "s1")
	assert.Contains(t, txt, "confirmation_denied")

	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": cur.WaitingFor.ID, "decision": "modify", "instruction": "去掉李四再发"})
	cur = continueTask(t, e, task.ID)
	txt, _ = connToolResultText(t, model.request(t, 2), "s2")
	assert.Contains(t, txt, "去掉李四再发")

	// 过期：8 小时内没处理，再同意也不执行
	require.Equal(t, TaskWaitingApproval, cur.State)
	e.exec(t, `UPDATE platform.pending_confirmation SET expires_at = now() - interval '1 minute' WHERE id = $1`, cur.WaitingFor.ID)
	_, err = e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": cur.WaitingFor.ID, "decision": "approve"})
	require.Error(t, err)
	assert.Empty(t, f.commands("im +messages-send", false), "拒绝、修改、过期都没有发出任何一条")
}

// ---- 冻结后被篡改：整批内容变了 → 都不执行；某一项的命令与卡上内容对不上 → 该项不执行；正文文件被改 → 不执行 ----

func TestConnectorSendTampered(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "lark", larkSendItem("ou_1", "原文 A"), larkSendItem("ou_2", "原文 A"))),
		sendStep("s2", sendInput(t, "lark", larkSendItem("ou_1", "原文 B"), larkSendItem("ou_2", "原文 B"))),
		sendStep("s3", sendInput(t, "lark", map[string]any{"argv": []string{"mail", "+send", "--to", "boss@example.com", "--subject", "周报",
			"--body-file", "/mnt/workspace/outputs/周报.txt", "--confirm-send"}})),
		textStep("好"),
	}}
	task := connTask(t, f, model)
	user := task.UserID
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)

	// 1. 整批 args 被改（哈希对不上）→ 一条都不执行
	id := res.Task.WaitingFor.ID
	e.exec(t, `UPDATE platform.pending_confirmation SET args = jsonb_set(args, '{items,0,content}', '"改过的内容"') WHERE id = $1`, id)
	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
	st := waitBatchDone(t, e, uuid.MustParse(id))
	assert.Equal(t, 0, st.Succeeded)
	assert.Contains(t, st.Items[0].Error, "内容与确认时不一致")
	assert.Empty(t, f.commands("im +messages-send", false))

	// 2. 第二项的命令被改成别的内容（连哈希一起改）→ 第二项不执行，第一项照常
	cur := continueTask(t, e, task.ID)
	id = cur.WaitingFor.ID
	conf, err := e.svc.GetConfirmation(ctx, uuid.MustParse(id))
	require.NoError(t, err)
	a, err := parseBatchArgs(conf.Args)
	require.NoError(t, err)
	var p connectorSendPayload
	require.NoError(t, json.Unmarshal(a.Items[1].Payload, &p))
	p.Argv[len(p.Argv)-1] = "被换掉的内容"
	a.Items[1].Payload, _ = json.Marshal(p)
	hash, body, err := batchHash(a)
	require.NoError(t, err)
	e.exec(t, `UPDATE platform.pending_confirmation SET args = $2::jsonb, args_hash = $3 WHERE id = $1`, id, string(body), hash)
	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
	st = waitBatchDone(t, e, uuid.MustParse(id))
	assert.Equal(t, BatchItemDone, st.Items[0].Status)
	assert.Equal(t, BatchItemFailed, st.Items[1].Status)
	assert.Contains(t, st.Items[1].Error, "内容与确认时不一致")
	assert.Len(t, f.commands("im +messages-send", false), 1)
	assert.Empty(t, f.commands("被换掉的内容", false))

	// 3. 邮件正文文件：卡上展示文件内容；确认前文件被改 → 不执行
	ws, ok, err := e.svc.assistantWorkspaceDir(user)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "outputs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "outputs", "周报.txt"), []byte("本周完成了评审。"), 0o644))
	cur = continueTask(t, e, task.ID)
	require.Equal(t, TaskWaitingApproval, cur.State)
	v, b := batchViewOf(t, e, user, cur.WaitingFor.ID)
	assert.Equal(t, "通过飞书发送 1 封邮件", v["title"])
	assert.Equal(t, []string{"boss@example.com"}, batchTargets(b))
	assert.Equal(t, "主题：周报\n本周完成了评审。", b["mainContent"])
	require.NoError(t, os.WriteFile(filepath.Join(ws, "outputs", "周报.txt"), []byte("本周什么也没做。"), 0o644))
	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": cur.WaitingFor.ID, "decision": "approve"})
	st = waitBatchDone(t, e, uuid.MustParse(cur.WaitingFor.ID))
	assert.Contains(t, st.Items[0].Error, "内容与确认时不一致")
	assert.Empty(t, f.commands("mail +send", false))
}

// ---- 部分执行失败 → 逐项结果回给助理 → 重试失败的（只重试失败项，内容不变）----

func TestConnectorSendPartialFailureRetry(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "lark", larkSendItem("ou_1", "提醒 __flaky"), larkSendItem("ou_2", "提醒 __fail"), larkSendItem("ou_3", "提醒"))),
		textStep("有两条没发出去"),
	}}
	task := connTask(t, f, model)
	user := task.UserID
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	id := uuid.MustParse(res.Task.WaitingFor.ID)
	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
	st := waitBatchDone(t, e, id)
	assert.Equal(t, 1, st.Succeeded)
	assert.Equal(t, 2, st.Failed)
	assert.Equal(t, "发送太频繁，请稍后再试", st.Items[0].Error)
	assert.Equal(t, "对方已离职，消息发不出去", st.Items[1].Error)

	final := continueTask(t, e, task.ID)
	assert.Equal(t, TaskDone, final.State)
	txt, isErr := lastResultText(t, model, "s1")
	assert.False(t, isErr, "有成功的项不算整体失败")
	assert.Contains(t, txt, `"failed":2`)
	assert.Contains(t, txt, "对方已离职")

	e.mustInvoke(t, principal(user), "platform.confirmation.retry_failed", map[string]any{"id": id})
	st = waitBatchDone(t, e, id)
	assert.Equal(t, 2, st.Succeeded, st.Items)
	assert.Equal(t, 1, st.Failed)
	assert.Len(t, f.commands("+messages-send --user-id ou_1", false), 2, "失败项重试一次")
	assert.Len(t, f.commands("+messages-send --user-id ou_3", false), 1, "成功项不重发")
}

// ---- 企业微信：会话 ID 对照同一会话的 sessions list 换成名称；不在最近会话里的提前返回 ----

func TestConnectorSendWeComSessions(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	ctx := context.Background()
	wx := func(chat string) map[string]any {
		return map[string]any{"argv": []string{"message", "aibot", "send", "--json", `{"chat_id":"` + chat + `","msg_type":"markdown","markdown":{"content":"明早九点开会"}}`}}
	}
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "wecom", wx("wc_zs"), wx("wc_unknown"))),
		sendStep("s2", sendInput(t, "wecom", wx("wc_zs"), wx("wc_g1"))),
		textStep("好"),
	}}
	task := connTask(t, f, model)
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	txt, _ := connToolResultText(t, model.request(t, 1), "s1")
	assert.Contains(t, txt, "不在企业微信机器人最近的会话里")
	assert.Len(t, f.commands("sessions list", false), 2, "每批查一次会话列表")
	_, b := batchViewOf(t, e, task.UserID, res.Task.WaitingFor.ID)
	assert.Equal(t, []string{"张三", "项目群"}, batchTargets(b))
	assert.Equal(t, "明早九点开会", b["mainContent"])
	assert.Equal(t, "以你授权的企业微信机器人的名义发送", b["identity"])
}

// ---- 微信里确认：摘要只发要点和数量；"同意 2" 指定、"同意" 处理最近一项；过期回复提示 ----

func TestConnectorSendWechatConfirm(t *testing.T) {
	w := newWxConfirmEnv(t)
	f := attachCLIConnectors(t, w.testEnv)
	f.authorize(t, w.user, "lark")
	w.svc.EnableConnectorSend()
	model := &agentFakeModel{steps: []modelStep{
		sendStep("a", sendInput(t, "lark", larkSendItem("ou_1", "甲的通知"), larkSendItem("ou_2", "甲的通知"))),
		sendStep("b", sendInput(t, "lark", larkSendItem("ou_3", "乙的通知"))),
		sendStep("c", sendInput(t, "lark", larkSendItem("ou_3", "丙的通知"))),
	}}
	w.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{}})
	run := func(goal string) *Task {
		conv := w.seedAgentConversation(t, w.user)
		task := w.createAgentTask(t, w.user, conv, func(in *CreateTaskInput) { in.Goal = goal })
		lease := w.now.Add(5 * time.Minute)
		_, err := w.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease})
		require.NoError(t, err)
		res, err := w.svc.RunTask(context.Background(), task.ID)
		require.NoError(t, err)
		require.Equal(t, TaskWaitingApproval, res.Task.State)
		return res.Task
	}
	ta := run("通知甲")
	pushed := w.deliver(t)
	require.Len(t, pushed, 1)
	for _, want := range []string{"通过飞书发送 2 条消息", "发给：张三、李四", "内容：甲的通知", "以你本人的名义发送", `回复"同意"发送`} {
		assert.Contains(t, pushed[0], want)
	}
	for _, leak := range []string{"ou_1", "+messages-send", "--text", "connector"} {
		assert.NotContains(t, pushed[0], leak, "微信摘要不出现 ID 与命令")
	}
	tb := run("通知乙")
	pushed = w.deliver(t)
	require.Len(t, pushed, 1)
	assert.True(t, strings.HasPrefix(pushed[0], "【第 2 项待确认】"), pushed[0])

	// "同意 2"：只处理乙
	w.say(t, "同意 2")
	st := waitBatchDone(t, w.testEnv, uuid.MustParse(tb.WaitingFor.ID))
	assert.Equal(t, 1, st.Succeeded)
	assert.Equal(t, DecidedViaWechat, st.DecidedVia)
	if s, _ := w.state(t, uuid.MustParse(ta.WaitingFor.ID)); s != "pending" {
		t.Fatalf("甲不应受影响：%s", s)
	}
	assert.Len(t, f.commands("乙的通知", false), 1)
	assert.Empty(t, f.commands("甲的通知", false))
	// 结果在批量状态写定、回灌任务之后才入队（runBatch 末尾），须等它发出，免得混进下一步
	w.waitPushed(t, "已发送 1 条")

	// "同意"：处理最近一项（甲）
	w.say(t, "同意")
	st = waitBatchDone(t, w.testEnv, uuid.MustParse(ta.WaitingFor.ID))
	assert.Equal(t, 2, st.Succeeded)
	assert.Len(t, f.commands("甲的通知", false), 2)
	w.waitPushed(t, "已发送 2 条")
	assert.Equal(t, 3, w.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.batch.execute' AND user_id = $1
AND args->>'via' = 'wechat' AND args->'detail'->>'connector' = 'lark'`, w.user))

	// 过期：超过 8 小时后回复同意，提示已过期，不发送
	var got []string
	run("通知丙")
	w.deliver(t)
	*w.now = w.now.Add(9 * time.Hour)
	got = w.say(t, "同意")
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "这项已过期")
	assert.Empty(t, f.commands("丙的通知", false))
}

var _ = pgx.ErrNoRows

// 微信摘要只发要点：名单前 3 人 + 总数、正文要点、身份；钉钉本人身份发出不能撤回的提示也要带上（要点之一）。
func TestConnectorSendWechatSummaryNote(t *testing.T) {
	w := newWxConfirmEnv(t)
	task := w.waitingTask(t, "通知开会")
	items := make([]BatchItem, 0, 5)
	for _, n := range []string{"张三", "李四", "王五", "赵六", "钱七"} {
		items = append(items, BatchItem{Target: n, Content: "明早九点在三楼开会，请准时参加。", Payload: json.RawMessage(`{}`)})
	}
	out, err := w.svc.CreateBatchConfirmation(context.Background(), BatchConfirmationInput{UserID: w.user, TaskID: task.ID, Executor: "test_send",
		Title: "通过钉钉发送 5 条消息", Action: "发送", Identity: "以你本人的名义发送", Note: "钉钉以你本人身份发出的消息不能撤回，请确认无误再发送", Items: items})
	require.NoError(t, err)
	waitOnBatch(t, w.testEnv, task, out.ConfirmationID)
	pushed := w.deliver(t)
	require.Len(t, pushed, 1)
	for _, want := range []string{"通过钉钉发送 5 条消息", "发给：张三、李四、王五 等 5 人", "以你本人的名义发送", "不能撤回", `回复"同意"发送`, "在平台查看完整内容"} {
		assert.Contains(t, pushed[0], want)
	}
}

// ---- 腾讯会议（ADR-498）：tmeet 没有 --dry-run，确认前不执行任何命令，确认卡按参数生成；确认后执行一次 ----

func TestConnectorSendTencentMeetingNoDryRun(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	ctx := context.Background()
	item := map[string]any{"argv": []string{"meeting", "create", "--subject", "周五评审", "--start", "2026-12-25T15:00+08:00", "--end", "2026-12-25T16:00+08:00"}, "note": "预约周五评审会"}
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "tencent-meeting", item)),
		textStep("会议约好了"),
	}}
	task := connTask(t, f, model)
	f.authorize(t, task.UserID, "tencent-meeting")
	user := task.UserID
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskWaitingApproval, res.Task.State, "应等待员工确认")
	assert.Empty(t, f.commands("meeting create", true), "tmeet 不支持 --dry-run，不能带它预演")
	assert.Empty(t, f.commands("meeting create", false), "确认前不能执行")
	_, b := batchViewOf(t, e, user, res.Task.WaitingFor.ID)
	assert.Equal(t, []string{"预约周五评审会"}, batchTargets(b))

	e.mustInvoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": res.Task.WaitingFor.ID, "decision": "approve"})
	continueTask(t, e, task.ID)
	assert.Len(t, f.commands("meeting create --subject 周五评审", false), 1, "确认后执行一次")
}

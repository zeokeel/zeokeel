package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// personal.chat attachments（ADR-431、432）：校验、补全、存 used.attachments 与消息附件块；conversation.get 返回附件；
// 运行时把附件段写进本轮用户消息，能看图时同一任务的每次调用都带上图片（不进检查点），不能看图时只按文件处理。
func TestPersonalChatAttachments(t *testing.T) {
	e, cat, user := personalChatTestEnv(t)
	p := principal(user)
	ctx := context.Background()
	usersDir := e.useTempWorkspaces(t)
	ws := userWorkspace(usersDir, user)
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 40, 30)))
	ftWrite(t, ws, "uploads/截图.png", pngBuf.Bytes())
	ftWrite(t, ws, "uploads/报价单.csv", []byte("客户,金额\n甲,100\n"))

	// 校验
	for name, args := range map[string]map[string]any{
		"空消息且无附件": {"message": ""},
		"越界路径":    {"message": "x", "attachments": []map[string]any{{"path": "../etc/passwd"}}},
		"文件不存在":   {"message": "x", "attachments": []map[string]any{{"path": "uploads/没有.png"}}},
	} {
		if _, err := e.invoke(t, p, "platform.assistant.personal.chat", args); contract.AsError(err) == nil || contract.AsError(err).Code != contract.CodeValidationFailed {
			t.Errorf("%s 应 validation_failed: %v", name, err)
		}
	}

	out := e.mustPersonalChat(t, p, map[string]any{"message": "", "attachments": []map[string]any{
		{"path": "uploads/截图.png"}, {"path": "/mnt/workspace/uploads/报价单.csv", "name": "报价单.csv"},
	}})
	tk := personalChatTask(t, e, out["taskId"].(string))
	if tk.Goal != "请查看附件：截图.png、报价单.csv" {
		t.Fatalf("只有附件时的目标: %q", tk.Goal)
	}
	var used map[string]json.RawMessage
	_ = json.Unmarshal(tk.Used, &used)
	items := agentTaskAttachments(used)
	if len(items) != 2 || items[0].Kind != "image" || items[0].MediaType != "image/png" || items[0].Width != 40 || items[0].Height != 30 ||
		items[0].Size != int64(pngBuf.Len()) || items[1].Kind != "file" || items[1].Path != "uploads/报价单.csv" || items[1].Name != "报价单.csv" {
		t.Fatalf("used.attachments = %s", used["attachments"])
	}
	conv := e.mustInvoke(t, p, "platform.assistant.conversation.get", map[string]any{"conversationId": out["conversationId"]})
	msgs := conv["messages"].([]any)
	first := msgs[0].(map[string]any)
	atts, _ := first["attachments"].([]any)
	if len(atts) != 2 || atts[0].(map[string]any)["kind"] != "image" || first["text"] != tk.Goal {
		t.Fatalf("conversation.get 用户消息附件: %v", first)
	}

	// 运行时：能看图的模型
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("l1", AgentToolListFiles, `{}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("看到了"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: ftVisionModel{model}, Invoker: &agentFakeInvoker{}, Tools: cat})
	runClaimed(t, e, tk.ID)
	userMsg := func(req AgentModelRequest) AgentMessage {
		for _, m := range req.Messages {
			if m.Role == AgentRoleUser && len(m.Content) > 0 && m.Content[0].Text == tk.Goal {
				return m
			}
		}
		t.Fatalf("请求中没有本轮用户消息: %+v", req.Messages)
		return AgentMessage{}
	}
	for i := 0; i < 2; i++ {
		m := userMsg(model.request(t, i))
		s := agentHistoryJSON(t, m)
		if !strings.Contains(s, agentAttachmentsNotePrefix) || !strings.Contains(s, "uploads/截图.png（图片，40×30") || !strings.Contains(s, "uploads/报价单.csv") {
			t.Fatalf("第 %d 次调用缺附件段: %s", i, s)
		}
		var imgs int
		for _, b := range m.Content {
			if b.Type == AgentBlockImage && len(b.Images) == 1 && bytes.Equal(b.Images[0].Data, pngBuf.Bytes()) && b.Images[0].Width == 40 {
				imgs++
			}
		}
		if imgs != 1 {
			t.Fatalf("第 %d 次调用应带 1 张图片: %+v", i, m.Content)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_checkpoint WHERE task_id = $1 AND messages::text LIKE '%iVBOR%'`, tk.ID); n != 0 {
		t.Fatal("检查点不应保存图片字节")
	}
	if pf := e.svc.agentMentionedFilesPrompt(ctx, tk); !strings.Contains(pf, "uploads/报价单.csv") || !strings.Contains(pf, "uploads/截图.png") {
		t.Fatalf("附件应并入【员工提到的文件】: %s", pf)
	}

	// 不能看图的模型：同一会话下一轮只按文件处理；上一轮的附件只留文字
	out2 := e.mustPersonalChat(t, p, map[string]any{"conversationId": out["conversationId"], "message": "再看这张", "attachments": []map[string]any{{"path": "uploads/截图.png"}}})
	plain := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("只能看文件信息"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: plain, Invoker: &agentFakeInvoker{}, Tools: cat})
	runClaimed(t, e, uuid.MustParse(out2["taskId"].(string)))
	req := plain.request(t, 0)
	allB, _ := json.Marshal(req.Messages)
	all := string(allB)
	if !strings.Contains(all, "不能直接看图") {
		t.Fatalf("不能看图时应说明: %s", all)
	}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if len(b.Images) > 0 {
				t.Fatal("不能看图的模型不应收到图片")
			}
		}
	}
	if strings.Count(all, agentAttachmentsNotePrefix) != 2 {
		t.Fatalf("两轮的附件段都应在历史中（上一轮只留文字）: %s", all)
	}
}

// runClaimed 领取任务并运行到结束。
func runClaimed(t *testing.T, e *testEnv, id uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	lease := e.svc.d.Now().Add(2 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: id, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := e.svc.RunTask(ctx, id); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
}

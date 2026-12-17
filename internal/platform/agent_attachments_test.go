package platform

import (
	"encoding/json"
	"strings"
	"testing"
)

// personal.chat attachments 的输入校验（ADR-431）：路径与 refs 同一规则、去重、≤ 10 项。
func TestParseAgentAttachmentsInput(t *testing.T) {
	got, err := parseAgentAttachmentsInput(json.RawMessage(`[{"path":"uploads/a.png"},{"path":"/mnt/workspace/uploads/b.xlsx","name":"报价单.xlsx"},{"path":"uploads/a.png"}]`))
	if err != nil || len(got) != 2 || got[0].Path != "uploads/a.png" || got[1].Path != "uploads/b.xlsx" || got[1].Name != "报价单.xlsx" {
		t.Fatalf("规范化与去重: %+v %v", got, err)
	}
	for _, bad := range []string{`[{"path":"../etc/passwd"}]`, `[{"path":"/etc/passwd"}]`, `[{"path":""}]`, `{"path":"a"}`} {
		if _, err := parseAgentAttachmentsInput(json.RawMessage(bad)); err == nil {
			t.Errorf("应拒绝 %s", bad)
		}
	}
	many := make([]map[string]string, agentAttachmentsMax+1)
	for i := range many {
		many[i] = map[string]string{"path": "uploads/f" + strings.Repeat("x", i) + ".txt"}
	}
	raw, _ := json.Marshal(many)
	if _, err := parseAgentAttachmentsInput(raw); err == nil {
		t.Error("超过 10 项应拒绝")
	}
	if got, err := parseAgentAttachmentsInput(nil); err != nil || got != nil {
		t.Errorf("省略: %v %v", got, err)
	}
}

// 有附件时空消息的任务目标（ADR-431）。
func TestAgentAttachmentsGoal(t *testing.T) {
	items := []agentAttachment{{Path: "uploads/截图.png", Name: "截图.png"}, {Path: "uploads/b.xlsx", Name: "报价单.xlsx"}}
	if g := agentAttachmentsGoal("", items); g != "请查看附件：截图.png、报价单.xlsx" {
		t.Fatalf("goal = %q", g)
	}
	if g := agentAttachmentsGoal("帮我看看", items); g != "帮我看看" {
		t.Fatalf("有文字时保持原文: %q", g)
	}
}

// 哪些图片直接给模型看（ADR-432）：最多 5 张、单张 ≤ 3.75 MB、长边 ≤ 8000。
func TestAgentAttachmentImagePlan(t *testing.T) {
	var items []agentAttachment
	for i := 0; i < 7; i++ {
		items = append(items, agentAttachment{Path: "uploads/" + string(rune('a'+i)) + ".png", Kind: "image", MediaType: "image/png", Size: 1000, Width: 100, Height: 100})
	}
	items[1].Size = agentReadImageMaxBytes + 1
	items[2].Width = 9000
	items = append(items, agentAttachment{Path: "uploads/x.pdf", Kind: "file", MediaType: "application/pdf", Size: 10})
	plan := agentAttachmentImagePlan(items)
	var sent []string
	for i, r := range plan {
		if r == "" && items[i].Kind == "image" {
			sent = append(sent, items[i].Path)
		}
	}
	if strings.Join(sent, ",") != "uploads/a.png,uploads/d.png,uploads/e.png,uploads/f.png,uploads/g.png" {
		t.Fatalf("直接给模型看的图片: %v / %v", sent, plan)
	}
	if plan[1] != agentImageSkipTooLarge || plan[2] != agentImageSkipTooLarge || plan[7] != "" {
		t.Fatalf("跳过原因: %v", plan)
	}
	items = append(items, agentAttachment{Path: "uploads/h.png", Kind: "image", MediaType: "image/png", Size: 10})
	if plan = agentAttachmentImagePlan(items); plan[8] != agentImageSkipTooMany {
		t.Fatalf("第 6 张起超出张数: %v", plan)
	}
}

// 附件段文字（ADR-431、432）：列出路径、类型、尺寸、大小；能看图时说明哪些图片已附上、哪些没有；不能看图时说明只能按文件处理。
func TestAgentAttachmentsNote(t *testing.T) {
	items := []agentAttachment{
		{Path: "uploads/截图.png", Name: "截图.png", Kind: "image", MediaType: "image/png", Size: 250 * 1024, Width: 1280, Height: 720},
		{Path: "uploads/报价单.xlsx", Name: "报价单.xlsx", Kind: "file", MediaType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", Size: 4096},
	}
	note := agentAttachmentsNote(items)
	for _, want := range []string{agentAttachmentsNotePrefix, "uploads/截图.png（图片，1280×720，250.0 KB）", "uploads/报价单.xlsx（", "read_file"} {
		if !strings.Contains(note, want) {
			t.Fatalf("缺少 %q:\n%s", want, note)
		}
	}
	vis := agentAttachmentsVisionNote(items, true)
	if !strings.Contains(vis, "截图.png") || !strings.Contains(vis, "已直接附在") {
		t.Fatalf("能看图: %s", vis)
	}
	if no := agentAttachmentsVisionNote(items, false); !strings.Contains(no, "不能直接看图") {
		t.Fatalf("不能看图: %s", no)
	}
	if s := agentAttachmentsVisionNote(items[1:], false); s != "" {
		t.Fatalf("没有图片时不说明: %q", s)
	}
}

// 会话消息的附件块（conversation.get，ADR-431）。
func TestMessageAttachments(t *testing.T) {
	content := []byte(`[{"type":"text","text":"看图"},{"type":"attachments","items":[{"path":"uploads/a.png","name":"a.png","size":10,"mediaType":"image/png","kind":"image","width":4,"height":3}]}]`)
	got := messageAttachments(content)
	if len(got) != 1 || got[0].Path != "uploads/a.png" || got[0].Kind != "image" || got[0].Width != 4 {
		t.Fatalf("附件: %+v", got)
	}
	if got := messageAttachments([]byte(`[{"type":"text","text":"x"}]`)); got != nil {
		t.Fatalf("旧消息没有附件: %+v", got)
	}
}

// 预估 token 计入图片（ADR-432）：每张 min(宽×高/750, 1600)，尺寸未知按 1600。
func TestAgentEstimatePromptTokensImages(t *testing.T) {
	base := agentEstimatePromptTokens("", []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: "x"}}}}, nil)
	with := agentEstimatePromptTokens("", []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{
		{Type: AgentBlockText, Text: "x"},
		{Type: AgentBlockImage, Images: []AgentImage{{MediaType: "image/png", Data: make([]byte, 100000), Width: 750, Height: 100}}},
		{Type: AgentBlockToolResult, Images: []AgentImage{{MediaType: "image/webp", Data: []byte{1}}}},
	}}}, nil)
	if with-base != 100+1600 {
		t.Fatalf("图片 token 估算 = %d，want %d", with-base, 1700)
	}
	if agentImageTokens(AgentImage{Width: 4000, Height: 3000}) != 1600 {
		t.Fatal("大图按 1600 封顶")
	}
}

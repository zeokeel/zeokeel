package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 企业机器人纯逻辑（第 23 章 6.2，ADR-391～396）。

func TestBotToolDefsOnlyKBReadOnly(t *testing.T) {
	// 结构保证（P3）：机器人的工具列表里只有知识库的只读工具，没有沙箱、记忆、连接器、写能力。
	defs := botToolDefs()
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	if strings.Join(names, ",") != "kb_search,kb_read_page" {
		t.Fatalf("机器人工具 = %v，只允许 kb_search、kb_read_page", names)
	}
	for _, d := range defs {
		if !json.Valid(d.InputSchema) {
			t.Fatalf("%s 的参数 Schema 不是合法 JSON", d.Name)
		}
		if strings.Contains(d.Description, "员工") {
			t.Fatalf("机器人工具描述不应提到员工: %s", d.Description)
		}
	}
}

func TestNormalizeBotInput(t *testing.T) {
	in := botInput{Name: "  人事小助手 ", Intro: " 回答考勤、假期问题 ", Audience: ""}
	got, err := normalizeBotInput(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "人事小助手" || got.Intro != "回答考勤、假期问题" {
		t.Fatalf("应去掉首尾空白: %+v", got)
	}
	if got.Audience != botAudienceInternal {
		t.Fatalf("面向默认内部: %q", got.Audience)
	}
	if got.FallbackText != botDefaultFallback {
		t.Fatalf("查不到时的提示语默认值: %q", got.FallbackText)
	}
	cases := []struct {
		name string
		in   botInput
		want string
	}{
		{"空名称", botInput{Name: " "}, "name"},
		{"名称过长", botInput{Name: strings.Repeat("长", 41)}, "name"},
		{"介绍过长", botInput{Name: "a", Intro: strings.Repeat("长", 201)}, "intro"},
		{"开场白过长", botInput{Name: "a", Greeting: strings.Repeat("长", 501)}, "greeting"},
		{"人设过长", botInput{Name: "a", Persona: strings.Repeat("长", 2001)}, "persona"},
		{"提示语过长", botInput{Name: "a", FallbackText: strings.Repeat("长", 501)}, "fallbackText"},
		{"面向不合法", botInput{Name: "a", Audience: "public"}, "audience"},
	}
	for _, c := range cases {
		_, err := normalizeBotInput(c.in)
		ce := contract.AsError(err)
		if ce == nil || len(ce.FieldErrors) == 0 || ce.FieldErrors[0].Field != c.want {
			t.Errorf("%s: 期望字段 %s 校验失败，得到 %v", c.name, c.want, err)
		}
	}
}

func TestBotGateStreamsNormalAnswer(t *testing.T) {
	g := newBotGate()
	var out strings.Builder
	for _, d := range []string{"年假", "按工龄计算，", "满 1 年 5 天。"} {
		out.WriteString(g.Write(d))
	}
	out.WriteString(g.Flush())
	if out.String() != "年假按工龄计算，满 1 年 5 天。" {
		t.Fatalf("流出内容 = %q", out.String())
	}
	text, noAnswer := g.Final()
	if noAnswer || text != "年假按工龄计算，满 1 年 5 天。" {
		t.Fatalf("Final = %q %v", text, noAnswer)
	}
}

func TestBotGateHoldsMarkerPrefix(t *testing.T) {
	// 模型按约定输出「查不到」标记时，标记本身一个字也不能流给提问人。
	g := newBotGate()
	var out strings.Builder
	for _, d := range []string{"[", "[NO_", "ANSWER", "]]"} {
		out.WriteString(g.Write(d))
	}
	out.WriteString(g.Flush())
	if out.String() != "" {
		t.Fatalf("标记不应流出: %q", out.String())
	}
	if _, noAnswer := g.Final(); !noAnswer {
		t.Fatal("应识别为查不到")
	}
	// 前导空白 + 标记 + 多余解释：同样视为查不到。
	g = newBotGate()
	if s := g.Write("  [[NO_ANSWER]] 抱歉"); s != "" {
		t.Fatalf("标记不应流出: %q", s)
	}
	if _, noAnswer := g.Final(); !noAnswer {
		t.Fatal("应识别为查不到")
	}
	// 以 [ 开头但不是标记：确认不是标记后照常流出。
	g = newBotGate()
	got := g.Write("[1] 见制度")
	got += g.Flush()
	if got != "[1] 见制度" {
		t.Fatalf("非标记内容应流出: %q", got)
	}
}

func TestBotGateMarkerInsideAnswer(t *testing.T) {
	// 标记出现在正文中间（模型先客套再放弃）：最终按查不到处理，标记从文字中去掉。
	g := newBotGate()
	g.Write("我查了一下，")
	g.Write("[[NO_ANSWER]]")
	text, noAnswer := g.Final()
	if !noAnswer || strings.Contains(text, "NO_ANSWER") {
		t.Fatalf("Final = %q %v", text, noAnswer)
	}
}

func TestBuildBotSystemPrompt(t *testing.T) {
	b := botRow{Name: "人事小助手", Persona: "语气亲切，只回答人事问题。", Audience: botAudienceExternal}
	kbs := []kbAgentEntry{{Name: "员工手册", Description: "考勤与假期", Pages: 3, Top: []string{"考勤", "假期"}}}
	p := buildBotSystemPrompt(b, kbs)
	for _, want := range []string{"人事小助手", "语气亲切，只回答人事问题。", "员工手册：考勤与假期", "考勤、假期", "kb_search", "kb_read_page", botNoAnswerMarker} {
		if !strings.Contains(p, want) {
			t.Errorf("系统提示缺少 %q:\n%s", want, p)
		}
	}
	if !strings.Contains(p, "外部") {
		t.Errorf("面向外部的机器人应在提示中说明对方是外部人员:\n%s", p)
	}
	// 回答不写站内链接（引用由平台以结构化列表附在回答后，各渠道自行展示）。
	if !strings.Contains(p, "不要写链接") {
		t.Errorf("应要求不写链接:\n%s", p)
	}
}

func TestBotCitations(t *testing.T) {
	kb := uuid.MustParse("0193b3c0-7d2a-7c1e-9a51-2f0e3d4c6a01")
	read := []BotCitation{{KBID: kb, KBName: "手册", Path: "假期/年假", Title: "年假"}, {KBID: kb, KBName: "手册", Path: "假期/年假", Title: "年假"}}
	hits := []BotCitation{{KBID: kb, KBName: "手册", Path: "考勤/打卡", Title: "打卡规则"}, {KBID: kb, KBName: "手册", Path: "报销", Title: "报销"}}
	got := botCollectCitations(read, hits, "年假按工龄计算；另见《打卡规则》。")
	if len(got) != 2 || got[0].Path != "假期/年假" || got[1].Path != "考勤/打卡" {
		t.Fatalf("引用 = %+v（读过的页面去重在前，搜到且回答里提到标题的页面在后）", got)
	}
	if got[0].Link != kbPageLink(kb, "假期/年假") {
		t.Fatalf("引用链接 = %q", got[0].Link)
	}
	// 没读过页面、回答也没提到任何标题：不附引用。
	if got := botCollectCitations(nil, hits, "你好，请问有什么可以帮你？"); len(got) != 0 {
		t.Fatalf("不应附引用: %+v", got)
	}
}

func TestBotHistoryMessages(t *testing.T) {
	rows := []botHistoryRow{
		{Role: "user", Content: "年假几天？"},
		{Role: "assistant", Content: "满 1 年 5 天。"},
		{Role: "user", Content: "病假呢？"},
		{Role: "assistant", Content: ""}, // 出错没有回答：跳过
	}
	msgs := botHistoryMessages(rows)
	if len(msgs) != 3 || msgs[0].Role != AgentRoleUser || msgs[1].Role != AgentRoleAssistant || msgs[2].Role != AgentRoleUser {
		t.Fatalf("历史消息 = %+v", msgs)
	}
	// 历史以提问结尾时与新提问合并为一条（模型要求角色交替）。
	merged := botAppendQuestion(msgs, "那事假呢？")
	if len(merged) != 3 || !strings.Contains(merged[2].Content[0].Text, "病假呢？") || !strings.Contains(merged[2].Content[0].Text, "那事假呢？") {
		t.Fatalf("合并后 = %+v", merged)
	}
	// 以回答开头的历史：去掉开头的回答。
	if got := botHistoryMessages([]botHistoryRow{{Role: "assistant", Content: "x"}, {Role: "user", Content: "y"}}); len(got) != 1 || got[0].Role != AgentRoleUser {
		t.Fatalf("开头的回答应去掉: %+v", got)
	}
}

func TestBotChannelKinds(t *testing.T) {
	kinds := botChannelKinds()
	want := []string{"wecom", "feishu", "dingtalk", "web", "mp"}
	if len(kinds) != len(want) {
		t.Fatalf("渠道 = %+v", kinds)
	}
	for i, k := range kinds {
		if k.Kind != want[i] || k.Title == "" || len(k.Steps) == 0 {
			t.Errorf("渠道 %d = %+v", i, k)
		}
	}
	// 企业微信智能机器人与服务号的应用凭据是全平台一份（ADR-381），在渠道设置里填写（ADR-421），渠道只引用；服务号另有回调令牌（机密）。
	if kinds[0].AppKind != "wecom_bot" || len(kinds[0].Fields) != 0 || kinds[1].AppKind != "feishu" || kinds[2].AppKind != "dingtalk" || kinds[3].AppKind != "" {
		t.Fatalf("企业应用引用: %+v", kinds)
	}
	mp := kinds[4]
	if mp.AppKind != "wechat_mp" || len(mp.Fields) == 0 || mp.Fields[0].Key != "token" || !mp.Fields[0].Secret || !mp.Fields[0].Required {
		t.Fatalf("服务号字段 = %+v", mp)
	}
}

// 渠道定义原样发给界面（platform.bot.get 的 channelKinds）：没有配置项的渠道也必须是空数组而不是 null，
// 否则新建向导第 3 步 def.fields.map 直接崩溃（r7 走查在试用环境复现）。
func TestBotChannelKindsJSONFieldsNeverNull(t *testing.T) {
	b, err := json.Marshal(botChannelKinds())
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range got {
		if _, ok := k["fields"].([]any); !ok {
			t.Errorf("渠道 %v 的 fields 应为数组，实际 %v", k["kind"], k["fields"])
		}
		if _, ok := k["steps"].([]any); !ok {
			t.Errorf("渠道 %v 的 steps 应为数组，实际 %v", k["kind"], k["steps"])
		}
	}
}

type botKeyBilling struct{ fail bool }

func (b botKeyBilling) BillingModel(context.Context) (string, error) { return "default-model", nil }
func (b botKeyBilling) BillingBindingKey(_ context.Context, key string) (string, any, error) {
	if b.fail {
		return "", nil, errors.New("模型不存在")
	}
	return "model-" + key, nil, nil
}

// 机器人指定模型：按 key 解析；指定的模型已删除时回落到平台默认模型。
func TestBotBindingFallback(t *testing.T) {
	s := &Service{}
	id, _, err := s.botBinding(t.Context(), AgentRuntimeOptions{Billing: botKeyBilling{}}, "cheap")
	if err != nil || id != "model-cheap" {
		t.Fatalf("按 key: %s %v", id, err)
	}
	id, _, err = s.botBinding(t.Context(), AgentRuntimeOptions{Billing: botKeyBilling{fail: true}}, "gone")
	if err != nil || id != "default-model" {
		t.Fatalf("回落默认: %s %v", id, err)
	}
	if id, _, _ := s.botBinding(t.Context(), AgentRuntimeOptions{Billing: botKeyBilling{}}, ""); id != "default-model" {
		t.Fatalf("未指定: %s", id)
	}
}

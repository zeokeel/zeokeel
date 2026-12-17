package main

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// assistantStaticKnowledgeBudget 是系统提示词中静态知识（DSL 规范摘要 + 工作流与脚本 + CEL 函数库）的体积上限（第 14.3.1 节）。
// 44 KiB：M4 新增 Inbound、PublicForm、PrintTemplate 与透视 / 甘特 / 树形视图的写法要点（ADR-089 由 40 KiB 调整）。
const assistantStaticKnowledgeBudget = 44 << 10

// assistantKnowledge 生成 AI 构建助手的静态知识（第 14.3.1 节）：全部由各领域包中的注册表生成
// （dsl：kind、逻辑类型、生成动词、平台事件与写法要点；workflow：任务类型与 Script ctx；expr：CEL 变量与函数）。
// 模板目录另由 initExt 填入。
func assistantKnowledge(apiGroup string) assistant.Knowledge {
	return assistant.Knowledge{
		DSLSummary:   dsl.AssistantSummary(apiGroup),
		Workflow:     workflow.KnowledgeText(),
		CELFunctions: expr.KnowledgeText(),
	}
}

// estTokens 粗略估算 token 数：非 ASCII 字符按每字 1 个、ASCII 按每 4 字节 1 个（用于体积预算的报告）。
func estTokens(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < utf8.RuneSelf {
			ascii++
		} else {
			other++
		}
	}
	return other + ascii/4
}

// assistantChannels 实现 assistant.ChannelSource：只交出通知渠道的名称、类型与类别（不含地址与密钥）。
type assistantChannels struct{ p func() channelConfigs }

func (a assistantChannels) NotifyChannels(ctx context.Context) ([]assistant.ChannelInfo, error) {
	src := a.p()
	if src == nil {
		return nil, nil
	}
	chs, err := src.NotifyChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]assistant.ChannelInfo, 0, len(chs))
	for _, c := range chs {
		out = append(out, assistant.ChannelInfo{Name: c.Name, Type: c.Type, Kinds: c.Kinds})
	}
	return out, nil
}

// assistantTemplateSummary 生成 AI 构建助手的模板目录摘要（assistant.Knowledge.TemplateCatalog，第 14.3.1 节）：
// 每个模板一行：名称、标题、简介、对象、角色、审批。
func assistantTemplateSummary(ts []platform.Template) string {
	var b strings.Builder
	for _, t := range ts {
		d := t.ScopeDetail
		var objs, roles, apvs []string
		for _, o := range d.Objects {
			objs = append(objs, fmt.Sprintf("%s（%s）", o.Name, o.Title))
		}
		for _, r := range d.Roles {
			roles = append(roles, fmt.Sprintf("%s（%s）", r.Name, r.Title))
		}
		for _, a := range d.Approvals {
			apvs = append(apvs, fmt.Sprintf("%s（%s）", a.Name, a.Title))
		}
		fmt.Fprintf(&b, "- %s %s：%s。对象：%s；角色：%s；审批：%s\n", t.Name, t.Title, t.Summary,
			strings.Join(objs, "、"), strings.Join(roles, "、"), strings.Join(apvs, "、"))
	}
	return b.String()
}

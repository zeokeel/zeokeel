package platform

import (
	"strconv"
	"strings"
)

// 系统提示中的渐进披露索引（ADR-336；技能 / 记忆 / 知识库统一格式）：
//
//	【小节名】（共 N 项；只列名称和一句描述，<读取方式>）
//	- <工具参数用的标识>：<名称> —— <一句描述>（<尾注>）
//	- …另有 K 项未列出
//
// 只放名称与一句描述，详细内容由模型按需用工具读取（load_skill、memory_search、知识库读取工具等）。
// r6memory、r6kb 的小节请复用 agentIndexSection，保持同一风格。

// agentIndexItem 是索引中的一项。Key 为调用读取工具时用的标识（如技能内部名）；Name 为显示名；
// Desc 为一句描述（可空）；Note 为可选尾注（如 "我的"、"试用中"）。
type agentIndexItem struct {
	Key  string
	Name string
	Desc string
	Note string
}

// agentIndexDescMax 是一句描述的字数上限（超出截断加省略号）。
const agentIndexDescMax = 80

// agentIndexSection 生成一个索引小节（前导换行、末尾换行）；没有条目时返回空串。max ≤ 0 表示不限条数。
func agentIndexSection(heading, howToRead string, items []agentIndexItem, max int) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n【" + heading + "】（共 " + strconv.Itoa(len(items)) + " 项；只列名称和一句描述")
	if howToRead != "" {
		b.WriteString("，" + howToRead)
	}
	b.WriteString("）\n")
	shown := items
	if max > 0 && len(items) > max {
		shown = items[:max]
	}
	for _, it := range shown {
		b.WriteString("- ")
		if it.Key != "" && it.Key != it.Name {
			b.WriteString(it.Key + "：")
		}
		b.WriteString(it.Name)
		if d := strings.TrimSpace(strings.ReplaceAll(it.Desc, "\n", " ")); d != "" {
			if r := []rune(d); len(r) > agentIndexDescMax {
				d = string(r[:agentIndexDescMax]) + "…"
			}
			b.WriteString(" —— " + d)
		}
		if it.Note != "" {
			b.WriteString("（" + it.Note + "）")
		}
		b.WriteString("\n")
	}
	if rest := len(items) - len(shown); rest > 0 {
		b.WriteString("- …另有 " + strconv.Itoa(rest) + " 项未列出\n")
	}
	return b.String()
}

// agentSkillIndexSection 生成系统提示中的技能索引小节（本人的个人技能标 "我的"，团队分发的标 "团队"，试用中另注）。
func agentSkillIndexSection(index []SkillIndex) string {
	items := make([]agentIndexItem, 0, len(index))
	for _, it := range index {
		note := "团队"
		if it.Personal {
			note = "我的"
		}
		if it.Trial {
			note += "，试用中"
		}
		items = append(items, agentIndexItem{Key: it.Name, Name: it.Title, Desc: it.When, Note: note})
	}
	return agentIndexSection("我的技能", "需要时先调用 load_skill(名称) 读取完整步骤再照做", items, MaxSkillIndex)
}

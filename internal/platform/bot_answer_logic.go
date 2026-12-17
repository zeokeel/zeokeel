package platform

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// 企业机器人问答的纯逻辑（第 23 章 6.2，ADR-392）：工具集、系统提示、「查不到」标记的流式闸门、引用、上下文。

// botNoAnswerMarker 是模型在知识库里查不到答案时输出的约定标记；平台把它换成机器人配置的「查不到时的提示语」。
const botNoAnswerMarker = "[[NO_ANSWER]]"

// botToolDefs 是机器人唯一可用的工具：知识库只读搜索与读页（结构保证 P3：没有沙箱、记忆、连接器、写能力）。
func botToolDefs() []AgentToolDef {
	return []AgentToolDef{
		{Name: AgentToolKBSearch, Title: "查阅知识库", Description: "在本机器人可查阅的知识库中按关键词搜索，返回页面标题、所在知识库、摘要与片段。",
			InputSchema: json.RawMessage(kbAgentSearchSchema)},
		{Name: AgentToolKBReadPage, Title: "阅读知识库页面", Description: "读取知识库中一页的完整内容（Markdown）。kb 填知识库名称，path 取自搜索结果。",
			InputSchema: json.RawMessage(kbAgentReadSchema)},
	}
}

// buildBotSystemPrompt 生成机器人的系统提示：身份与人设、可查阅的知识库（与员工助理同一风格的索引）、回答规则。
func buildBotSystemPrompt(b botRow, kbs []kbAgentEntry) string {
	var p strings.Builder
	fmt.Fprintf(&p, "你是「%s」，公司的答疑机器人。", b.Name)
	if b.Audience == botAudienceExternal {
		p.WriteString("提问的人是公司外部人员（客户、合作伙伴等），不要透露知识库以外的任何内部信息。")
	} else {
		p.WriteString("提问的人是公司同事。")
	}
	p.WriteString("\n\n回答规则：\n" +
		"1. 只根据下面知识库里的内容回答。先用 kb_search 搜索，再用 kb_read_page 阅读相关页面；最多检索 4 轮。\n" +
		"2. 调用工具前不要输出任何文字；拿到资料后直接给出简洁、准确的回答，用中文，可以用简单的 Markdown（列表、加粗）。\n" +
		"3. 不要写链接，也不要写「参考资料」一节：平台会把你读过的页面作为引用附在回答后面。\n" +
		"4. 知识库里查不到能回答问题的内容时，只输出 " + botNoAnswerMarker + " 这一个标记，不要编造，也不要凭常识回答。\n" +
		"5. 打招呼、致谢这类寒暄可以直接简短回应，不需要检索。\n" +
		"6. 你不能办理任何事务（不能修改数据、不能发消息、不能联系别人），被要求时说明自己只能解答问题。\n")
	if s := strings.TrimSpace(b.Persona); s != "" {
		p.WriteString("\n管理员给你的补充要求（语气与范围）：\n" + s + "\n")
	}
	if len(kbs) > 0 {
		p.WriteString("\n【可查阅的知识库】\n")
		for _, k := range kbs {
			p.WriteString("- " + k.Name + "：" + strings.TrimSpace(k.Description))
			if k.Pages == 0 {
				p.WriteString("（暂无内容）\n")
				continue
			}
			fmt.Fprintf(&p, "（%d 页", k.Pages)
			if len(k.Top) > 0 {
				top, more := k.Top, ""
				if len(top) > kbAgentTopMax {
					top, more = top[:kbAgentTopMax], " 等"
				}
				p.WriteString("；目录：" + strings.Join(top, "、") + more)
			}
			p.WriteString("）\n")
		}
	}
	return p.String()
}

// botGate 是流式输出的闸门：可能是「查不到」标记的文字先扣住，确认不是标记再放行，保证标记一个字也不流给提问人；
// 一旦出现标记（开头或正文中间），之后的文字都不再流出，最终按「查不到」处理。
type botGate struct {
	all     strings.Builder // 模型输出的全部文字
	pending string          // 扣住未发的部分
	marker  bool            // 已出现标记
}

func newBotGate() *botGate { return &botGate{} }

// Write 接收一段模型输出，返回现在可以流出的文字。
func (g *botGate) Write(delta string) string {
	g.all.WriteString(delta)
	if g.marker {
		return ""
	}
	g.pending += delta
	if strings.Contains(g.pending, botNoAnswerMarker) {
		g.marker, g.pending = true, ""
		return ""
	}
	// 末尾可能是标记的开头（含开头空白时整段判断）：扣住这一段，其余放出。
	keep := 0
	for n := min(len(g.pending), len(botNoAnswerMarker)-1); n > 0; n-- {
		if strings.HasPrefix(botNoAnswerMarker, g.pending[len(g.pending)-n:]) {
			keep = n
			break
		}
	}
	out := g.pending[:len(g.pending)-keep]
	g.pending = g.pending[len(g.pending)-keep:]
	if strings.TrimSpace(out) == "" && g.all.Len() == len(out)+len(g.pending) {
		// 开头只有空白：并入扣住的部分，避免先流出空白
		g.pending = out + g.pending
		return ""
	}
	return out
}

// Flush 在一次模型调用结束时放出仍扣住的文字（不是完整标记的半截内容）。
func (g *botGate) Flush() string {
	if g.marker || strings.TrimSpace(g.pending) == "" {
		return ""
	}
	out := g.pending
	g.pending = ""
	return out
}

// Final 返回去掉标记后的全部文字，以及是否「查不到」。
func (g *botGate) Final() (string, bool) {
	all := g.all.String()
	if g.marker || strings.Contains(all, botNoAnswerMarker) {
		return strings.TrimSpace(strings.ReplaceAll(all, botNoAnswerMarker, "")), true
	}
	return strings.TrimSpace(all), false
}

// BotCitation 是回答引用的知识库页面（渠道按各自能力展示；Link 为平台站内相对地址）。
type BotCitation struct {
	KBID   uuid.UUID `json:"kbId"`
	KBName string    `json:"kbName"`
	Path   string    `json:"path"`
	Title  string    `json:"title"`
	Link   string    `json:"link"`
}

const botCitationMax = 5

// botCollectCitations：读过的页面（去重、按阅读顺序）在前；搜到但没读、且回答里提到了标题的页面在后；最多 5 条。
func botCollectCitations(read, hits []BotCitation, answer string) []BotCitation {
	out := []BotCitation{}
	seen := map[string]bool{}
	add := func(c BotCitation) {
		key := c.KBID.String() + "\x00" + c.Path
		if seen[key] || len(out) >= botCitationMax {
			return
		}
		seen[key] = true
		c.Link = kbPageLink(c.KBID, c.Path)
		out = append(out, c)
	}
	for _, c := range read {
		add(c)
	}
	for _, c := range hits {
		if t := strings.TrimSpace(c.Title); t != "" && strings.Contains(answer, t) {
			add(c)
		}
	}
	return out
}

// botHistoryRow 是上下文中的一条历史消息。
type botHistoryRow struct {
	Role    string
	Content string
}

// botHistoryMessages 把最近几轮对话转成模型消息：跳过空回答，开头的回答去掉，相邻同角色合并（模型要求角色交替、以提问开头）。
func botHistoryMessages(rows []botHistoryRow) []AgentMessage {
	var out []AgentMessage
	for _, r := range rows {
		text := strings.TrimSpace(r.Content)
		if text == "" {
			continue
		}
		role := AgentRoleUser
		if r.Role == "assistant" {
			role = AgentRoleAssistant
		}
		if len(out) == 0 && role == AgentRoleAssistant {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content[0].Text += "\n" + text
			continue
		}
		out = append(out, AgentMessage{Role: role, Content: []AgentContentBlock{{Type: AgentBlockText, Text: text}}})
	}
	return out
}

// botAppendQuestion 把本次提问接在历史后面（历史以提问结尾时合并为一条）。
func botAppendQuestion(msgs []AgentMessage, q string) []AgentMessage {
	if n := len(msgs); n > 0 && msgs[n-1].Role == AgentRoleUser {
		msgs[n-1].Content[0].Text += "\n" + q
		return msgs
	}
	return append(msgs, AgentMessage{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: q}}})
}

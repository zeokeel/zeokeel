package platform

import (
	"encoding/json"
	"strings"
	"unicode"
)

// 检索 / 探索类工具的空转判定（ADR-371，fix5 B3）。
//
// 走查里"知识库和平台里都没有"的问题用了 15 轮：能力目录每次都返回非空的能力列表，列文件、应用列表也总有内容，
// 原来的"非空即有新信息"判定让它们每轮都清零。这里把这类工具单独分类：
//   - 目录类（search_capabilities / describe_capability / mcp_tool_describe）：只说明有哪些操作，永远不算命中；
//   - 检索类（kb_search / kb_list / memory_search / list_files / search_files / 平台全局搜索与 platform.*.list|search）：
//     结果里出现员工问题中的关键词才算"与问题相关的命中"。
// 关键词按中文二字组 + 英文 / 数字词粗略切分，去掉疑问词、虚词等泛化词；关键词超过 3 个时要求命中至少 2 个，
// 避免只因为"规则""制度"这类泛化词碰巧出现就当成命中。没有关键词（例如"继续"）时退回"非空即命中"。

type agentLookupKind int

const (
	agentLookupNone agentLookupKind = iota
	agentLookupCatalog
	agentLookupSearch
)

// agentLookupKindOf 判断一次工具调用属于哪一类（invoke_capability 按其 tool 参数判断；能力名点号与下划线等价）。
func agentLookupKindOf(use AgentContentBlock) agentLookupKind {
	name := use.Name
	if name == AgentToolInvokeCap {
		var in struct {
			Tool string `json:"tool"`
		}
		if json.Unmarshal(use.Input, &in) != nil {
			return agentLookupNone
		}
		name = strings.TrimSpace(in.Tool)
	}
	name = strings.ReplaceAll(name, ".", "_")
	switch name {
	case AgentToolSearchCaps, AgentToolDescribeCap, AgentToolMCPDescribe:
		return agentLookupCatalog
	case AgentToolKBSearch, AgentToolKBList, AgentToolMemorySearch, AgentToolListFiles, AgentToolSearchFiles, "platform_search":
		return agentLookupSearch
	}
	if strings.HasPrefix(name, "platform_") && (strings.HasSuffix(name, "_list") || strings.HasSuffix(name, "_search")) {
		return agentLookupSearch
	}
	return agentLookupNone
}

// agentLookupRelevant 判断检索结果是否含有与问题相关的命中。
func agentLookupRelevant(content string, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	need := 1
	if len(terms) > 3 {
		need = 2
	}
	low := strings.ToLower(content)
	hit := 0
	for _, t := range terms {
		if strings.Contains(low, t) {
			if hit++; hit >= need {
				return true
			}
		}
	}
	return false
}

// agentQuestionStopRunes 是不构成关键词的虚词、代词与疑问字（含它们的二字组整体丢弃）。
const agentQuestionStopRunes = "的了吗呢吧啊呀嘛是我你您他她它们么和与及或把被给请帮这那就都也还很再又哪啥谁怎什"

// agentQuestionStopWords 是泛化的二字组（疑问、客套、"公司"等几乎出现在任何资料里的词）。
// bounded: 只读常量表，初始化后不再写入。
var agentQuestionStopWords = map[string]bool{
	"一下": true, "多少": true, "可以": true, "能否": true, "是否": true, "如何": true, "需要": true, "公司": true,
	"现在": true, "时候": true, "告诉": true, "知道": true, "查询": true, "查找": true, "查看": true, "看看": true,
	"一个": true, "有没": true, "没有": true, "关于": true, "应该": true, "怎样": true, "情况": true, "相关": true,
	"内容": true, "问题": true, "目前": true, "具体": true, "有关": true, "继续": true,
}

// bounded: 只读常量表，初始化后不再写入。
var agentQuestionLatinStop = map[string]bool{
	"the": true, "and": true, "for": true, "what": true, "how": true, "is": true, "are": true, "of": true, "to": true,
	"in": true, "on": true, "a": true, "an": true, "me": true, "my": true, "please": true, "can": true, "you": true,
}

// agentQuestionTerms 从员工的话里取关键词（中文二字组、英文 / 数字词，小写、去重）。
func agentQuestionTerms(text string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(t string) {
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	var han []rune
	var latin []rune
	flushHan := func() {
		for i := 0; i+1 < len(han); i++ {
			a, b := han[i], han[i+1]
			if strings.ContainsRune(agentQuestionStopRunes, a) || strings.ContainsRune(agentQuestionStopRunes, b) {
				continue
			}
			if w := string([]rune{a, b}); !agentQuestionStopWords[w] {
				add(w)
			}
		}
		han = han[:0]
	}
	flushLatin := func() {
		if w := strings.ToLower(string(latin)); len([]rune(w)) >= 2 && !agentQuestionLatinStop[w] {
			add(w)
		}
		latin = latin[:0]
	}
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			flushLatin()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			latin = append(latin, r)
		default:
			flushHan()
			flushLatin()
		}
	}
	flushHan()
	flushLatin()
	return out
}

// agentQuestionRecent 是判断相关性时参考的员工消息条数（原问题 + 追问补充）。
const agentQuestionRecent = 3

// agentMergeTerms 合并几条消息的关键词（去重、保持先后）。
func agentMergeTerms(sets [][]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, set := range sets {
		for _, t := range set {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

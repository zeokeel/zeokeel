package platform

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// 查不到就尽快收敛（ADR-365）：按"没有新信息"判定，不按调用次数。
//
// 一轮 = 一条带工具调用的助理消息 + 紧随其后的工具结果。这一轮的每个结果都属于下面之一时，记为"没有新信息"：
//   - 出错；
//   - 空结果（列表为空、命令失败且没有输出、"没有找到"之类的短文字）；
//   - 与之前同一调用（同工具、同参数）得到的结果完全相同。
//
// 与上一轮完全相同的调用（原地重复）不在这里计数，交给循环保护（agentDetectLoop，重复次数由管理员设置），
// 避免两套机制抢先、绕过管理员的设置。
//
// 连续 agentNoProgressNudgeRounds 轮没有新信息时，本次请求末尾追加提示，请模型直接告诉员工没找到；
// 仍然继续到 agentNoProgressStopRounds 轮时做收尾调用并暂停（kind = no_progress）。
//
// 检索 / 探索类工具（能力目录、全局搜索、知识库、记忆、列文件 / 搜文件、平台列表类查询，ADR-371）另有更短的计数：
// 一轮只调用了这类工具、且没有得到"与问题相关的命中"（能力目录只列出可用操作，一律不算命中；其余要求结果里出现
// 员工问题中的关键词）时记一轮；连续 agentNoProgressLookupNudgeRounds 轮提示、agentNoProgressLookupStopRounds 轮收尾。
// 命令、读文件、业务操作等其他工具仍按上面的规则，正常多步任务（调试脚本、批量写操作）不受影响。
const (
	agentNoProgressNudgeRounds       = 4
	agentNoProgressStopRounds        = 8
	agentNoProgressLookupNudgeRounds = 3
	agentNoProgressLookupStopRounds  = 6
	agentStopNoProgress              = "no_progress"

	agentNoProgressPrompt = "【运行时提示】最近几轮查找都没有得到新的信息（没有找到与员工问题直接相关的内容）。" +
		"如果确实还没找到，请不要再换着方式反复尝试，也不要再调用工具：直接告诉员工没有找到，列出已经查过的范围（例如知识库、平台全局搜索、记忆、工作区文件），" +
		"以及员工可以补充什么信息（例如资料名称、所在位置）或找谁开通。如果已经找到需要的资料或操作，就直接完成。"
	agentNoProgressWrapUpPrompt = "【运行时提示】已经连续多轮没有查到新的信息，请不要再调用工具。" +
		"请直接告诉员工：没有找到需要的信息，已经查过哪些地方，员工可以补充什么信息或找谁开通后再问。"
)

// agentEmptyResultPhrases 是"没有结果"的常见说法（只用于较短的文字结果）。
var agentEmptyResultPhrases = []string{"没有找到", "未找到", "找不到", "没有匹配", "没有相关", "无结果", "no results", "not found"}

const agentEmptyResultTextMax = 120

// agentToolResultEmpty 判断一个工具结果是否为空结果。
func agentToolResultEmpty(content string) bool {
	s := strings.TrimSpace(content)
	if s == "" {
		return true
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return agentEmptyText(s)
	}
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == "" || agentEmptyText(x)
	case []any:
		return len(x) == 0
	case map[string]any:
		return agentEmptyObject(x)
	}
	return false
}

func agentEmptyText(s string) bool {
	if utf8.RuneCountInString(s) > agentEmptyResultTextMax {
		return false
	}
	low := strings.ToLower(s)
	for _, p := range agentEmptyResultPhrases {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

func agentEmptyObject(m map[string]any) bool {
	if len(m) == 0 {
		return true
	}
	// 命令执行：失败且没有任何输出（例如 grep 没有命中）
	if code, ok := m["exitCode"].(float64); ok {
		out, _ := m["stdout"].(string)
		errOut, _ := m["stderr"].(string)
		return code != 0 && strings.TrimSpace(out) == "" && strings.TrimSpace(errOut) == ""
	}
	arrays, nonEmpty := 0, false
	for _, val := range m {
		if a, ok := val.([]any); ok {
			arrays++
			if len(a) > 0 {
				nonEmpty = true
			}
		}
	}
	if arrays > 0 {
		if nonEmpty {
			return false
		}
		for _, k := range []string{"total", "count"} {
			if n, ok := m[k].(float64); ok && n > 0 {
				return false
			}
		}
		return true
	}
	if msg, ok := m["message"].(string); ok && len(m) <= 2 {
		return agentEmptyText(msg)
	}
	return false
}

// agentNoProgressRounds 返回消息末尾连续"没有新信息"的轮数；助理纯文字回复与员工文字消息会重新计数。
func agentNoProgressRounds(msgs []AgentMessage) int { return agentNoProgress(msgs).Rounds }

// agentNoProgressState 是消息末尾的空转计数：Rounds 为连续没有新信息的轮数（任何工具）；
// Lookup 为其中连续"只做检索 / 探索、且没有与问题相关命中"的轮数（ADR-371）。
type agentNoProgressState struct {
	Rounds int
	Lookup int
}

// nudge 报告本次请求末尾是否追加"查不到就直接说明"的提示。
func (st agentNoProgressState) nudge() bool {
	return st.Rounds >= agentNoProgressNudgeRounds || st.Lookup >= agentNoProgressLookupNudgeRounds
}

// stop 报告是否做收尾调用并暂停（kind = no_progress）。
func (st agentNoProgressState) stop() bool {
	return st.Rounds >= agentNoProgressStopRounds || st.Lookup >= agentNoProgressLookupStopRounds
}

// agentNoProgress 计算消息末尾的空转计数（见 agentNoProgressState）。
func agentNoProgress(msgs []AgentMessage) agentNoProgressState {
	seen := map[string]string{} // 工具 + 规范化参数 → 上次的结果
	var st agentNoProgressState
	var terms []string  // 员工最近几条消息的关键词（用于判断检索结果是否与问题相关）
	var asks [][]string // 最近几条员工消息各自的关键词
	lastSig := ""       // 上一轮的调用签名：紧挨着的完全相同调用交给循环保护（agentDetectLoop，管理员可设次数）
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		uses := agentToolUses(m)
		if m.Role == AgentRoleAssistant {
			if len(uses) == 0 {
				st, lastSig = agentNoProgressState{}, ""
			}
			continue
		}
		if m.Role != AgentRoleUser {
			continue
		}
		results := agentToolResults(m)
		if len(results) == 0 {
			st, lastSig = agentNoProgressState{}, "" // 员工文字消息
			// 关键词取员工最近几条消息的并集：追问 / 补充（"叫《差旅管理办法》"）与原问题一起判断；"继续"之类没有实义词
			if t := agentQuestionTerms(agentHistoryText(m)); len(t) > 0 {
				asks = append(asks, t)
				if len(asks) > agentQuestionRecent {
					asks = asks[1:]
				}
				terms = agentMergeTerms(asks)
			}
			continue
		}
		prevUses := map[string]AgentContentBlock{}
		var sigParts []string
		if i > 0 {
			for _, u := range agentToolUses(msgs[i-1]) {
				prevUses[u.ID] = u
				sigParts = append(sigParts, u.Name+" "+agentCanonicalJSON(u.Input))
			}
		}
		sig := strings.Join(sigParts, "\n")
		exactRepeat := sig != "" && sig == lastSig
		lastSig = sig
		progress, lookupOnly := false, true
		for _, r := range results {
			use, known := prevUses[r.ToolUseID]
			kind := agentLookupNone
			dup := false
			if known {
				kind = agentLookupKindOf(use)
				key := use.Name + " " + agentCanonicalJSON(use.Input)
				if old, ok := seen[key]; ok && old == r.Content {
					dup = true
				}
				seen[key] = r.Content
			}
			if kind == agentLookupNone {
				lookupOnly = false
			}
			if r.IsError || dup || agentToolResultEmpty(r.Content) {
				continue
			}
			switch kind {
			case agentLookupCatalog:
				// 能力目录只说明"有哪些操作"，不是问题的答案
			case agentLookupSearch:
				if agentLookupRelevant(r.Content, terms) {
					progress = true
				}
			default:
				progress = true
			}
		}
		switch {
		case exactRepeat && !progress:
			// 与上一轮完全相同的调用、同样的结果：属于"原地重复"，由循环保护按管理员设置的次数处理，这里不计
		case progress:
			st = agentNoProgressState{}
		default:
			st.Rounds++
			if lookupOnly {
				st.Lookup++
			} else {
				st.Lookup = 0
			}
		}
	}
	return st
}

func agentToolUses(m AgentMessage) []AgentContentBlock {
	var out []AgentContentBlock
	for _, b := range m.Content {
		if b.Type == AgentBlockToolUse {
			out = append(out, b)
		}
	}
	return out
}

func agentToolResults(m AgentMessage) []AgentContentBlock {
	var out []AgentContentBlock
	for _, b := range m.Content {
		if b.Type == AgentBlockToolResult {
			out = append(out, b)
		}
	}
	return out
}

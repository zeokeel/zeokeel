package platform

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 记忆渐进式引入、去重合并与自动记忆（第 21.14.5 节，ADR-343～345）。
//   - 系统提示只放【记忆】小节：一句描述（按类别的条数）+ 按需工具 + 至多 3 条要点（≤ 60 字 / 条，整节 ≤ 400 字）；
//   - memory_save 去重：完全相同 → existing；Jaccard ≥ 0.6 → 原地更新；0.3～0.6 → needs_decision；
//   - 自动记忆关闭：只有明确的记忆指令才保存，不写工作日志。

const (
	agentMemoryIndexHighlights   = 3
	agentMemoryIndexItemMaxRunes = 60
	agentMemoryIndexMaxChars     = 400

	agentMemoryMergeThreshold   = 0.6
	agentMemoryRelatedThreshold = 0.3
	agentMemoryRelatedMax       = 3
)

// agentMemoryStats 是按类别的记忆条数（工作日志按天计）。
type agentMemoryStats struct {
	Fact       int
	Preference int
	Daily      int
}

func (s agentMemoryStats) total() int { return s.Fact + s.Preference + s.Daily }

func readAgentMemoryStatsTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (agentMemoryStats, error) {
	var st agentMemoryStats
	if err := tx.QueryRow(ctx, memoryQ("agent_memory_kind_counts"), userID).Scan(&st.Fact, &st.Preference, &st.Daily); err != nil {
		return st, fmt.Errorf("统计记忆条数: %w", err)
	}
	return st, nil
}

// buildAgentMemoryIndex 生成系统提示的【记忆】小节（与 Skill、知识库同一风格：名称 + 一句描述 + 按需工具 + 少量条目）。
// highlights 为候选要点（调用方按相关度 / 时间排好）；外部来源条目不进要点（ADR-343）。auto=false 表示员工关闭了自动记忆。
func buildAgentMemoryIndex(st agentMemoryStats, highlights []agentMemoryItem, auto bool) string {
	var b strings.Builder
	// 与【我的技能】【可查阅的知识库】同一格式：小节名（条数；只列要点，按需工具）+ 一句用法 + 条目（ADR-343）。
	if st.total() == 0 {
		b.WriteString("\n【记忆】（还没有记忆；需要时调用 memory_save 记下）\n")
	} else {
		b.WriteString("\n【记忆】（共 " + strconv.Itoa(st.total()) + " 条：事实 " + strconv.Itoa(st.Fact) + " 条、偏好 " + strconv.Itoa(st.Preference) +
			" 条、工作日志 " + strconv.Itoa(st.Daily) + " 天；只列要点，需要时调用 memory_search 查找）\n")
		b.WriteString("用到员工以前说过的事、偏好或做过的工作时先 memory_search，不要凭印象回答。")
	}
	if auto {
		b.WriteString("员工告诉你值得长期记住的事实或偏好时用 memory_save 记下（一句话，员工口吻；不存密码等敏感信息）；情况变了就更新旧记忆，不要另存矛盾的一条。\n")
	} else {
		b.WriteString("员工关闭了自动记忆：只在员工明确要求\"记住\"时才用 memory_save。\n")
	}
	n := 0
	for _, m := range highlights {
		if n >= agentMemoryIndexHighlights {
			break
		}
		if m.Source == AgentMemorySourceExternal || m.Kind == AgentMemoryDaily {
			continue
		}
		c := strings.Join(strings.Fields(m.Content), " ")
		if utf8.RuneCountInString(c) > agentMemoryIndexItemMaxRunes {
			c = truncateAgentRunes(c, agentMemoryIndexItemMaxRunes) + "…"
		}
		line := "- " + agentMemoryKindLabel(m.Kind) + "：" + c + "\n"
		if utf8.RuneCountInString(b.String())+utf8.RuneCountInString(line) > agentMemoryIndexMaxChars {
			break
		}
		b.WriteString(line)
		n++
	}
	return b.String()
}

// agentMemorySimilarity 是两段文字二字词集合的 Jaccard 重合度（与检索同一切词，ADR-257、344）。
func agentMemorySimilarity(a, b string) float64 {
	ta, tb := agentMemoryTerms(a), agentMemoryTerms(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	set := make(map[string]bool, len(ta))
	for _, t := range ta {
		set[t] = true
	}
	inter := 0
	union := len(set)
	for _, t := range tb {
		if set[t] {
			inter++
		} else {
			union++
		}
	}
	return float64(inter) / float64(union)
}

// agentMemoryIntentWords 是明确的记忆指令（自动记忆关闭时，只有这些说法允许 memory_save）。
var agentMemoryIntentWords = []string{"记住", "记一下", "记下", "记着", "别忘", "不要忘", "remember", "memorize"}

// agentMemoryExplicitIntent 判断员工本轮是否明确要求记住某事（ADR-345）。
func agentMemoryExplicitIntent(goal string) bool {
	g := strings.ToLower(goal)
	for _, w := range agentMemoryIntentWords {
		if strings.Contains(g, w) {
			return true
		}
	}
	return false
}

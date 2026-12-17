package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 元工具 save_skill_note（ADR-336，参考 SOP.md 的 Field Notes 思路）：助理用完本人的个人技能且任务顺利时，追加或更新一条经验笔记。
// 只能写「本人的、本任务已加载的」个人技能；文本经 sanitizeSkillNote 清洗（去路径、凭据、时间戳），与已有条目去重，超过软上限合并最旧两条。
const AgentToolSaveSkillNote = "save_skill_note"

const agentSkillNoteSchema = `{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":100,"description":"已加载的个人技能标识（索引中的名称前缀，如 personal-xxxx）"},"note":{"type":"string","minLength":1,"maxLength":300,"description":"一条经验：1–3 行，写容易出错的地方或诀窍；不要写个人路径、账号密码或具体时间"},"replace":{"type":"integer","minimum":1,"maximum":20,"description":"可选：要更新的已有笔记序号（从 1 开始）；省略则追加"}},"required":["name","note"],"additionalProperties":false}`

// agentSkillNoteToolDefs：本任务加载了本人的个人技能时才下发 save_skill_note。
func agentSkillNoteToolDefs(sk *agentSkillRuntime) []AgentToolDef {
	if sk == nil {
		return nil
	}
	for _, name := range sk.LoadedOrder {
		if def := sk.LoadedDefs[name]; def != nil && def.Personal {
			return []AgentToolDef{{
				Name: AgentToolSaveSkillNote, Title: "记下技能经验",
				Description: "任务顺利完成后，为本次用到的个人技能追加或更新一条经验笔记（员工可在技能编辑器里查看和修改）。",
				InputSchema: json.RawMessage(agentSkillNoteSchema),
			}}
		}
	}
	return nil
}

func skillNoteResult(ok bool, msg string, extra map[string]any) agentPlanOutcome {
	v := map[string]any{"ok": ok}
	if msg != "" {
		if ok {
			v["message"] = msg
		} else {
			v["error"] = msg
		}
	}
	raw, _ := json.Marshal(v)
	if !ok {
		extra = map[string]any{"error": true}
	}
	return agentPlanOutcome{Raw: raw, IsError: !ok, Extra: extra}
}

// runSaveSkillNote 执行 save_skill_note。
func (s *Service) runSaveSkillNote(ctx context.Context, task *Task, call agentToolCall) agentPlanOutcome {
	if call.InputError != "" {
		return skillNoteResult(false, "参数不合法："+call.InputError, nil)
	}
	var in struct {
		Name    string `json:"name"`
		Note    string `json:"note"`
		Replace int    `json:"replace"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil || strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Note) == "" {
		return skillNoteResult(false, "name 与 note 必填", nil)
	}
	name := strings.TrimSpace(in.Name)
	skills, _, err := parseTaskUsedSkills(task.Used)
	if err != nil || !taskHasSkill(skills, name) {
		return skillNoteResult(false, "只能为本任务已加载的个人技能记经验", nil)
	}
	var count int
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var id uuid.UUID
		var raw []byte
		if err := tx.QueryRow(ctx, `SELECT id, notes FROM platform.skill
WHERE name = $1 AND owner_user_id = $2 AND scope_level = 'personal' AND deleted_at IS NULL FOR UPDATE`, name, task.UserID).Scan(&id, &raw); err != nil {
			return err
		}
		var notes []skillNote
		_ = json.Unmarshal(raw, &notes)
		merged := mergeSkillNote(notes, in.Note, in.Replace-1, s.d.Now())
		count = len(merged)
		b, _ := json.Marshal(nonNilNotes(merged))
		_, err := tx.Exec(ctx, skillMineQ("skill_mine_notes_set"), id, string(b), s.d.Now())
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return skillNoteResult(false, "只能为本人的个人技能记经验", nil)
	}
	if err != nil {
		return skillNoteResult(false, "保存经验失败，请稍后再试", nil)
	}
	return skillNoteResult(true, "已记下", map[string]any{"skillNote": map[string]any{"name": name, "count": count}})
}

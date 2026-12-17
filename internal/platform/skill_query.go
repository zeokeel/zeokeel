package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- 懒加载查询 ----

// SkillsForUser 返回任务开始时下发给模型的 Skill 索引（20.4.4）：该用户经直接授予、用户组、所在部门
// （含 include_sub_departments 的下级展开）匹配到的全部已启用且未删除 Skill，按 name 升序，最多 MaxSkillIndex 条。
// 每次调用都重新计算（不复用缓存）；未分发的、停用的、已删除的、已撤回的都不返回。
func (s *Service) SkillsForUser(ctx context.Context, userID uuid.UUID) ([]SkillIndex, error) {
	out := []SkillIndex{}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT s.name, s.spec #>> '{}', s.scope_level = 'personal', s.trial FROM platform.skill s
WHERE s.enabled AND s.deleted_at IS NULL AND `+skillUsableSQL("$1")+`
ORDER BY (s.scope_level = 'personal') DESC, s.name, s.id LIMIT `+strconv.Itoa(MaxSkillIndex), userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name, raw string
			var personal, trial bool
			if err := rows.Scan(&name, &raw, &personal, &trial); err != nil {
				return err
			}
			title, when := skillIndexFromRaw(raw, name)
			out = append(out, SkillIndex{Name: name, Title: title, When: when, Personal: personal, Trial: trial})
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("查询用户 Skill 索引: %w", err)
	}
	return out, nil
}

// SkillForUser 按名加载用户可用的完整 Skill 定义（load_skill 用）：必须是已启用、未删除且已分发给该用户的
// Skill；否则返回 not_found。加载后由调用方用 IntersectSkillCaps 与接收者可调能力、任务卡 allowedCaps 求交。
func (s *Service) SkillForUser(ctx context.Context, userID uuid.UUID, name string) (*SkillDefinition, error) {
	var def *SkillDefinition
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		var id uuid.UUID
		var version int
		var raw string
		var updatedAt time.Time
		var personal, trial bool
		var filesRaw, notesRaw []byte
		err := tx.QueryRow(ctx, `SELECT s.id, s.version, s.spec #>> '{}', s.updated_at, s.scope_level = 'personal', s.trial, s.files, s.notes
FROM platform.skill s
WHERE s.name = $1 AND s.enabled AND s.deleted_at IS NULL AND `+skillUsableSQL("$2"), name, userID).
			Scan(&id, &version, &raw, &updatedAt, &personal, &trial, &filesRaw, &notesRaw)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("Skill")
		}
		if err != nil {
			return err
		}
		var doc skillYAML
		if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
			return fmt.Errorf("解析 Skill %s 的 YAML: %w", name, err)
		}
		title, cerr := skillDisplayTitle(doc.Metadata.Title)
		if cerr != nil || title == "" {
			title = name
		}
		caps := make([]string, 0, len(doc.Spec.Capabilities))
		for _, c := range doc.Spec.Capabilities {
			if t := strings.TrimSpace(c); t != "" {
				caps = append(caps, t)
			}
		}
		resources := make([]string, 0, len(doc.Spec.Resources))
		for _, r := range doc.Spec.Resources {
			if t := strings.TrimSpace(r); t != "" {
				resources = append(resources, t)
			}
		}
		steps, inputs, outputs, _ := validateSkillStructure(doc.Spec.Steps, doc.Spec.Inputs, doc.Spec.Outputs)
		def = &SkillDefinition{
			ID: id, Name: name, Version: version, Title: title, When: strings.TrimSpace(doc.Spec.When),
			Capabilities: caps, Prompt: strings.TrimSpace(doc.Spec.Prompt), Resources: resources, UpdatedAt: updatedAt,
			Personal: personal, Trial: trial, Steps: steps, Inputs: inputs, Outputs: outputs,
		}
		_ = json.Unmarshal(filesRaw, &def.Files)
		_ = json.Unmarshal(notesRaw, &def.Notes)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return def, nil
}

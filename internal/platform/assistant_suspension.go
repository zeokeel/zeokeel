package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 暂停某个员工的个人助理（第 20.6.6 节，ADR-213）：名单存平台设置 assistant.suspended_users，
// 只能经 platform.assistant.suspension.set 修改（settings.update 中只读）；被暂停者调用 personal.chat 返回 forbidden。
// 第 21 章 agent_profile 落地后迁移为其 status 列。

const settingAssistantSuspendedUsers = "assistant.suspended_users"

// assistantSuspension 是暂停名单中的一条。
type assistantSuspension struct {
	UserID uuid.UUID `json:"userId"`
	At     time.Time `json:"at"`
	By     uuid.UUID `json:"by"`
	Note   string    `json:"note,omitempty"`
}

func (s *Service) assistantSuspensionSpecs() []contract.CapabilitySpec {
	entry := outSchema(prop("userId", uuidType)+","+prop("at", dateTime)+","+prop("by", uuidType)+","+prop("note", `{"type":"string"}`),
		"userId", "at", "by")
	list := querySpec("platform.assistant.suspension.list", "查看助理暂停名单",
		"列出被管理员暂停个人助理的员工（按暂停时间升序）。平台管理员看全部；分级管理员只看管辖部门内的员工。",
		"", outSchema(prop("items", `{"type":"array","items":`+entry+`}`), "items"), s.assistantSuspensionList,
		ex("查看暂停名单", `{}`, ""))
	list.Expose = contract.Exposure{UI: true}
	list.Tier = contract.TierHidden
	set := mutationSpec("platform.assistant.suspension.set", "暂停或恢复员工的助理",
		"suspended=true 暂停该员工的个人助理（之后的新对话被拒绝，进行中的任务继续到当前回合结束），false 恢复。重复设置幂等。"+
			"平台管理员可操作任何员工；分级管理员只能操作管辖部门内的员工。",
		contract.RiskMedium, false, prop("userId", uuidType)+","+prop("suspended", `{"type":"boolean"}`)+","+
			prop("note", `{"type":"string","maxLength":500}`),
		outSchema(prop("userId", uuidType)+","+prop("suspended", `{"type":"boolean"}`), "userId", "suspended"),
		[]string{"userId", "suspended"}, s.assistantSuspensionSet,
		ex("暂停示例员工的助理", `{"userId":"`+exAdminUser+`","suspended":false}`, ""))
	set.Expose = contract.Exposure{UI: true}
	set.Tier = contract.TierHidden
	return []contract.CapabilitySpec{list, set}
}

// loadAssistantSuspensions 读取暂停名单；未设置返回空。
func loadAssistantSuspensions(ctx context.Context, tx pgx.Tx) ([]assistantSuspension, error) {
	raw, err := store.GetSetting(ctx, tx, settingAssistantSuspendedUsers)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []assistantSuspension
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("设置 %s 格式错误: %w", settingAssistantSuspendedUsers, err)
	}
	return out, nil
}

// assistantSuspendedErr 在用户被暂停时返回 forbidden（personal.chat 使用）。
func (s *Service) assistantSuspendedErr(ctx context.Context, c *contract.Call, userID uuid.UUID) error {
	suspended := false
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		list, err := loadAssistantSuspensions(ctx, tx)
		if err != nil {
			return err
		}
		suspended = slices.ContainsFunc(list, func(e assistantSuspension) bool { return e.UserID == userID })
		return nil
	})
	if err != nil {
		return err
	}
	if suspended {
		return contract.Errorf(contract.CodeForbidden, "管理员已暂停你的 AI 助理，如有疑问请联系管理员")
	}
	return nil
}

func (s *Service) assistantSuspensionList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if c.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	items := []map[string]any{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		if !admin && sc == nil {
			return contract.Errorf(contract.CodeForbidden, "仅平台管理员或分级管理员可查看助理暂停名单")
		}
		list, err := loadAssistantSuspensions(ctx, tx)
		if err != nil {
			return err
		}
		for _, e := range list {
			if !admin {
				if err := sc.checkUserVisible(ctx, tx, e.UserID); err != nil {
					if contract.AsError(err) != nil {
						continue // 范围外的员工不展示
					}
					return err
				}
			}
			m := map[string]any{"userId": e.UserID, "at": e.At.UTC(), "by": e.By}
			if e.Note != "" {
				m["note"] = e.Note
			}
			items = append(items, m)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: map[string]any{"items": items}, Text: "助理暂停名单"}, nil
}

func (s *Service) assistantSuspensionSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if c.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	var in struct {
		UserID    uuid.UUID `json:"userId"`
		Suspended bool      `json:"suspended"`
		Note      string    `json:"note"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	note := strings.TrimSpace(in.Note)
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !admin && sc == nil {
			return nil, contract.Errorf(contract.CodeForbidden, "仅平台管理员或分级管理员可暂停员工的助理")
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM platform.users WHERE id = $1)`, in.UserID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, notFound("用户")
		}
		if !admin {
			// 与修改用户相同：只能作用于可管理的用户（不能对自己、平台管理员、审计员或同级、上级分级管理员操作，ADR-523）
			if err := sc.checkUserManaged(ctx, tx, in.UserID); err != nil {
				return nil, err
			}
		}
		// 名单整体读改写：按设置键串行化
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('platform.setting:' || $1))`, settingAssistantSuspendedUsers); err != nil {
			return nil, err
		}
		list, err := loadAssistantSuspensions(ctx, tx)
		if err != nil {
			return nil, err
		}
		idx := slices.IndexFunc(list, func(e assistantSuspension) bool { return e.UserID == in.UserID })
		changed := false
		switch {
		case in.Suspended && idx < 0:
			list = append(list, assistantSuspension{UserID: in.UserID, At: s.d.Now().UTC(), By: c.Principal.UserID, Note: note})
			changed = true
		case !in.Suspended && idx >= 0:
			list = slices.Delete(list, idx, idx+1)
			changed = true
		}
		if changed {
			if list == nil {
				list = []assistantSuspension{}
			}
			b, err := json.Marshal(list)
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, settingAssistantSuspendedUsers, string(b)); err != nil {
				return nil, err
			}
		}
		return &outcome{Value: map[string]any{"userId": in.UserID, "suspended": in.Suspended},
			Ident: map[string]any{"userId": in.UserID, "suspended": in.Suspended}}, nil
	})
}

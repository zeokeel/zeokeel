package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 任务级 Skill 加载（第 20.4.4、20.4.7 节）：
//   - 加载状态落库 agent_task.used.skills（[{name, version, loadedAtTurn}]），不依赖内存；
//   - 加载时能力求交：Skill.capabilities ∩ 接收者当前可调能力 ∩ 任务卡 allowedCaps（每次重算）；
//   - tools_version 在工具集变化（加载 / 撤回）时递增，强制下一回合重建 prompt，不命中缓存；
//   - 任务中途 Skill 被撤回/停用/删除时，ReconcileTaskSkills 在下一回合开始前移除并写 skill_revoked 事件。
//
// 本文件不直接做模型调用；由后续 Agent 调度器在回合开始前调用。

// TaskLoadedSkill 是 agent_task.used.skills 的一项。
// Capabilities 是加载时快照的 Skill 声明能力：Skill 之后被停用/撤回时 Reconcile 用它记录 withheld 能力
// （used.revokedSkillCaps），使这些能力不回落基础工具集（20.4.4「剩余回合不再可用其能力」）。
type TaskLoadedSkill struct {
	Name         string   `json:"name"`
	Version      int      `json:"version"`
	LoadedAtTurn int      `json:"loadedAtTurn"`
	Capabilities []string `json:"capabilities,omitempty"`
	// Personal 表示加载的是任务所有者本人的个人技能（ADR-336：不降级任务来源）。
	Personal bool `json:"personal,omitempty"`
}

// taskLoadedTeamSkill 报告已加载的技能中是否有团队技能（非本人个人技能；其 prompt 属外部内容）。
func taskLoadedTeamSkill(skills []TaskLoadedSkill) bool {
	for _, sk := range skills {
		if !sk.Personal {
			return true
		}
	}
	return false
}

// TaskSkillLoad 是一次 LoadTaskSkill 的结果。
type TaskSkillLoad struct {
	Task          *Task
	Skill         *SkillDefinition
	EffectiveCaps []string
	Replayed      bool // 该 Skill 已加载过，本次幂等返回，不递增 tools_version
}

// TaskSkillReconcile 是一次 ReconcileTaskSkills 的结果。
type TaskSkillReconcile struct {
	Task    *Task
	Revoked []string // 本次被移除的 Skill 名称
}

func parseTaskUsedSkills(raw json.RawMessage) ([]TaskLoadedSkill, map[string]json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, nil, fmt.Errorf("解析任务 used: %w", err)
		}
	}
	var skills []TaskLoadedSkill
	if b, ok := m["skills"]; ok && len(bytes.TrimSpace(b)) > 0 && !bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		if err := json.Unmarshal(b, &skills); err != nil {
			return nil, nil, fmt.Errorf("解析任务 used.skills: %w", err)
		}
	}
	return skills, m, nil
}

func marshalTaskUsedSkills(m map[string]json.RawMessage, skills []TaskLoadedSkill) (json.RawMessage, error) {
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	b, err := json.Marshal(skills)
	if err != nil {
		return nil, err
	}
	m["skills"] = b
	out, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func taskHasSkill(skills []TaskLoadedSkill, name string) bool {
	_, ok := loadedSkillVersion(skills, name)
	return ok
}

func loadedSkillVersion(skills []TaskLoadedSkill, name string) (int, bool) {
	for _, sk := range skills {
		if sk.Name == name {
			return sk.Version, true
		}
	}
	return 0, false
}

// receiverCapabilities 返回接收者当前可调能力（第 20.4.4 节）。Catalog 未实现 SkillCapabilityCatalog 时
// 返回空集合（保守：不能证明可调就不加入工具集）；错误向上返回。
func (s *Service) receiverCapabilities(ctx context.Context, task *Task) ([]string, error) {
	cat, ok := s.d.Catalog.(SkillCapabilityCatalog)
	if !ok {
		return nil, nil
	}
	p := &contract.Principal{
		UserID: task.UserID, ClientID: "agent:" + task.ID.String(), Channel: contract.ChannelAgent,
		AllowedCaps: append([]string(nil), task.AllowedCaps...), AgentOrigin: string(task.Origin),
	}
	caps, err := cat.CallableCapabilities(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("读取接收者可调能力: %w", err)
	}
	return caps, nil
}

// LoadTaskSkill 为任务加载一个 Skill（任务级、最多 MaxSkillsPerTask 个）：
//   - 仅 running 任务可加载；Skill 必须已启用且已分发给任务所有者；
//   - 有效能力 = Skill.capabilities ∩ 接收者当前可调能力 ∩ 任务卡 allowedCaps；
//   - 已加载过的同名 Skill 幂等返回（Replayed=true），不递增 tools_version。
func (s *Service) LoadTaskSkill(ctx context.Context, taskID uuid.UUID, name string, turnSeq int) (*TaskSkillLoad, error) {
	name = strings.TrimSpace(name)
	if taskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if name == "" {
		return nil, validationf("name", reasonRequired, "Skill 名称必填")
	}
	if turnSeq < 0 {
		return nil, validationf("turnSeq", reasonInvalid, "turnSeq 不能为负")
	}
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if task.State != TaskRunning {
		return nil, contract.Errorf(contract.CodeConflict, "仅 running 任务可加载 Skill（当前 %s）", task.State)
	}
	skills, _, err := parseTaskUsedSkills(task.Used)
	if err != nil {
		return nil, err
	}
	if loadedVer, ok := loadedSkillVersion(skills, name); ok {
		def, err := s.SkillForUser(ctx, task.UserID, name)
		if err != nil {
			return nil, err
		}
		if def.Version != loadedVer {
			return nil, contract.Errorf(contract.CodeConflict, "Skill %s 已更新为新版本（v%d → v%d），请先执行 ReconcileTaskSkills 再重新加载", name, loadedVer, def.Version)
		}
		var visible bool
		if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var verr error
			visible, verr = skillVisibleForTask(ctx, tx, task.UserID, name, def.Version)
			return verr
		}); err != nil {
			return nil, err
		}
		if !visible {
			return nil, contract.Errorf(contract.CodeConflict, "Skill %s 已停用或撤回，请先执行 ReconcileTaskSkills", name)
		}
		recv, err := s.receiverCapabilities(ctx, task)
		if err != nil {
			return nil, err
		}
		return &TaskSkillLoad{Task: task, Skill: def, EffectiveCaps: IntersectSkillCaps(def.Capabilities, recv, task.AllowedCaps), Replayed: true}, nil
	}
	if len(skills) >= MaxSkillsPerTask {
		return nil, contract.Errorf(contract.CodeConflict, "单任务最多同时加载 %d 个 Skill", MaxSkillsPerTask)
	}
	def, err := s.SkillForUser(ctx, task.UserID, name)
	if err != nil {
		return nil, err
	}
	recv, err := s.receiverCapabilities(ctx, task)
	if err != nil {
		return nil, err
	}
	effective := IntersectSkillCaps(def.Capabilities, recv, task.AllowedCaps)

	var out *TaskSkillLoad
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		locked, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		if locked.State != TaskRunning {
			return contract.Errorf(contract.CodeConflict, "仅 running 任务可加载 Skill（当前 %s）", locked.State)
		}
		curSkills, usedMap, err := parseTaskUsedSkills(locked.Used)
		if err != nil {
			return err
		}
		if loadedVer, ok := loadedSkillVersion(curSkills, name); ok {
			if loadedVer != def.Version {
				return contract.Errorf(contract.CodeConflict, "Skill %s 已更新为新版本（v%d → v%d），请先执行 ReconcileTaskSkills 再重新加载", name, loadedVer, def.Version)
			}
			visible, verr := skillVisibleForTask(ctx, tx, locked.UserID, name, def.Version)
			if verr != nil {
				return verr
			}
			if !visible {
				return contract.Errorf(contract.CodeConflict, "Skill %s 已停用或撤回，请先执行 ReconcileTaskSkills", name)
			}
			out = &TaskSkillLoad{Task: locked, Skill: def, EffectiveCaps: effective, Replayed: true}
			return nil
		}
		if len(curSkills) >= MaxSkillsPerTask {
			return contract.Errorf(contract.CodeConflict, "单任务最多同时加载 %d 个 Skill", MaxSkillsPerTask)
		}
		// 锁内复核：预读之后 Skill 可能被停用/换版/撤回；只有当前启用的仍是同一版本时才允许加载。
		visible, err := skillVisibleForTask(ctx, tx, locked.UserID, name, def.Version)
		if err != nil {
			return err
		}
		if !visible {
			return contract.Errorf(contract.CodeConflict, "Skill %s 的版本或分发已变化，请重试", name)
		}
		curSkills = append(curSkills, TaskLoadedSkill{Name: name, Version: def.Version, LoadedAtTurn: turnSeq, Capabilities: append([]string(nil), def.Capabilities...), Personal: def.Personal})
		used, err := marshalTaskUsedSkills(usedMap, curSkills)
		if err != nil {
			return fmt.Errorf("编码任务 used: %w", err)
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = $2::jsonb, tools_version = tools_version + 1,
 updated_at = GREATEST(updated_at, $3) WHERE id = $1`, taskID, string(used), now); err != nil {
			return fmt.Errorf("更新任务 Skill 状态: %w", err)
		}
		if _, err := s.appendTaskEventTx(ctx, tx, taskID, TaskEventSkillLoaded, map[string]any{
			"name": name, "version": def.Version, "loadedAtTurn": turnSeq, "effectiveCaps": effective,
		}, now); err != nil {
			return err
		}
		updated, err := s.loadTaskTx(ctx, tx, taskID, false)
		if err != nil {
			return err
		}
		out = &TaskSkillLoad{Task: updated, Skill: def, EffectiveCaps: effective}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// skillVisibleForTask 报告已加载的 Skill（按加载时的 name + version）当前是否仍启用且仍分发给任务所有者。
func skillVisibleForTask(ctx context.Context, tx pgx.Tx, userID uuid.UUID, name string, version int) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.skill s
WHERE s.name = $1 AND s.version = $2 AND s.enabled AND s.deleted_at IS NULL AND `+skillUsableSQL("$3")+`)`, name, version, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("检查任务 Skill 可见性: %w", err)
	}
	return ok, nil
}

// ReconcileTaskSkills 在回合开始前核对任务已加载的 Skill：若 Skill 已被撤回、停用、删除或版本已被替换，
// 则从 agent_task.used.skills 移除、递增 tools_version 并写 skill_revoked 事件（不打断正在进行的回合）。
// 返回被移除的 Skill 名称；没有变化时返回当前任务且不写事件。
func (s *Service) ReconcileTaskSkills(ctx context.Context, taskID uuid.UUID, turnSeq int) (*TaskSkillReconcile, error) {
	if taskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if turnSeq < 0 {
		return nil, validationf("turnSeq", reasonInvalid, "turnSeq 不能为负")
	}
	var out *TaskSkillReconcile
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		if task.State.IsTerminal() {
			out = &TaskSkillReconcile{Task: task}
			return nil
		}
		skills, usedMap, err := parseTaskUsedSkills(task.Used)
		if err != nil {
			return err
		}
		if len(skills) == 0 {
			out = &TaskSkillReconcile{Task: task}
			return nil
		}
		kept := make([]TaskLoadedSkill, 0, len(skills))
		var revoked []string
		var revokedCaps []string
		for _, sk := range skills {
			ok, err := skillVisibleForTask(ctx, tx, task.UserID, sk.Name, sk.Version)
			if err != nil {
				return err
			}
			if ok {
				kept = append(kept, sk)
				continue
			}
			revoked = append(revoked, sk.Name)
			// 记录该 Skill 声明的能力为 withheld（不回落基础工具集）；旧数据无 Capabilities 时尽力从当前定义补齐。
			caps := sk.Capabilities
			if len(caps) == 0 {
				if def, derr := s.SkillForUser(ctx, task.UserID, sk.Name); derr == nil {
					caps = def.Capabilities
				}
			}
			for _, c := range caps {
				if c = trimAgentCap(c); c != "" && !slices.Contains(revokedCaps, c) {
					revokedCaps = append(revokedCaps, c)
				}
			}
		}
		if len(revoked) == 0 {
			out = &TaskSkillReconcile{Task: task}
			return nil
		}
		if len(revokedCaps) > 0 {
			prev := parseAgentWithheldCaps(usedMap["revokedSkillCaps"])
			merged := append([]string{}, prev...)
			for _, c := range revokedCaps {
				if !slices.Contains(merged, c) {
					merged = append(merged, c)
				}
			}
			if b, merr := json.Marshal(merged); merr == nil {
				usedMap["revokedSkillCaps"] = b
			}
		}
		used, err := marshalTaskUsedSkills(usedMap, kept)
		if err != nil {
			return fmt.Errorf("编码任务 used: %w", err)
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = $2::jsonb, tools_version = tools_version + 1,
 updated_at = GREATEST(updated_at, $3) WHERE id = $1`, taskID, string(used), now); err != nil {
			return fmt.Errorf("更新任务 Skill 状态: %w", err)
		}
		if _, err := s.appendTaskEventTx(ctx, tx, taskID, TaskEventSkillRevoked, map[string]any{
			"names": revoked, "turnSeq": turnSeq,
		}, now); err != nil {
			return err
		}
		updated, err := s.loadTaskTx(ctx, tx, taskID, false)
		if err != nil {
			return err
		}
		out = &TaskSkillReconcile{Task: updated, Revoked: revoked}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

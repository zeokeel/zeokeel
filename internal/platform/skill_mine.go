package platform

import (
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 我的技能（第 21.3.9 节，ADR-335～338）：platform.skill.mine.*（仅界面、本人）、
// platform.skill.personal.overview / platform.skill.promote（平台管理员）、platform.skill.step.confirm（需人工确认的步骤）。

//go:embed skill_mine.sql
var skillMineSQLText string

var skillMineSQL = parseNamedSQL(skillMineSQLText)

func skillMineQ(name string) string {
	q := namedQ(skillMineSQL, "skill_mine.sql", name)
	return strings.ReplaceAll(q, "/*GRANTED*/", skillGrantMatchSQL("s.id", "$1"))
}

// skillMineItem 是 "我的技能" 列表中的一项。
type skillMineItem struct {
	ID             uuid.UUID  `json:"id"`
	Name           string     `json:"name"` // 技能标识（输入框 / 引用与 load_skill 用；界面不显示）
	Title          string     `json:"title"`
	Description    string     `json:"description,omitempty"`
	When           string     `json:"when"`
	Source         string     `json:"source"` // mine | team
	ScopeLevel     string     `json:"scopeLevel"`
	OwnerDeptID    *uuid.UUID `json:"ownerDeptId"`
	Status         string     `json:"status"` // enabled | trial | disabled（对本人的生效状态）
	ShareRequested bool       `json:"shareRequested"`
	FileCount      int        `json:"fileCount"`
	NoteCount      int        `json:"noteCount"`
	StepCount      int        `json:"stepCount"`
	LastSuccessAt  *time.Time `json:"lastSuccessAt"`
	Stale          bool       `json:"stale"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

// skillMineDetail 是单个技能的详情（编辑器用）。
type skillMineDetail struct {
	skillMineItem
	Instructions          string        `json:"instructions"`
	Steps                 []skillStep   `json:"steps"`
	Inputs                []skillInput  `json:"inputs"`
	Outputs               []skillOutput `json:"outputs"`
	Files                 []skillFile   `json:"files"`
	Notes                 []skillNote   `json:"notes"`
	Capabilities          []string      `json:"capabilities"`
	SourceConversationIDs []string      `json:"sourceConversationIds"`
	SourceTaskIDs         []string      `json:"sourceTaskIds"`
}

type skillSource struct {
	ConversationIDs []string `json:"conversationIds,omitempty"`
	TaskIDs         []string `json:"taskIds,omitempty"`
}

// skillMineStatus 计算对本人的生效状态。
func skillMineStatus(personal, enabled, trial, prefDisabled bool) string {
	switch {
	case personal && !enabled, !personal && prefDisabled:
		return "disabled"
	case trial:
		return "trial"
	}
	return "enabled"
}

// skillIsStale：未停用、且最近一次成功使用（从未使用则按创建时间）早于 90 天。
func skillIsStale(status string, lastSuccess *time.Time, createdAt, now time.Time) bool {
	if status == "disabled" {
		return false
	}
	ref := createdAt
	if lastSuccess != nil {
		ref = *lastSuccess
	}
	return now.Sub(ref) > skillStaleDays*24*time.Hour
}

type skillMineRowScan struct {
	item  skillMineItem
	name  string
	spec  string
	files []byte
	notes []byte
	src   []byte
}

func (s *Service) scanSkillMine(row pgx.Row, detail bool) (*skillMineRowScan, error) {
	var r skillMineRowScan
	var version int
	var enabled, trial, prefDisabled bool
	dest := []any{&r.item.ID, &r.name, &version, &r.item.ScopeLevel, &r.item.OwnerDeptID, &r.spec, &enabled, &trial,
		&r.item.FileCount, &r.item.NoteCount, &r.item.ShareRequested, &r.item.CreatedAt, &r.item.UpdatedAt, &prefDisabled, &r.item.LastSuccessAt}
	if detail {
		dest = append(dest, &r.files, &r.notes, &r.src)
	}
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("技能")
		}
		return nil, err
	}
	personal := r.item.ScopeLevel == skillScopePersonal
	r.item.Source = "team"
	if personal {
		r.item.Source = "mine"
	}
	r.item.Name = r.name
	r.item.Status = skillMineStatus(personal, enabled, trial, prefDisabled)
	var doc skillYAML
	_ = yaml.Unmarshal([]byte(r.spec), &doc)
	title, cerr := skillDisplayTitle(doc.Metadata.Title)
	if cerr != nil || title == "" {
		title = r.name
	}
	r.item.Title, r.item.Description, r.item.When = title, strings.TrimSpace(doc.Metadata.Description), strings.TrimSpace(doc.Spec.When)
	r.item.StepCount = len(doc.Spec.Steps)
	if !personal {
		r.item.FileCount, r.item.NoteCount = 0, 0 // 团队技能的附件与笔记只给模型，不在员工页展开
	}
	r.item.Stale = skillIsStale(r.item.Status, r.item.LastSuccessAt, r.item.CreatedAt, s.d.Now())
	return &r, nil
}

func (r *skillMineRowScan) detail() skillMineDetail {
	var doc skillYAML
	_ = yaml.Unmarshal([]byte(r.spec), &doc)
	steps, inputs, outputs, _ := validateSkillStructure(doc.Spec.Steps, doc.Spec.Inputs, doc.Spec.Outputs)
	d := skillMineDetail{skillMineItem: r.item, Steps: steps, Inputs: inputs, Outputs: outputs,
		Files: []skillFile{}, Notes: []skillNote{}, Capabilities: []string{}, SourceConversationIDs: []string{}, SourceTaskIDs: []string{}}
	if r.item.Source == "mine" {
		d.Instructions = strings.TrimSpace(doc.Spec.Prompt)
		_ = json.Unmarshal(r.files, &d.Files)
		_ = json.Unmarshal(r.notes, &d.Notes)
		var src skillSource
		if json.Unmarshal(r.src, &src) == nil {
			d.SourceConversationIDs = append(d.SourceConversationIDs, src.ConversationIDs...)
			d.SourceTaskIDs = append(d.SourceTaskIDs, src.TaskIDs...)
		}
		if d.Files == nil {
			d.Files = []skillFile{}
		}
		if d.Notes == nil {
			d.Notes = []skillNote{}
		}
	} else {
		for _, c := range doc.Spec.Capabilities {
			if c = strings.TrimSpace(c); c != "" && c != SkillStepConfirmCap {
				d.Capabilities = append(d.Capabilities, c)
			}
		}
	}
	return d
}

func (s *Service) loadSkillMine(ctx context.Context, tx pgx.Tx, userID, id uuid.UUID) (skillMineDetail, error) {
	r, err := s.scanSkillMine(tx.QueryRow(ctx, skillMineQ("skill_mine_get"), userID, id), true)
	if err != nil {
		return skillMineDetail{}, err
	}
	return r.detail(), nil
}

// ---- handlers ----

func requireUser(c *contract.Call) error {
	if c.Principal == nil || c.Principal.UserID == uuid.Nil {
		return contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	return nil
}

func (s *Service) skillMineList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := requireUser(c); err != nil {
		return nil, err
	}
	items := []skillMineItem{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, skillMineQ("skill_mine_list"), c.Principal.UserID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := s.scanSkillMine(rows, false)
			if err != nil {
				return err
			}
			items = append(items, r.item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	mine := 0
	for _, it := range items {
		if it.Source == "mine" {
			mine++
		}
	}
	return &contract.Result{Value: map[string]any{"items": items, "mineCount": mine, "mineLimit": personalSkillMaxPerUser}, Text: "我的技能"}, nil
}

func (s *Service) skillMineGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeSkillID(c)
	if err != nil {
		return nil, err
	}
	if err := requireUser(c); err != nil {
		return nil, err
	}
	var out skillMineDetail
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.loadSkillMine(ctx, tx, c.Principal.UserID, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

type skillMineSaveIn struct {
	ID *uuid.UUID `json:"id"`
	personalSkillForm
	Status                string   `json:"status"`
	SourceConversationIDs []string `json:"sourceConversationIds"`
	SourceTaskIDs         []string `json:"sourceTaskIds"`
}

func statusFlags(status string) (enabled, trial bool, cerr *contract.Error) {
	switch status {
	case "", "enabled":
		return true, false, nil
	case "trial":
		return true, true, nil
	case "disabled":
		return false, false, nil
	}
	return false, false, validation("status", reasonInvalid, "status 只能是 enabled、trial 或 disabled")
}

// newPersonalSkillName 生成个人技能的内部名 personal-<12 位十六进制>（取新 UUID 的随机段）。
func (s *Service) newPersonalSkillName() string {
	id := s.d.NewID()
	return personalSkillNamePrefix + hex.EncodeToString(id[10:16])
}

func cleanIDs(ids []string, max int) []string {
	out := []string{}
	for _, v := range ids {
		if u, err := uuid.Parse(strings.TrimSpace(v)); err == nil && len(out) < max {
			out = append(out, u.String())
		}
	}
	return out
}

func (s *Service) skillMineSave(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in skillMineSaveIn
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := requireUser(c); err != nil {
		return nil, err
	}
	if cerr := in.validate(); cerr != nil {
		return nil, cerr
	}
	enabled, trial, cerr := statusFlags(in.Status)
	if cerr != nil {
		return nil, cerr
	}
	var src []byte
	if conv, tasks := cleanIDs(in.SourceConversationIDs, 5), cleanIDs(in.SourceTaskIDs, 10); len(conv)+len(tasks) > 0 {
		src, _ = json.Marshal(skillSource{ConversationIDs: conv, TaskIDs: tasks})
	}
	files, _ := json.Marshal(nonNilFiles(in.Files))
	notes, _ := json.Marshal(nonNilNotes(in.Notes))
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		apiGroup, err := store.GetSettingString(ctx, tx, store.SettingAPIGroup)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		var id uuid.UUID
		if in.ID == nil {
			var n int
			if err := tx.QueryRow(ctx, skillMineQ("skill_mine_count"), me).Scan(&n); err != nil {
				return nil, err
			}
			if n >= personalSkillMaxPerUser {
				e := contract.Errorf(contract.CodeConflict, "个人技能最多 %d 个", personalSkillMaxPerUser)
				e.Hint = "删除不再使用的技能后再新建"
				return nil, e
			}
			id = s.d.NewID()
			name := s.newPersonalSkillName()
			spec := buildPersonalSkillYAML(apiGroup, name, in.personalSkillForm)
			if _, cerr := parseAndValidateSkill(apiGroup, name, spec); cerr != nil {
				return nil, cerr
			}
			if _, err := tx.Exec(ctx, skillMineQ("skill_mine_insert"), id, name, me, spec, enabled, trial, string(files), string(notes), skillSourceArg(src), now); err != nil {
				return nil, err
			}
		} else {
			id = *in.ID
			var name string
			var version int
			var curEnabled, curTrial bool
			var curNotes []byte
			err := tx.QueryRow(ctx, skillMineQ("skill_mine_lock_personal"), me, id).Scan(&name, &version, &curEnabled, &curTrial, &curNotes)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, notFound("技能")
			}
			if err != nil {
				return nil, err
			}
			if in.Status == "" {
				enabled, trial = curEnabled, curTrial
			}
			spec := buildPersonalSkillYAML(apiGroup, name, in.personalSkillForm)
			if _, cerr := parseAndValidateSkill(apiGroup, name, spec); cerr != nil {
				return nil, cerr
			}
			if _, err := tx.Exec(ctx, skillMineQ("skill_mine_update"), id, spec, enabled, trial, string(files), string(notes), skillSourceArg(src), now); err != nil {
				return nil, err
			}
		}
		out, err := s.loadSkillMine(ctx, tx, me, id)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"id": id}}, nil
	})
}

func skillSourceArg(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

func nonNilFiles(f []skillFile) []skillFile {
	if f == nil {
		return []skillFile{}
	}
	return f
}

func nonNilNotes(n []skillNote) []skillNote {
	if n == nil {
		return []skillNote{}
	}
	return n
}

func (s *Service) skillMineSetStatus(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID     uuid.UUID `json:"id"`
		Status string    `json:"status"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := requireUser(c); err != nil {
		return nil, err
	}
	enabled, trial, cerr := statusFlags(in.Status)
	if cerr != nil || in.Status == "" {
		return nil, validation("status", reasonInvalid, "status 只能是 enabled、trial 或 disabled")
	}
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := s.loadSkillMine(ctx, tx, me, in.ID)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		if cur.Source == "mine" {
			if _, err := tx.Exec(ctx, skillMineQ("skill_mine_set_status"), in.ID, enabled, trial, now); err != nil {
				return nil, err
			}
		} else {
			if in.Status == "trial" {
				return nil, validation("status", reasonInvalid, "团队分发的技能只能启用或停用")
			}
			var name string
			if err := tx.QueryRow(ctx, `SELECT name FROM platform.skill WHERE id = $1`, in.ID).Scan(&name); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, skillMineQ("skill_pref_set_disabled"), me, name, !enabled, now); err != nil {
				return nil, err
			}
		}
		out, err := s.loadSkillMine(ctx, tx, me, in.ID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"id": in.ID, "status": in.Status}}, nil
	})
}

func (s *Service) skillMineDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeSkillID(c)
	if err != nil {
		return nil, err
	}
	if err := requireUser(c); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := s.loadSkillMine(ctx, tx, me, id)
		if err != nil {
			return nil, err
		}
		if cur.Source != "mine" {
			return nil, validation("id", reasonInvalid, "团队分发的技能不能删除，可以停用")
		}
		if _, err := tx.Exec(ctx, skillMineQ("skill_mine_delete"), id, s.d.Now()); err != nil {
			return nil, err
		}
		v := map[string]any{"id": id, "deleted": true}
		return &outcome{Value: v, Ident: v}, nil
	})
}

func (s *Service) skillMineShare(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID     uuid.UUID `json:"id"`
		Cancel bool      `json:"cancel"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := requireUser(c); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := s.loadSkillMine(ctx, tx, me, in.ID)
		if err != nil {
			return nil, err
		}
		if cur.Source != "mine" {
			return nil, validation("id", reasonInvalid, "只能分享自己创建的技能")
		}
		if _, err := tx.Exec(ctx, skillMineQ("skill_mine_share"), in.ID, !in.Cancel, s.d.Now()); err != nil {
			return nil, err
		}
		out, err := s.loadSkillMine(ctx, tx, me, in.ID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"id": in.ID, "cancel": in.Cancel}}, nil
	})
}

// ---- 管理员：个人技能概况与提升（ADR-338） ----

type skillShareRequest struct {
	ID          uuid.UUID `json:"id"`
	Title       string    `json:"title"`
	When        string    `json:"when"`
	OwnerID     uuid.UUID `json:"ownerId"`
	OwnerName   string    `json:"ownerName"`
	RequestedAt time.Time `json:"requestedAt"`
}

func (s *Service) skillPersonalOverview(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	out := struct {
		Total         int                 `json:"total"`
		Owners        int                 `json:"owners"`
		ShareRequests []skillShareRequest `json:"shareRequests"`
	}{ShareRequests: []skillShareRequest{}}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, skillMineQ("skill_personal_overview")).Scan(&out.Total, &out.Owners); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, skillMineQ("skill_personal_share_requests"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r skillShareRequest
			var name, raw string
			if err := rows.Scan(&r.ID, &name, &raw, &r.OwnerID, &r.OwnerName, &r.RequestedAt); err != nil {
				return err
			}
			r.Title, r.When = skillIndexFromRaw(raw, name)
			out.ShareRequests = append(out.ShareRequests, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) skillPromote(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID   uuid.UUID `json:"id"`
		Name string    `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := requireUser(c); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if cerr := validateAdminSkillName(name); cerr != nil {
		return nil, cerr
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var raw string
		var files, notes []byte
		var trial bool
		err := tx.QueryRow(ctx, skillMineQ("skill_personal_lock_shared"), in.ID).Scan(&raw, &files, &notes, &trial)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("分享申请")
		}
		if err != nil {
			return nil, err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.skill WHERE name = $1 AND deleted_at IS NULL)`, name).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, validation("name", reasonDuplicate, "已有同名技能，请换一个名称")
		}
		var next int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) + 1 FROM platform.skill WHERE name = $1`, name).Scan(&next); err != nil {
			return nil, err
		}
		apiGroup, err := store.GetSettingString(ctx, tx, store.SettingAPIGroup)
		if err != nil {
			return nil, err
		}
		spec := renameSkillYAML(raw, name)
		if _, cerr := parseAndValidateSkill(apiGroup, name, spec); cerr != nil {
			return nil, cerr
		}
		newID := s.d.NewID()
		now := s.d.Now()
		if _, err := tx.Exec(ctx, skillMineQ("skill_promote_insert"), newID, name, next, spec, string(files), string(notes), in.ID, c.Principal.UserID, now); err != nil {
			if isSkillUniqueViolation(err) {
				return nil, validation("name", reasonDuplicate, "已有同名技能，请换一个名称")
			}
			return nil, err
		}
		if _, err := tx.Exec(ctx, skillMineQ("skill_mine_share"), in.ID, false, now); err != nil {
			return nil, err
		}
		out, err := loadSkillOut(ctx, tx, newID, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"id": newID, "name": name, "from": in.ID}}, nil
	})
}

// renameSkillYAML 把技能 YAML 的 metadata.name 改为 name（逐行替换 metadata 下的第一处 name）。
func renameSkillYAML(raw, name string) string {
	lines := strings.Split(raw, "\n")
	inMeta := false
	for i, l := range lines {
		if strings.HasPrefix(l, "metadata:") {
			inMeta = true
			continue
		}
		if inMeta && len(l) > 0 && l[0] != ' ' {
			break
		}
		if inMeta && strings.HasPrefix(strings.TrimSpace(l), "name:") {
			indent := l[:len(l)-len(strings.TrimLeft(l, " "))]
			lines[i] = indent + "name: " + name
			break
		}
	}
	return strings.Join(lines, "\n")
}

// ---- 需人工确认的步骤（Confirm=human，复用现有确认卡） ----

func (s *Service) skillStepConfirm(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Skill   string `json:"skill"`
		Step    int    `json:"step"`
		Summary string `json:"summary"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := requireUser(c); err != nil {
		return nil, err
	}
	// 走到 handler 说明员工已在确认卡上同意（registry 按 Confirm=human 拦截并等待本人确认）。
	v := map[string]any{"confirmed": true, "skill": in.Skill, "step": in.Step, "summary": truncateRunes(strings.TrimSpace(in.Summary), 500)}
	return &contract.Result{Value: v, Text: "员工已确认：" + truncateRunes(strings.TrimSpace(in.Summary), 200)}, nil
}

// RecordSkillSuccess 记录任务成功结束时已加载技能的最近一次成功使用（ADR-336）；失败只记日志，不影响任务。
func (s *Service) recordSkillSuccess(ctx context.Context, task *Task) {
	if task == nil {
		return
	}
	skills, _, err := parseTaskUsedSkills(task.Used)
	if err != nil || len(skills) == 0 {
		return
	}
	names := make([]string, 0, len(skills))
	for _, sk := range skills {
		names = append(names, sk.Name)
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := s.platformWrite(bg, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, skillMineQ("skill_pref_record_success"), task.UserID, names, s.d.Now())
		return err
	}); err != nil && s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, "记录技能最近成功使用失败", "taskId", task.ID.String(), "err", err)
	}
}

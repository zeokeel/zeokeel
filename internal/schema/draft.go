package schema

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Version 是 DSL 版本或草稿的对外表示。Source 是按 content 中资源顺序拼接的多文档 YAML。
type Version struct {
	ID          uuid.UUID         `json:"id"`
	VersionNo   *int              `json:"versionNo"`
	ParentNo    *int              `json:"parentNo"`
	Status      string            `json:"status"`
	ContentHash string            `json:"contentHash"`
	Content     json.RawMessage   `json:"content,omitempty"`
	Sources     map[string]string `json:"sources,omitempty"`
	Source      string            `json:"source,omitempty"`
	MigrationID *string           `json:"migrationId,omitempty"`
	UpdatedBy   uuid.UUID         `json:"updatedBy"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	PublishedBy *uuid.UUID        `json:"publishedBy,omitempty"`
	PublishedAt *time.Time        `json:"publishedAt,omitempty"`
	// Summary 是业务语言的变更摘要（只在 dsl.versions 中填写，ADR-043）。
	Summary string `json:"summary,omitempty"`
}

func toVersion(v *sysdb.Version, withContent bool) *Version {
	out := &Version{ID: v.ID, VersionNo: v.VersionNo, ParentNo: v.ParentNo, Status: v.Status, ContentHash: v.ContentHash,
		MigrationID: v.MigrationID, UpdatedBy: v.UpdatedBy, UpdatedAt: v.UpdatedAt, PublishedBy: v.PublishedBy, PublishedAt: v.PublishedAt}
	if withContent {
		out.Content, out.Sources = v.Content, v.Sources
		out.Source = JoinSources(v.Content, v.Sources)
	}
	return out
}

type contentDoc struct {
	Resources []struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"metadata"`
	} `json:"resources"`
}

// JoinSources 按 content 中的资源顺序拼接 sources 为多文档 YAML（jsonb 不保存键顺序，类型化 DSL 必须从 sources 重建）。
func JoinSources(content []byte, sources map[string]string) string {
	var c contentDoc
	_ = json.Unmarshal(content, &c)
	parts := make([]string, 0, len(c.Resources))
	for _, r := range c.Resources {
		if s, ok := sources[r.Metadata.ID]; ok {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "---\n")
}

// previousIDs 返回已发布 content 中各资源的稳定 ID（键 "<kind>/<name>"）。
func previousIDs(content []byte) map[string]string {
	var c contentDoc
	_ = json.Unmarshal(content, &c)
	out := map[string]string{}
	for _, r := range c.Resources {
		out[r.Kind+"/"+r.Metadata.Name] = r.Metadata.ID
	}
	return out
}

// SaveResult 是保存草稿的结果。语义错误不阻止保存（编辑器需要保存中间状态），Valid 与 Diagnostics 给出校验结果。
type SaveResult struct {
	ID          uuid.UUID        `json:"id"`
	ContentHash string           `json:"contentHash"`
	UpdatedAt   time.Time        `json:"updatedAt"`
	Valid       bool             `json:"valid"`
	Diagnostics dsl.Diagnostics  `json:"diagnostics"`
	AssignedIDs []dsl.AssignedID `json:"assignedIds"`
	// TestEnvSyncQueued 表示已为测试环境入队（或合并到已排队的）同步任务（v2，第 6.20.2 节）。
	TestEnvSyncQueued bool `json:"testEnvSyncQueued"`
}

// SaveDraft 整份保存草稿（第 5.16 节）：改写组名为本部署组名、为缺少稳定 ID 的元素分配 ID，
// 语法错误或缺少 ID 时不保存（validation_failed），其余诊断随结果返回。
func (s *Service) SaveDraft(ctx context.Context, key string, actor uuid.UUID, src []byte) (*SaveResult, error) {
	return s.SaveDraftWith(ctx, key, actor, SaveInput{Source: string(src)})
}

// validateDocs 执行第 5.16 节第 1–6 步：要求全部稳定 ID、与已发布版本的 ID 一致。
func (s *Service) validateDocs(ctx context.Context, tx pgx.Tx, n store.AppNames, key string, docs []*dsl.Document, ds dsl.Diagnostics) (*dsl.Result, error) {
	opts, err := s.validateOptions(ctx, tx, n, key)
	if err != nil {
		return nil, err
	}
	return dsl.ValidateDocuments(docs, ds, opts), nil
}

// validateOptions 返回保存草稿时的校验选项（含上一发布版本的稳定 ID 与名字保留期）。
func (s *Service) validateOptions(ctx context.Context, tx pgx.Tx, n store.AppNames, key string) (dsl.Options, error) {
	opts := s.options(key)
	opts.RequireIDs = true
	st, err := sysdb.GetState(ctx, tx, n)
	if err != nil {
		return opts, err
	}
	if st.PublishedVersionNo != nil {
		v, err := sysdb.GetVersion(ctx, tx, n, *st.PublishedVersionNo)
		if err != nil {
			return opts, err
		}
		opts.PreviousIDs = previousIDs(v.Content)
	}
	if opts.NameHolds, err = nameHolds(ctx, tx, n, opts.Now); err != nil {
		return opts, err
	}
	return opts, nil
}

func diagError(msg string, ds dsl.Diagnostics) error {
	e := contract.Errorf(contract.CodeValidationFailed, "%s：%s", msg, ds.Errors().Error())
	e.Details = map[string]any{"diagnostics": ds}
	return e
}

func mapNotFound(err error, what string) error {
	if errors.Is(err, store.ErrNotFound) {
		return contract.Errorf(contract.CodeNotFound, "%s不存在", what)
	}
	return err
}

// GetDraft 返回当前草稿。
func (s *Service) GetDraft(ctx context.Context, key string) (*Version, error) {
	var out *Version
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		v, err := sysdb.GetDraft(ctx, tx, n)
		if err != nil {
			return mapNotFound(err, "草稿")
		}
		out = toVersion(v, true)
		return nil
	})
	return out, err
}

// GetDSL 返回指定版本（versionNo = 0 时为当前发布版本）。
func (s *Service) GetDSL(ctx context.Context, key string, versionNo int) (*Version, error) {
	var out *Version
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if versionNo == 0 {
			st, err := sysdb.GetState(ctx, tx, n)
			if err != nil {
				return err
			}
			if st.PublishedVersionNo == nil {
				return contract.Errorf(contract.CodeNotFound, "应用尚未发布")
			}
			versionNo = *st.PublishedVersionNo
		}
		v, err := sysdb.GetVersion(ctx, tx, n, versionNo)
		if err != nil {
			return mapNotFound(err, fmt.Sprintf("DSL 版本 %d ", versionNo))
		}
		out = toVersion(v, true)
		return nil
	})
	return out, err
}

// Versions 返回版本历史（版本号降序）。
func (s *Service) Versions(ctx context.Context, key string, limit int) ([]*Version, error) {
	var out []*Version
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		vs, err := sysdb.ListVersions(ctx, tx, n, limit)
		if err != nil {
			return err
		}
		for i := range vs {
			out = append(out, toVersion(&vs[i], false))
		}
		return summarizeVersions(ctx, tx, n, out)
	})
	return out, err
}

// ValidateResult 是草稿校验的结果。
type ValidateResult struct {
	Valid       bool            `json:"valid"`
	Diagnostics dsl.Diagnostics `json:"diagnostics"`
	// Candidate 只在校验候选（sources / remove，第 5.17 节 v2）时输出。
	Candidate *Candidate `json:"candidate,omitempty"`
}

// Validate 对当前草稿执行第 5.16 节第 1–6 步。
func (s *Service) Validate(ctx context.Context, key string) (*ValidateResult, error) {
	var out *ValidateResult
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		d, err := sysdb.GetDraft(ctx, tx, n)
		if err != nil {
			return mapNotFound(err, "草稿")
		}
		docs, ds := dsl.Parse([]byte(JoinSources(d.Content, d.Sources)))
		r, err := s.validateDocs(ctx, tx, n, key, docs, ds)
		if err != nil {
			return err
		}
		out = &ValidateResult{Valid: r.OK(), Diagnostics: r.Diagnostics}
		if out.Diagnostics == nil {
			out.Diagnostics = dsl.Diagnostics{}
		}
		return nil
	})
	return out, err
}

// ResourceChange 是资源级差异。
type ResourceChange struct {
	Change string `json:"change"` // added | removed | modified
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	ID     string `json:"id"`
}

// PlanResult 是 dsl.draft.plan 的结果。
type PlanResult struct {
	Risk string `json:"risk"`
	// Summary 是面向业务用户的一句话摘要（变更数量与对已有数据的影响，不含表名、SQL，ADR-040）。
	Summary     string           `json:"summary"`
	Text        string           `json:"text"`
	Executable  bool             `json:"executable"` // 全部步骤在当前版本可执行且没有阻止项
	Changes     []ResourceChange `json:"changes"`
	Plan        *plan.Plan       `json:"plan"`
	ContentHash string           `json:"contentHash"`
	// Rehearsal 是预演报告（dsl.draft.plan 的 rehearse 选项，第 6.6.5 节）。
	Rehearsal *exec.Rehearsal `json:"rehearsal,omitempty"`

	rehearse exec.RehearseInput // 预演所需的当前与目标模型（不输出）
}

// RehearsalSampleRows 是预演时每张表抽样复制的行数（第 6.6.5 节）。
const RehearsalSampleRows = 1000

// PlanOptions 是 dsl.draft.plan 的选项。
type PlanOptions struct {
	Rehearse bool `json:"rehearse"` // 生成计划后在临时 schema 中预演
}

// Plan 为当前草稿生成迁移计划（第 5.16 节第 7–8 步、第 6.6 节）。草稿校验失败时返回 validation_failed。
func (s *Service) Plan(ctx context.Context, key string) (*PlanResult, error) {
	return s.PlanWith(ctx, key, PlanOptions{})
}

// PlanWith 同 Plan；Rehearse 为 true 时在计划生成之后（计划事务之外）预演计划，报告放在 Rehearsal 中。
func (s *Service) PlanWith(ctx context.Context, key string, po PlanOptions) (*PlanResult, error) {
	out, err := s.plan(ctx, key)
	if err != nil || !po.Rehearse {
		return out, err
	}
	in := out.rehearse
	in.Plan, in.SampleRows = out.Plan, RehearsalSampleRows
	if out.Rehearsal, err = s.ex.Rehearse(ctx, in); err != nil {
		return nil, fmt.Errorf("预演迁移计划: %w", err)
	}
	return out, nil
}

func (s *Service) plan(ctx context.Context, key string) (*PlanResult, error) {
	var out *PlanResult
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		d, err := sysdb.GetDraft(ctx, tx, n)
		if err != nil {
			return mapNotFound(err, "草稿")
		}
		out, _, err = s.planDraft(ctx, tx, n, key, d, PublishOptions{}, "")
		return err
	})
	return out, err
}

func (s *Service) planDraft(ctx context.Context, tx pgx.Tx, n store.AppNames, key string, d *sysdb.Version, po PublishOptions,
	migrationID string) (*PlanResult, *sysdb.State, error) {
	docs, ds := dsl.Parse([]byte(JoinSources(d.Content, d.Sources)))
	opts, err := s.validateOptions(ctx, tx, n, key)
	if err != nil {
		return nil, nil, err
	}
	// 发布（migrationID 非空）时完整检查，不用保存草稿时的增量缓存（ADR-512）。
	opts.NoIncremental = migrationID != ""
	r := dsl.ValidateDocuments(docs, ds, opts)
	if !r.OK() {
		return nil, nil, diagError("草稿校验失败", r.Diagnostics)
	}
	st, err := sysdb.GetState(ctx, tx, n)
	if err != nil {
		return nil, nil, err
	}
	snap, err := sysdb.GetSnapshot(ctx, tx, n, st.SnapshotNo)
	if err != nil {
		return nil, nil, err
	}
	cur, err := physical.Unmarshal(snap.Model)
	if err != nil {
		return nil, nil, err
	}
	var curApp *dsl.App
	var curContent []byte
	if st.PublishedVersionNo != nil {
		v, err := sysdb.GetVersion(ctx, tx, n, *st.PublishedVersionNo)
		if err != nil {
			return nil, nil, err
		}
		curContent = v.Content
		pr := dsl.ValidateSource([]byte(JoinSources(v.Content, v.Sources)), s.options(key))
		curApp = pr.App
	}
	pol := PolicyFor(n.Env) // 测试环境以测试策略执行（第 6.20.2 节）
	target, err := physical.Compile(r.App, physical.Options{Key: key, Content: d.Content, Policies: s.d.Policies, Prev: cur, Now: s.d.Now(), Expr: s.eng,
		AliasDays: pol.AliasDays})
	if err != nil {
		return nil, nil, fmt.Errorf("编译物理模型: %w", err)
	}
	var biPlan *bi.Plan
	if pol.BI {
		if biPlan, err = biRebuild(key, r.App, cur, target); err != nil {
			return nil, nil, err
		}
	}
	stats, err := tableStats(ctx, tx, n)
	if err != nil {
		return nil, nil, err
	}
	using, err := s.translateUsing(curApp, r.App, key, po.Using)
	if err != nil {
		return nil, nil, err
	}
	popts := plan.Options{Key: key, Timezone: r.App.Application.Spec.Timezone, Stats: stats, MigrationID: migrationID,
		TrashDays: r.App.Application.Spec.TrashDaysOrDefault(), Maintenance: po.Maintenance, ExternalBackupConfirmed: po.ExternalBackupConfirmed,
		EnumMappings: po.EnumMappings, LossyChoices: po.LossyChoices, Using: using, BI: biPlan}
	pol.applyPlan(&popts)
	p, err := plan.Build(diff.Diff(diff.Input{Cur: cur, Target: target, CurApp: curApp, TargetApp: r.App}), target, popts)
	if err != nil {
		return nil, nil, err
	}
	p.ContentHash = d.ContentHash
	changes := resourceChanges(curContent, d.Content)
	return &PlanResult{Risk: string(p.Risk), Summary: publishSummary(changes, p), Text: p.Text(), Executable: p.Supported() && len(p.Blocked) == 0,
		Changes: changes, Plan: p, ContentHash: d.ContentHash,
		rehearse: exec.RehearseInput{Key: key, Timezone: r.App.Application.Spec.Timezone, Cur: cur, CurApp: curApp, Target: target}}, st, nil
}

// translateUsing 把发布选项中的 USING 转换表达式（CEL）翻译为 SQL（第 6.6.2 节、第 8.6 节）；不可翻译时返回 invalid_input。
func (s *Service) translateUsing(cur, target *dsl.App, key string, using map[string]string) (map[string]string, error) {
	if len(using) == 0 {
		return nil, nil
	}
	if cur == nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "首次发布没有可转换的字段，不能给出 using")
	}
	out := map[string]string{}
	for fid, src := range using {
		sql, err := physical.TranslateUsing(cur, target, key, fid, src, s.eng)
		if err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, fmt.Sprintf("字段 %s 的 USING 转换表达式不合法：%v", fid, err))
		}
		out[fid] = sql
	}
	return out, nil
}

// tableStats 读取业务表的估计行数与大小（第 6.6.3 节小表判定）。
func tableStats(ctx context.Context, tx pgx.Tx, n store.AppNames) (map[string]plan.TableStats, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname, greatest(c.reltuples, 0)::bigint, pg_total_relation_size(c.oid)
  FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace WHERE s.nspname = $1 AND c.relkind IN ('r', 'p')`, n.Schema)
	if err != nil {
		return nil, fmt.Errorf("读取表大小: %w", err)
	}
	defer rows.Close()
	out := map[string]plan.TableStats{}
	for rows.Next() {
		var name string
		var ts plan.TableStats
		if err := rows.Scan(&name, &ts.Rows, &ts.Bytes); err != nil {
			return nil, err
		}
		out[name] = ts
	}
	return out, rows.Err()
}

// resourceChanges 比较两份 content 的资源（按稳定 ID）。
func resourceChanges(cur, next []byte) []ResourceChange {
	type res struct {
		kind, name string
		raw        json.RawMessage
	}
	index := func(b []byte) map[string]res {
		var c struct {
			Resources []json.RawMessage `json:"resources"`
		}
		_ = json.Unmarshal(b, &c)
		out := map[string]res{}
		for _, r := range c.Resources {
			var h struct {
				Kind     string                    `json:"kind"`
				Metadata struct{ Name, ID string } `json:"metadata"`
			}
			_ = json.Unmarshal(r, &h)
			out[h.Metadata.ID] = res{h.Kind, h.Metadata.Name, r}
		}
		return out
	}
	a, b := index(cur), index(next)
	out := []ResourceChange{}
	for id, r := range b {
		if old, ok := a[id]; !ok {
			out = append(out, ResourceChange{"added", r.kind, r.name, id})
		} else if !jsonEqual(old.raw, r.raw) {
			out = append(out, ResourceChange{"modified", r.kind, r.name, id})
		}
	}
	for id, r := range a {
		if _, ok := b[id]; !ok {
			out = append(out, ResourceChange{"removed", r.kind, r.name, id})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}

// PublishResult 是 dsl.publish 的结果：迁移已写入并入队 migration.run，进度用 migration.get 查询。
type PublishResult struct {
	MigrationID string `json:"migrationId"`
	Status      string `json:"status"`
	Risk        string `json:"risk"`
	PlanText    string `json:"planText"`
	// Summary 是面向业务用户的发布摘要（同 dsl.draft.plan 的 summary，ADR-040）；非发布迁移为空。
	Summary string `json:"summary,omitempty"`
}

// openStatuses 是未结束的迁移状态。
var openStatuses = []string{"approved", "running", "paused", "failed"}

// Publish 发布当前草稿（第 5.16 节、第 6.6.1 节第 7 步）：重新校验并生成计划，写入已批准的迁移并入队 migration.run。
// expectedHash 非空时要求草稿内容未变（确认页展示的就是被发布的内容）。确认由 registry 按能力的风险执行。
func (s *Service) Publish(ctx context.Context, key string, actor uuid.UUID, expectedHash string) (*PublishResult, error) {
	return s.PublishWith(ctx, key, actor, expectedHash, PublishOptions{})
}

// PublishWith 同 Publish，带迁移选项（写入 migration.options）。存在阻止性的结构漂移时返回 conflict（第 6.14 节）。
func (s *Service) PublishWith(ctx context.Context, key string, actor uuid.UUID, expectedHash string, po PublishOptions) (*PublishResult, error) {
	var out *PublishResult
	err := s.rw(ctx, key, actor, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		d, err := sysdb.GetDraft(ctx, tx, n)
		if err != nil {
			return mapNotFound(err, "草稿")
		}
		if expectedHash != "" && expectedHash != d.ContentHash {
			return contract.Errorf(contract.CodeConflict, "草稿已被修改（内容哈希 %s），请重新生成计划后再发布", d.ContentHash)
		}
		var open string
		err = tx.QueryRow(ctx, `SELECT id FROM `+pgx.Identifier{n.SysSchema, "migration"}.Sanitize()+
			` WHERE status = ANY ($1) ORDER BY created_at DESC LIMIT 1`, openStatuses).Scan(&open)
		if err == nil {
			e := contract.Errorf(contract.CodeConflict, "已有迁移进行中：%s", open)
			e.Details = map[string]any{"migrationId": open}
			return e
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		pol := PolicyFor(n.Env)
		if pol.DriftCheck {
			if err := s.checkDrift(ctx, tx, n, key); err != nil {
				return err
			}
		}
		id := s.d.NewMigrationID()
		pr, st, err := s.planDraft(ctx, tx, n, key, d, po, id)
		if err != nil {
			return err
		}
		if err := pol.checkRisk(pr.Plan.Risk); err != nil {
			return err
		}
		if len(pr.Plan.Blocked) > 0 {
			return contract.Errorf(contract.CodeConflict, "迁移计划被阻止：%s", strings.Join(pr.Plan.Blocked, "；"))
		}
		if err := s.ensureDataKey(ctx, key, pr.Plan.Target); err != nil {
			return err
		}
		pj, err := json.Marshal(pr.Plan)
		if err != nil {
			return err
		}
		now := s.d.Now()
		optsJSON, err := json.Marshal(po)
		if err != nil {
			return err
		}
		m := &sysdb.Migration{ID: id, Kind: "publish", Options: optsJSON, Status: "approved", DraftID: &d.ID,
			FromVersionNo: st.PublishedVersionNo, FromSnapshotNo: st.SnapshotNo, Plan: pj, PlanText: pr.Text, Risk: pr.Risk,
			CreatedBy: actor, CreatedAt: now, ApprovedBy: &actor, ApprovedAt: &now}
		if err := sysdb.InsertMigration(ctx, tx, n, m); err != nil {
			return err
		}
		if err := exec.Enqueue(ctx, tx, key, m.ID, &actor, now); err != nil {
			return err
		}
		out = &PublishResult{MigrationID: m.ID, Status: m.Status, Risk: pr.Risk, PlanText: pr.Text, Summary: pr.Summary}
		return nil
	})
	return out, err
}

// Migration 是迁移的对外表示。
type Migration struct {
	ID             string          `json:"id"`
	Kind           string          `json:"kind"`
	Status         string          `json:"status"`
	Phase          *string         `json:"phase"`
	Risk           string          `json:"risk"`
	PlanText       string          `json:"planText"`
	FromVersionNo  *int            `json:"fromVersionNo"`
	ToVersionNo    *int            `json:"toVersionNo"`
	FromSnapshotNo int64           `json:"fromSnapshotNo"`
	ToSnapshotNo   *int64          `json:"toSnapshotNo"`
	Error          *string         `json:"error"`
	BlockedBy      json.RawMessage `json:"blockedBy,omitempty"`
	CreatedBy      uuid.UUID       `json:"createdBy"`
	CreatedAt      time.Time       `json:"createdAt"`
	StartedAt      *time.Time      `json:"startedAt"`
	FinishedAt     *time.Time      `json:"finishedAt"`
	Steps          []Step          `json:"steps,omitempty"`
}

// Step 是迁移步骤的对外表示。
type Step struct {
	Seq       int     `json:"seq"`
	Phase     string  `json:"phase"`
	Kind      string  `json:"kind"`
	Status    string  `json:"status"`
	Attempts  int     `json:"attempts"`
	LastError *string `json:"lastError"`
	// Progress 是备份、回填步骤的进度（其他步骤为 null）。
	Progress   *StepProgress `json:"progress"`
	StartedAt  *time.Time    `json:"startedAt"`
	FinishedAt *time.Time    `json:"finishedAt"`
}

// StepProgress 是 migration_step.progress 的对外部分：已处理行数、表总行数（估计，可能缺失）与是否完成。
type StepProgress struct {
	Rows  int64  `json:"rows"`
	Total *int64 `json:"total,omitempty"`
	Done  bool   `json:"done"`
}

func toStep(s sysdb.Step) Step {
	out := Step{Seq: s.Seq, Phase: s.Phase, Kind: s.Kind, Status: s.Status, Attempts: s.Attempts, LastError: s.LastError,
		StartedAt: s.StartedAt, FinishedAt: s.FinishedAt}
	if len(s.Progress) > 0 && string(s.Progress) != "null" {
		var p StepProgress
		if json.Unmarshal(s.Progress, &p) == nil {
			out.Progress = &p
		}
	}
	return out
}

func toMigration(m *sysdb.Migration) *Migration {
	return &Migration{ID: m.ID, Kind: m.Kind, Status: m.Status, Phase: m.Phase, Risk: m.Risk, PlanText: m.PlanText,
		FromVersionNo: m.FromVersionNo, ToVersionNo: m.ToVersionNo, FromSnapshotNo: m.FromSnapshotNo, ToSnapshotNo: m.ToSnapshotNo,
		Error: m.Error, BlockedBy: m.BlockedBy, CreatedBy: m.CreatedBy, CreatedAt: m.CreatedAt, StartedAt: m.StartedAt, FinishedAt: m.FinishedAt}
}

// GetMigration 返回迁移及其步骤。
func (s *Service) GetMigration(ctx context.Context, key, id string) (*Migration, error) {
	var out *Migration
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		m, err := sysdb.GetMigration(ctx, tx, n, id)
		if err != nil {
			return mapNotFound(err, "迁移 "+id)
		}
		out = toMigration(m)
		steps, err := sysdb.ListSteps(ctx, tx, n, id)
		for _, s := range steps {
			out.Steps = append(out.Steps, toStep(s))
		}
		return err
	})
	return out, err
}

// ListMigrations 按创建时间倒序返回迁移（不含步骤）。
func (s *Service) ListMigrations(ctx context.Context, key string, limit int) ([]*Migration, error) {
	var out []*Migration
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		ms, err := sysdb.ListMigrations(ctx, tx, n, limit)
		for i := range ms {
			out = append(out, toMigration(&ms[i]))
		}
		return err
	})
	return out, err
}

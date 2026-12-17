package schema

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ReleaseResult 是升级导入（platform.app.import 的 targetApp）与回滚（<app>.dsl.rollback）的结果（第 6.19、6.21 节，ADR-097）：
// 保存的草稿与迁移计划。草稿有语义错误时 Plan 为空（诊断见 Draft）。TrashDays 是本应用回收站保留天数，
// 计划中被删除的字段与对象在这段时间内可以恢复。
type ReleaseResult struct {
	Draft     *SaveResult `json:"draft"`
	Plan      *PlanResult `json:"plan,omitempty"`
	TrashDays int         `json:"trashDays"`
	// ReplacesDraft 只在预览（dsl.rollback 的 dryRun，ADR-104）中出现：已有内容不同的草稿，确认后将被覆盖。
	ReplacesDraft bool `json:"replacesDraft,omitempty"`
}

// ImportDraft 把导出包的 DSL（已改写为本部署组名与目标应用 key）保存为应用 key 的草稿并生成计划（升级导入，第 6.19 节）。
// 导出包的 Application 稳定 ID 必须与目标应用相同；目标已有内容不同的草稿时返回 conflict，replace 为 true 时覆盖。
// 不导入数据，也不发布：发布仍走 <app>.dsl.publish。
func (s *Service) ImportDraft(ctx context.Context, key string, src []byte, actor uuid.UUID, replace bool) (*ReleaseResult, error) {
	return s.saveRelease(ctx, key, actor, replace, func(_ context.Context, tx pgx.Tx, n store.AppNames) ([]byte, error) {
		if err := s.checkSameApp(ctx, tx, n, key, src); err != nil {
			return nil, err
		}
		return src, nil
	})
}

// Rollback 把历史版本 toVersion 保存时的原文存为草稿并生成计划（第 6.21 节）：保留稳定 ID，发布即正向迁移，
// 该版本之后新增的字段与对象进入回收站。草稿冲突规则同 ImportDraft。
func (s *Service) Rollback(ctx context.Context, key string, toVersion int, actor uuid.UUID, replace bool) (*ReleaseResult, error) {
	if toVersion < 1 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "toVersion 必须是正整数")
	}
	return s.saveRelease(ctx, key, actor, replace, rollbackSource(toVersion))
}

// errPreviewDone 使预览事务回滚（RollbackPreview 不留下任何写入）。
var errPreviewDone = errors.New("预览完成")

// RollbackPreview 只读地给出 Rollback 的结果（ADR-104）：在一个事务中把历史原文按草稿保存、生成计划，然后回滚事务，
// 草稿与测试环境同步都不变。已有内容不同的草稿时不报冲突，ReplacesDraft 为 true（确认后以 replaceDraft 回滚）。
func (s *Service) RollbackPreview(ctx context.Context, key string, toVersion int) (*ReleaseResult, error) {
	if toVersion < 1 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "toVersion 必须是正整数")
	}
	out := &ReleaseResult{}
	var src []byte
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		var err error
		if src, err = rollbackSource(toVersion)(ctx, tx, n); err != nil {
			return err
		}
		pr, err := s.prepare(src)
		if err != nil {
			return err
		}
		d, err := sysdb.GetDraft(ctx, tx, n)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return err
		default:
			out.ReplacesDraft = d.ContentHash != pr.hash
		}
		if out.Draft, err = s.saveSource(ctx, tx, n, key, uuid.Nil, string(src)); err != nil {
			return err
		}
		out.Draft.TestEnvSyncQueued = false // 事务回滚，不会入队
		if out.Draft.Valid {
			nd, err := sysdb.GetDraft(ctx, tx, n)
			if err != nil {
				return err
			}
			if out.Plan, _, err = s.planDraft(ctx, tx, n, key, nd, PublishOptions{}, ""); err != nil {
				return err
			}
		}
		return errPreviewDone
	})
	if err != nil && !errors.Is(err, errPreviewDone) {
		return nil, err
	}
	if r := dsl.ValidateSource(src, s.options(key)); r.App != nil {
		out.TrashDays = r.App.Application.Spec.TrashDaysOrDefault()
	}
	return out, nil
}

// rollbackSource 取历史版本 toVersion 的原文（转换为当前存储版本）；toVersion 是当前发布版本时返回 invalid_input。
func rollbackSource(toVersion int) func(ctx context.Context, tx pgx.Tx, n store.AppNames) ([]byte, error) {
	return func(ctx context.Context, tx pgx.Tx, n store.AppNames) ([]byte, error) {
		v, err := sysdb.GetVersion(ctx, tx, n, toVersion)
		if err != nil {
			return nil, mapNotFound(err, fmt.Sprintf("DSL 版本 %d ", toVersion))
		}
		st, err := sysdb.GetState(ctx, tx, n)
		if err != nil {
			return nil, err
		}
		if st.PublishedVersionNo != nil && *st.PublishedVersionNo == toVersion {
			return nil, contract.Errorf(contract.CodeInvalidInput, "版本 %d 就是当前发布的版本，不需要回滚", toVersion)
		}
		src := []byte(JoinSources(v.Content, v.Sources))
		// 历史原文按存储版本保存；转换为当前存储版本（第 6.2 节，目前只改 apiVersion）。
		if out, _, ds := dsl.ConvertVersion(src, dsl.StorageVersion); !ds.HasErrors() {
			src = out
		}
		return src, nil
	}
}

// saveRelease 在一个事务中取得要保存的 DSL（source）、检查草稿冲突并保存草稿；草稿有效时随后生成计划。
func (s *Service) saveRelease(ctx context.Context, key string, actor uuid.UUID, replace bool,
	source func(ctx context.Context, tx pgx.Tx, n store.AppNames) ([]byte, error)) (*ReleaseResult, error) {
	out := &ReleaseResult{}
	var src []byte
	err := s.rw(ctx, key, actor, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if err := lockDraft(ctx, tx, key); err != nil {
			return err
		}
		var err error
		if src, err = source(ctx, tx, n); err != nil {
			return err
		}
		pr, err := s.prepare(src)
		if err != nil {
			return err
		}
		d, err := sysdb.GetDraft(ctx, tx, n)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return err
		case d.ContentHash != pr.hash && !replace:
			e := contract.Errorf(contract.CodeConflict, "应用已有未发布的修改；确认放弃这些修改时请选择覆盖草稿（replaceDraft）")
			e.Details = map[string]any{"contentHash": d.ContentHash}
			return e
		}
		out.Draft, err = s.saveSource(ctx, tx, n, key, actor, string(src))
		return err
	})
	if err != nil {
		return nil, err
	}
	if r := dsl.ValidateSource(src, s.options(key)); r.App != nil {
		out.TrashDays = r.App.Application.Spec.TrashDaysOrDefault()
	}
	if !out.Draft.Valid {
		return out, nil
	}
	if out.Plan, err = s.Plan(ctx, key); err != nil {
		return nil, err
	}
	return out, nil
}

// checkSameApp 要求导出包的 Application 稳定 ID 与目标应用（发布版本，尚未发布时为草稿）相同。
func (s *Service) checkSameApp(ctx context.Context, tx pgx.Tx, n store.AppNames, key string, src []byte) error {
	cur, err := baseline(ctx, tx, n)
	if err != nil || cur == nil {
		return err
	}
	if pub, err := published(ctx, tx, n); err != nil {
		return err
	} else if pub != nil {
		cur = pub
	}
	want := previousIDs(cur.Content)["Application/"+key]
	docs, _ := dsl.Parse(src)
	for _, d := range docs {
		if d.Kind() == dsl.KindApplication && want != "" && d.ID() != want {
			e := contract.Errorf(contract.CodeValidationFailed, "导出包不是该应用的版本（应用标识不同），不能用来升级")
			e.FieldErrors = []contract.FieldError{{Field: "targetApp", Reason: "FieldValueInvalid", Message: e.Message}}
			return e
		}
	}
	return nil
}

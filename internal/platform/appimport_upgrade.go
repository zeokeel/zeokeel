package platform

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// AppDraftImporter 由 Deps.Lifecycle 可选实现（cmd/zeokeel 以 schema 实现，第 6.19 节升级导入、ADR-097）：
// 读取并校验导出包，改写组名与应用 key 为目标应用后保存为其草稿并生成迁移计划。导出包必须来自同一应用
// （Application 稳定 ID 相同）；目标已有内容不同的草稿时返回 conflict，replace 为 true 时覆盖。
// 返回值是 {draft, plan, trashDays}（schema.ReleaseResult）。在应用自己的事务中执行，不导入数据、不发布。
type AppDraftImporter interface {
	ImportDraft(ctx context.Context, app AppRecord, src ImportSource, actor uuid.UUID, replace bool) (any, error)
}

// authorizeImport 是 platform.app.import 的按参数授权（第 8.11 节）：新建导入只限平台管理员；
// 升级导入（targetApp）为平台管理员或目标应用的负责人 / 开发者（能力级要求为 RequireAdminOrAppDeveloper，ADR-227）。
func (s *Service) authorizeImport(ctx context.Context, p *contract.Principal, args json.RawMessage) error {
	if p == nil {
		return contract.Errorf(contract.CodeForbidden, "需要登录")
	}
	var in struct {
		TargetApp string `json:"targetApp"`
	}
	_ = json.Unmarshal(args, &in) // 格式错误由输入校验与 handler 报告
	admin, err := s.isPlatformAdmin(ctx, p.UserID)
	if err != nil || admin {
		return err
	}
	if in.TargetApp == "" {
		return contract.Errorf(contract.CodeForbidden, "从导出包新建应用需要平台管理员")
	}
	roles, err := s.appRoleIDs(ctx, in.TargetApp, p.UserID)
	if err != nil && !errors.Is(err, ErrAppNotReady) {
		return err
	}
	if b := (AppBuiltinRoles{}).with(roles); !b.Owner && !b.Developer {
		return contract.Errorf(contract.CodeForbidden, "升级导入需要平台管理员或应用 %s 的负责人 / 开发者", in.TargetApp)
	}
	return nil
}

// appImportInto 执行升级导入：目标应用须为 active 或 disabled；草稿保存与计划由 AppDraftImporter 完成，审计不保存导出包正文。
func (s *Service) appImportInto(ctx context.Context, c *contract.Call, target string, src ImportSource, replace bool) (*contract.Result, error) {
	lc, err := s.lifecycle()
	if err != nil {
		return nil, err
	}
	imp, ok := lc.(AppDraftImporter)
	if !ok {
		return nil, contract.Errorf(contract.CodeUnavailable, "本部署不支持升级导入")
	}
	args := map[string]any{"targetApp": target, "replaceDraft": replace}
	if src.Content != "" {
		args["contentBytes"] = len(src.Content)
	} else {
		args["fileId"] = src.FileID
	}
	auditArgs, _ := json.Marshal(args)
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, err := loadApp(ctx, tx, target, false)
		if err != nil {
			return nil, err
		}
		if a.Status != AppActive && a.Status != AppDisabled {
			return nil, validation("targetApp", reasonInvalid, "应用当前状态为 "+a.Status+"，不能升级")
		}
		out, err := imp.ImportDraft(ctx, *a, src, c.Principal.UserID, replace)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"targetApp": target}, AuditArgs: auditArgs}, nil
	})
}

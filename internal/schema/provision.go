package schema

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 应用创建任务（第 6.19.1 节）。
const (
	ProvisionJobKind  = "app.provision"
	ProvisionJobQueue = "maintenance"
	// RoleAdminID 是内置 admin 角色的稳定 ID（第 8.3 节）。
	RoleAdminID = "rol_admin"
)

// 创建阶段（platform.app.create 的 stage，第 6.19.1 节）。
const (
	StagePublished = "published" // 默认（v1 行为）：模板直接发布
	StageDraft     = "draft"     // 新建向导：正式版发布空白 Application，模板改写后存为草稿
)

// ProvisionPayload 是 app.provision 任务的 payload。Template 是已改写组名与 key 的模板 DSL（多文档 YAML），为空时为空白应用。
// v2：Stage 为空等同 published；Name / Description 用于 stage = draft 的空白 Application；
// TestEnv 为 true（或 stage = draft）时在启用后创建测试环境（第 6.19.1 节第 8 步）。
type ProvisionPayload struct {
	App         string    `json:"app"`
	CreatedBy   uuid.UUID `json:"created_by"`
	Template    string    `json:"template,omitempty"`
	Stage       string    `json:"stage,omitempty"`
	Name        string    `json:"name,omitempty"`
	Description string    `json:"description,omitempty"`
	TestEnv     bool      `json:"test_env,omitempty"`
}

func (p ProvisionPayload) draft() bool { return p.Stage == StageDraft }

// EnqueueProvision 在 platform.app.create 的事务中（zeokeel_platform_rw）入队 app.provision
// （unique_key = app.provision:<应用 ID>）。等同 EnqueueProvisionWith 只给出模板（stage = published）。
func EnqueueProvision(ctx context.Context, tx pgx.Tx, appID uuid.UUID, key, template string, createdBy uuid.UUID) (uuid.UUID, error) {
	return EnqueueProvisionWith(ctx, tx, appID, ProvisionPayload{App: key, CreatedBy: createdBy, Template: template})
}

// EnqueueProvisionWith 入队 app.provision（payload 含 v2 字段）。cmd/zeokeel 用它实现 platform.AppLifecycle.EnqueueProvision。
func EnqueueProvisionWith(ctx context.Context, tx pgx.Tx, appID uuid.UUID, p ProvisionPayload) (uuid.UUID, error) {
	key, createdBy := p.App, p.CreatedBy
	payload, err := json.Marshal(p)
	if err != nil {
		return uuid.Nil, err
	}
	id := uuid.Must(uuid.NewV7())
	var got uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, unique_key, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, now(), 'queued', $6, $7, now())
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued', 'running') DO UPDATE SET unique_key = EXCLUDED.unique_key
RETURNING id`, id, ProvisionJobQueue, ProvisionJobKind, key, payload, ProvisionJobKind+":"+appID.String(), createdBy).Scan(&got)
	if err != nil {
		return uuid.Nil, fmt.Errorf("入队应用创建任务: %w", err)
	}
	if err := store.Notify(ctx, tx, store.ChannelJobs, ProvisionJobQueue); err != nil {
		return uuid.Nil, err
	}
	return got, nil
}

// HandleProvisionJob 是 app.provision 任务的处理器。
func (s *Service) HandleProvisionJob(ctx context.Context, payload []byte) error {
	var p ProvisionPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("解码 %s 任务参数: %w", ProvisionJobKind, err)
	}
	return s.ProvisionWith(ctx, p)
}

// Provision 执行第 6.19.1 节的创建步骤（stage = published，不创建测试环境）。
func (s *Service) Provision(ctx context.Context, key string, creator uuid.UUID, template string) error {
	return s.ProvisionWith(ctx, ProvisionPayload{App: key, CreatedBy: creator, Template: template})
}

// ProvisionWith 执行第 6.19.1 节的创建步骤。每一步先检查目标是否已存在，失败后可从头续跑。
func (s *Service) ProvisionWith(ctx context.Context, p ProvisionPayload) error {
	key, creator, template := p.App, p.CreatedBy, p.Template
	n, err := store.AppNamesFor(key)
	if err != nil {
		return err
	}
	// 1–3. 角色、schema、授权。
	if err := store.CreateAppRoles(ctx, s.d.Migrator, key); err != nil {
		return err
	}
	if err := store.CreateAppSchemas(ctx, s.d.Migrator, key); err != nil {
		return err
	}
	if err := store.GrantAppPrivileges(ctx, s.d.Migrator, key); err != nil {
		return err
	}
	// 4–5. 系统表、round_half_even、快照 0；创建者绑定 rol_admin。
	err = store.MigratorTx(ctx, s.d.Migrator, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		if err := sysdb.CreateSystemTables(ctx, tx, key, s.d.Now()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO `+pgx.Identifier{n.SysSchema, "role_binding"}.Sanitize()+`
  (role_id, subject_type, subject_id, created_by, created_at) VALUES ($1, 'user', $2, $2, $3) ON CONFLICT DO NOTHING`,
			RoleAdminID, creator, s.d.Now())
		return err
	})
	if err != nil {
		return fmt.Errorf("创建系统表: %w", err)
	}
	if s.d.AfterSystemTables != nil {
		if err := s.d.AfterSystemTables(ctx, key); err != nil {
			return fmt.Errorf("建系统表之后的步骤: %w", err)
		}
	}
	// 6. 首次发布：stage = draft 时发布空白 Application，模板保存为草稿（第 6.19.1 节）。
	initial := template
	if p.draft() {
		initial = s.blankDraftApplication(key, p.Name, p.Description)
	}
	if err := s.firstPublish(ctx, key, creator, initial); err != nil {
		return fmt.Errorf("首次发布: %w", err)
	}
	if p.draft() && template != "" {
		if err := s.saveTemplateDraft(ctx, key, creator, template); err != nil {
			return fmt.Errorf("保存模板草稿: %w", err)
		}
	}
	// 7. 启用；stage = published 时同时置 launched_at（stage = draft 保持 NULL，首次发布到正式版时设置，第 6.20.7 节）。
	err = store.MigratorTx(ctx, s.d.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE platform.app SET status = 'active',
       launched_at = CASE WHEN $2 THEN coalesce(launched_at, now()) ELSE launched_at END
 WHERE key = $1 AND status = 'provisioning'`, key, !p.draft())
		if err != nil {
			return fmt.Errorf("启用应用: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventAppStatus, App: key, Status: "active"})
	})
	if err != nil {
		return err
	}
	// 8. 测试环境（v2）：stage = draft 总是创建；入队可重复（续跑时再次调用）。
	if (p.TestEnv || p.draft()) && s.d.StartTestEnv != nil {
		if err := s.d.StartTestEnv(ctx, key, creator); err != nil {
			return fmt.Errorf("创建测试环境: %w", err)
		}
	}
	return nil
}

// saveTemplateDraft 把模板（已改写 key）保存为草稿：按资源合并到空白版本上，沿用 Application 的稳定 ID。
// 已有草稿或已发布过其他版本时跳过（续跑）。
func (s *Service) saveTemplateDraft(ctx context.Context, key string, creator uuid.UUID, template string) error {
	var skip bool
	err := s.rw(ctx, key, creator, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		st, err := sysdb.GetState(ctx, tx, n)
		if err != nil {
			return err
		}
		if st.PublishedVersionNo == nil || *st.PublishedVersionNo != 1 {
			skip = true
			return nil
		}
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+pgx.Identifier{n.SysSchema, "dsl_version"}.Sanitize()+
			` WHERE status = 'draft')`).Scan(&skip)
	})
	if err != nil || skip {
		return err
	}
	_, err = s.SaveDraftWith(ctx, key, creator, SaveInput{Resources: []string{template}})
	return err
}

// blankDraftApplication 是 stage = draft 的空白 Application：title = 名称，description = 描述的前 1024 个字符。
func (s *Service) blankDraftApplication(key, name, desc string) string {
	if name == "" {
		name = key
	}
	if r := []rune(desc); len(r) > 1024 {
		desc = string(r[:1024])
	}
	q := func(v string) string { b, _ := json.Marshal(v); return string(b) } // JSON 字符串是合法的 YAML 双引号标量
	out := fmt.Sprintf("apiVersion: %s/v1\nkind: Application\nmetadata:\n  name: %s\n  title: %s\n", s.d.APIGroup, key, q(name))
	if desc != "" {
		out += "  description: " + q(desc) + "\n"
	}
	return out + fmt.Sprintf("spec:\n  timezone: %s\n", s.d.Timezone)
}

// firstPublish 以空白 Application（或模板）保存草稿、发布并执行迁移；已有未结束的迁移时续跑它。创建者即发布者。
func (s *Service) firstPublish(ctx context.Context, key string, creator uuid.UUID, template string) error {
	var published bool
	var open string
	err := s.rw(ctx, key, creator, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		st, err := sysdb.GetState(ctx, tx, n)
		if err != nil {
			return err
		}
		published = st.PublishedVersionNo != nil
		err = tx.QueryRow(ctx, `SELECT id FROM `+pgx.Identifier{n.SysSchema, "migration"}.Sanitize()+
			` WHERE status = ANY ($1) ORDER BY created_at DESC LIMIT 1`, openStatuses).Scan(&open)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || published {
		return err
	}
	if open == "" {
		src := template
		if src == "" {
			src = s.blankApplication(key)
		}
		saved, err := s.SaveDraft(ctx, key, creator, []byte(src))
		if err != nil {
			return err
		}
		if !saved.Valid {
			return fmt.Errorf("初始 DSL 校验失败：%s", saved.Diagnostics.Errors().Error())
		}
		pub, err := s.Publish(ctx, key, creator, saved.ContentHash)
		if err != nil {
			return err
		}
		open = pub.MigrationID
	}
	return s.ex.Run(ctx, key, open)
}

func (s *Service) blankApplication(key string) string {
	return fmt.Sprintf("apiVersion: %s/v1\nkind: Application\nmetadata:\n  name: %s\n  title: %s\nspec:\n  timezone: %s\n",
		s.d.APIGroup, key, key, s.d.Timezone)
}

package main

// 本文件把 M4/M5 与 P2 功能装配进 serve（第 3.5 节各步骤；wire.go 中只留挂接行）：
// 联邦（10.14）、配置助手（14）、保存的视图（12.9）、BI 凭据与只读 SQL 工具（6.18、10.4.5）、
// 加密字段与应用数据密钥（5.5.10）、外部对象（10.9.6）、MCP 资源 / 提示词 / 聚合端点（10.9.2、10.10.2）、读审计批量写入（10.8）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/sensitive"
	"github.com/zeokeel/zeokeel/internal/data/sqltool"
	"github.com/zeokeel/zeokeel/internal/federation"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/adopt"
	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
)

// dslFeatures 是部署支持的 DSL 功能集合（全部里程碑）。
var dslFeatures = dsl.FeaturesAll

// extState 持有 M4/M5 与 P2 功能的实例。
type extState struct {
	fed   *federation.Service
	asst  *assistant.Service // assistant.enabled = false 时为 nil
	views *platform.SavedViews
	sql   *sqltool.Service
	audit *data.BatchAuditor
}

// ---- 第 6 步：读审计、数据密钥、数据模型编译器 ----

// readAuditor 创建并启动读审计批量写入器（第 10.8 节）；在连接池关闭前由 closeExt 刷写并关闭。
func (w *wiring) readAuditor() data.ReadAuditor {
	b, err := data.NewBatchAuditor(data.BatchAuditorOptions{DB: w.pools.Runtime, Dropped: w.env.metrics.AuditDropped, Logger: w.env.log})
	if err != nil {
		w.log().Error("读审计写入器", "err", err)
		return nil
	}
	b.Start(context.Background())
	w.ext.audit = b
	return b
}

// closeExt 在 HTTP 与后台任务停止后、连接池关闭前调用。
func (w *wiring) closeExt() {
	if w.ext.audit != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := w.ext.audit.Close(ctx); err != nil {
			w.log().Warn("关闭读审计写入器", "err", err)
		}
	}
}

// loadDataKey 从 platform.data_key 加载一个数据密钥到 Keyring（其他实例生成的应用 DEK）。
func (w *wiring) loadDataKey(ctx context.Context, id string) error {
	return w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		keys, err := store.ListDataKeys(ctx, tx)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if k.ID != id {
				continue
			}
			dek, err := w.kek.OpenDataKey(crypto.DataKeyRecord{ID: k.ID, Purpose: k.Purpose, Ciphertext: k.Ciphertext, KEKVersion: k.KEKVersion})
			if err != nil {
				return fmt.Errorf("解密数据密钥 %s: %w", id, err)
			}
			return w.keyring.Add(id, dek)
		}
		return fmt.Errorf("数据密钥 %s 不存在", id)
	})
}

func (w *wiring) fieldCipher() lazyCipher { return lazyCipher{k: w.keyring, load: w.loadDataKey} }

// fieldCodec 返回应用加密字段的编解码器（第 5.5.10 节）。
func (w *wiring) fieldCodec(app string) (*sensitive.Codec, error) {
	return sensitive.NewCodec(app, w.fieldCipher(), w.signer)
}

// appDataKeys 实现 schema.DataKeyEnsurer：发布含加密字段的版本前生成 dek_app_<key>（幂等）。
type appDataKeys struct{ w *wiring }

func (d appDataKeys) EnsureAppDataKey(ctx context.Context, app string) error {
	w := d.w
	id := sensitive.DataKeyID(app)
	var dek []byte
	err := w.platformTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		keys, err := store.ListDataKeys(ctx, tx)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if k.ID == id {
				return nil
			}
		}
		rec, plain, err := w.kek.GenerateDataKey(id, sensitive.DataKeyPurpose)
		if err != nil {
			return err
		}
		if err := store.InsertDataKey(ctx, tx, store.DataKey{ID: rec.ID, Purpose: rec.Purpose, Ciphertext: rec.Ciphertext,
			KEKVersion: rec.KEKVersion, CreatedAt: time.Now()}); err != nil {
			return err
		}
		dek = plain
		return nil
	})
	if err != nil {
		return fmt.Errorf("生成应用数据密钥 %s: %w", id, err)
	}
	if dek == nil {
		if _, err := w.keyring.Encrypt(id, nil); err == nil {
			return nil
		}
		return w.loadDataKey(ctx, id)
	}
	return w.keyring.Add(id, dek)
}

// blindIndexer 实现 exec.BlindIndexer（回收站恢复加密字段后的盲索引回填）。
type blindIndexer struct{ w *wiring }

func (b blindIndexer) BlindIndex(_ context.Context, app, fieldID, ciphertext string) ([]byte, error) {
	c, err := b.w.fieldCodec(app)
	if err != nil {
		return nil, err
	}
	return c.Reindex(fieldID, ciphertext)
}

// sourceTypes 实现 adapt.SourceTypeReader：读取外部对象来源表的列类型（pg_catalog，只读事务）。
type sourceTypes struct{ w *wiring }

func (s sourceTypes) SourceTypes(ctx context.Context, schemaName, table string) (string, map[string]string, error) {
	var key string
	var cols map[string]string
	err := s.w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		t, err := adopt.ReadTable(ctx, tx, schemaName, table)
		if err != nil {
			return err
		}
		key, cols = adopt.SourceTypes(t)
		return nil
	})
	return key, cols, err
}

// dataModelCompiler 返回数据管道模型的快照编译器（外部对象来源、加密字段编解码器）。
func (w *wiring) dataModelCompiler() adapt.DataModelCompiler {
	return adapt.DataModelCompiler{APIGroup: w.apiGroup, DeploymentID: w.deployID, Sources: sourceTypes{w},
		Crypto: func(app string) (model.FieldCrypto, error) { return w.fieldCodec(app) }}
}

// ---- 第 7 步：联邦、助手、保存的视图、SQL 工具 ----

// initExt 在注册表创建后、设置平台能力前调用。
func (w *wiring) initExt(ctx context.Context, env *serveEnv) error {
	cfg := env.cfg
	var err error
	w.ext.fed, err = federation.New(federation.Deps{DB: w.pools.Runtime, HTTP: env.outbound, Cipher: fedCipher{w.keyring},
		PublicURL: cfg.Server.PublicURL, Logger: env.log, OnChange: func() { w.rebuildPlatform(context.Background()) }})
	if err != nil {
		return fmt.Errorf("联邦服务: %w", err)
	}
	w.ext.fed.SetInvoker(lateInvoker{w.registry})
	w.ext.fed.SetStdioHost(stdioHost{w.platform}) // 命令型自定义连接在员工电脑环境里运行（wire_stdio_mcp.go，ADR-414）
	w.ext.views = platform.NewSavedViews(platform.SavedViewsOptions{DB: w.pools.Runtime, Catalog: viewCatalog{w}})
	connCfg, err := pgx.ParseConfig(cfg.Database.URL)
	if err != nil {
		return fmt.Errorf("SQL 工具连接配置: %w", err)
	}
	w.ext.sql, err = sqltool.New(sqltool.Options{ConnConfig: connCfg, MAC: w.signer, Provisioner: sqlProvisioner{w}})
	if err != nil {
		return fmt.Errorf("SQL 工具: %w", err)
	}
	if cfg.Assistant.Enabled {
		loc, err := time.LoadLocation(cfg.Server.Timezone)
		if err != nil {
			loc = time.UTC
		}
		pg := assistant.NewPGStore(w.pools.Runtime)
		know := assistantKnowledge(w.apiGroup) // DSL 规范摘要、工作流与脚本、CEL 函数库（第 14.3.1 节）
		if ts, err := newTemplateCatalog(builtinTemplateStore(), w.apiGroup).Templates(ctx); err == nil {
			know.TemplateCatalog = assistantTemplateSummary(ts) // 新应用的系统提示词附模板目录摘要（第 14.3.1 节）
		}
		// 计费：构建/数据助手模型调用写 usage_record（20.5.5）；平台服务未就绪时适配器跳过计费。
		var asstBilling assistant.Billing
		asstBilling = &assistantBillingAdapter{svc: func() *platform.Service { return w.platform }}
		w.ext.asst, err = assistant.New(assistant.Options{Invoker: lateInvoker{w.registry}, Catalog: assistantCatalog{w.registry},
			Settings: assistantSettings{w}, Doer: env.outbound, Store: pg, Usage: pg, Location: loc, Knowledge: know, Billing: asstBilling,
			Channels: assistantChannels{p: func() channelConfigs {
				if w.platform == nil {
					return nil
				}
				return w.platform
			}}})
		if err != nil {
			return fmt.Errorf("配置助手: %w", err)
		}
	}
	return nil
}

// extPlatformSpecs 返回联邦管理能力与已批准的外部工具能力（Source = federated）。
func (w *wiring) extPlatformSpecs(ctx context.Context) []contract.CapabilitySpec {
	if w.ext.fed == nil {
		return nil
	}
	specs := w.ext.fed.Specs()
	fed, err := w.ext.fed.FederatedSpecs(ctx)
	if err != nil {
		w.log().Error("读取外部工具能力失败，暂不提供", "err", err)
		return specs
	}
	return append(specs, fed...)
}

// rebuildPlatform 重建平台能力集（外部能力集变化，第 10.14.3 节）。
func (w *wiring) rebuildPlatform(ctx context.Context) {
	r := w.registry()
	if r == nil {
		return
	}
	if err := r.SetPlatform(w.platformSpecs()); err != nil {
		w.log().Error("重建平台能力失败", "err", err)
		return
	}
	if h := w.mcp.Load(); h != nil {
		h.SnapshotChanged(ctx, "", 0)
	}
}

// extEvent 处理与扩展功能相关的 zeokeel_events。
func (w *wiring) extEvent(ctx context.Context, ev store.Event) {
	if ev.Type == store.EventCacheInvalidate && ev.Cache == "federation" {
		w.rebuildPlatform(ctx)
	}
}

// extAppSpecs 返回应用的扩展能力：保存的视图、助手、dsl.adopt；BI 开启时 bi.credentials.reset 与 sql.query。
// ref 为应用引用；测试环境只提供 view.*（assistant、dsl.adopt、bi、sql 只在正式版，第 6.20.3 节）。
func (w *wiring) extAppSpecs(ref string, s *snapshot.Snapshot) []contract.CapabilitySpec {
	var specs []contract.CapabilitySpec
	if w.ext.views != nil {
		specs = append(specs, w.ext.views.Specs(ref)...)
	}
	app, env := store.SplitAppRef(ref)
	if env.IsTest() {
		return specs
	}
	if w.ext.asst != nil {
		specs = append(specs, w.ext.asst.Specs(app)...)
	}
	specs = append(specs, adoptSpec(app, w.apiGroup, w.adopt, w.authorizeAppDevelop(app)))
	if a, err := snapshot.ArtifactOf[*dsl.App](s, schema.ArtifactDSL); err == nil && bi.Enabled(a) {
		specs = append(specs, bi.CredentialsResetSpec(app, bi.CredentialDeps{Store: bi.PoolStore{DB: w.pools.Migrator},
			Authorize: w.authorizeAppManage(app)}))
		if w.ext.sql != nil {
			specs = append(specs, w.ext.sql.Spec(app))
		}
	}
	return specs
}

// adopt 以应用 rw 角色在只读事务中读取来源表结构（第 10.9.6 节：本期只支持 local 连接）。
func (w *wiring) adopt(ctx context.Context, app string, req adopt.Request) (*adopt.Report, error) {
	if req.Connection != adopt.ConnLocal {
		return nil, contract.Errorf(contract.CodeInvalidInput, "本期只支持 local 连接（平台库本身）")
	}
	names, err := store.AppNamesFor(app)
	if err != nil {
		return nil, err
	}
	var rep *adopt.Report
	err = store.InTx(ctx, w.pools.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession(""), ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			rep, err = adopt.Adopt(ctx, tx, req)
			return err
		})
	return rep, err
}

// authorizeAppDevelop 要求调用者能修改应用结构：应用负责人或应用开发者（dsl.adopt 等，第 8.3.1 节）。
func (w *wiring) authorizeAppDevelop(app string) func(ctx context.Context, p *contract.Principal, _ json.RawMessage) error {
	return w.authorizeAppRole(app, authz.Subject.CanDevelop, "需要应用 %s 的负责人或开发者")
}

// authorizeAppManage 要求调用者能做成员与运维管理：应用负责人或业务管理员（bi.credentials.reset 等，第 8.3.1 节）。
func (w *wiring) authorizeAppManage(app string) func(ctx context.Context, p *contract.Principal, _ json.RawMessage) error {
	return w.authorizeAppRole(app, authz.Subject.CanManage, "需要应用 %s 的负责人或业务管理员")
}

func (w *wiring) authorizeAppRole(app string, ok func(authz.Subject) bool, msg string) func(ctx context.Context, p *contract.Principal, _ json.RawMessage) error {
	return func(ctx context.Context, p *contract.Principal, _ json.RawMessage) error {
		if p == nil {
			return contract.Errorf(contract.CodeForbidden, msg, app)
		}
		if p.IsSystem() {
			return nil
		}
		sub, err := w.subjects.Subject(ctx, app, p.UserID)
		if err != nil {
			return err
		}
		if !ok(sub) {
			return contract.Errorf(contract.CodeForbidden, msg, app)
		}
		return nil
	}
}

// sqlProvisioner 实现 sqltool.Provisioner（迁移器连接池）。
type sqlProvisioner struct{ w *wiring }

func (s sqlProvisioner) EnsureSQLLogin(ctx context.Context, app, password string) error {
	return store.EnsureSQLLogin(ctx, s.w.pools.Migrator, app, password)
}

// assistantSettings 实现 assistant.SettingsSource（platform.setting，api_key 以 Keyring 解密）。
type assistantSettings struct{ w *wiring }

// 上下文带用途（assistant.WithModelPurpose）或模型 key（assistant.WithModelKey）时按多模型设置选用（ADR-279）。
func (a assistantSettings) AssistantSettings(ctx context.Context) (assistant.Settings, error) {
	var all map[string]json.RawMessage
	var routed *platform.AIModelConfig
	purpose, key := assistant.ModelPurposeFrom(ctx), assistant.ModelKeyFrom(ctx)
	if err := a.w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if all, err = store.ListSettings(ctx, tx); err != nil {
			return err
		}
		if purpose != "" || key != "" {
			routed, err = platform.ResolveAIModelTx(ctx, tx, purpose, key, time.Now())
		}
		return err
	}); err != nil {
		return assistant.Settings{}, err
	}
	s, err := assistantSettingsFrom(all, a.w.keyring.Decrypt)
	if err != nil {
		return assistant.Settings{}, err
	}
	return applyAIModel(s, routed, a.w.keyring.Decrypt)
}

// viewCatalog 实现 platform.ViewCatalog：当前快照 + 当前用户的字段读规则。
type viewCatalog struct{ w *wiring }

func (v viewCatalog) ViewObject(ctx context.Context, p *contract.Principal, app, ref string) (*platform.ViewObject, error) {
	a := v.w.dslApp(app)
	pol, ok := v.w.policy(app)
	if a == nil || !ok {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用快照未加载")
	}
	sub, err := v.w.subject(ctx, app, p)
	if err != nil {
		return nil, err
	}
	var name string
	for _, o := range a.Objects {
		if o.Metadata.Name == ref || o.Metadata.ID == ref {
			name = o.Metadata.Name
		}
	}
	if name == "" {
		return nil, nil
	}
	readable := pol.Allowed(sub, name, "read")
	fields := map[string]bool{}
	if readable {
		rp, err := pol.ReadPlan(sub, name, "t", 0)
		if err != nil {
			return nil, err
		}
		for f, r := range rp.Fields {
			fields[f] = r.Mode != authz.FieldHidden
		}
	}
	return viewObject(a, ref, readable, func(f string) bool { return fields[f] }), nil
}

// subject 返回调用者在应用中的授权事实（system 为隐式管理员）。
func (w *wiring) subject(ctx context.Context, app string, p *contract.Principal) (authz.Subject, error) {
	if p == nil {
		return authz.Subject{}, contract.Errorf(contract.CodeForbidden, "缺少调用者")
	}
	if p.IsSystem() {
		return authz.SystemSubject(), nil
	}
	return w.subjects.Subject(ctx, app, p.UserID)
}

// ---- MCP：资源、提示词、聚合端点 ----

// mcpExtras 为应用端点视图补充对象资源与提示词（第 10.9.2 节、第 5.13 节）。
func (w *wiring) mcpExtras(ctx context.Context, p *contract.Principal, app string, v *mcpserver.EndpointView) error {
	v.Prompts = promptSpecs(w.dslApp(app))
	m, err := w.dataModel(ctx, app)
	if err != nil {
		return err
	}
	pol, ok := w.policy(app)
	if !ok {
		return nil
	}
	sub, err := w.subject(ctx, app, p)
	if err != nil {
		return err
	}
	v.Objects = objectSpecs(m, func(o string) bool { return pol.Allowed(sub, o, "read") })
	return nil
}

// mcpApps 实现 mcpserver.AppLister：用户在其中有任一有效角色的 active 应用（P2，第 10.10.2 节）。
type mcpApps struct{ w *wiring }

func (m mcpApps) MCPApps(ctx context.Context, p *contract.Principal) ([]string, error) {
	keys, err := m.w.activeApps(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range keys {
		sub, err := m.w.subject(ctx, k, p)
		if err != nil {
			if contract.AsError(err).Code == contract.CodeNotFound || errors.Is(err, context.Canceled) {
				continue
			}
			return nil, err
		}
		if len(sub.RoleIDs) > 0 {
			out = append(out, k)
		}
	}
	return out, nil
}

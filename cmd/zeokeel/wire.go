package main

// 本文件把各模块装配为 serve 的启动步骤（第 3.5 节）。各步骤共享 wiring 中的实例。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/auth"
	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/botchannel"
	"github.com/zeokeel/zeokeel/internal/brand"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/federation"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/oauth"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/testenv"
	"github.com/zeokeel/zeokeel/internal/search"
	"github.com/zeokeel/zeokeel/internal/search/semantic"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// productionHooks 返回真实装配的启动步骤。
func productionHooks() serveHooks {
	w := &wiring{}
	return serveHooks{
		openDatabase:     w.openDatabase,
		loadKeys:         w.loadKeys,
		registerInstance: w.registerInstance,
		loadSnapshots:    w.loadSnapshots,
		buildRegistry:    w.buildRegistry,
		startListener:    w.startListener,
		startWorkers:     w.startWorkers,
		mountRoutes:      w.mountRoutes,
	}
}

// wiring 持有 serve 进程中的全部模块实例。
type wiring struct {
	env        *serveEnv
	instanceID uuid.UUID
	pools      *store.Pools
	apiGroup   string
	deployID   string

	kek     *crypto.KEKRing
	keyring *crypto.Keyring
	signer  *crypto.Signer

	engine    *expr.Engine
	calendars *calendarCache // 工作日历缓存（wire_calendar.go）
	platform  *platform.Service
	browser   *browserRuntime // 浏览器插件桥（browser.go；第 20.6.5 节）
	states    *platform.AppStates
	subjects  *authz.Subjects
	decider   *authz.Decider
	schema    *schema.Service
	snaps     *snapshot.Manager
	data      *data.Service
	roles     *authz.Roles
	seg       *search.Segmenter
	dict      *dictState                        // 分词器的企业词典与业务词（wire_dict.go）
	mcp       atomic.Pointer[mcpserver.Handler] // 快照 OnChange 在其他 goroutine 中读取
	files     *files.Service
	search    *search.Service
	sem       *semantic.Service // 语义检索；未配置嵌入接口时为 nil（wire_search.go）
	semDims   int
	authSvc   *auth.Service
	oauth     *oauth.Server
	limiter   *registry.MemoryLimiter
	callLog   *registry.AsyncCallLog

	regMu sync.RWMutex
	reg   *registry.Registry

	// loads 是本实例的能力加载记录（ADR-468，wire_loadstatus.go）。
	loads     *registry.LoadStatusBook
	loadsOnce sync.Once

	listener *store.Listener
	worker   *queue.Worker

	// 流程引擎（wire_workflow.go）
	wf         *workflow.Engine
	wfDefs     *workflow.Catalog
	dispatcher atomic.Pointer[workflow.Dispatcher]

	ext extState // M4/M5 与 P2 功能（wire_ext_setup.go）

	// testEnv 是测试环境管理（v2，wire_testenv.go）。
	testEnv     *testenv.Manager
	testEnvOnce sync.Once

	// botCh 是机器人渠道（钉钉 / 飞书 / 企业微信长连接）管理器（wire_botchannel.go）。
	botCh     *botchannel.Manager
	botChOnce sync.Once
}

func (w *wiring) registry() *registry.Registry {
	w.regMu.RLock()
	defer w.regMu.RUnlock()
	return w.reg
}

func (w *wiring) log() *slog.Logger { return w.env.log }

// 第 3 步：连接池、PG 版本、平台库结构版本。
func (w *wiring) openDatabase(ctx context.Context, env *serveEnv) error {
	w.env = env
	cfg := env.cfg
	w.instanceID = uuid.Must(uuid.NewV7())
	rpw, err := config.ReadSecretFile(cfg.Database.RuntimePasswordFile)
	if err != nil {
		return fmt.Errorf("读取 runtime 密码: %w", err)
	}
	mpw, err := config.ReadSecretFile(cfg.Database.MigratorPasswordFile)
	if err != nil {
		return fmt.Errorf("读取 migrator 密码: %w", err)
	}
	p := cfg.Database.Pool
	w.pools, err = store.OpenPools(ctx, store.PoolConfig{
		RuntimeURL: cfg.Database.URL, RuntimePassword: rpw, MigratorURL: cfg.Database.MigratorURL, MigratorPassword: mpw,
		InstanceID: w.instanceID.String(), NumCPU: runtime.NumCPU(), Worker: cfg.HasRole(config.RoleWorker),
		Sizes: store.PoolSizes{RuntimeMax: p.RuntimeMax, WorkerMax: p.WorkerMax, MigratorMax: p.MigratorMax},
	})
	if err != nil {
		return err
	}
	env.spawn("db-pools", func(ctx context.Context) error {
		<-ctx.Done()
		w.closeExt() // 读审计刷写（wire_ext_setup.go）须在连接池关闭前
		w.pools.Close()
		return nil
	})
	migs, err := store.PlatformMigrations()
	if err != nil {
		return err
	}
	if err := store.VerifyStartup(ctx, w.pools.Runtime, migs); err != nil {
		return err
	}
	env.ready.addCheck("database", func(ctx context.Context) error { return w.pools.Runtime.Ping(ctx) })
	return w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		if w.apiGroup, err = store.GetSettingString(ctx, tx, store.SettingAPIGroup); err != nil {
			return fmt.Errorf("读取 %s: %w", store.SettingAPIGroup, err)
		}
		if err := store.CheckAPIGroupMatches(w.apiGroup, brand.APIGroup); err != nil {
			return err
		}
		if w.deployID, err = store.GetSettingString(ctx, tx, store.SettingDeploymentID); err != nil {
			return fmt.Errorf("读取 %s: %w", store.SettingDeploymentID, err)
		}
		return nil
	})
}

func (w *wiring) platformTx(ctx context.Context, readOnly bool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, w.pools.Runtime, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession(""), ReadOnly: readOnly}, fn)
}

// 第 4 步：加载 KEK，解密全部 DEK。
func (w *wiring) loadKeys(ctx context.Context, env *serveEnv) error {
	var err error
	if w.kek, err = kekRing(env.cfg); err != nil {
		return err
	}
	w.keyring = crypto.NewKeyring()
	var keys []store.DataKey
	if err := w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		keys, err = store.ListDataKeys(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	for _, k := range keys {
		dek, err := w.kek.OpenDataKey(crypto.DataKeyRecord{ID: k.ID, Purpose: k.Purpose, Ciphertext: k.Ciphertext, KEKVersion: k.KEKVersion})
		if err != nil {
			return fmt.Errorf("解密数据密钥 %s: %w", k.ID, err)
		}
		if err := w.keyring.Add(k.ID, dek); err != nil {
			return err
		}
	}
	w.signer, err = w.keyring.PlatformSigner()
	return err
}

// 第 5 步：登记实例并维持心跳；创建平台领域服务。
func (w *wiring) registerInstance(ctx context.Context, env *serveEnv) error {
	cfg := env.cfg
	w.engine = expr.NewEngine(expr.EngineOptions{})
	var err error
	w.subjects = authz.NewSubjects(w.pools.Runtime, authz.SubjectsOptions{})
	w.browser = &browserRuntime{}
	// 助理免确认（ADR-500）：网页里的提交 / 修改请求按任务判定是否直接放行（w.platform 在下面创建，调用时已就绪）。
	w.browser.autoApprove = func(ctx context.Context, userID uuid.UUID, taskID string) bool {
		return w.platform != nil && w.platform.AgentAutoApproveTask(ctx, userID, taskID)
	}
	w.platform, err = platform.New(platform.Deps{
		Roles: appRoles{w.subjects}, RoleAdmin: appRoleAdmin{roles: w.roleAdminSource} /* wire_perm.go */, Revoker: authRevoker{}, Version: readBuildInfo().Version, PublicURL: cfg.Server.PublicURL,
		DB: w.pools.Runtime, Confirmed: lateConfirmed{w.registry}, Catalog: capabilityCatalog{w.registry},
		PersonalMCP: personalMCPBridge{fed: func() *federation.Service { return w.ext.fed }}, // 个人 MCP 连接（wire_personal_mcp.go，ADR-341）
		Browser:     w.browser,                                                               // 浏览器插件桥（第 20.6.5 节；browser.go）
		Wechat:      wechatAPI(env),                                                          // 微信 ClawBot 协议客户端（wire_wechat.go）
		Metrics:     platformMetrics{env.metrics},                                            // Agent / 计费 / 沙箱打点（第 15.7 节，ADR-248；gauges.go）
		Location:    billingLocation(cfg.Server.Timezone),                                    // 计费账期/日限额按平台时区（ADR-196；doctor_billing.go）
		Apps:        appInfo{w}, Lifecycle: appLifecycle{apiGroup: w.apiGroup, files: w.bundleFilesOf, drafts: w.releaseDrafts}, Logger: env.log, Consent: platformConsent{w.oauthConsent}, ReauthWindow: cfg.Security.ReauthWindow,
		WebAuthn: webAuthnBridge{svc: func() *auth.Service { return w.authSvc }}, // wire_platform.go
		Channels: w.channelPusher(),                                              // 通知渠道推送（wire_notify.go）
		Personal: personalPusher{enqueue: workflow.EnqueueNotification},          // 助理在等你的 IM / 邮件推送（wire_notify.go，ADR-244）
		Handover: recordHandover{w},                                              // 离职交接与委托转交（wire_handover.go）
		AssistantConfigured: func(ctx context.Context) (bool, error) { // platform.assistant.status（wire_assistantstatus.go）
			return assistantConfigured(ctx, w.ext.asst != nil, assistantSettings{w})
		},
		OpsChecks: func(ctx context.Context) []store.Check { // system.status 的 health.ops 段：doctor 的运维检查（doctor_robust.go，ADR-481）
			return robustnessChecks(ctx, cfg, w.pools.Runtime)
		},
		AssistantState: func(ctx context.Context) (platform.AssistantState, error) { // system.status 的 assistant 段（wire_assistantadmin.go）
			loc, err := time.LoadLocation(cfg.Server.Timezone)
			if err != nil {
				loc = time.UTC
			}
			return assistantState(ctx, cfg.Assistant.Enabled, assistantSettings{w}, assistant.NewPGStore(w.pools.Runtime), loc, time.Now())
		},
		AssistantTest: func(ctx context.Context, p platform.AssistantProbe) (platform.AssistantProbeResult, error) { // platform.assistant.test
			return assistantProbe(ctx, assistantSettings{w}, env.outbound, cfg.Security.OutboundMaxStreamTimeout, p)
		},
		Templates: newTemplateCatalog(builtinTemplateStore(), w.apiGroup), // 模板库（templatecatalog.go，第 14.8 节）
		CalendarChanged: func(ctx context.Context, tx pgx.Tx, name string) error { // 修改日历后批量重算服务时限（第 11.12 节）
			return workflow.EnqueueSLARecalc(ctx, tx, name)
		},
		EncryptSecret: func(_, plaintext string) (string, error) {
			return w.keyring.Encrypt(dekPlatformSecrets, []byte(plaintext))
		},
		DecryptSecret: func(ciphertext string) (string, error) { // 组织同步读取 IdP 密钥
			b, err := w.keyring.Decrypt(ciphertext)
			return string(b), err
		},
	})
	if err != nil {
		return err
	}
	w.setupBrowser(env)
	if err := w.setupRuntime(ctx, env); err != nil {
		return err
	}
	w.states = platform.NewAppStates(w.platform)
	w.platform.SetKBExtractor(kbExtractText) // 知识库资料文字抽取（wire_kb.go）
	wireBot(w.platform)                      // 企业机器人（wire_bot.go）
	importBundledConnectors(ctx, env)        // 镜像内置的连接器包（ADR-492）
	wireConnectors(w.platform, env)          // 企业应用与连接器框架（wire_connector.go，ADR-381～385）
	host, _ := os.Hostname()
	in := store.Instance{ID: w.instanceID.String(), Hostname: host, Version: readBuildInfo().Version, Roles: cfg.Server.Roles,
		Pools: w.pools.Limits, StartedAt: time.Now()}
	if err := w.platformTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error { return store.RegisterInstance(ctx, tx, in) }); err != nil {
		return err
	}
	env.spawn("instance", func(ctx context.Context) error {
		if err := w.platform.RunInstance(ctx, in, 10*time.Second); err != nil && !errors.Is(err, context.Canceled) {
			env.log.Error("实例心跳", "err", err)
		}
		return nil
	})
	return nil
}

// 第 6 步：快照管理器；并行加载全部 active 应用（每个应用独立失败）。
func (w *wiring) loadSnapshots(ctx context.Context, env *serveEnv) error {
	cfg := env.cfg
	w.decider = authz.NewDecider(policySource{w}, w.subjects, platform.NewAuthorizer(w.platform))
	w.roles = authz.NewRoles(authz.RolesOptions{DB: w.pools.Runtime, Policies: policySource{w}, Subjects: w.subjects})
	if err := w.openFiles(env); err != nil {
		return err
	}
	bulkMax, exportRows := w.quotas(ctx)
	if err := w.openWorkflow(env); err != nil {
		return err
	}
	w.data = data.New(data.Deps{
		DB: w.pools.Runtime, Migrator: w.pools.Migrator, Signer: w.signer, Expr: w.engine, Org: authz.NewOrg(w.pools.Runtime),
		Directory:            authz.NewDirectory(w.pools.Runtime), // 导入导出的人员、部门名称（第 7.12.1 节）
		Decider:              &adapt.DataDecider{Policies: w.policy, Subjects: w.subjects},
		ShowSensitiveHistory: !cfg.History.MaskSensitive,
		Snapshot:             w.dataModel,
		Reload: func(ctx context.Context, app string) (*model.App, error) {
			s, err := w.snaps.Reload(ctx, app)
			if err != nil {
				return nil, err
			}
			return snapshot.ArtifactOf[*model.App](s, adapt.ArtifactDataModel)
		},
		Approvals:        dataApprovals{w.wf},
		Linker:           w.files,
		Files:            dataFileStore{w.files},
		BulkMax:          bulkMax,
		ExportRowsPerDay: exportRows,
		ReadAudit:        w.readAuditor(),         // wire_ext_setup.go
		CrossApp:         lateInvoker{w.registry}, // 跨应用引用的 expand（第 5.5.3 节）
		Print:            w.printDeps(env),        // 打印：PDF 转换、站点地址（wire_print.go）
	})
	w.data.SetExportRoleQuotas(w.exportRoleQuotas(ctx))             // 按角色覆盖的导出额度；变更后由 settingsChanged 重新读取
	w.calendars = newCalendarCache(w.platform, cfg.Server.Timezone) // 工作日历（wire_calendar.go，ADR-090）
	w.engine.SetCalendars(w.calendars)
	// data 先于 schema 构造：迁移执行器的发布后回填由 data 计算（Calc，注入边 schema → data）。
	// InstancesLoaded 为空时 schema 查询 platform.instance。
	w.schema = schema.New(schema.Deps{
		Calc:    w.data,
		Runtime: w.pools.Runtime, Migrator: w.pools.Migrator, LockConn: w.pools.ConnectMigratorLock, APIGroup: w.apiGroup,
		Expr: adapt.NewExprChecker(w.engine), Policies: &adapt.PolicyCompiler{Engine: w.engine}, Timezone: cfg.Server.Timezone,
		Features: dslFeatures, DataKeys: appDataKeys{w}, BlindIndexer: blindIndexer{w}, // wire_ext_setup.go
		Capabilities: dslCatalog{w.registry}, Apps: dslApps{w.registry}, // wire_schema.go
		OwnCapabilities:       adapt.DraftInputSchemas,        // 草稿中本应用能力的参数定义（ADR-505）
		OwnObjectCapabilities: adapt.DraftObjectInputSchemas,  // 按对象生成，大应用只为受影响的对象重新生成（ADR-512）
		RuntimeCheck:          runtimeCheck(w.engine),         // 第 8 步：按运行时链路编译草稿（ADR-508）
		Calendars:             w.calendars,                    // 工作日历是否存在（wire_calendar.go）
		AfterSystemTables:     w.provisionSemanticTable,       // 语义检索向量表（wire_search.go）
		StartTestEnv:          w.startTestEnv,                 // 测试环境创建（wire_testenv.go）
		LoadStatus:            loadStatusSource{w.loadBook()}, // 能力加载记录（wire_loadstatus.go，ADR-468）
	})
	compilers := append(w.schema.Compilers(),
		adapt.AuthzCompiler{Engine: w.engine},
		w.dataModelCompiler())
	w.snaps = snapshot.NewManager(w.schema, compilers...)
	w.openSearch(env)
	if err := w.openSemantic(env); err != nil { // wire_search.go
		return err
	}

	keys, err := w.activeApps(ctx)
	if err != nil {
		return err
	}
	if refs, err := w.testEnvApps(ctx); err != nil { // 测试环境快照（"<key>@test"，wire_testenv.go）
		env.log.Warn("读取测试环境列表", "err", err)
	} else {
		keys = append(keys, refs...)
	}
	g, gctx := run.WithContext(ctx)
	for _, k := range keys {
		g.Go("snapshot:"+k, func(context.Context) error {
			if _, err := w.snaps.Get(gctx, k); err != nil {
				env.log.Error("应用快照加载失败，标记为不可用", "app", k, "err", err)
			}
			return nil // 每个应用独立失败（第 3.5 节第 6 步）
		})
	}
	return g.Wait()
}

func (w *wiring) openFiles(env *serveEnv) error {
	cfg := env.cfg
	var st files.Store
	var err error
	switch cfg.Files.Backend {
	case "s3":
		ak, err1 := config.ReadSecretFile(cfg.Files.S3.AccessKeyIDFile)
		sk, err2 := config.ReadSecretFile(cfg.Files.S3.SecretAccessKeyFile)
		if err := errors.Join(err1, err2); err != nil {
			return err
		}
		st, err = files.NewS3Store(files.S3Config{Endpoint: cfg.Files.S3.Endpoint, Region: cfg.Files.S3.Region, Bucket: cfg.Files.S3.Bucket,
			Prefix: cfg.Files.S3.Prefix, AccessKeyID: ak, SecretAccessKey: sk, ForcePathStyle: cfg.Files.S3.ForcePathStyle})
	default:
		st, err = files.NewLocalStore(cfg.Files.Local.Dir)
	}
	if err != nil {
		return fmt.Errorf("附件存储: %w", err)
	}
	w.files, err = files.New(files.Deps{
		DB: w.pools.Runtime, Store: st, Signer: w.signer, Audit: files.TableAuditor{DB: w.pools.Runtime},
		Visibility: filesVisibility{w.lateData()},
		MaxSize:    int64(cfg.Files.MaxSize), PublicURL: cfg.Files.PublicURL, ServerURL: cfg.Server.PublicURL,
		Allowlist: filesAllowlist(cfg.Files.MimeAllowlist, w.platform), // platform.setting 覆盖（wire_filesallowlist.go）
		// 文本提取任务与提取后重建检索索引（wire_fileextract.go）
		EnqueueExtraction: enqueueFileExtraction, OnTextExtracted: w.onTextExtracted,
	})
	return err
}

// openSearch 加载中文分词词典；找不到词典时不提供检索能力。
func (w *wiring) openSearch(env *serveEnv) {
	path := dictPath()
	if path == "" {
		env.log.Warn("未找到 jieba 词典，检索能力不可用")
		return
	}
	seg, err := search.NewSegmenter(path)
	if err != nil {
		env.log.Warn("加载 jieba 词典失败，检索能力不可用", "err", err)
		return
	}
	w.seg = seg
	w.dict = newDictState(seg)
	w.search, err = search.New(search.Deps{DB: w.pools.Runtime, Segmenter: seg, Visibility: searchVisibility{w.lateData()}})
	if err != nil {
		env.log.Warn("检索服务", "err", err)
	}
}

// dictPath 查找词典：工作目录下 dict/，或可执行文件旁 ../dict、./dict。
// （ZEOKEEL_ 前缀的环境变量全部属于配置项，这里不另设环境变量。）
func dictPath() string {
	cands := []string{"dict/dict.txt"}
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		cands = append(cands, filepath.Join(d, "..", "dict", "dict.txt"), filepath.Join(d, "dict", "dict.txt"))
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func (w *wiring) activeApps(ctx context.Context) ([]string, error) {
	var keys []string
	err := w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key FROM platform.app WHERE status = 'active' ORDER BY key`)
		if err != nil {
			return err
		}
		keys, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return keys, err
}

func (w *wiring) policy(app string) (*authz.Policy, bool) {
	s := w.snaps.Current(app)
	if s == nil {
		return nil, false
	}
	p, err := snapshot.ArtifactOf[*authz.Policy](s, adapt.ArtifactPolicy)
	return p, err == nil
}

func (w *wiring) dslApp(app string) *dsl.App {
	s := w.snaps.Current(app)
	if s == nil {
		return nil
	}
	a, err := snapshot.ArtifactOf[*dsl.App](s, schema.ArtifactDSL)
	if err != nil {
		return nil
	}
	return a
}

package main

// 本文件装配流程引擎（第 11 章）：引擎依赖的适配器、任务处理器、outbox 分发器、调度器与平台内置定时任务。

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

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/federation"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 平台内置定时任务名（第 11.6 节；trash_cleanup 等由 workflow 按 SystemHooks 登记）。
const (
	taskAuditChainVerify = "audit_chain_verify"
	taskAliasExpiry      = "alias_expiry"
)

// openWorkflow 创建流程引擎（第 6 步，data 之前：写入管道的审批锁与流转审批由引擎提供）。
// 引擎对注册表、data 的依赖都经延迟适配器在调用时取得。
func (w *wiring) openWorkflow(env *serveEnv) error {
	cfg := env.cfg
	loc, err := time.LoadLocation(cfg.Server.Timezone)
	if err != nil {
		loc = nil // workflow 使用默认时区
	}
	mailer, err := newMailer(cfg.Mail)
	if err != nil {
		return err
	}
	w.wfDefs = workflow.NewCatalog(w.pools.Runtime, w.engine, w.apiGroup)
	d := workflow.Deps{
		DB: w.pools.Runtime, Migrator: w.pools.Migrator, Defs: w.wfDefs,
		EgressRetentionDays: cfg.Runtime.Egress.RetentionDays,
		Invoker:             wfInvoker{w.registry},
		Capabilities:        regCapInfo{w.registry},
		Directory:           wfDirectory{w},
		ApprovedCalls: lateApproved{reg: w.registry,
			execute: func(ctx context.Context, clientID, approvalID string, invoke func(context.Context) (*contract.Result, error)) (*contract.Result, error) {
				if w.platform == nil {
					return invoke(ctx)
				}
				return w.platform.ExecuteAgentApproval(ctx, clientID, approvalID, invoke)
			}},
		// 审批被拒绝/撤回：把拒绝结果回灌等待中的 Agent 任务（H4-2）；尽力重试 3 次，失败只记日志（任务仍可由维护 TTL 收敛）。
		ApprovalFinished: func(ctx context.Context, app string, instanceID uuid.UUID, status string) {
			if w.platform == nil {
				return
			}
			var lastErr error
			for attempt := 0; attempt < 3; attempt++ {
				if err := w.platform.ResumeAgentApprovalOutcome(ctx, instanceID, status); err == nil {
					return
				} else {
					lastErr = err
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(30 * time.Millisecond):
				}
			}
			if env.log != nil {
				env.log.Warn("审批结束回灌 Agent 任务失败", "app", app, "instanceId", instanceID.String(), "status", status, "err", lastErr)
			}
		},
		// 确认清理（审计第十轮高 1）：auth_cleanup 走 platform.CleanupConfirmations（approved 超时按幂等表恢复
		// executed/failed 并写 agent_result；expire/purge 同事务），不再由 SQL 直接置 failed。
		ConfirmCleanup: func(ctx context.Context) error {
			if w.platform == nil {
				return nil
			}
			st, err := w.platform.CleanupConfirmations(ctx)
			if err != nil {
				if env.log != nil {
					env.log.Warn("确认清理失败", "err", err)
				}
				return err
			}
			if env.log != nil && (st.Expired+st.Recovered+st.Failed+st.Deleted) > 0 {
				env.log.Info("确认清理完成", "expired", st.Expired, "recovered", st.Recovered, "failed", st.Failed, "deleted", st.Deleted)
			}
			return nil
		},
		Transitions: wfTransitions{run: lateTransitionRunner{w}, model: w.dataModel},
		Records:     w.approvalRecords(), // wire_records.go
		HTTP:        env.outbound,
		Secrets:     w.keyring,
		Channels:    notifyChannelSource{w.platform}, // wire_notify.go
		IM:          imDirectory{w.platform},         // 个人工作通知（wire_im.go，ADR-084）
		Todos:       todoWriter{w.platform},          // 统一待办同步（wire_todo.go，ADR-092）
		SLAFields:   slaFieldWriter{w},               // 服务时限写回字段（wire_calendar.go，ADR-091）
		IMClients:   newIMClients(env),
		PublicURL:   imPublicURL(env),
		Signer:      w.signer, // 审批列表游标（用途 cursor）
		MCP: wfMCP{func() fedCaller {
			if w.ext.fed == nil {
				return nil
			}
			return w.ext.fed
		}},
		Expr:     w.engine,
		APIGroup: w.apiGroup, DeploymentID: w.deployID, ServerTZ: loc, Logger: env.log,
		Hooks: workflow.SystemHooks{
			Trash:       w.enqueueTrashCleanup, // wire_maintenance.go：回收站与软删除记录清理
			Attachments: w.sweepAttachments,
			// 组织同步（第 9.4.3 节）：每分钟检查各 IdP 的同步计划，到期的入队 idp.sync。
			OrgSync:     func(ctx context.Context) error { _, err := w.orgSyncScheduler(loc).Tick(ctx); return err },
			OrgSyncCron: "* * * * *",
			SigningKeys: w.maintainSigningKeys, // wire_maintenance.go（第 9.3.5 节）
		},
	}
	if mailer != nil {
		d.Mailer = mailer
	}
	if env.outbound == nil {
		d.HTTP = nil
	}
	w.wf, err = workflow.New(d)
	if err != nil {
		return err
	}
	w.wireAgentApprovalWithdraw() // ADR-296：Agent 任务等待到期/终态时撤回审批实例（wire_approval_withdraw.go）
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskAuditChainVerify, Cron: "30 3 * * *", Run: w.verifyAuditChains})
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskAliasExpiry, Cron: "0 3 * * *", Run: w.enqueueAliasExpiry})
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskAPITokenExpiry, Cron: "0 9 * * *", Run: apiTokenExpiryHook(w.platform)}) // wire_apitoken.go
	w.registerRoutineTick()                                                                                                   // 定时任务：每分钟处理到期定时任务（wire_routine.go）
	w.registerBillingMaintenance()                                                                                            // 计费维护：月初账期/结转 + 超时预扣回收（billing_period.go）
	// 离职员工助理数据清理（wire_offboard.go，ADR-476）
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskAgentOffboard, Cron: "*/10 * * * *", Run: agentOffboardHook(w.platform, env.log)})
	// 运行记录保留（wire_runrecords.go，ADR-527）
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskRunRecords, Cron: cronRunRecords, Run: runRecordsHook(w.platform, env.log)})
	return nil
}

func newMailer(c config.Mail) (*workflow.SMTPMailer, error) {
	if c.SMTPHost == "" {
		return nil, nil
	}
	pw := ""
	if c.PasswordFile != "" {
		v, err := config.ReadSecretFile(c.PasswordFile)
		if err != nil {
			return nil, fmt.Errorf("读取邮件密码: %w", err)
		}
		pw = v
	}
	return workflow.NewSMTPMailer(c, pw)
}

// startWorkflow 在 worker 角色中登记引擎的任务处理器并启动 outbox 分发器与调度器（第 11.2、11.6 节）。
func (w *wiring) startWorkflow(env *serveEnv) {
	w.wf.Register(w.worker)
	syncer := &orgsync.Syncer{Sources: orgSources(env), Creds: w.orgStore(), Writer: w.orgStore()}
	w.worker.Handle(platform.JobKindIdPSync, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		res, err := syncer.HandleJob(ctx, j.Payload)
		return queue.Outcome{Result: res}, err
	}})
	w.worker.Handle(schema.AliasExpiryJobKind, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		return queue.Outcome{}, w.schema.HandleAliasExpiryJob(ctx, j.Payload)
	}})
	w.startSearchIndex()      // search.index 订阅者与语义检索回填（wire_search.go），须在分发器之前登记
	w.startRoutineEvents(env) // agent.routine.event 订阅者：事件触发的定时任务（wire_routine.go），须在分发器之前登记
	w.startFileExtraction()   // file.extract_text 任务（wire_fileextract.go）
	disp := w.wf.NewDispatcher(0)
	w.dispatcher.Store(disp)
	env.spawn("outbox-dispatcher", disp.Run)
	env.spawn("scheduler", func(ctx context.Context) error {
		if err := w.wf.RunScheduler(ctx); err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	})
}

// orgStore 以 platform 的同步写入方法实现 orgsync 的 Writer、CredentialLoader、ScheduleStore。
func (w *wiring) orgStore() *orgsync.PlatformStore { return &orgsync.PlatformStore{P: w.platform} }

func (w *wiring) orgSyncScheduler(loc *time.Location) *orgsync.Scheduler {
	return &orgsync.Scheduler{Store: w.orgStore(), Loc: loc}
}

// orgSources 是组织同步的通讯录来源（企业微信、钉钉、飞书经出站客户端；LDAP 为内网目录连接）。
func orgSources(env *serveEnv) []platform.DirectorySource {
	srcs := []platform.DirectorySource{&orgsync.WeCom{Client: env.outbound}, &orgsync.DingTalk{Client: env.outbound}, &orgsync.LDAP{}}
	if im := newIMClients(env); im != nil {
		srcs = append(srcs, &orgsync.Feishu{API: im.Feishu}) // ADR-085
	}
	return srcs
}

// wakeOutbox 处理 NOTIFY zeokeel_outbox（payload 为应用 key）。
func (w *wiring) wakeOutbox(app string) {
	if d := w.dispatcher.Load(); d != nil {
		d.Wake(app)
	}
}

// onPublished 在应用发布新的 DSL 版本后调用（Webhook 失败计数清零，第 11.7 节）。
func (w *wiring) onPublished(ctx context.Context, app string) {
	if w.wf == nil {
		return
	}
	if err := w.wf.OnPublished(ctx, app); err != nil && !errors.Is(err, workflow.ErrNotPublished) {
		w.log().Warn("流程引擎处理发布", "app", app, "err", err)
	}
}

// workflowSpecs 返回应用的流程、审批、任务能力与 DSL Action 能力。
func (w *wiring) workflowSpecs(app string, a *dsl.App) []contract.CapabilitySpec {
	if w.wf == nil {
		return nil
	}
	specs := w.wf.AppCapabilities(app)
	if a != nil {
		specs = append(specs, actionSpecs(a, w.wf.RunAction, func(id string, err error) {
			w.log().Error("动作能力无效，已跳过", "app", app, "capability", id, "err", err)
		})...)
	}
	return specs
}

// ---- 内置定时任务 ----

// enqueueAliasExpiry 为每个 active 应用入队别名期满清理（schema.AliasExpiryJobKind，第 6.5 节）。
func (w *wiring) enqueueAliasExpiry(ctx context.Context) error {
	return w.enqueuePerApp(ctx, schema.AliasExpiryJobQueue, schema.AliasExpiryJobKind, func(app string) any { return schema.AliasExpiryPayload{App: app} })
}

// enqueuePerApp 在一个平台事务中为每个 active 应用入队一个任务（unique_key = <kind>:<app>，已有排队的不重复）。
func (w *wiring) enqueuePerApp(ctx context.Context, q, kind string, payload func(app string) any) error {
	apps, err := w.activeApps(ctx)
	if err != nil {
		return err
	}
	return w.platformTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		for _, app := range apps {
			b, _ := json.Marshal(payload(app))
			if _, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: q, Kind: kind, AppKey: app, Payload: b, UniqueKey: kind + ":" + app}); err != nil {
				return fmt.Errorf("入队 %s（%s）: %w", kind, app, err)
			}
		}
		return nil
	})
}

// sweepAttachments 对每个 active 应用执行附件孤儿清理（第 13.1.3 节）。
func (w *wiring) sweepAttachments(ctx context.Context) error {
	if w.files == nil {
		return nil
	}
	apps, err := w.activeApps(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, app := range apps {
		if _, err := w.files.Sweep(ctx, app); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", app, err))
		}
	}
	return errors.Join(errs...)
}

// verifyAuditChains 校验平台与各应用的审计哈希链（第 10.8.1 节）；不完整时通知平台管理员。
func (w *wiring) verifyAuditChains(ctx context.Context) error {
	reports, err := store.VerifyAllAuditChains(ctx, w.pools.Runtime, store.VerifyOptions{})
	if err != nil {
		return err
	}
	var bad []string
	for _, r := range reports {
		if !r.OK() {
			bad = append(bad, r.Chain)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	w.log().Error("审计哈希链校验失败", "chains", bad)
	admins, err := wfDirectory{w}.PlatformAdmins(ctx)
	if err != nil {
		return err
	}
	if len(admins) == 0 {
		return nil
	}
	return w.platformTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		day := time.Now().UTC().Format("2006-01-02")
		n := workflow.Notification{Users: admins, Kind: workflow.NotifySystem, Title: "审计哈希链校验失败",
			Body: fmt.Sprintf("%d 条审计链不完整：%v", len(bad), bad), Email: true}
		return workflow.EnqueueNotification(ctx, tx, n, "audit_chain_verify:"+day)
	})
}

// ---- 引擎依赖的适配器 ----

// wfInvoker 在调用时取得注册表（引擎先于注册表创建）。
type wfInvoker struct{ reg func() *registry.Registry }

func (l wfInvoker) Invoke(ctx context.Context, p *contract.Principal, id string, raw json.RawMessage) (*contract.Result, error) {
	r := l.reg()
	if r == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "能力注册表尚未就绪")
	}
	return r.Invoke(ctx, p, id, raw)
}

// lateApproved 实现 workflow.ApprovedCallInvoker（registry.InvokeApproved，第 10.6.4 节）。
// validate 用于 Agent 任务：审批通过后、执行冻结调用前复核任务仍在等待该审批（审计 H4 审批路径）。
type lateApproved struct {
	reg func() *registry.Registry
	// execute 在 Agent 审批路径上串行化执行（占位→调用→回灌→释放；H4-3）；nil 时退回 validate+invoke+resume。
	execute  func(ctx context.Context, clientID, approvalID string, invoke func(context.Context) (*contract.Result, error)) (*contract.Result, error)
	validate func(ctx context.Context, clientID, approvalID string) error
	resume   func(ctx context.Context, clientID, approvalID string, result json.RawMessage) error
}

func (l lateApproved) InvokeApproved(ctx context.Context, p *contract.Principal, id string, frozen json.RawMessage, key string) (*contract.Result, error) {
	isAgent := p != nil && strings.HasPrefix(p.ClientID, "agent:")
	approvalID := strings.TrimPrefix(key, "approval:")
	// 兼容/单测路径：未注入 execute 时先做独立校验（H4-1）。
	if isAgent && l.execute == nil && l.validate != nil {
		if err := l.validate(ctx, p.ClientID, approvalID); err != nil {
			return nil, err
		}
	}
	r := l.reg()
	if r == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "能力注册表尚未就绪")
	}
	if isAgent && l.execute != nil {
		return l.execute(ctx, p.ClientID, approvalID, func(ctx context.Context) (*contract.Result, error) {
			return r.InvokeApproved(ctx, p, id, frozen, key)
		})
	}
	res, err := r.InvokeApproved(ctx, p, id, frozen, key)
	if err != nil {
		return nil, err
	}
	if l.resume != nil && p != nil && strings.HasPrefix(p.ClientID, "agent:") {
		approvalID := strings.TrimPrefix(key, "approval:")
		var rj json.RawMessage = json.RawMessage(`{}`)
		if res != nil {
			if res.Value != nil {
				if b, jerr := json.Marshal(res.Value); jerr == nil {
					rj = rawJSONBytes(b)
				}
			} else if res.Text != "" {
				if b, jerr := json.Marshal(map[string]any{"text": res.Text}); jerr == nil {
					rj = rawJSONBytes(b)
				}
			}
		}
		if rerr := l.resume(ctx, p.ClientID, approvalID, rj); rerr != nil {
			return nil, rerr
		}
	}
	return res, nil
}

func rawJSONBytes(b []byte) json.RawMessage { return json.RawMessage(b) }

// regCapInfo 实现 workflow.CapabilityInfo（按当前注册表快照）。
type regCapInfo struct{ reg func() *registry.Registry }

func (c regCapInfo) CapabilityKind(id string) (contract.Kind, bool, bool) {
	r := c.reg()
	if r == nil {
		return "", false, false
	}
	cp, ok := r.Snapshot().Capability(id)
	if !ok {
		return "", false, false
	}
	s := cp.Spec()
	return s.Kind, s.Idempotent, true
}

// ValidateArgs 实现 workflow.ArgsValidator（ADR-505）：测试版拦截跨应用与平台 mutation 前按当前注册表快照校验参数。
func (c regCapInfo) ValidateArgs(id string, raw json.RawMessage) error {
	r := c.reg()
	if r == nil {
		return nil // 注册表未就绪：不校验，与拦截前的行为相同
	}
	return r.Snapshot().ValidateArgs(id, raw)
}

var _ workflow.ArgsValidator = regCapInfo{}

// transitionApprovals 是 workflow.Engine 中写入管道需要的部分。
type transitionApprovals interface {
	RecordLocked(ctx context.Context, tx pgx.Tx, app, objectID string, recordID uuid.UUID) (bool, error)
	StartTransitionApproval(ctx context.Context, tx pgx.Tx, r workflow.TransitionApprovalRequest) (uuid.UUID, error)
}

// dataApprovals 实现 data.ApprovalStarter（方法名与 workflow 不同，在此适配）。
type dataApprovals struct{ e transitionApprovals }

func (a dataApprovals) Locked(ctx context.Context, tx pgx.Tx, app *model.App, objectID string, recordID uuid.UUID) (bool, error) {
	return a.e.RecordLocked(ctx, tx, app.Ref(), objectID, recordID)
}

func (a dataApprovals) StartTransition(ctx context.Context, tx pgx.Tx, r *data.TransitionApproval) (uuid.UUID, error) {
	return a.e.StartTransitionApproval(ctx, tx, workflow.TransitionApprovalRequest{
		App: r.App.Ref(), ApprovalName: r.Transition.Approval, ObjectID: r.Object.ID, ObjectName: r.Object.Name,
		RecordID: r.RecordID, Record: r.Record, Transition: r.Transition.Name, Input: r.Input, Initiator: r.Initiator,
		RecordFields: calc.Record(r.Object).Fields, // 审批条件按字段类型求值，与写入管道的 condition 一致
	})
}

// approvedRunner 是 data.Service 中执行审批通过的流转的部分。
type approvedRunner interface {
	RunApprovedTransition(ctx context.Context, at data.ApprovedTransition) error
	ApplyApproverFields(ctx context.Context, f data.ApproverFields) error
}

type lateTransitionRunner struct{ w *wiring }

func (l lateTransitionRunner) RunApprovedTransition(ctx context.Context, at data.ApprovedTransition) error {
	if l.w.data == nil {
		return contract.Errorf(contract.CodeUnavailable, "数据服务尚未就绪")
	}
	return l.w.data.RunApprovedTransition(ctx, at)
}

func (l lateTransitionRunner) ApplyApproverFields(ctx context.Context, f data.ApproverFields) error {
	if l.w.data == nil {
		return contract.Errorf(contract.CodeUnavailable, "数据服务尚未就绪")
	}
	return l.w.data.ApplyApproverFields(ctx, f)
}

// ApplyApproverFields 实现 workflow.ApproverFieldsWriter（审批人填写字段，ADR-073；同一注入边 workflow → data）。
func (t wfTransitions) ApplyApproverFields(ctx context.Context, f workflow.ApproverFields) error {
	m, err := t.model(ctx, f.App)
	if err != nil {
		return err
	}
	return t.run.ApplyApproverFields(ctx, data.ApproverFields{App: m, ObjectID: f.ObjectID, RecordID: f.RecordID, Actor: f.Actor,
		Values: f.Values, Claim: f.Claim})
}

// wfTransitions 实现 workflow.ApprovedTransitionRunner：按应用 key 取当前数据模型后交给 data。
type wfTransitions struct {
	run   approvedRunner
	model func(ctx context.Context, app string) (*model.App, error)
}

func (t wfTransitions) RunApprovedTransition(ctx context.Context, at workflow.ApprovedTransition) error {
	m, err := t.model(ctx, at.App)
	if err != nil {
		return err
	}
	return t.run.RunApprovedTransition(ctx, data.ApprovedTransition{
		App: m, ObjectID: at.ObjectID, RecordID: at.RecordID, Transition: at.Transition, Input: at.Input,
		Initiator: at.Initiator, ApprovalInstanceID: at.ApprovalInstanceID, Claim: at.Claim,
	})
}

// wfDirectory 实现 workflow.Directory（组织与角色信息）。
type wfDirectory struct{ w *wiring }

func (d wfDirectory) UserInfo(ctx context.Context, app string, id uuid.UUID) (*expr.User, error) {
	if id == contract.SystemUserID {
		return &expr.User{ID: id.String(), Roles: []string{"admin"}}, nil
	}
	sub, err := d.w.subjects.Subject(ctx, app, id)
	if err != nil {
		return nil, err
	}
	u := &expr.User{ID: id.String(), Departments: sub.DeptIDs, PrimaryDepartment: sub.PrimaryDept, Level: sub.Level,
		Company: sub.PrimaryCompany, Companies: sub.CompanyIDs}
	if p, ok := d.w.policy(app); ok && p != nil {
		u.Roles = p.RoleNames(sub.RoleIDs) // 与内置名同名的 DSL 角色优先（ADR-228）
	} else if sub.IsOwner() {
		u.Roles = []string{authz.AdminRoleName}
	}
	return u, nil
}

func (d wfDirectory) RoleMembers(ctx context.Context, app, role string) ([]uuid.UUID, error) {
	return d.w.platform.RoleMembers(ctx, app, role)
}

func (d wfDirectory) optionalUser(ctx context.Context, q string, id uuid.UUID) (uuid.UUID, bool, error) {
	var out *uuid.UUID
	err := d.w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, q, id).Scan(&out)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || out == nil {
		return uuid.Nil, false, err
	}
	return *out, true, nil
}

func (d wfDirectory) ManagerOf(ctx context.Context, id uuid.UUID) (uuid.UUID, bool, error) {
	return d.optionalUser(ctx, `SELECT manager_id FROM platform.users WHERE id = $1`, id)
}

func (d wfDirectory) DepartmentLeaderOf(ctx context.Context, id uuid.UUID) (uuid.UUID, bool, error) {
	return d.optionalUser(ctx, `SELECT d.leader_id FROM platform.user_department ud
JOIN platform.department d ON d.id = ud.dept_id WHERE ud.user_id = $1 AND ud.is_primary`, id)
}

// AppAdmins 返回 "需要应用管理者处理" 的通知对象（挂起审批、流程失败等，第 8.3.1 节）：应用负责人与业务管理员；
// 测试环境另含正式版负责人与开发者（隐式 rol_admin，第 6.20.6 节）。按角色 ID 查询，不受 DSL 同名角色影响。
func (d wfDirectory) AppAdmins(ctx context.Context, app string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	add := func(ref, role string) error {
		ms, err := d.w.platform.RoleMembers(ctx, ref, role)
		if err != nil {
			return err
		}
		for _, id := range ms {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		return nil
	}
	if err := add(app, authz.AdminRoleName); err != nil {
		return nil, err
	}
	key, env := store.SplitAppRef(app)
	if !env.IsTest() {
		if err := add(app, authz.BizAdminRoleID); err != nil {
			return nil, err
		}
		return ids, nil
	}
	for _, role := range []string{authz.AdminRoleName, authz.DeveloperRoleID} {
		if err := add(key, role); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func (d wfDirectory) PlatformAdmins(ctx context.Context) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := d.w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT u.id FROM platform.users u WHERE u.status = 'active' AND u.id IN (
  SELECT subject_id FROM platform.role_binding WHERE role = $1 AND subject_type = 'user'
  UNION SELECT gm.user_id FROM platform.role_binding rb JOIN platform.group_member gm ON gm.group_id = rb.subject_id
   WHERE rb.role = $1 AND rb.subject_type = 'group') ORDER BY u.id`, store.PlatformRoleAdmin)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	return ids, err
}

// IsAppAdmin 实现 workflow.Directory：审批与流程运维（负责人或业务管理员，第 8.3.1 节）。
func (d wfDirectory) IsAppAdmin(ctx context.Context, app string, id uuid.UUID) (bool, error) {
	if id == contract.SystemUserID {
		return true, nil
	}
	sub, err := d.w.subjects.Subject(ctx, app, id)
	if err != nil {
		return false, err
	}
	return sub.CanManage(), nil // 负责人或业务管理员（第 8.3.1 节）
}

// IsAppDeveloper 实现 workflow.DeveloperDirectory：应用开发者可以查看流程实例（第 8.3.1 节）。
func (d wfDirectory) IsAppDeveloper(ctx context.Context, app string, id uuid.UUID) (bool, error) {
	if id == contract.SystemUserID {
		return true, nil
	}
	sub, err := d.w.subjects.Subject(ctx, app, id)
	if err != nil {
		return false, err
	}
	return sub.CanDevelop(), nil
}

// fedCaller 是 federation.Service 中流程 call: mcp 需要的部分。
type fedCaller interface {
	CallMCP(ctx context.Context, p *contract.Principal, call federation.MCPCall) (*contract.Result, error)
}

// wfMCP 实现 workflow.MCPCaller：联邦服务在注册表之后创建，调用时取得。
type wfMCP struct{ fed func() fedCaller }

func (m wfMCP) CallMCP(ctx context.Context, p *contract.Principal, c workflow.MCPCall) (*contract.Result, error) {
	f := m.fed()
	if f == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "外部 MCP 服务不可用")
	}
	return f.CallMCP(ctx, p, federation.MCPCall{Endpoint: c.Endpoint, Headers: c.Headers, Method: c.Method,
		Parameters: c.Parameters, IdempotencyKey: c.IdempotencyKey})
}

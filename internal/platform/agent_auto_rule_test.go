package platform

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func autoRuleCap(id string, verb contract.Verb, risk contract.Risk, confirm contract.ConfirmPolicy) AgentToolInfo {
	app := ""
	if !strings.HasPrefix(id, "platform.") {
		app = strings.SplitN(id, ".", 2)[0]
	}
	return AgentToolInfo{ID: id, Title: id, Kind: contract.KindMutation, Verb: verb, App: app, Risk: risk, Confirm: confirm}
}

// 能力是否可建 / 可命中规则（ADR-264）：只覆盖应用的低 / 中风险、Confirm=none、非删除类写操作，且受管理员上限约束。
func TestAgentAutoRuleCapEligible(t *testing.T) {
	on := autoRulePolicy{Enabled: true, MaxRisk: contract.RiskMedium}
	lowOnly := autoRulePolicy{Enabled: true, MaxRisk: contract.RiskLow}
	off := autoRulePolicy{Enabled: false, MaxRisk: contract.RiskMedium}
	query := AgentToolInfo{ID: "crm.customer.query", App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	cases := []struct {
		name   string
		info   AgentToolInfo
		pol    autoRulePolicy
		ok     bool
		reason string
	}{
		{"低风险新建", autoRuleCap("crm.customer.create", contract.VerbCreate, contract.RiskLow, contract.ConfirmNone), on, true, ""},
		{"中风险修改", autoRuleCap("crm.customer.update", contract.VerbUpdate, contract.RiskMedium, contract.ConfirmNone), on, true, ""},
		{"流转", autoRuleCap("crm.customer.follow", contract.VerbTransition, contract.RiskLow, contract.ConfirmNone), on, true, ""},
		{"转移负责人", autoRuleCap("crm.customer.assign", contract.VerbAssign, contract.RiskLow, contract.ConfirmNone), on, true, ""},
		{"动作", autoRuleCap("crm.customer.notify", contract.VerbAction, contract.RiskLow, contract.ConfirmNone), on, true, ""},
		{"恢复", autoRuleCap("crm.customer.restore", contract.VerbRestore, contract.RiskLow, contract.ConfirmNone), on, true, ""},
		{"删除永不", autoRuleCap("crm.customer.delete", contract.VerbDelete, contract.RiskLow, contract.ConfirmNone), on, false, "verb"},
		{"批量删除永不", autoRuleCap("crm.customer.bulk_delete", contract.VerbBulkDelete, contract.RiskMedium, contract.ConfirmNone), on, false, "verb"},
		{"批量修改永不", autoRuleCap("crm.customer.bulk_update", contract.VerbBulkUpdate, contract.RiskMedium, contract.ConfirmNone), on, false, "verb"},
		{"导入永不", autoRuleCap("crm.customer.import", contract.VerbImport, contract.RiskMedium, contract.ConfirmNone), on, false, "verb"},
		{"共享永不", autoRuleCap("crm.customer.share", contract.VerbShare, contract.RiskLow, contract.ConfirmNone), on, false, "verb"},
		{"审批决定永不", autoRuleCap("crm.approval.decide", contract.VerbOther, contract.RiskMedium, contract.ConfirmNone), on, false, "verb"},
		{"高风险永不", autoRuleCap("crm.contract.update", contract.VerbUpdate, contract.RiskHigh, contract.ConfirmNone), on, false, "risk"},
		{"极高风险永不", autoRuleCap("crm.contract.update", contract.VerbUpdate, contract.RiskCritical, contract.ConfirmNone), on, false, "risk"},
		{"未知风险按不可", autoRuleCap("crm.contract.update", contract.VerbUpdate, 0, contract.ConfirmNone), on, false, "risk"},
		{"管理员限低风险：中风险不可", autoRuleCap("crm.customer.update", contract.VerbUpdate, contract.RiskMedium, contract.ConfirmNone), lowOnly, false, "risk"},
		{"管理员限低风险：低风险可", autoRuleCap("crm.customer.create", contract.VerbCreate, contract.RiskLow, contract.ConfirmNone), lowOnly, true, ""},
		{"Confirm=human 永不", autoRuleCap("crm.customer.update", contract.VerbUpdate, contract.RiskLow, contract.ConfirmHuman), on, false, "confirm"},
		{"Confirm=approval 永不", autoRuleCap("crm.customer.update", contract.VerbUpdate, contract.RiskLow, contract.ConfirmApproval), on, false, "confirm"},
		{"未知确认策略按不可", autoRuleCap("crm.customer.update", contract.VerbUpdate, contract.RiskLow, ""), on, false, "confirm"},
		{"平台能力不可", autoRuleCap("platform.todo.dismiss", contract.VerbOther, contract.RiskLow, contract.ConfirmNone), on, false, "platform"},
		{"外部服务工具不可", autoRuleCap("platform.ext.mail.send", contract.VerbOther, contract.RiskLow, contract.ConfirmNone), on, false, "platform"},
		{"读不需要", query, on, false, "query"},
		{"全局关闭", autoRuleCap("crm.customer.create", contract.VerbCreate, contract.RiskLow, contract.ConfirmNone), off, false, "disabled"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ok, reason := agentAutoRuleCapEligible(c.info, c.pol)
			if ok != c.ok || reason != c.reason {
				t.Fatalf("eligible = %v/%q，期望 %v/%q", ok, reason, c.ok, c.reason)
			}
		})
	}
}

// 任务来源是否适用规则：只有 autonomous（推断 / 读过外部内容）适用；定时任务、事件、外部 Agent 委托永不适用。
func TestAgentAutoRuleTaskApplies(t *testing.T) {
	cases := []struct {
		name   string
		origin TaskOrigin
		source []string
		want   bool
	}{
		{"员工指令本来就直接执行", TaskOriginUserDirective, []string{SourceConsoleInput}, false},
		{"读过网页", TaskOriginAutonomous, []string{SourceConsoleInput, SourceBrowserPage}, true},
		{"联网命令输出", TaskOriginAutonomous, []string{SourceConsoleInput, SourceSandboxOutput}, true},
		{"粘贴", TaskOriginAutonomous, []string{SourceConsolePaste}, true},
		{"页面上下文", TaskOriginAutonomous, []string{SourceConsoleInput, SourcePageContext}, true},
		{"Skill", TaskOriginAutonomous, []string{SourceConsoleInput, SourceSkillPrompt}, true},
		{"定时任务", TaskOriginAutonomous, []string{SourceScheduled}, false},
		{"定时任务（C1 来源）", TaskOriginAutonomous, []string{agentSourceRoutine}, false},
		{"定时任务后又读网页", TaskOriginAutonomous, []string{agentSourceRoutine, SourceBrowserPage}, false},
		{"外部 Agent 委托", TaskOriginAutonomous, []string{SourceMCPInbound}, false},
		{"Webhook 事件", TaskOriginAutonomous, []string{SourceInboundWebhook}, false},
		{"空 origin 按 autonomous 但无来源", "", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := agentAutoRuleTaskApplies(&Task{Origin: c.origin, Source: c.source}); got != c.want {
				t.Fatalf("applies = %v，期望 %v", got, c.want)
			}
		})
	}
	if agentAutoRuleTaskApplies(nil) {
		t.Fatal("nil 任务不适用")
	}
}

// 规则匹配：风险级别 × 来源 × 是否过期 × 是否撤销 × 全局开关（表驱动，ADR-264）。
func TestAgentAutoRuleMatch(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	future := now.Add(90 * 24 * time.Hour)
	objRule := autoRule{ID: uuid.New(), Scope: autoRuleScopeObject, App: "crm", Object: "customer", Label: "客户关系管理 · 新建/修改客户", ExpiresAt: &future}
	capRule := autoRule{ID: uuid.New(), Scope: autoRuleScopeCapability, App: "crm", CapabilityID: "crm.customer.create", Label: "客户关系管理 · 新建客户", ExpiresAt: &future}
	expired := objRule
	expired.ExpiresAt = &past
	revoked := objRule
	revoked.RevokedAt = &past
	noExpiry := objRule
	noExpiry.ExpiresAt = nil

	external := &Task{Origin: TaskOriginAutonomous, Source: []string{SourceConsoleInput, SourceBrowserPage}}
	routine := &Task{Origin: TaskOriginAutonomous, Source: []string{agentSourceRoutine}}
	directive := &Task{Origin: TaskOriginUserDirective, Source: []string{SourceConsoleInput}}
	on := autoRulePolicy{Enabled: true, MaxRisk: contract.RiskMedium}
	off := autoRulePolicy{Enabled: false, MaxRisk: contract.RiskMedium}
	lowOnly := autoRulePolicy{Enabled: true, MaxRisk: contract.RiskLow}

	create := autoRuleCap("crm.customer.create", contract.VerbCreate, contract.RiskLow, contract.ConfirmNone)
	updateMed := autoRuleCap("crm.customer.update", contract.VerbUpdate, contract.RiskMedium, contract.ConfirmNone)
	updateHigh := autoRuleCap("crm.customer.update", contract.VerbUpdate, contract.RiskHigh, contract.ConfirmNone)
	del := autoRuleCap("crm.customer.delete", contract.VerbDelete, contract.RiskLow, contract.ConfirmNone)
	human := autoRuleCap("crm.customer.update", contract.VerbUpdate, contract.RiskLow, contract.ConfirmHuman)
	otherObj := autoRuleCap("crm.deal.create", contract.VerbCreate, contract.RiskLow, contract.ConfirmNone)
	otherApp := autoRuleCap("hr.customer.create", contract.VerbCreate, contract.RiskLow, contract.ConfirmNone)

	cases := []struct {
		name  string
		task  *Task
		info  AgentToolInfo
		pol   autoRulePolicy
		rules []autoRule
		want  *autoRule
	}{
		{"对象规则命中新建（低）", external, create, on, []autoRule{objRule}, &objRule},
		{"对象规则命中修改（中）", external, updateMed, on, []autoRule{objRule}, &objRule},
		{"高风险不命中", external, updateHigh, on, []autoRule{objRule}, nil},
		{"删除不命中", external, del, on, []autoRule{objRule}, nil},
		{"Confirm=human 不命中", external, human, on, []autoRule{objRule}, nil},
		{"管理员限低风险：中风险不命中", external, updateMed, lowOnly, []autoRule{objRule}, nil},
		{"管理员限低风险：低风险命中", external, create, lowOnly, []autoRule{objRule}, &objRule},
		{"全局关闭不命中", external, create, off, []autoRule{objRule}, nil},
		{"定时任务不命中", routine, create, on, []autoRule{objRule}, nil},
		{"员工指令无需命中", directive, create, on, []autoRule{objRule}, nil},
		{"过期不命中", external, create, on, []autoRule{expired}, nil},
		{"撤销不命中", external, create, on, []autoRule{revoked}, nil},
		{"无有效期的规则命中", external, create, on, []autoRule{noExpiry}, &noExpiry},
		{"单操作规则命中同一操作", external, create, on, []autoRule{capRule}, &capRule},
		{"单操作规则不覆盖修改", external, updateMed, on, []autoRule{capRule}, nil},
		{"其他对象不命中", external, otherObj, on, []autoRule{objRule}, nil},
		{"其他应用同名对象不命中", external, otherApp, on, []autoRule{objRule}, nil},
		{"过期规则后有生效规则", external, create, on, []autoRule{expired, capRule}, &capRule},
		{"没有规则", external, create, on, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := agentAutoRuleMatch(c.task, c.info, c.pol, c.rules, now)
			if (got == nil) != (c.want == nil) || (got != nil && got.ID != c.want.ID) {
				t.Fatalf("match = %+v，期望 %+v", got, c.want)
			}
		})
	}
}

func TestAgentCapObject(t *testing.T) {
	cases := map[string]string{
		"crm.customer.create":      "customer",
		"crm.customer.follow_up":   "customer",
		"crm.customer.action.call": "customer",
		"crm.create":               "",
		"platform.todo.dismiss":    "",
	}
	for id, want := range cases {
		info := autoRuleCap(id, contract.VerbCreate, contract.RiskLow, contract.ConfirmNone)
		if got := agentCapObject(info); got != want {
			t.Errorf("%s 的对象 = %q，期望 %q", id, got, want)
		}
	}
}

// 范围标签："这类操作" 优先用 "新建/修改<对象名>"，否则列出操作标题；单操作用操作标题。
func TestAgentAutoRuleLabels(t *testing.T) {
	mk := func(id, title string, verb contract.Verb) AgentToolInfo {
		i := autoRuleCap(id, verb, contract.RiskLow, contract.ConfirmNone)
		i.Title = title
		return i
	}
	siblings := []AgentToolInfo{
		mk("crm.customer.create", "新建客户", contract.VerbCreate),
		mk("crm.customer.update", "修改客户", contract.VerbUpdate),
		mk("crm.customer.assign", "转移客户负责人", contract.VerbAssign),
		mk("crm.customer.delete", "删除客户", contract.VerbDelete),
		mk("crm.deal.create", "新建商机", contract.VerbCreate),
		{ID: "crm.customer.query", Title: "查询客户", App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone},
	}
	pol := autoRulePolicy{Enabled: true, MaxRisk: contract.RiskMedium}
	scopes := agentAutoRuleScopes("客户关系管理", siblings[0], siblings, pol)
	if len(scopes) != 2 {
		t.Fatalf("应有两种范围：%+v", scopes)
	}
	if scopes[0].Scope != autoRuleScopeObject || scopes[0].Label != "客户关系管理 · 新建/修改客户" {
		t.Fatalf("对象范围标签 = %+v", scopes[0])
	}
	if strings.Join(scopes[0].Covers, "、") != "新建客户、修改客户、转移客户负责人" {
		t.Fatalf("对象范围应只覆盖可自动执行的写操作：%v", scopes[0].Covers)
	}
	if scopes[1].Scope != autoRuleScopeCapability || scopes[1].Label != "客户关系管理 · 新建客户" {
		t.Fatalf("单操作标签 = %+v", scopes[1])
	}
	// 没有新建 / 修改标题时退回列出操作标题
	only := []AgentToolInfo{mk("crm.customer.follow", "跟进", contract.VerbTransition), mk("crm.customer.close", "关闭", contract.VerbTransition),
		{ID: "crm.customer.query", Title: "查询客户", App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}}
	sc := agentAutoRuleScopes("客户关系管理", only[0], only, pol)
	if sc[0].Label != "客户关系管理 · 客户：跟进、关闭" {
		t.Fatalf("退回标签 = %q", sc[0].Label)
	}
	// 没有应用名时用应用 key
	sc = agentAutoRuleScopes("", siblings[0], siblings, pol)
	if !strings.HasPrefix(sc[1].Label, "crm · ") {
		t.Fatalf("无应用名 = %q", sc[1].Label)
	}
}

func TestAgentAutoRulePromptSection(t *testing.T) {
	if got := agentAutoRulePrompt(nil); got != "" {
		t.Fatalf("没有规则时不加段：%q", got)
	}
	got := agentAutoRulePrompt([]string{"客户关系管理 · 新建/修改客户"})
	for _, want := range []string{"【员工设置的总是允许】", "客户关系管理 · 新建/修改客户", "不要因为有规则就做员工没有要求的事"} {
		if !strings.Contains(got, want) {
			t.Fatalf("规则段缺少 %q：%s", want, got)
		}
	}
}

func TestParseAutoRulePolicy(t *testing.T) {
	cases := []struct {
		enabled, maxRisk string
		want             autoRulePolicy
	}{
		{"", "", autoRulePolicy{Enabled: true, MaxRisk: contract.RiskMedium}},
		{"false", "", autoRulePolicy{Enabled: false, MaxRisk: contract.RiskMedium}},
		{"true", `"low"`, autoRulePolicy{Enabled: true, MaxRisk: contract.RiskLow}},
		{"true", `"high"`, autoRulePolicy{Enabled: true, MaxRisk: contract.RiskMedium}}, // 上限最多 medium
		{"oops", `"bad"`, autoRulePolicy{Enabled: true, MaxRisk: contract.RiskMedium}},
	}
	for _, c := range cases {
		var e, m []byte
		if c.enabled != "" {
			e = []byte(c.enabled)
		}
		if c.maxRisk != "" {
			m = []byte(c.maxRisk)
		}
		if got := parseAutoRulePolicy(e, m); got != c.want {
			t.Errorf("parse(%s,%s) = %+v，期望 %+v", c.enabled, c.maxRisk, got, c.want)
		}
	}
}

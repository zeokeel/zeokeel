package templates

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/adhocore/gronx"
	"github.com/open-workflow-specification/sdk-go/v4/parser"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

var engine = expr.NewEngine(expr.EngineOptions{})

// validate 用平台实际使用的功能集合（dsl.FeaturesAll，与 cmd/zeokeel 相同）与真实的 CEL 检查器校验 src。
func validate(t *testing.T, src []byte, group string, requireIDs bool) *dsl.Result {
	t.Helper()
	return dsl.ValidateSource(src, dsl.Options{APIGroup: group, Features: dsl.FeaturesAll,
		Expr: exprChecker{engine}, RequireIDs: requireIDs})
}

func mustSource(t *testing.T, name string) []byte {
	t.Helper()
	src, err := Source(name)
	if err != nil {
		t.Fatalf("Source(%q): %v", name, err)
	}
	return src
}

// mustApp 返回模板校验通过后的类型化应用；有任何诊断（含警告）即失败。
func mustApp(t *testing.T, name string) *dsl.App {
	t.Helper()
	res := validate(t, mustSource(t, name), dsl.ExampleAPIGroup, false)
	for _, d := range res.Diagnostics {
		t.Errorf("%s: %s", name, d)
	}
	if res.App == nil {
		t.Fatalf("%s: 校验未产生应用（停在第 %d 步）", name, res.LastStep)
	}
	return res.App
}

func TestNames(t *testing.T) {
	want := []string{"asset", "contract", "crm", "expense", "inspection", "inventory", "itsm", "oa", "project",
		"purchase", "recruit", "visitor"}
	if got := Names(); !slices.Equal(got, want) {
		t.Fatalf("Names() = %v", got)
	}
}

func TestSourceUnknown(t *testing.T) {
	for _, n := range []string{"", "nope", "../crm", "crm/objects"} {
		if _, err := Source(n); !errors.Is(err, ErrNotFound) {
			t.Errorf("Source(%q) err = %v，期望 ErrNotFound", n, err)
		}
	}
}

// kindDirs 是第 5.3.3 节导出目录中各 kind 的位置。
var kindDirs = map[dsl.Kind]string{
	dsl.KindApplication: "", dsl.KindObject: "objects", dsl.KindRole: "roles", dsl.KindWorkflow: "workflows",
	dsl.KindApproval: "approvals", dsl.KindAction: "actions", dsl.KindScript: "scripts", dsl.KindForm: "forms",
	dsl.KindView: "views", dsl.KindNavigation: "", dsl.KindPrompt: "prompts", dsl.KindConnector: "connectors",
	dsl.KindPosting: "postings", dsl.KindConversion: "conversions", dsl.KindPrintTemplate: "printtemplates",
	dsl.KindInbound: "inbounds", dsl.KindPublicForm: "publicforms",
}

// TestLayout：模板目录与 zeokeel dsl export 的导出格式一致（第 5.3.3 节），每个文件一个资源，文件名等于
// metadata.name；使用占位组名；不带稳定 ID（创建应用时生成）。
func TestLayout(t *testing.T) {
	for _, name := range Names() {
		sub, err := fs.Sub(files, name)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		err = fs.WalkDir(sub, ".", func(p string, de fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if de.IsDir() && p == "samples" {
				return fs.SkipDir // 示例数据（第 14.8.1 节）
			}
			if de.IsDir() || p == "template.yaml" { // 元数据，不是 DSL 资源
				return nil
			}
			n++
			b, _ := fs.ReadFile(sub, p)
			docs, ds := dsl.Parse(b)
			if ds.HasErrors() || len(docs) != 1 {
				t.Errorf("%s/%s: 应当恰好一个资源（%d 个，%v）", name, p, len(docs), ds)
				return nil
			}
			d := docs[0]
			dir, file := path.Split(p)
			want := kindDirs[d.Kind()]
			switch d.Kind() {
			case dsl.KindApplication:
				if p != "application.yaml" || d.Name() != name {
					t.Errorf("%s/%s: Application 应为 application.yaml，metadata.name = %s", name, p, name)
				}
			case dsl.KindNavigation:
				if p != "navigation.yaml" {
					t.Errorf("%s/%s: Navigation 应为 navigation.yaml", name, p)
				}
			default:
				if strings.TrimSuffix(dir, "/") != want || file != d.Name()+".yaml" {
					t.Errorf("%s/%s: %s %q 应位于 %s/%s.yaml", name, p, d.Kind(), d.Name(), want, d.Name())
				}
			}
			if g, _, _ := dsl.ParseAPIVersion(d.APIVersion()); g != dsl.ExampleAPIGroup {
				t.Errorf("%s/%s: apiVersion 应使用占位组名 %s", name, p, dsl.ExampleAPIGroup)
			}
			if d.ID() != "" || strings.Contains(d.Source, "x-zeokeel-id") {
				t.Errorf("%s/%s: 模板不应带稳定 ID", name, p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if docs, _ := dsl.Parse(mustSource(t, name)); len(docs) != n {
			t.Errorf("%s: Source 含 %d 个资源，目录中有 %d 个文件", name, len(docs), n)
		}
	}
}

// TestSourceOrder：Source 先输出 Application，同 kind 内按名字排序，kind 按第 5.3.2 节顺序。
func TestSourceOrder(t *testing.T) {
	for _, name := range Names() {
		docs, _ := dsl.Parse(mustSource(t, name))
		var keys []string
		for _, d := range docs {
			keys = append(keys, fmt.Sprintf("%02d/%s", slices.Index(dsl.AllKinds, d.Kind()), d.Name()))
		}
		if !sort.StringsAreSorted(keys) || docs[0].Kind() != dsl.KindApplication {
			t.Errorf("%s: 资源顺序 %v", name, keys)
		}
	}
}

// TestValidate：每个模板在平台功能集合下通过第 5.16 节第 1–6 步，没有任何错误或警告。
func TestValidate(t *testing.T) {
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) { mustApp(t, name) })
	}
}

// TestInstall 模拟 platform.app.create 从模板创建应用（第 5.2.4 节、第 6.19.1 节）：改写组名、生成稳定 ID、
// 把应用 key 改为与模板名不同的 key 后，在 RequireIDs 下仍然通过。
func TestInstall(t *testing.T) {
	const group = "paas.acme.cn"
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			src, ds := dsl.RewriteAPIGroup(mustSource(t, name), group)
			if ds.HasErrors() {
				t.Fatalf("RewriteAPIGroup: %v", ds)
			}
			src, _, ds = dsl.AssignIDs(src)
			if ds.HasErrors() {
				t.Fatalf("AssignIDs: %v", ds)
			}
			src, ds = dsl.RewriteAppKey(src, "my"+name)
			if ds.HasErrors() {
				t.Fatalf("RewriteAppKey: %v", ds)
			}
			res := validate(t, src, group, true)
			for _, d := range res.Diagnostics {
				t.Errorf("%s", d)
			}
			if res.App == nil || res.App.Key != "my"+name {
				t.FailNow()
			}
			if !strings.Contains(string(src), "type: cn.acme.paas.") && len(res.App.Workflows) > 0 {
				t.Errorf("流程中的事件类型前缀应改写为 cn.acme.paas")
			}
			// 改写后不应残留旧应用 key：通知链接的 link.app 不在 RewriteAppKey 的改写范围内（第 6.19.1 节），
			// 写死模板名会使流程以新 key 运行时被 notification.send 拒绝，因此模板用 ${ workflow.definition.document.namespace }。
			for _, w := range res.App.Workflows {
				if s := res.App.Doc(w).Source; regexp.MustCompile(`(?m)^\s*app:\s*['"]?` + name + `['"]?\s*$`).MatchString(s) {
					t.Errorf("%s: 通知链接写死了应用 key %s", w.Metadata.Name, name)
				}
			}
		})
	}
}

// TestWorkflows：每个流程能被 Open Workflow 官方 Go SDK 解析（第 5.16 节第 3 步）；"${ … }" 中的 CEL
// 在流程环境（第 5.15.1 节）中编译通过；cron 恰好 5 个字段（第 11.6 节）；事件过滤的 subject 属于本应用。
// 做法与 internal/workflow.CompileWorkflow 相同：SDK 按 jq 校验运行时表达式，先替换为占位符。
func TestWorkflows(t *testing.T) {
	env, err := engine.Env(expr.WorkflowDecls(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range Names() {
		app := mustApp(t, name)
		for _, w := range app.Workflows {
			d := app.Doc(w)
			var doc map[string]any
			if err := json.Unmarshal(d.JSON, &doc); err != nil {
				t.Fatal(err)
			}
			var exprs []string
			b, err := json.Marshal(replaceExprs(doc["spec"], &exprs))
			if err != nil {
				t.Fatal(err)
			}
			m, err := parser.FromJSONSource(b)
			if err != nil {
				t.Errorf("%s/%s: SDK 解析失败: %v", name, w.Metadata.Name, err)
				continue
			}
			for _, e := range exprs {
				if _, err := env.Compile(e, expr.AnyResult); err != nil {
					t.Errorf("%s/%s: 表达式 %q: %v", name, w.Metadata.Name, e, err)
				}
			}
			if s := m.Schedule; s != nil && s.Cron != "" && (len(strings.Fields(s.Cron)) != 5 || !gronx.New().IsValid(s.Cron)) {
				t.Errorf("%s/%s: cron %q 不合法", name, w.Metadata.Name, s.Cron)
			}
			if strings.Contains(d.Source, "subject:") && !strings.Contains(d.Source, "subject: "+name+"/") {
				t.Errorf("%s/%s: 事件 subject 应为 %s/<对象>", name, w.Metadata.Name, name)
			}
		}
	}
}

var strictExprRe = regexp.MustCompile(`(?s)^\$\{(.*)\}$`)

func replaceExprs(v any, out *[]string) any {
	switch x := v.(type) {
	case string:
		if m := strictExprRe.FindStringSubmatch(x); m != nil {
			*out = append(*out, strings.TrimSpace(m[1]))
			return fmt.Sprintf("${ .__cel_%d }", len(*out)-1)
		}
	case []any:
		for i := range x {
			x[i] = replaceExprs(x[i], out)
		}
	case map[string]any:
		for k := range x {
			x[k] = replaceExprs(x[k], out)
		}
	}
	return v
}

var toolNameRe = regexp.MustCompile(`^[a-z0-9_]+$`)

// TestToolNames：生成的全部 MCP 工具名 ≤ 48 字符、只含 [a-z0-9_]、互不重复（第 10.2 节）。
func TestToolNames(t *testing.T) {
	for _, name := range Names() {
		app := mustApp(t, name)
		seen := map[string]bool{}
		for _, tl := range app.Tools() {
			if len(tl.Name) > dsl.MaxToolNameLength || !toolNameRe.MatchString(tl.Name) || seen[tl.Name] {
				t.Errorf("%s: 工具名 %q（%s）不合规", name, tl.Name, tl.Capability)
			}
			seen[tl.Name] = true
		}
		if len(seen) == 0 {
			t.Errorf("%s: 没有生成任何工具", name)
		}
	}
}

// grant 汇总角色 r 对对象 obj 授予动作 action 的全部条目。
func grants(r *dsl.Role, obj, action string) []dsl.Permission {
	var out []dsl.Permission
	for _, p := range r.Spec.Permissions {
		if (slices.Contains(p.Objects, obj) || slices.Contains(p.Objects, "*")) &&
			(slices.Contains(p.Actions, action) || slices.Contains(p.Actions, "*")) {
			out = append(out, p)
		}
	}
	return out
}

// scopes 返回条目集合的数据范围（scope 名，filter 记为 "filter:<表达式>"；省略 rows 记为 all）。
func scopes(ps []dsl.Permission) []string {
	set := map[string]bool{}
	for _, p := range ps {
		if len(p.Rows) == 0 {
			set["all"] = true
		}
		for _, r := range p.Rows {
			if r.Filter != "" {
				set["filter:"+r.Filter] = true
			} else {
				set[r.Scope] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func mustRole(t *testing.T, app *dsl.App, name string) *dsl.Role {
	t.Helper()
	r := app.Role(name)
	if r == nil {
		t.Fatalf("缺少角色 %s", name)
	}
	return r
}

const publicPool = "filter:!has(self.owner_id)"

var crmObjects = []string{"customer", "contact", "opportunity", "opportunity_line", "followup", "contract"}

// TestCRMModel：M2 验收的五个对象与合同（第 17.3 节第 3 条），以及状态机、公式、汇总、自动编号、校验规则。
func TestCRMModel(t *testing.T) {
	app := mustApp(t, "crm")
	var names []string
	for _, o := range app.Objects {
		names = append(names, o.Metadata.Name)
	}
	if !slices.Equal(sortedCopy(names), sortedCopy(crmObjects)) {
		t.Fatalf("CRM 对象 = %v", names)
	}
	opp := app.Object("opportunity")
	sm := opp.Spec.StateMachine
	if sm == nil || sm.Field != "stage" || sm.Initial != "lead" {
		t.Fatalf("opportunity 状态机 = %+v", sm)
	}
	trn := map[string]dsl.Transition{}
	for _, tr := range sm.Transitions {
		trn[tr.Name] = tr
	}
	for _, n := range []string{"qualify", "quote", "negotiate", "win", "lose", "reopen"} {
		if _, ok := trn[n]; !ok {
			t.Errorf("缺少流转 %s", n)
		}
	}
	if trn["quote"].Guard == "" || trn["win"].Approval == nil || !slices.Contains(trn["lose"].RequiredFields, "lost_reason") {
		t.Errorf("quote 应有 guard、win 应有审批、lose 应要求输单原因")
	}
	if !slices.Equal(trn["reopen"].Roles, []string{"sales_manager"}) {
		t.Errorf("reopen 只允许经理：%v", trn["reopen"].Roles)
	}
	for obj, fields := range map[string]map[string]string{
		"customer":         {"code": "autonumber", "opportunity_count": "rollup", "won_amount": "rollup"},
		"opportunity":      {"code": "autonumber", "lines_total": "rollup", "total": "formula"},
		"opportunity_line": {"subtotal": "formula"},
	} {
		o := app.Object(obj)
		for f, kind := range fields {
			s := o.Field(f)
			ok := s != nil && s.ReadOnly != nil && *s.ReadOnly
			switch kind {
			case "autonumber":
				ok = ok && s.XAutonumber != nil
			case "rollup":
				ok = ok && s.XRollup != nil
			case "formula":
				ok = ok && s.XFormula != ""
			}
			if !ok {
				t.Errorf("%s.%s 应为只读的 %s 字段", obj, f, kind)
			}
		}
	}
	if len(opp.Spec.Schema.XValidations) == 0 {
		t.Errorf("opportunity 应有对象级校验规则")
	}
	// 合同：每个商机至多一份合同（唯一索引），引用商机与客户。
	ct := app.Object("contract")
	if f := ct.Field("opportunity"); f == nil || f.XRef == nil || f.XRef.Object != "opportunity" {
		t.Fatalf("contract.opportunity 应引用商机")
	}
	unique := false
	for _, ix := range ct.Spec.Indexes {
		unique = unique || ix.Unique && slices.Equal(ix.Fields, []string{"opportunity"})
	}
	if !unique || ct.Field("customer") == nil || ct.Field("code") == nil || ct.Field("code").XAutonumber == nil {
		t.Errorf("contract 应有 opportunity 唯一索引、customer 与自动编号")
	}
}

// TestCRMContractFlow：商机赢单（有审批时审批通过后流转才执行并发出 record.transitioned）时自动创建合同，
// 并把合同交给商机负责人（第 17.3 节第 3 条、第 5.7 节示例）。
func TestCRMContractFlow(t *testing.T) {
	app := mustApp(t, "crm")
	var src string
	for _, w := range app.Workflows {
		if w.Metadata.Name == "create_contract_on_win" {
			src = app.Doc(w).Source
		}
	}
	for _, want := range []string{"type: com.zeokeel.record.transitioned", "subject: crm/opportunity",
		"transition: win", "capability: crm.contract.create", "capability: crm.contract.assign"} {
		if !strings.Contains(src, want) {
			t.Errorf("流程 create_contract_on_win 应包含 %q", want)
		}
	}
	// 附件按上传时声明的目标字段关联（第 13.1.3 节第 5 步）：商机的 contract_file 不能写入合同的 contract_file，
	// 否则 contract.create 返回 validation_failed（file_field_mismatch），合同建不出来
	if strings.Contains(src, "contract_file:") {
		t.Errorf("流程 create_contract_on_win 不应把商机附件写入合同的 contract_file")
	}
}

// TestCRMRoles：销售只能看自己负责的记录与公海客户，不能删除；经理能看下属与本部门的记录，
// 可以删除、恢复、转移负责人（M2 验收 "销售与经理的权限隔离"，第 17.3 节第 4 条）。
func TestCRMRoles(t *testing.T) {
	app := mustApp(t, "crm")
	sales := mustRole(t, app, "sales")
	mgr := mustRole(t, app, "sales_manager")
	for _, obj := range crmObjects {
		for _, a := range []string{"read", "create", "update"} {
			if len(grants(sales, obj, a)) == 0 || len(grants(mgr, obj, a)) == 0 {
				t.Errorf("销售与经理都应对 %s 有 %s", obj, a)
			}
		}
		want := []string{"owner"}
		if obj == "customer" {
			want = []string{publicPool, "owner"}
		}
		if got := scopes(grants(sales, obj, "read")); !slices.Equal(got, want) {
			t.Errorf("销售读 %s 的范围 = %v，期望 %v", obj, got, want)
		}
		if got := scopes(grants(sales, obj, "update")); !slices.Equal(got, []string{"owner"}) {
			t.Errorf("销售改 %s 的范围 = %v", obj, got)
		}
		for _, a := range []string{"delete", "restore", "share", "export"} {
			if len(grants(sales, obj, a)) > 0 {
				t.Errorf("销售不应对 %s 有 %s", obj, a)
			}
		}
		wantMgr := []string{"department", "owner", "subordinates"}
		if obj == "customer" {
			wantMgr = []string{"department", publicPool, "owner", "subordinates"}
		}
		for _, a := range []string{"read", "update", "delete", "restore", "assign"} {
			if got := scopes(grants(mgr, obj, a)); !slices.Equal(got, wantMgr) && !(a != "read" && slices.Equal(got, []string{"department", "owner", "subordinates"})) {
				t.Errorf("经理 %s %s 的范围 = %v", a, obj, got)
			}
		}
	}
	// 销售只能在公海领取客户（assign 给自己），不能转移自己负责的记录。
	if got := scopes(grants(sales, "customer", "assign")); !slices.Equal(got, []string{publicPool}) {
		t.Errorf("销售 assign customer 的范围 = %v", got)
	}
	for _, obj := range crmObjects[1:] {
		if len(grants(sales, obj, "assign")) > 0 {
			t.Errorf("销售不应 assign %s", obj)
		}
	}
	// 推进阶段：销售可以推进自己的商机，赢单受折扣条件限制；重新打开只有经理。
	for _, tr := range []string{"qualify", "quote", "negotiate", "win", "lose"} {
		if got := scopes(grants(sales, "opportunity", tr)); !slices.Equal(got, []string{"owner"}) {
			t.Errorf("销售 %s 的范围 = %v", tr, got)
		}
		if len(grants(mgr, "opportunity", tr)) == 0 {
			t.Errorf("经理应能 %s", tr)
		}
	}
	if w := grants(sales, "opportunity", "win"); len(w) != 1 || w[0].When == "" {
		t.Errorf("销售赢单应带 when 条件")
	}
	if len(grants(sales, "opportunity", "reopen")) > 0 || len(grants(mgr, "opportunity", "reopen")) == 0 {
		t.Errorf("reopen 只授予经理")
	}
	// 字段权限：客户等级由经理评定，销售只读。
	if r := grants(sales, "customer", "update"); len(r) != 1 || r[0].Fields == nil || !slices.Contains(r[0].Fields.ReadOnly, "level") {
		t.Errorf("销售对 customer.level 应只读")
	}
	// 没有任何角色拿到 all 范围的写权限；总监只读全部商机。
	for _, r := range app.Roles {
		for _, obj := range crmObjects {
			for _, a := range []string{"update", "delete", "assign"} {
				if slices.Contains(scopes(grants(r, obj, a)), "all") {
					t.Errorf("角色 %s 不应以 all 范围 %s %s", r.Metadata.Name, a, obj)
				}
			}
		}
	}
	dir := mustRole(t, app, "sales_director")
	if got := scopes(grants(dir, "opportunity", "read")); !slices.Equal(got, []string{"all"}) {
		t.Errorf("总监读商机的范围 = %v", got)
	}
}

// TestCRMUI：每个对象有表单与表格视图；商机有看板；导航覆盖全部对象。
func TestCRMUI(t *testing.T) {
	app := mustApp(t, "crm")
	checkUI(t, app, crmObjects)
	if !hasView(app, "opportunity", "kanban") || !hasView(app, "opportunity", "detail") || !hasView(app, "customer", "detail") {
		t.Errorf("缺少商机看板或详情视图")
	}
	if !hasView(app, "followup", "calendar") {
		t.Errorf("缺少跟进日历视图")
	}
}

var oaObjects = []string{"leave_request", "expense_claim", "seal_request"}

// TestOAModel：请假、报销、用印都有状态机，提交流转需要审批；有通知流程；有看板与日历视图。
func TestOAModel(t *testing.T) {
	app := mustApp(t, "oa")
	var names []string
	for _, o := range app.Objects {
		names = append(names, o.Metadata.Name)
	}
	if !slices.Equal(sortedCopy(names), sortedCopy(oaObjects)) {
		t.Fatalf("OA 对象 = %v", names)
	}
	for _, obj := range oaObjects {
		o := app.Object(obj)
		sm := o.Spec.StateMachine
		if sm == nil || sm.Initial != "draft" {
			t.Errorf("%s 应有初始状态 draft 的状态机", obj)
			continue
		}
		var submit *dsl.Transition
		for i := range sm.Transitions {
			if sm.Transitions[i].Name == "submit" {
				submit = &sm.Transitions[i]
			}
		}
		if submit == nil || submit.Approval == nil {
			t.Errorf("%s 的 submit 流转应需要审批", obj)
		} else {
			ap := approvalNamed(app, submit.Approval.Name)
			if ap == nil || ap.Spec.Object != obj || ap.Spec.LockRecord == nil || !*ap.Spec.LockRecord {
				t.Errorf("%s: 审批 %s 应存在并锁定记录", obj, submit.Approval.Name)
			}
		}
		if f := o.Field("code"); f == nil || f.XAutonumber == nil {
			t.Errorf("%s 应有自动编号 code", obj)
		}
		if !hasView(app, obj, "kanban") {
			t.Errorf("%s 缺少看板视图", obj)
		}
	}
	if !hasView(app, "leave_request", "calendar") || !hasView(app, "seal_request", "calendar") {
		t.Errorf("请假、用印应有日历视图")
	}
	// 审批涵盖会签 / 或签、条件步骤与上级审批人。
	modes, cond, mgr := map[string]bool{}, false, false
	for _, ap := range app.Approvals {
		for _, s := range ap.Spec.Steps {
			modes[s.Mode] = true
			cond = cond || s.When != ""
			for _, a := range s.Assignees {
				mgr = mgr || a.ManagerOf != ""
			}
		}
	}
	if !modes["single"] || !modes["any"] || !modes["all"] || !cond || !mgr {
		t.Errorf("审批步骤应覆盖 single/any/all、条件步骤与 managerOf：%v %v %v", modes, cond, mgr)
	}
	// 通知：至少一个流程调用 platform.notification.send。
	notify := false
	for _, w := range app.Workflows {
		notify = notify || strings.Contains(app.Doc(w).Source, "platform.notification.send")
	}
	if !notify {
		t.Errorf("OA 应有发送通知的流程")
	}
	checkUI(t, app, oaObjects)
}

// TestOARoles：员工只能操作自己的申请；经理看下属；职能角色只看本职能的单据。
func TestOARoles(t *testing.T) {
	app := mustApp(t, "oa")
	emp := mustRole(t, app, "employee")
	mgr := mustRole(t, app, "manager")
	for _, obj := range oaObjects {
		for _, a := range []string{"read", "create", "update", "delete", "submit", "cancel"} {
			if got := scopes(grants(emp, obj, a)); !slices.Equal(got, []string{"owner"}) {
				t.Errorf("员工 %s %s 的范围 = %v", a, obj, got)
			}
		}
		for _, a := range []string{"update", "delete"} {
			for _, p := range grants(emp, obj, a) {
				if p.When == "" {
					t.Errorf("员工 %s %s 应限于草稿（when）", a, obj)
				}
			}
		}
		if len(grants(emp, obj, "assign")) > 0 {
			t.Errorf("员工不应 assign %s", obj)
		}
		if got := scopes(grants(mgr, obj, "read")); !slices.Equal(got, []string{"department", "subordinates"}) {
			t.Errorf("经理读 %s 的范围 = %v", obj, got)
		}
		for _, a := range []string{"update", "delete", "create"} {
			if len(grants(mgr, obj, a)) > 0 {
				t.Errorf("经理不应 %s 他人的 %s", a, obj)
			}
		}
	}
	for role, obj := range map[string]string{"hr": "leave_request", "finance": "expense_claim", "seal_admin": "seal_request"} {
		r := mustRole(t, app, role)
		for _, o := range oaObjects {
			got := scopes(grants(r, o, "read"))
			if o == obj && !slices.Equal(got, []string{"all"}) || o != obj && len(got) > 0 {
				t.Errorf("%s 读 %s 的范围 = %v", role, o, got)
			}
		}
	}
	if len(grants(mustRole(t, app, "finance"), "expense_claim", "pay")) == 0 {
		t.Errorf("财务应能执行 pay")
	}
}

func checkUI(t *testing.T, app *dsl.App, objects []string) {
	t.Helper()
	forms := map[string]bool{}
	for _, f := range app.Forms {
		forms[f.Spec.Object] = true
	}
	navObjects := map[string]bool{}
	var walk func(items []dsl.NavItem)
	walk = func(items []dsl.NavItem) {
		for _, it := range items {
			if it.Object != "" {
				navObjects[it.Object] = true
			}
			if it.View != "" {
				for _, v := range app.Views {
					if v.Metadata.Name == it.View {
						navObjects[v.Spec.Object] = true
					}
				}
			}
			walk(it.Children)
		}
	}
	if app.Navigation == nil {
		t.Fatalf("%s 缺少导航", app.Key)
	}
	walk(app.Navigation.Spec.Items)
	for _, obj := range objects {
		if !forms[obj] || !hasView(app, obj, "table") || !navObjects[obj] {
			t.Errorf("%s: 对象 %s 应有表单、表格视图并出现在导航中", app.Key, obj)
		}
	}
}

func hasView(app *dsl.App, obj, typ string) bool {
	for _, v := range app.Views {
		if v.Spec.Object == obj && v.Spec.Type == typ {
			return true
		}
	}
	return false
}

func approvalNamed(app *dsl.App, name string) *dsl.Approval {
	for _, ap := range app.Approvals {
		if ap.Metadata.Name == name {
			return ap
		}
	}
	return nil
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	sort.Strings(c)
	return c
}

// exprChecker 是测试用的 dsl.ExprChecker：与 cmd/zeokeel 注入的实现相同，按表达式位置构造声明，
// 编译、类型检查、估算成本，需要时检查 SQL 可翻译子集（第 5.16 节第 6 步、第 8.6 节）。
type exprChecker struct{ eng *expr.Engine }

var celLogical = map[string]string{
	"string": "text", "int": "integer", "double": "decimal", "bool": "boolean",
	"timestamp": "datetime", "list(string)": "multienum", "map": "json",
}

func (c exprChecker) CheckExpr(req dsl.ExprRequest) (dsl.ExprInfo, error) {
	var d expr.Decls
	has := func(v string) bool { return slices.Contains(req.Vars, v) }
	if has("self") {
		switch {
		case req.Self != nil:
			d.Self = celRecord("self", req.Self)
		case req.SelfType != "":
			lt, ok := celLogical[req.SelfType]
			if !ok {
				return dsl.ExprInfo{}, fmt.Errorf("不支持的字段类型 %s", req.SelfType)
			}
			d.SelfField = &expr.Field{Name: "self", Type: lt}
		default:
			d.DynSelf = true
		}
		if has("oldSelf") {
			d.OldSelf = expr.OldSelfPlain
			if req.OptionalOldSelf {
				d.OldSelf = expr.OldSelfOptional
			}
		}
	}
	if has("child") {
		d.Child = celRecord("child", req.Child)
	}
	// 跨对象变量（ADR-062）
	if has("ref") && len(req.Ref) > 0 {
		d.Refs = map[string]*expr.Record{}
		for n, fs := range req.Ref {
			d.Refs[n] = celRecord(n, fs)
		}
	}
	if has("parent") && req.Parent != nil {
		d.Parent = celRecord("parent", req.Parent)
	}
	if has("children") && len(req.Children) > 0 {
		d.Children = map[string]*expr.Record{}
		for n, fs := range req.Children {
			d.Children[n] = celRecord(n, fs)
			d.Children[n].MaxItems = req.ChildrenMax[n]
		}
	}
	if has("line") && req.Line != nil {
		d.Line = celRecord("line", req.Line)
	}
	d.Input = has("input")
	d.Request = has("request") || has("result") // 入站接口与公开表单（ADR-081、086）
	// 流程表达式（dsl.ExprWorkflow）：input context output workflow task runtime event
	d.Workflow = req.Kind == dsl.ExprWorkflow
	env, err := c.eng.Env(d, nil)
	if err != nil {
		return dsl.ExprInfo{}, err
	}
	var want expr.Result
	switch req.Result {
	case "bool":
		want = expr.BoolResult
	case "string":
		want = expr.StringResult
	case "list(string)":
		want = expr.StringListResult
	case "duration": // 服务时限 target（ADR-091）
		want = expr.DurationResult
	case "", "dyn":
		want = expr.AnyResult
	default:
		lt, ok := celLogical[req.Result]
		if !ok {
			return dsl.ExprInfo{}, fmt.Errorf("不支持的结果类型 %s", req.Result)
		}
		want = expr.FieldResult(lt)
	}
	p, err := env.Compile(req.Expr, want)
	if err != nil {
		return dsl.ExprInfo{}, err
	}
	if req.Translatable {
		mode := sqlgen.RowFilter
		if req.Kind == dsl.ExprRollupFilter {
			mode = sqlgen.RollupFilter
		}
		if err := sqlgen.Check(p, mode); err != nil {
			return dsl.ExprInfo{}, err
		}
	}
	var info dsl.ExprInfo
	for _, v := range []string{"child", "event", "input", "now", "oldSelf", "self", "user"} {
		if p.UsesVar(v) {
			info.Vars = append(info.Vars, v)
		}
	}
	return info, nil
}

func celRecord(name string, fields map[string]dsl.Field) *expr.Record {
	sys := map[string]string{}
	for _, f := range expr.SystemFields() {
		sys[f.Name] = f.Type
	}
	names := make([]string, 0, len(fields))
	for n := range fields {
		names = append(names, n)
	}
	sort.Strings(names)
	r := &expr.Record{Name: name}
	for _, n := range names {
		f := fields[n]
		lt, ok := sys[n]
		if !ok {
			if lt, ok = celLogical[f.Type]; !ok {
				continue
			}
		}
		r.Fields = append(r.Fields, expr.Field{Name: n, Type: lt, MaxLength: f.MaxLength, MaxItems: f.MaxItems})
	}
	return r
}

// 模板中源单据的详情视图列出了按钮（spec.actions）时，必须包含该单据的单据转换（ADR-066），否则详情页没有转换入口。
func TestConversionButtonsOnDetailViews(t *testing.T) {
	for _, name := range Names() {
		app := mustApp(t, name)
		for _, cv := range app.Conversions {
			for _, v := range app.Views {
				if v.Spec.Object != cv.Spec.From || v.Spec.Type != "detail" || len(v.Spec.Actions) == 0 {
					continue
				}
				if !slices.Contains(v.Spec.Actions, cv.Metadata.Name) {
					t.Errorf("%s：详情视图 %s 的 actions 缺少单据转换 %s", name, v.Metadata.Name, cv.Metadata.Name)
				}
			}
		}
	}
}

// 过账键里的日期分量必须显式写应用时区：CEL 的 getFullYear() 不带时区时按 UTC 取分量，
// 东八区元旦 00:00–08:00 会把本地新年的日期算成上一年（报销预算按年度占用时找不到预算）。
func TestPostingDateComponentsUseExplicitTimezone(t *testing.T) {
	bare := regexp.MustCompile(`\bget(?:FullYear|Month|Date|DayOfWeek|Hours|Minutes|Seconds)\(\)`)
	for _, name := range Names() {
		app := mustApp(t, name)
		for _, p := range app.Postings {
			for field, ex := range p.Spec.Key {
				if bare.MatchString(ex) {
					t.Errorf("%s Posting/%s key[%s] = %q：日期分量必须显式写应用时区，如 getFullYear('Asia/Shanghai')", name, p.Metadata.Name, field, ex)
				}
			}
		}
	}
}

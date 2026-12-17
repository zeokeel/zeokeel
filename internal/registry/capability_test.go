package registry

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func mustBuild(t *testing.T, s contract.CapabilitySpec) *Capability {
	t.Helper()
	c, err := Build(s)
	if err != nil {
		t.Fatalf("Build(%s): %v", s.ID, err)
	}
	return c
}

func buildErr(t *testing.T, s contract.CapabilitySpec, want string) {
	t.Helper()
	_, err := Build(s)
	if err == nil {
		t.Fatalf("Build(%s) 应当失败（%s）", s.ID, want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("错误 %q 不含 %q", err, want)
	}
}

func TestBuildCompilesSchemasAndKeepsDocs(t *testing.T) {
	c := mustBuild(t, querySpec("crm", "crm.opportunity.query"))
	if c.Input == nil || c.Output == nil {
		t.Fatal("schema 未编译")
	}
	if string(c.InputDoc) != testQueryInput || string(c.OutputDoc) != testOutput {
		t.Fatal("原始 schema 文档未保留")
	}
	if c.Spec().ID != "crm.opportunity.query" {
		t.Fatal("Spec 未保留")
	}
}

func TestBuildAssertsFormat(t *testing.T) {
	c := mustBuild(t, querySpec("crm", "crm.opportunity.query"))
	if err := c.ValidateInput(map[string]any{"email": "not-an-email"}); err == nil {
		t.Fatal("format 应当断言校验")
	}
	if err := c.ValidateInput(map[string]any{"email": "a@b.cn"}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildDefaultsByVerb(t *testing.T) {
	type want struct {
		risk    contract.Risk
		confirm contract.ConfirmPolicy
		ann     contract.Annotations
	}
	q := contract.Annotations{ReadOnly: true, Idempotent: true}
	d := contract.Annotations{Destructive: true}
	none := contract.Annotations{}
	cases := map[contract.Verb]want{
		contract.VerbCreate:         {contract.RiskLow, contract.ConfirmNone, none},
		contract.VerbUpdate:         {contract.RiskLow, contract.ConfirmNone, d},
		contract.VerbTransition:     {contract.RiskLow, contract.ConfirmNone, d},
		contract.VerbAssign:         {contract.RiskLow, contract.ConfirmNone, d},
		contract.VerbShare:          {contract.RiskMedium, contract.ConfirmNone, d},
		contract.VerbUnshare:        {contract.RiskMedium, contract.ConfirmNone, d},
		contract.VerbDelete:         {contract.RiskMedium, contract.ConfirmNone, d},
		contract.VerbRestore:        {contract.RiskMedium, contract.ConfirmNone, contract.Annotations{Idempotent: true}},
		contract.VerbBulkUpdate:     {contract.RiskHigh, contract.ConfirmHuman, d},
		contract.VerbBulkTransition: {contract.RiskHigh, contract.ConfirmHuman, d},
		contract.VerbBulkDelete:     {contract.RiskHigh, contract.ConfirmHuman, d},
		contract.VerbImport:         {contract.RiskHigh, contract.ConfirmHuman, d},
		contract.VerbExport:         {contract.RiskHigh, contract.ConfirmHuman, none},
		contract.VerbAction:         {contract.RiskLow, contract.ConfirmNone, none},
	}
	for verb, w := range cases {
		s := mutationSpec("crm", "crm.opportunity."+string(verb), verb)
		if verb == contract.VerbAction {
			s.ID = "crm.opportunity.win"
		}
		if strings.HasPrefix(string(verb), "bulk") || verb == contract.VerbImport || verb == contract.VerbExport {
			s.Kind = contract.KindJob
		}
		c := mustBuild(t, s)
		if c.Risk != w.risk || c.Confirm != w.confirm || c.Annotations != w.ann || c.Reauth {
			t.Errorf("%s: got risk=%v confirm=%v ann=%+v reauth=%v", verb, c.Risk, c.Confirm, c.Annotations, c.Reauth)
		}
	}
	for _, verb := range []contract.Verb{contract.VerbQuery, contract.VerbGet, contract.VerbAggregate, contract.VerbHistory, contract.VerbShares, contract.VerbPrint} {
		s := querySpec("crm", "crm.opportunity."+string(verb))
		s.Verb = verb
		c := mustBuild(t, s)
		if c.Risk != contract.RiskLow || c.Confirm != contract.ConfirmNone || c.Annotations != q {
			t.Errorf("%s: got risk=%v confirm=%v ann=%+v", verb, c.Risk, c.Confirm, c.Annotations)
		}
	}
}

func TestBuildGeneratedVerbAnnotationsOverrideSpec(t *testing.T) {
	s := mutationSpec("crm", "crm.opportunity.update", contract.VerbUpdate)
	s.Annotations = contract.Annotations{ReadOnly: true, OpenWorld: true}
	c := mustBuild(t, s)
	if c.Annotations != (contract.Annotations{Destructive: true}) {
		t.Fatalf("生成动词的注解按 10.1.3 表：%+v", c.Annotations)
	}
}

func TestBuildActionAndOtherKeepSpecAnnotations(t *testing.T) {
	s := mutationSpec("crm", "crm.opportunity.win", contract.VerbAction)
	s.Annotations = contract.Annotations{Destructive: true, OpenWorld: true}
	if c := mustBuild(t, s); c.Annotations != s.Annotations {
		t.Fatalf("got %+v", c.Annotations)
	}
	s = mutationSpec("crm", "crm.file.upload", contract.VerbOther)
	s.Risk = contract.RiskLow
	if c := mustBuild(t, s); c.Annotations != (contract.Annotations{}) {
		t.Fatalf("got %+v", c.Annotations)
	}
}

func TestBuildQueryKindForcesQueryAnnotations(t *testing.T) {
	s := platformSpec("platform.user.me", contract.KindQuery, 0)
	s.Annotations = contract.Annotations{Destructive: true}
	c := mustBuild(t, s)
	if c.Annotations != (contract.Annotations{ReadOnly: true, Idempotent: true}) {
		t.Fatalf("got %+v", c.Annotations)
	}
	if c.Risk != contract.RiskLow || c.Confirm != contract.ConfirmNone {
		t.Fatalf("got %v %v", c.Risk, c.Confirm)
	}
}

func TestBuildMutationCannotBeReadOnly(t *testing.T) {
	s := platformSpec("platform.user.create", contract.KindMutation, contract.RiskHigh)
	s.Annotations = contract.Annotations{ReadOnly: true}
	buildErr(t, s, "readOnly")
}

func TestBuildPlatformDefaults(t *testing.T) {
	c := mustBuild(t, platformSpec("platform.user.create", contract.KindMutation, contract.RiskHigh))
	if c.Confirm != contract.ConfirmHuman || c.Reauth {
		t.Fatalf("平台管理 high 默认 human：%v reauth=%v", c.Confirm, c.Reauth)
	}
	if c.RateClass != contract.RateWrite || c.Audit != contract.AuditMutation || c.Source != contract.SourceStatic {
		t.Fatalf("defaults: %v %v %v", c.RateClass, c.Audit, c.Source)
	}
	if !slices.Equal(c.Scopes, []string{"platform:admin"}) {
		t.Fatalf("scopes %v", c.Scopes)
	}
	c = mustBuild(t, platformSpec("platform.notification.send", contract.KindMutation, contract.RiskMedium))
	if c.Confirm != contract.ConfirmNone {
		t.Fatalf("medium 默认 none：%v", c.Confirm)
	}
	c = mustBuild(t, platformSpec("platform.app.delete", contract.KindMutation, contract.RiskCritical))
	if !c.Reauth || c.Confirm != contract.ConfirmHuman {
		t.Fatalf("critical 强制 reauth：%v %v", c.Reauth, c.Confirm)
	}
	c = mustBuild(t, platformSpec("platform.user.me", contract.KindQuery, 0))
	if c.RateClass != contract.RateRead || c.Audit != contract.AuditNone || !slices.Equal(c.Scopes, []string{"platform:read"}) {
		t.Fatalf("query defaults: %v %v %v", c.RateClass, c.Audit, c.Scopes)
	}
}

func TestBuildExplicitValuesKept(t *testing.T) {
	s := platformSpec("platform.consent.revoke", contract.KindMutation, contract.RiskLow)
	s.Scopes = []string{"platform:write"}
	s.Confirm = contract.ConfirmNone
	s.RateClass = contract.RateHeavy
	s.Audit = contract.AuditNone
	c := mustBuild(t, s)
	if !slices.Equal(c.Scopes, []string{"platform:write"}) || c.RateClass != contract.RateHeavy || c.Audit != contract.AuditNone {
		t.Fatalf("显式值被覆盖：%+v", c)
	}
}

func TestBuildAppDefaults(t *testing.T) {
	c := mustBuild(t, querySpec("crm", "crm.opportunity.query"))
	if c.Audit != contract.AuditReadAsync || !slices.Equal(c.Scopes, []string{"app:crm:read"}) {
		t.Fatalf("got %v %v", c.Audit, c.Scopes)
	}
	s := mutationSpec("crm", "crm.opportunity.export", contract.VerbExport)
	s.Kind = contract.KindJob
	c = mustBuild(t, s)
	if c.RateClass != contract.RateHeavy {
		t.Fatalf("job 默认 heavy：%v", c.RateClass)
	}
	s = querySpec("crm", "crm.opportunity.query")
	s.Tier = ""
	if c := mustBuild(t, s); c.Tier != contract.TierExtended {
		t.Fatalf("tier 默认 extended：%v", c.Tier)
	}
}

func TestBuildGeneratedRiskMayOnlyBeRaised(t *testing.T) {
	s := mutationSpec("crm", "crm.opportunity.delete", contract.VerbDelete)
	s.Risk = contract.RiskHigh
	if c := mustBuild(t, s); c.Risk != contract.RiskHigh {
		t.Fatal("提高风险应当保留")
	}
	s.Risk = contract.RiskLow
	buildErr(t, s, "风险")
}

func TestBuildInvariants(t *testing.T) {
	type mod func(*contract.CapabilitySpec)
	cases := map[string]struct {
		base contract.CapabilitySpec
		m    mod
		want string
	}{
		"bad id":           {querySpec("crm", "crm.Opp.query"), nil, "能力 ID"},
		"app prefix":       {querySpec("crm", "hr.opp.query"), nil, "前缀"},
		"app empty":        {querySpec("", "crm.opp.query"), nil, "App"},
		"app platform":     {querySpec("platform", "platform.opp.query"), nil, "platform"},
		"platform app set": {platformSpec("platform.user.me", contract.KindQuery, 0), func(s *contract.CapabilitySpec) { s.App = "crm" }, "App"},
		"platform prefix":  {platformSpec("crm.user.me", contract.KindQuery, 0), nil, "platform."},
		"bad scope":        {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Scope = "x" }, "Scope"},
		"bad kind":         {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Kind = "x" }, "Kind"},
		"no title":         {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Title = "" }, "Title"},
		"long desc":        {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Description = strings.Repeat("长", 1025) }, "1024"},
		"no input":         {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Input = nil }, "Input"},
		"bad input json":   {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Input = json.RawMessage(`{`) }, "Input"},
		"bad input schema": {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Input = json.RawMessage(`{"type":"object","minLength":"x"}`) }, "Input"},
		"input not object": {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Input = json.RawMessage(`{"type":"string"}`) }, "object"},
		"input too large": {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) {
			s.Input = json.RawMessage(`{"type":"object","description":"` + strings.Repeat("x", 8200) + `"}`)
		}, "8 KB"},
		"no output":         {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Output = nil }, "Output"},
		"no examples":       {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Examples = nil }, "Examples"},
		"bad example input": {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Examples[0].Input = json.RawMessage(`{"limit":0}`) }, "示例"},
		"bad example output": {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) {
			s.Examples[0].Output = json.RawMessage(`{"id":1}`)
		}, "示例"},
		"no handler":        {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Handler = nil }, "Handler"},
		"hidden mcp":        {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Tier = contract.TierHidden }, "hidden"},
		"no exposure":       {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Expose = contract.Exposure{} }, "暴露"},
		"bad tier":          {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Tier = "x" }, "Tier"},
		"mutation not idem": {mutationSpec("crm", "crm.opp.create", contract.VerbCreate), func(s *contract.CapabilitySpec) { s.Idempotent = false }, "Idempotent"},
		"job not idem": {mutationSpec("crm", "crm.opp.export", contract.VerbExport), func(s *contract.CapabilitySpec) {
			s.Kind = contract.KindJob
			s.Idempotent = false
		}, "Idempotent"},
		"idem without key": {mutationSpec("crm", "crm.opp.create", contract.VerbCreate), func(s *contract.CapabilitySpec) {
			s.Input = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)
		}, "idempotency_key"},
		"approval platform":         {platformSpec("platform.user.create", contract.KindMutation, contract.RiskHigh), func(s *contract.CapabilitySpec) { s.Confirm = contract.ConfirmApproval }, "approval"},
		"reauth not critical":       {platformSpec("platform.user.create", contract.KindMutation, contract.RiskHigh), func(s *contract.CapabilitySpec) { s.Reauth = true }, "Reauth"},
		"other mutation needs risk": {platformSpec("platform.user.create", contract.KindMutation, 0), nil, "Risk"},
		"bad risk":                  {platformSpec("platform.user.create", contract.KindMutation, 9), nil, "Risk"},
		"bad confirm":               {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Confirm = "x" }, "Confirm"},
		"bad rate class":            {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.RateClass = "x" }, "RateClass"},
		"bad source":                {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Source = "x" }, "Source"},
		"bad audit":                 {querySpec("crm", "crm.opp.query"), func(s *contract.CapabilitySpec) { s.Audit = "x" }, "Audit"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := c.base
			s.Examples = slices.Clone(s.Examples)
			if c.m != nil {
				c.m(&s)
			}
			buildErr(t, s, c.want)
		})
	}
}

func TestBuildReportsAllViolations(t *testing.T) {
	s := querySpec("crm", "crm.opp.query")
	s.Title = ""
	s.Handler = nil
	_, err := Build(s)
	if err == nil || !strings.Contains(err.Error(), "Title") || !strings.Contains(err.Error(), "Handler") {
		t.Fatalf("应当列出全部违规：%v", err)
	}
}

func TestBuildCatalogInvokeWithoutOutput(t *testing.T) {
	s := mutationSpec("crm", "crm.catalog.invoke", contract.VerbOther)
	s.Risk = contract.RiskLow
	s.Output = nil
	s.Examples[0].Output = nil
	s.Annotations = contract.Annotations{Destructive: true, OpenWorld: true}
	c := mustBuild(t, s)
	if c.Output != nil || c.OutputDoc != nil {
		t.Fatal("catalog_invoke 无 outputSchema")
	}
	s2 := platformSpec("platform.catalog.invoke", contract.KindMutation, contract.RiskLow)
	s2.Output = nil
	mustBuild(t, s2)
}

func TestValidateOutput(t *testing.T) {
	s := querySpec("crm", "crm.opp.query")
	s.Output = json.RawMessage(testOutputStrict)
	c := mustBuild(t, s)
	if err := c.ValidateOutput(map[string]any{"id": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ValidateOutput(map[string]any{"name": "x"}); err == nil {
		t.Fatal("缺 id 应当失败")
	}
	type rec struct {
		ID string `json:"id"`
	}
	if err := c.ValidateOutput(rec{ID: "x"}); err != nil {
		t.Fatalf("结构体应当按 JSON 序列化后校验：%v", err)
	}
	if err := c.ValidateOutput(func() {}); err == nil {
		t.Fatal("无法序列化应当失败")
	}
	s = mutationSpec("crm", "crm.catalog.invoke", contract.VerbOther)
	s.Risk = contract.RiskLow
	s.Output = nil
	s.Examples[0].Output = nil
	if err := mustBuild(t, s).ValidateOutput(map[string]any{"any": 1}); err != nil {
		t.Fatal("无 outputSchema 时不校验")
	}
}

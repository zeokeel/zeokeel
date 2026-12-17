package contracttest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func validSpec() contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: "crm.note.create", Scope: contract.ScopeApp, App: "crm", Kind: contract.KindMutation, Verb: contract.VerbCreate,
		Title: "新建记录", Description: "新建一条记录",
		Input:  json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"idempotency_key":{"type":"string"}},"required":["name"],"additionalProperties":false}`),
		Output: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"}},"required":["id"]}`),
		Examples: []contract.Example{
			{Title: "最简", Input: json.RawMessage(`{"name":"甲","idempotency_key":"k"}`), Output: json.RawMessage(`{"id":"n1","name":"甲"}`)},
			{Title: "不带幂等键", Input: json.RawMessage(`{"name":"乙"}`)},
		},
		Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Idempotent: true,
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		Handler: func(_ context.Context, c *contract.Call) (*contract.Result, error) {
			var in struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(c.Args, &in)
			return &contract.Result{Value: map[string]any{"id": "n1", "name": in.Name}}, nil
		},
	}
}

func TestCheckSpecStaticPass(t *testing.T) {
	if errs := CheckSpecStatic(validSpec()); len(errs) != 0 {
		t.Fatal(errs)
	}
	// catalog_invoke 允许没有 outputSchema。
	s := validSpec()
	s.ID, s.App, s.Kind, s.Verb = "crm.catalog.invoke", "crm", contract.KindQuery, contract.VerbOther
	s.Output, s.Idempotent = nil, false
	s.Input = json.RawMessage(`{"type":"object"}`)
	s.Examples = []contract.Example{{Title: "最简", Input: json.RawMessage(`{}`)}}
	s.Annotations = contract.Annotations{ReadOnly: true, Idempotent: true}
	if errs := CheckSpecStatic(s); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestCheckSpecStaticRejects(t *testing.T) {
	cases := map[string]struct {
		mutate func(*contract.CapabilitySpec)
		want   string
	}{
		"platform 带 App": {func(s *contract.CapabilitySpec) {
			s.Scope, s.App, s.ID = contract.ScopePlatform, "crm", "platform.note.create"
		}, "App 必须为空"},
		"app 缺 App":         {func(s *contract.CapabilitySpec) { s.App = "" }, "App 不能为空"},
		"app ID 前缀不符":       {func(s *contract.CapabilitySpec) { s.App = "crm2" }, "前缀"},
		"Scope 无效":          {func(s *contract.CapabilitySpec) { s.Scope = "other" }, "Scope"},
		"平台能力 ID 前缀":        {func(s *contract.CapabilitySpec) { s.Scope, s.App, s.ID = contract.ScopePlatform, "", "note.create" }, "platform."},
		"ID 不合规":            {func(s *contract.CapabilitySpec) { s.ID, s.App = "crm.Note.Create", "crm" }, "命名规则"},
		"Kind 无效":           {func(s *contract.CapabilitySpec) { s.Kind = "bogus" }, "Kind"},
		"Title 为空":          {func(s *contract.CapabilitySpec) { s.Title = "" }, "Title"},
		"Description 超长":    {func(s *contract.CapabilitySpec) { s.Description = strings.Repeat("长", 1025) }, "Description"},
		"Risk 为 0":          {func(s *contract.CapabilitySpec) { s.Risk = 0 }, "Risk"},
		"Risk 越界":           {func(s *contract.CapabilitySpec) { s.Risk = contract.RiskCritical + 1 }, "Risk"},
		"mutation 非幂等":      {func(s *contract.CapabilitySpec) { s.Idempotent = false }, "Idempotent"},
		"readOnly 非 query":  {func(s *contract.CapabilitySpec) { s.Annotations.ReadOnly = true }, "readOnly"},
		"hidden 暴露 MCP":     {func(s *contract.CapabilitySpec) { s.Tier = contract.TierHidden }, "hidden"},
		"未暴露任何通道":           {func(s *contract.CapabilitySpec) { s.Expose = contract.Exposure{} }, "至少暴露"},
		"Reauth 非 critical": {func(s *contract.CapabilitySpec) { s.Reauth = true }, "Reauth"},
		"Confirm 无效":        {func(s *contract.CapabilitySpec) { s.Confirm = "bogus" }, "Confirm"},
		"Confirm approval 平台": {func(s *contract.CapabilitySpec) {
			s.Scope, s.App, s.ID, s.Confirm = contract.ScopePlatform, "", "platform.note.create", contract.ConfirmApproval
		}, "approval"},
		"缺 Handler":  {func(s *contract.CapabilitySpec) { s.Handler = nil }, "Handler"},
		"缺 Examples": {func(s *contract.CapabilitySpec) { s.Examples = nil }, "Examples"},
		"inputSchema 超 8KB": {func(s *contract.CapabilitySpec) {
			s.Input = json.RawMessage(`{"type":"object","description":"` + strings.Repeat("x", 9*1024) + `"}`)
		}, "8"},
		"inputSchema 非 object": {func(s *contract.CapabilitySpec) { s.Input = json.RawMessage(`{"type":"array"}`) }, "type: object"},
		"inputSchema 无效 JSON":  {func(s *contract.CapabilitySpec) { s.Input = json.RawMessage(`{"type":`) }, "Input schema"},
		"缺 idempotency_key": {func(s *contract.CapabilitySpec) {
			s.Input = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)
		}, "idempotency_key"},
		"outputSchema 无效":  {func(s *contract.CapabilitySpec) { s.Output = json.RawMessage(`{"type":`) }, "Output schema"},
		"缺 Output":         {func(s *contract.CapabilitySpec) { s.Output = nil }, "Output"},
		"示例输入不合规":          {func(s *contract.CapabilitySpec) { s.Examples[0].Input = json.RawMessage(`{"name":1}`) }, "输入不符合 inputSchema"},
		"示例输出不合规":          {func(s *contract.CapabilitySpec) { s.Examples[0].Output = json.RawMessage(`{"name":"甲"}`) }, "输出不符合 outputSchema"},
		"SecretOutput 缺字段": {func(s *contract.CapabilitySpec) { s.SecretOutput = []string{"missing"} }, "SecretOutput"},
		"SecretInput 缺字段":  {func(s *contract.CapabilitySpec) { s.SecretInput = []string{"missing"} }, "SecretInput"},
		"approval 带 SecretInput": {func(s *contract.CapabilitySpec) {
			s.Confirm, s.SecretInput = contract.ConfirmApproval, []string{"name"}
		}, "SecretInput"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := validSpec()
			tc.mutate(&s)
			errs := CheckSpecStatic(s)
			if len(errs) == 0 {
				t.Fatalf("应报错（%s）", tc.want)
			}
			if got := errors.Join(errs...).Error(); !strings.Contains(got, tc.want) {
				t.Fatalf("错误 %q 不含 %q", got, tc.want)
			}
		})
	}
}

func TestCompileSchemaAndValidate(t *testing.T) {
	sch, err := CompileSchema("x", json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateJSON(sch, []byte(`{"name":"甲"}`)); err != nil {
		t.Fatal(err)
	}
	if err := ValidateJSON(sch, []byte(`{}`)); err == nil {
		t.Fatal("缺必填字段应报错")
	}
	if err := ValidateValue(sch, map[string]any{"name": "乙"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateValue(sch, map[string]any{}); err == nil {
		t.Fatal("缺必填字段应报错")
	}
	if _, err := CompileSchema("bad", json.RawMessage(`{"type":`)); err == nil {
		t.Fatal("非法 Schema 应报错")
	}
}

func TestCompileSchemaWithCompiler(t *testing.T) {
	called := false
	factory := func() *jsonschema.Compiler {
		called = true
		return DefaultCompiler()
	}
	sch, err := CompileSchemaWith(factory, "x", json.RawMessage(`{"type":"string"}`))
	if err != nil || !called || sch == nil {
		t.Fatalf("自定义编译器未被使用: called=%v err=%v", called, err)
	}
	if got := CompileSchemaT(t, "x", json.RawMessage(`{"type":"string"}`)); got == nil {
		t.Fatal("CompileSchemaT 返回 nil")
	}
}

func TestNormalizedCall(t *testing.T) {
	p := &contract.Principal{ClientID: "x"}
	c := NormalizedCall(p, "crm.note.create", json.RawMessage(`{"b":1,"a":2,"idempotency_key":"k"}`))
	if string(c.Args) != `{"a":2,"b":1}` {
		t.Fatalf("Args = %s", c.Args)
	}
	if c.IdempotencyKey != "k" || c.ArgsHash == "" || c.RequestID == "" || c.CapabilityID != "crm.note.create" || c.Principal != p {
		t.Fatalf("call = %+v", c)
	}
	if c2 := NormalizedCall(p, "crm.note.create", json.RawMessage(`{"a":2,"b":1}`)); c2.ArgsHash != NormalizedCall(p, "x", json.RawMessage(`{"a":2,"b":1}`)).ArgsHash {
		t.Fatal("相同参数（键顺序不同）的哈希应一致")
	}
	if c3 := NormalizedCall(p, "x", nil); string(c3.Args) != `{}` || c3.IdempotencyKey != "" {
		t.Fatalf("空参数 = %+v", c3)
	}
}

func TestJSONEqual(t *testing.T) {
	if !JSONEqual([]byte(`{"a":1,"b":[2,3]}`), []byte(`{"b":[2,3],"a":1}`)) {
		t.Fatal("键顺序不同应相等")
	}
	if JSONEqual([]byte(`{"a":1}`), []byte(`{"a":2}`)) {
		t.Fatal("不同值不应相等")
	}
	if JSONEqual([]byte(`not json`), []byte(`{}`)) {
		t.Fatal("非法 JSON 不应相等")
	}
}

func TestRunExamplesPass(t *testing.T) {
	var calls []*contract.Call
	s := validSpec()
	s.Handler = func(_ context.Context, c *contract.Call) (*contract.Result, error) {
		calls = append(calls, c)
		var in struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(c.Args, &in)
		return &contract.Result{Value: map[string]any{"id": "n1", "name": in.Name}}, nil
	}
	p := &contract.Principal{ClientID: "x", Channel: contract.ChannelMCP}
	if errs := RunExamples(context.Background(), s, WithPrincipal(p)); len(errs) != 0 {
		t.Fatal(errs)
	}
	if len(calls) != 2 {
		t.Fatalf("每个示例执行一次，实际 %d", len(calls))
	}
	if string(calls[0].Args) != `{"name":"甲"}` || calls[0].IdempotencyKey != "k" || calls[0].Principal != p || calls[0].RequestID == "" {
		t.Fatalf("call = %+v", calls[0])
	}
	if !strings.HasPrefix(calls[1].IdempotencyKey, "contract-test:") {
		t.Fatalf("Idempotent 能力无幂等键时应生成: %+v", calls[1])
	}
	if errs := RunExamples(context.Background(), s, WithPrincipal(p), WithExactOutput()); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestRunExamplesFailures(t *testing.T) {
	cases := map[string]struct {
		mutate func(*contract.CapabilitySpec)
		opts   []Option
		want   string
	}{
		"静态检查失败":  {func(s *contract.CapabilitySpec) { s.Title = "" }, nil, "Title"},
		"示例输入不合规": {func(s *contract.CapabilitySpec) { s.Examples[0].Input = json.RawMessage(`{"name":1}`) }, nil, "输入不符合 inputSchema"},
		"Authorize 拒绝": {func(s *contract.CapabilitySpec) {
			s.Authorize = func(context.Context, *contract.Principal, json.RawMessage) error { return errors.New("无权") }
		}, nil, "Authorize"},
		"handler 报错": {func(s *contract.CapabilitySpec) {
			s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) { return nil, errors.New("炸了") }
		}, nil, "炸了"},
		"handler 空结果": {func(s *contract.CapabilitySpec) {
			s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil }
		}, nil, "空结果"},
		"输出不合规": {func(s *contract.CapabilitySpec) {
			s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) {
				return &contract.Result{Value: map[string]any{"name": "甲"}}, nil
			}
		}, nil, "outputSchema"},
		"输出与示例不一致": {func(s *contract.CapabilitySpec) {
			s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) {
				return &contract.Result{Value: map[string]any{"id": "n2", "name": "甲"}}, nil
			}
		}, []Option{WithExactOutput()}, "不一致"},
		"handler panic": {func(s *contract.CapabilitySpec) {
			s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) { panic("boom") }
		}, nil, "panic"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := validSpec()
			tc.mutate(&s)
			errs := RunExamples(context.Background(), s, tc.opts...)
			if len(errs) == 0 {
				t.Fatalf("应报错（%s）", tc.want)
			}
			if got := errors.Join(errs...).Error(); !strings.Contains(got, tc.want) {
				t.Fatalf("错误 %q 不含 %q", got, tc.want)
			}
		})
	}
}

func TestRunExamplesSkipStaticAndAuthorize(t *testing.T) {
	s := validSpec()
	s.Title = ""
	s.Authorize = func(context.Context, *contract.Principal, json.RawMessage) error {
		return errors.New("不应被调用")
	}
	if errs := RunExamples(context.Background(), s, WithSkipStaticCheck(), WithSkipAuthorize()); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestRunExamplesWithNormalize(t *testing.T) {
	s := validSpec()
	s.Examples = []contract.Example{{Title: "自定义归一化", Input: json.RawMessage(`{"name":1}`), Output: json.RawMessage(`{"id":"n1","name":"甲"}`)}}
	var got *contract.Call
	s.Authorize = func(_ context.Context, _ *contract.Principal, args json.RawMessage) error {
		if string(args) != `{"name":"甲"}` {
			t.Fatalf("Authorize args = %s", args)
		}
		return nil
	}
	s.Handler = func(_ context.Context, c *contract.Call) (*contract.Result, error) {
		got = c
		return &contract.Result{Value: map[string]any{"id": "n1", "name": "甲"}}, nil
	}
	normalize := func(_ contract.CapabilitySpec, _ json.RawMessage) (json.RawMessage, string, string, error) {
		return json.RawMessage(`{"name":"甲"}`), "k", "hash", nil
	}
	if errs := RunExamples(context.Background(), s, WithNormalize(normalize), WithSkipStaticCheck()); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got == nil || string(got.Args) != `{"name":"甲"}` || got.IdempotencyKey != "k" || got.ArgsHash != "hash" {
		t.Fatalf("call = %+v", got)
	}
}

func TestRunExamplesUsesInjectedCompiler(t *testing.T) {
	s := validSpec()
	s.Input = json.RawMessage(`{"type":"object","properties":{"at":{"type":"string","format":"time"},"idempotency_key":{"type":"string"}},"required":["at"]}`)
	s.Output = json.RawMessage(`{"type":"object"}`)
	s.Examples = []contract.Example{{Title: "平台时间格式", Input: json.RawMessage(`{"at":"09:30:00"}`)}}
	s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{}}, nil
	}

	// 默认编译器的 time 为 RFC 3339 full-time，不接受平台约定的 HH:MM:SS：静态检查与示例执行都应报错。
	if errs := RunExamples(context.Background(), s); len(errs) == 0 {
		t.Fatal("默认编译器应拒绝 HH:MM:SS")
	}
	// 注入注册了平台自定义格式的编译器后通过（data 包注入 jsonfmt.NewCompiler 的场景）。
	custom := func() *jsonschema.Compiler {
		c := DefaultCompiler()
		c.RegisterFormat(&jsonschema.Format{Name: "time", Validate: func(v any) error {
			if v != "09:30:00" {
				return errors.New("必须是 HH:MM:SS")
			}
			return nil
		}})
		return c
	}
	if errs := RunExamples(context.Background(), s, WithCompiler(custom)); len(errs) != 0 {
		t.Fatal(errs)
	}
}

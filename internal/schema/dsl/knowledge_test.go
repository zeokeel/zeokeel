package dsl

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// collectEnums 收集 JSON Schema 中全部 enum 取值（键为最近的属性名，便于报错）。
func collectEnums(v any, prop string, out map[string]map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		if e, ok := x["enum"].([]any); ok {
			if out[prop] == nil {
				out[prop] = map[string]bool{}
			}
			for _, s := range e {
				out[prop][fmt.Sprint(s)] = true
			}
		}
		for k, c := range x {
			p := prop
			switch k {
			case "properties", "items", "$defs", "oneOf", "anyOf", "allOf", "additionalProperties":
			default:
				p = k
			}
			collectEnums(c, p, out)
		}
	case []any:
		for _, c := range x {
			collectEnums(c, prop, out)
		}
	}
}

// DSL 规范摘要覆盖全部 kind、逻辑类型、各 kind JSON Schema 中的全部枚举取值（视图类型、数据范围、审批方式、
// 导航内置页、branding 取值等）：在代码中新增取值而摘要未更新时测试失败。
func TestAssistantSummaryCoversCodeRegistries(t *testing.T) {
	sum := AssistantSummary(ExampleAPIGroup)
	for _, k := range AllKinds {
		if !strings.Contains(sum, "### "+string(k)+"\n") {
			t.Errorf("摘要缺少 kind %s 的小节", k)
		}
	}
	for _, lt := range AllLogicalTypes {
		if !strings.Contains(sum, "`"+string(lt)+"`") {
			t.Errorf("摘要缺少逻辑类型 %s", lt)
		}
	}
	for _, k := range AllKinds {
		raw, err := KindSchema(k, ExampleAPIGroup)
		if err != nil {
			t.Fatal(err)
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		enums := map[string]map[string]bool{}
		collectEnums(doc, "", enums)
		for prop, vals := range enums {
			if prop == "apiVersion" || prop == "dsl" {
				continue
			}
			for v := range vals {
				if !strings.Contains(sum, v) {
					t.Errorf("摘要缺少 %s 的 %s 取值 %q", k, prop, v)
				}
			}
		}
	}
	for _, v := range naming.GeneratedVerbs {
		if !strings.Contains(sum, v) {
			t.Errorf("摘要缺少生成动词 %s", v)
		}
	}
	for _, s := range PlatformEventSuffixes {
		if !strings.Contains(sum, ".record.") || !strings.Contains(sum, s) {
			t.Errorf("摘要缺少事件 %s", s)
		}
	}
	for v := range runtimeDefaults {
		if !strings.Contains(sum, v) {
			t.Errorf("摘要缺少运行时默认值 %s", v)
		}
	}
	// 事件类型按部署的 API 组名反转生成
	if !strings.Contains(sum, "com.example.paas.record.created") {
		t.Error("事件类型应带反转组名前缀")
	}
}

// M4 资源的写法要点（ADR-089）：模型据此写出可通过校验的入站接口与公开表单（执行身份、响应体、布局、成功提示）。
func TestAssistantSummaryCoversM4Essentials(t *testing.T) {
	sum := AssistantSummary(ExampleAPIGroup)
	inbound := sum[strings.Index(sum, "### Inbound\n"):strings.Index(sum, "### PublicForm\n")]
	for _, s := range []string{"runAs", "response.body", "`result`", "secretRef", "Idempotent"} {
		if !strings.Contains(inbound, s) {
			t.Errorf("Inbound 小节缺少 %s", s)
		}
	}
	pf := sum[strings.Index(sum, "### PublicForm\n"):strings.Index(sum, "### PrintTemplate\n")]
	for _, s := range []string{"runAs", "`form`", "success", "{字段名}", "进度", "emailField"} {
		if !strings.Contains(pf, s) {
			t.Errorf("PublicForm 小节缺少 %s", s)
		}
	}
}

// M5 写法要点（ADR-090、091、095、098）：服务时限、默认工作日历、多公司、移动端设备控件。
func TestAssistantSummaryCoversM5Essentials(t *testing.T) {
	sum := AssistantSummary(ExampleAPIGroup)
	sec := func(from, to string) string {
		i, j := strings.Index(sum, from), strings.Index(sum, to)
		if i < 0 || j < i {
			t.Fatalf("找不到小节 %q–%q", from, to)
		}
		return sum[i:j]
	}
	app := sec("### Application\n", "### Object\n")
	if !strings.Contains(app, "`calendar`") {
		t.Error("Application 小节缺少默认工作日历 calendar")
	}
	obj := sec("### Object\n", "### Role\n")
	for _, s := range []string{"`sla`", "warnBefore", "fields: {due", "readOnly", "running", "breached", "onBreach", "toRole",
		"`company`", "default: primary", "`scan`", "`location`", "`camera`", "watermark", "maxAccuracy"} {
		if !strings.Contains(obj, s) {
			t.Errorf("Object 小节缺少 %s", s)
		}
	}
	role := sec("### Role\n", "### Workflow\n")
	for _, s := range []string{"`company`", "includeSubsidiaries"} {
		if !strings.Contains(role, s) {
			t.Errorf("Role 小节缺少 %s", s)
		}
	}
}

func TestAssistantSummaryBudget(t *testing.T) {
	sum := AssistantSummary(ExampleAPIGroup)
	// 预算 28 KiB：ADR-081、086、087 新增三个 kind 的小节（ADR-089 由 26 KiB 调整）。
	if len(sum) > 28<<10 {
		t.Errorf("DSL 规范摘要 %d 字节，超过预算 28 KiB", len(sum))
	}
	if !strings.Contains(AssistantSummary("paas.acme.cn"), "apiVersion: paas.acme.cn/v1") {
		t.Error("apiVersion 应使用本部署的组名")
	}
}

func TestEventDataDocumented(t *testing.T) {
	for _, s := range PlatformEventSuffixes {
		if eventData[s] == "" {
			t.Errorf("事件 %s 缺少 data 说明", s)
		}
	}
	for _, k := range AllKinds {
		if kindPurposes[k] == "" {
			t.Errorf("kind %s 缺少作用说明", k)
		}
	}
}

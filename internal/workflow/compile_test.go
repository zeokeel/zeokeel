package workflow

import (
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr"
)

var testEngine = expr.NewEngine(expr.EngineOptions{})

const wonFlow = `{
  "document": {"dsl": "1.1.0", "namespace": "crm", "name": "on-opportunity-won", "version": "1.0.0"},
  "evaluate": {"language": "cel"},
  "schedule": {"on": {"one": {"with": {"type": "com.example.paas.record.transitioned", "subject": "crm/opportunity", "data": {"transition": "win"}}}}},
  "do": [
    {"createContract": {"call": "zeokeel", "with": {"capability": "crm.contract.create",
        "args": {"opportunity": "${ event.data.record.id }", "title": "${ \"赢单：\" + event.data.record.name }"}}}},
    {"check": {"if": "${ has(output.id) && output.id != '' }", "set": {"ok": true}}}
  ]
}`

func TestCompileWorkflowCELExpressions(t *testing.T) {
	wf, err := CompileWorkflow(WorkflowResource{ID: "flw_1", Name: "on_opportunity_won", Spec: []byte(wonFlow)}, testEngine, time.UTC, "paas.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if wf.RunAs != RunAsSystem || len(wf.On) != 1 || wf.On[0]["type"] != "com.example.paas.record.transitioned" {
		t.Fatalf("%+v", wf)
	}
	if len(wf.progs) != 3 {
		t.Fatalf("应编译 3 个 CEL 表达式，得到 %d", len(wf.progs))
	}
	if wf.lists["/do"] == nil || len(*wf.lists["/do"]) != 2 {
		t.Fatal("缺少根任务列表")
	}
	if wf.Model.Do == nil || (*wf.Model.Do)[0].AsCallFunctionTask() == nil {
		t.Fatal("call 任务未解析")
	}
	if !wf.SyncCompatible() {
		t.Fatal("不含 wait/listen 的流程可以同步执行")
	}
}

func TestCompileWorkflowRejects(t *testing.T) {
	base := func(task string) string {
		return `{"document": {"dsl": "1.1.0", "namespace": "crm", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"}, "do": [{"t": ` + task + `}]}`
	}
	cases := map[string]string{
		"jq":           `{"document": {"dsl": "1.1.0", "namespace": "crm", "name": "x", "version": "1.0.0"}, "do": [{"t": {"set": {"a": 1}}}]}`,
		"httpAuth":     base(`{"call": "http", "with": {"method": "get", "endpoint": {"uri": "https://x", "authentication": {"basic": {"username": "a", "password": "b"}}}}}`),
		"grpc":         base(`{"call": "grpc", "with": {}}`),
		"otherfn":      base(`{"call": "foo", "with": {}}`),
		"badcel":       base(`{"set": {"a": "${ 1 + }"}}`),
		"mcpSystem":    base(`{"call": "mcp", "with": {"method": "tools/list", "transport": {"http": {"endpoint": "https://m.example.com/mcp"}}}}`),
		"run":          base(`{"run": {"shell": {"command": "ls"}}}`),
		"listenAll":    base(`{"listen": {"to": {"all": [{"with": {"type": "a"}}, {"with": {"type": "b"}}]}}}`),
		"correlate":    base(`{"listen": {"to": {"one": {"with": {"type": "a"}, "correlate": {"x": {"from": "${ input }"}}}}}}`),
		"exprFilter":   base(`{"listen": {"to": {"one": {"with": {"type": "${ input.t }"}}}}}`),
		"cron6":        `{"document": {"dsl": "1.1.0", "namespace": "crm", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"}, "schedule": {"cron": "0 0 * * * *"}, "do": [{"t": {"set": {"a": 1}}}]}`,
		"loose":        `{"document": {"dsl": "1.1.0", "namespace": "crm", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel", "mode": "loose"}, "do": [{"t": {"set": {"a": 1}}}]}`,
		"tooManyTasks": `{"document": {"dsl": "1.1.0", "namespace": "crm", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"}, "do": [` + strings.Repeat(`{"t": {"set": {"a": 1}}},`, 200) + `{"t": {"set": {"a": 1}}}]}`,
	}
	for name, spec := range cases {
		if _, err := CompileWorkflow(WorkflowResource{ID: "flw_1", Name: "x", Spec: []byte(spec)}, testEngine, time.UTC, "paas.example.com"); err == nil {
			t.Errorf("%s: 应编译失败", name)
		}
	}
}

func TestCompileWorkflowRunAsAndCron(t *testing.T) {
	spec := `{"document": {"dsl": "1.1.0", "namespace": "crm", "name": "x", "version": "1.0.0"}, "evaluate": {"language": "cel"},
	  "schedule": {"cron": "30 9 * * 1-5"}, "do": [{"w": {"wait": {"seconds": 5}}}, {"l": {"listen": {"to": {"any": [{"with": {"type": "a"}}]}}}}]}`
	wf, err := CompileWorkflow(WorkflowResource{ID: "flw_2", Name: "x", Spec: []byte(spec),
		Annotations: map[string]string{"paas.example.com/run-as": "initiator"}}, testEngine, time.UTC, "paas.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if wf.RunAs != RunAsInitiator || wf.Cron != "30 9 * * 1-5" {
		t.Fatalf("%+v", wf)
	}
	if wf.SyncCompatible() {
		t.Fatal("含 wait / listen 的流程不能同步执行")
	}
}

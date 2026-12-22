package workflow

import (
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
)

// compileTaskYAML 把一个任务（YAML 列表项）放进最小的流程文档并编译。
func compileTaskYAML(t *testing.T, task string) error {
	t.Helper()
	doc := "document: {dsl: '1.1.0', namespace: crm, name: x, version: '1.0.0'}\nevaluate: {language: cel}\ndo:\n" +
		indent(task, "  ")
	js, err := yaml.YAMLToJSON([]byte(doc))
	if err != nil {
		t.Fatalf("示例不是合法 YAML：%v\n%s", err, doc)
	}
	_, err = CompileWorkflow(WorkflowResource{ID: "flw_1", Name: "x", Spec: js,
		Annotations: map[string]string{"zeokeel.com/run-as": RunAsInitiator}}, testEngine, time.UTC, "zeokeel.com")
	return err
}

func indent(s, p string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range lines {
		lines[i] = p + lines[i]
	}
	return strings.Join(lines, "\n") + "\n"
}

// 每种受支持任务类型的示例都能被执行器编译（说明与实现一致）；不支持的写法确实被拒绝。
func TestTaskDocsExamplesCompile(t *testing.T) {
	if len(TaskDocs) < 14 {
		t.Fatalf("任务类型说明不全：%d", len(TaskDocs))
	}
	for _, d := range TaskDocs {
		if d.Type == "" || d.Params == "" || d.Example == "" {
			t.Errorf("%+v 缺少字段", d)
			continue
		}
		if err := compileTaskYAML(t, d.Example); err != nil {
			t.Errorf("%s 的示例无法编译：%v\n%s", d.Type, err, d.Example)
		}
	}
	for _, u := range UnsupportedTasks {
		if err := compileTaskYAML(t, u.Example); err == nil {
			t.Errorf("%s 应被拒绝", u.Type)
		}
	}
}

func TestWorkflowKnowledgeText(t *testing.T) {
	txt := KnowledgeText()
	for _, d := range TaskDocs {
		if !strings.Contains(txt, d.Type) {
			t.Errorf("缺少任务类型 %s", d.Type)
		}
	}
	for _, u := range UnsupportedTasks {
		if !strings.Contains(txt, u.Type) {
			t.Errorf("缺少不支持的任务类型 %s", u.Type)
		}
	}
	for _, s := range []string{"run-as", "schedule.cron", "schedule.on", "zeokeel:1.0.0@default", "Idempotent", "platform.notification.send",
		"1000", "200", "ctx.call", "limit 最大 200"} {
		if !strings.Contains(txt, s) {
			t.Errorf("缺少 %q", s)
		}
	}
}

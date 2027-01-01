package platform

import (
	"strings"
	"testing"
)

// 个人助理的回答面向员工：系统提示必须要求用业务名称（应用、对象、字段、选项的显示名）称呼数据，
// 不得出现应用内部标识（对象键如 asset、选项值如 active、记录 ID 等）（第 21.3.10 节、ADR-224）。
func TestBuildAgentSystemPromptRequiresBusinessNames(t *testing.T) {
	got := buildAgentSystemPrompt(&Task{Goal: "帮我汇总本周商机"}, &agentSkillRuntime{}, false, true)
	for _, want := range []string{
		"显示名",
		"选项值",
		"不要出现内部标识",
		"记录 ID",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("系统提示缺少业务名称要求 %q：\n%s", want, got)
		}
	}
}

// 办公文件编辑（个人助理）：要求用沙盒里的 Office 库精确修改、覆盖所有位置、完成后回读校验并写入 outputs/。
// 真实模型评测里出现过“只改了一部分段落/漏掉标题或表格”的问题，系统提示需要明确这些保真与校验要求。
func TestBuildAgentSystemPromptOfficeEditingFidelity(t *testing.T) {
	got := buildAgentSystemPrompt(&Task{Goal: "把上传的 Word 文档里的英文改成小写并另存"}, &agentSkillRuntime{}, true, true)
	for _, want := range []string{
		"python-docx",
		"openpyxl",
		"python-pptx",
		"标题、正文、表格、文本框、页眉页脚",
		"不要改动无关",
		"回读文件校验",
		"outputs/",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("系统提示缺少办公文件编辑要求 %q：\n%s", want, got)
		}
	}
}

// 任务推进纪律与办公工具使用（参考 DSH/Anthropic 提示与工具设计）：计划、避免重复失败/查询、完成前逐项核验、
// Office 文件先加载工具技能、不拿只读检查代替修改、用 present_files 交付。
func TestBuildAgentSystemPromptTaskDiscipline(t *testing.T) {
	got := buildAgentSystemPrompt(&Task{Goal: "整理上传的 Word 并输出报告"}, &agentSkillRuntime{}, true, true)
	for _, want := range []string{
		"update_plan",
		"简单问答不要列计划",
		"不要原样重复失败调用",
		"不要只反复查询",
		"完成前逐项对照",
		"load_skill",
		"officecli/word",
		"officecli help",
		"document.paragraphs",
		"所有 w:p",
		"包括标题",
		"present_files",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("系统提示缺少任务推进/办公要求 %q：\n%s", want, got)
		}
	}
}

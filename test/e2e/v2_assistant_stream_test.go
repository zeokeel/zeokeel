package e2e

// 缺陷回归（ADR-031）：真实模型以大量小片段流式输出整套应用 DSL 时，SSE 累计字节远超 1 MB，
// 曾被出站客户端按非流式的 1 MB 总量上限中止（"读取模型回复失败：响应超过大小上限"）。
// 本用例让 fakellm 以每片 2 个字符流式返回一个完整的 propose_changes（内置 crm 模板的全部资源，约 40 KB），
// 端到端走 <app>.assistant.chat，断言得到提议、没有错误。

import (
	"bytes"
	"net/http"
	"testing"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

const largeStreamRequirement = "我需要一个完整的客户关系管理系统（大回复流式回归）"

// templateChanges 把内置模板的资源（Application 除外）转换为 propose_changes 的 upsert 变更。
func templateChanges(t *testing.T, name string) []map[string]any {
	t.Helper()
	src, err := templates.Source(name)
	require.NoError(t, err)
	var out []map[string]any
	for _, doc := range bytes.Split(src, []byte("\n---\n")) {
		doc = bytes.TrimPrefix(bytes.TrimSpace(doc), []byte("---\n"))
		if len(bytes.TrimSpace(doc)) == 0 {
			continue
		}
		var head struct {
			Kind     string `yaml:"kind"`
			Metadata struct {
				Name string `yaml:"name"`
			} `yaml:"metadata"`
		}
		require.NoError(t, yaml.Unmarshal(doc, &head), string(doc))
		if head.Kind == "Application" {
			continue
		}
		out = append(out, upsert(head.Kind, head.Metadata.Name, string(doc)+"\n"))
	}
	return out
}

func TestV2AssistantLargeStreamProposal(t *testing.T) {
	const chunk = 2
	if testing.Short() {
		t.Skip("端到端测试")
	}
	changes := templateChanges(t, "crm")
	require.Greater(t, len(changes), 30)
	args := proposeArgs("按需求生成完整的客户关系管理应用", changes...)
	// 每个分片的 SSE 包装约 150 字节：确认总量远超 1 MB（非流式上限）。
	require.Greater(t, utf8.RuneCount(args)/chunk*150, 2<<20, "测试数据应使 SSE 总量远超 1 MB")

	e := setupV2(t, v2Options{AI: true, ChunkSize: chunk, Script: fakellm.Script{Cases: []fakellm.Case{{
		Name:  "large-stream",
		Match: "大回复流式回归",
		Turns: []fakellm.Turn{
			{Text: "根据需求生成完整的客户关系管理应用，包含客户、联系人、商机、合同与跟进记录。",
				ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: args}}},
			{Text: "提议已生成，请在右侧逐项确认。"},
		},
	}}}})
	_, builder := e.makeBuilder("builder_stream")
	const app = "crm"
	e.createDraftApp(builder, app, "客户关系管理", "", largeStreamRequirement)

	code, evs, errOut := e.chat(builder, app, map[string]any{"message": largeStreamRequirement})
	require.Equal(t, http.StatusOK, code, "%v", errOut)
	require.Nil(t, lastEvent(evs, "error"), "不应有错误事件：%v", lastEvent(evs, "error"))
	p := proposalOf(t, evs)
	e.requireNoLLMErrors()
	assert.Equal(t, 0.0, p["fixRounds"], "提议无需修复")
	val, _ := p["validation"].(map[string]any)
	assert.Empty(t, val["errors"], "完整模板的提议没有 error：%v", val)
	assert.Len(t, proposalItems(t, p), len(changes))
	obj := itemByName(t, p, "Object", "customer")
	assert.Equal(t, "added", obj["change"])

	reqs := e.llm.Requests()
	require.NotEmpty(t, reqs)
	assert.True(t, reqs[0].Stream, "模型调用应为流式")

	// 接受全部变更：完整收到的 DSL 可以保存为有效草稿。
	code, saved := e.acceptItems(builder, app, p)
	require.Equal(t, 200, code, "%v", saved)
	assert.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
}

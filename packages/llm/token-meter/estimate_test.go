// Port of the `shared estimator` suite of DSH
// packages/llm/token-meter/tests/context-breakdown-projection.spec.ts.

package tokenmeter

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func TestEstimateContentPricesEveryBlockShape(t *testing.T) {
	eq(t, EstimateContent([]llm.ContentBlock{llm.TextBlock("abcd")}), 5)
	eq(t, EstimateContent([]llm.ContentBlock{llm.ReasoningBlock("abcdefgh")}), 6)
	eq(t, EstimateContent([]llm.ContentBlock{llm.ToolCallBlock("c", "bash", `{"a":1}`)}), 7)
	eq(t, EstimateContent([]llm.ContentBlock{llm.TextBlock("abcd")}), 5)
	unknown := llm.ContentBlock{Type: "mystery", Raw: json.RawMessage(`{"type":"mystery","payload":"abc"}`)}
	eq(t, EstimateContent([]llm.ContentBlock{unknown}), 4+ceilDiv4(utf16Len(string(unknown.Raw))))
}

func TestEstimateSystemMessageHasNoBlockOverheadAndZeroesEmpty(t *testing.T) {
	eq(t, EstimateSystemMessage(llm.CreateSystemMessage("")), 0)
	eq(t, EstimateSystemMessage(llm.CreateSystemMessage(" \n ")), 0)
	eq(t, EstimateSystemMessage(llm.CreateSystemMessage("abcdefgh")), 6)

	multi := llm.Message{Role: llm.RoleSystem, Content: []llm.ContentBlock{
		llm.TextBlock(" abcd "), llm.TextBlock("efgh"),
	}, Source: llm.MessageSource{Kind: llm.SourceSystemPrompt}}
	eq(t, EstimateSystemMessage(multi), EstimateSystemMessage(llm.CreateSystemMessage("abcd\n\nefgh")))
	// EstimateMessage routes the system role to the same figure.
	eq(t, EstimateMessage(llm.CreateSystemMessage("abcdefgh")), 6)

	// A non-text block in a system message keeps a conservative JSON price.
	image := llm.ImageBlock(imageRef("sys"))
	system := llm.Message{Role: llm.RoleSystem, Content: []llm.ContentBlock{llm.TextBlock("abcd"), image},
		Source: llm.MessageSource{Kind: llm.SourceSystemPrompt}}
	eq(t, EstimateSystemMessage(system), ceilDiv4(utf16Len("abcd")+2+utf16Len(jsonStringify(image)))+4)
}

func TestEstimateToolsTokensPricesEnvelopeSchemas(t *testing.T) {
	eq(t, EstimateToolsTokens(nil), 0)
	bare := header("test", "test-model")
	bare.Tools = []llm.ToolSchema{}
	eq(t, EstimateToolsTokens(&bare), 0)
	withTools := header("test", "test-model")
	withTools.Tools = []llm.ToolSchema{bashTool()}
	eq(t, EstimateToolsTokens(&withTools), ceilDiv4(utf16Len(jsonOf(t, withTools.Tools)))+4)
}

func TestUTF16LengthMatchesJSStringLength(t *testing.T) {
	eq(t, utf16Len("abcd"), 4)
	eq(t, utf16Len("你好"), 2)
	eq(t, utf16Len("🙂"), 2)
	eq(t, utf16Len(""), 0)
}

func TestJSONStringifyKeepsRawBlockBytes(t *testing.T) {
	unknown := llm.ContentBlock{Type: "mystery", Raw: json.RawMessage(`{"type":"mystery","payload":"a<b"}`)}
	eq(t, jsonStringify(unknown), `{"type":"mystery","payload":"a<b"}`)
	eq(t, jsonStringify(llm.TextBlock("x")), `{"type":"text","text":"x"}`)
}

// bashTool is the DSH context-breakdown sample tool schema.
func bashTool() llm.ToolSchema {
	return llm.ToolSchema{Name: "bash", Description: "run a command", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}
}

var _ = session.SessionSeq(0)

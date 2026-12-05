// Port of the configuration-shape assertions DSH's config.spec.ts and
// catalog.spec.ts make through schemastery: the schema must present exactly
// the fields PiAiProviderProfile / PiAiModelProfile / PiAiCompatProfile name,
// in declaration order, with DSH's defaults and enumerations. Settings
// surfaces render this schema, so its JSON shape is an interface.

package llmpiai

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// schemaNode is one node of schemastery's ref graph (ToJSON).
type schemaNode struct {
	Type  string         `json:"type"`
	Meta  map[string]any `json:"meta"`
	Dict  map[string]int `json:"dict"`
	Inner any            `json:"inner"`
	List  []int          `json:"list"`
	Value any            `json:"value"`
}

// schemaNodes decodes a schema into its root node and the ref table.
func schemaNodes(t *testing.T, schema *schemastery.Schema) (schemaNode, map[string]schemaNode) {
	t.Helper()
	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	var decoded struct {
		UID  int                   `json:"uid"`
		Refs map[string]schemaNode `json:"refs"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	root, ok := decoded.Refs[itoa(decoded.UID)]
	if !ok {
		t.Fatalf("schema has no root node: %s", raw)
	}
	return root, decoded.Refs
}

// schemaOrderedDict reads a schema's object dict keys in declaration order
// (schemastery emits fields in the order they were declared).
func schemaOrderedDict(t *testing.T, schema *schemastery.Schema) []string {
	t.Helper()
	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	parsed, err := jsParse(raw)
	if err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	document, _ := parsed.(*jsObject)
	uid, ok := numField(document, "uid")
	if !ok {
		t.Fatalf("schema has no uid: %s", raw)
	}
	refs := objField(document, "refs")
	root := objField(refs, strconv.Itoa(int(uid)))
	dict := objField(root, "dict")
	if dict == nil {
		t.Fatalf("schema is not an object: %s", raw)
	}
	return dict.ordered()
}

func schemaFieldOrder(t *testing.T, schema *schemastery.Schema) []string {
	t.Helper()
	return schemaOrderedDict(t, schema)
}

// schemaMeta reads one field's meta object.
func schemaMeta(t *testing.T, props []schemastery.Prop, key string) map[string]any {
	t.Helper()
	for _, prop := range props {
		if prop.Key != key {
			continue
		}
		root, _ := schemaNodes(t, prop.Schema)
		meta := root.Meta
		if meta == nil {
			meta = map[string]any{}
		}
		meta["$type"] = root.Type
		return meta
	}
	t.Fatalf("schema has no field %q", key)
	return nil
}

// unionConstValues lists a union schema's const members in declaration order.
func unionConstValues(t *testing.T, schema *schemastery.Schema) []string {
	t.Helper()
	root, refs := schemaNodes(t, schema)
	if root.Type != "union" {
		t.Fatalf("schema is not a union: %+v", root)
	}
	values := make([]string, 0, len(root.List))
	for _, member := range root.List {
		node := refs[itoa(member)]
		text, _ := node.Value.(string)
		values = append(values, text)
	}
	return values
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

// DSH config.ts PiAiProviderProfile, in declaration order.
var dshProfileFields = []string{
	"apiKeyEnv", "displayName", "api", "baseURL", "models", "modelOverrides", "compat",
	"defaultContextWindow", "defaultMaxTokens", "defaultInput", "headers", "reasoning",
	"thinkingBudgets", "cacheRetention", "transport", "timeoutMs", "websocketConnectTimeoutMs",
	"streamIdleTimeoutMs", "maxRequestImageBytes", "maxRequestImages", "imageOffloadCountQuantum",
	"requestImageBudgetCount", "requestImagePixelBudget", "requestImageMaxDimension",
	"requestImageMaxBytes", "retryPolicy",
}

// DSH catalog.ts PiAiModelProfile (the id-free override shape).
var dshModelFields = []string{"name", "contextWindow", "maxTokens", "input", "reasoningEfforts", "compat"}

// DSH config.ts compatProfile, in declaration order.
var dshCompatFields = []string{
	"supportsStore", "supportsDeveloperRole", "supportsReasoningEffort", "supportsUsageInStreaming",
	"supportsFinishReason", "maxTokensField", "requiresToolResultName", "requiresAssistantAfterToolResult",
	"requiresThinkingAsText", "requiresReasoningContentOnAssistantMessages", "thinkingFormat",
	"chatTemplateKwargs", "chatTemplateArgs", "supportsThinkingTokenBudget", "thinkingTokenBudgetField",
	"vllmPriority", "supportsMaxOutputTokens", "supportsStrictMode", "cacheControlFormat",
	"supportsLongCacheRetention", "supportsEagerToolInputStreaming", "supportsCacheControlOnTools",
	"supportsTemperature", "forceAdaptiveThinking", "allowEmptySignature", "supportsStrictTools",
}

func TestConfigSchemaFieldOrder(t *testing.T) {
	if got := profileFieldNames(); !equalStrings(got, dshProfileFields) {
		t.Fatalf("profile fields = %v, want %v", got, dshProfileFields)
	}
	modelOrder := schemaFieldOrder(t, schemastery.Object(
		append([]schemastery.Prop{schemastery.Field("id", schemastery.String().Required())}, modelFieldProps()...)...))
	want := append([]string{"id"}, dshModelFields...)
	if !equalStrings(modelOrder, want) {
		t.Fatalf("model profile fields = %v, want %v", modelOrder, want)
	}
	compatOrder := schemaFieldOrder(t, compatProfileSchema())
	if !equalStrings(compatOrder, dshCompatFields) {
		t.Fatalf("compat fields = %v, want %v", compatOrder, dshCompatFields)
	}
}

func TestConfigSchemaDefaultsAndEnums(t *testing.T) {
	props := profileProps()
	cases := map[string]any{
		"defaultContextWindow":    float64(1_000_000),
		"defaultMaxTokens":        float64(128_000),
		"streamIdleTimeoutMs":     float64(300_000),
		"maxRequestImageBytes":    float64(20 * 1024 * 1024),
		"maxRequestImages":        float64(50),
		"requestImageBudgetCount": float64(20),
		"requestImagePixelBudget": float64(2048 * 2048),
	}
	for field, want := range cases {
		meta := schemaMeta(t, props, field)
		got, ok := meta["default"]
		if !ok {
			t.Errorf("%s has no default; want %v", field, want)
			continue
		}
		if got != want {
			t.Errorf("%s default = %v, want %v", field, got, want)
		}
	}
	if meta := schemaMeta(t, props, "defaultInput"); meta["$type"] != "array" {
		t.Errorf("defaultInput = %v", meta)
	}
	if meta := schemaMeta(t, props, "apiKeyEnv"); meta["role"] != "credential-ref" {
		t.Errorf("apiKeyEnv meta = %v", meta)
	}
	// config.ts validates only the four protocols a hand-declared route reads.
	for _, prop := range props {
		if prop.Key != "api" {
			continue
		}
		if got := unionConstValues(t, prop.Schema); !equalStrings(got, supportedProtocols()) {
			t.Fatalf("api enum = %v, want %v", got, supportedProtocols())
		}
	}
}

func TestConfigRootIsVolatileProviderDict(t *testing.T) {
	configRoot, refs := schemaNodes(t, Config)
	providersRef, ok := configRoot.Dict["providers"]
	if !ok || len(configRoot.Dict) != 1 {
		t.Fatalf("Config dict = %v", configRoot.Dict)
	}
	node := refs[itoa(providersRef)]
	if node.Type != "dict" {
		t.Fatalf("providers type = %s", node.Type)
	}
	if volatile, _ := node.Meta["volatile"].(bool); !volatile {
		t.Fatalf("providers meta = %v", node.Meta)
	}
	if _, ok := node.Meta["default"]; !ok {
		t.Fatalf("providers has no default: %v", node.Meta)
	}
	// The provider row schema is the same profile, flat, plus its route field.
	rowOrder := schemaFieldOrder(t, ProviderConfig)
	if rowOrder[0] != providerRowField {
		t.Fatalf("provider row starts with %q", rowOrder[0])
	}
	if len(rowOrder) != len(dshProfileFields)+1 {
		t.Fatalf("provider row fields = %v", rowOrder)
	}
}

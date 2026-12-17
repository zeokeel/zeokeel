package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/federation"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/registry/registrytest"
	"github.com/zeokeel/zeokeel/internal/schema/adopt"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

func testKeyring(t *testing.T, ids ...string) *crypto.Keyring {
	t.Helper()
	k := crypto.NewKeyring()
	for _, id := range ids {
		require.NoError(t, k.Add(id, make([]byte, 32)))
	}
	return k
}

func TestCapabilityInfoCarriesSecretOutput(t *testing.T) {
	c, err := registry.Build(contract.CapabilitySpec{
		ID: "crm.bi.credentials.reset", Scope: contract.ScopeApp, App: "crm", Kind: contract.KindMutation, Verb: contract.VerbOther,
		Title: "重置 BI 凭据", Description: "x",
		Input:    json.RawMessage(`{"type":"object","properties":{"idempotency_key":{"type":"string"}}}`),
		Output:   json.RawMessage(`{"type":"object","properties":{"password":{"type":"string"}}}`),
		Examples: []contract.Example{{Title: "x", Input: json.RawMessage(`{}`)}}, Risk: contract.RiskHigh, Confirm: contract.ConfirmHuman,
		Idempotent: true, SecretOutput: []string{"password"}, Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true},
		Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil },
	})
	require.NoError(t, err)
	info := capabilityInfoOf(c)
	assert.Equal(t, []string{"password"}, info.SecretOutput, "确认页需要知道一次性密钥字段")
	assert.Equal(t, "crm", info.App)
	assert.Equal(t, "重置 BI 凭据", info.Title)
}

func TestFedCipherUsesPlatformSecretsKey(t *testing.T) {
	var c federation.Cipher = fedCipher{testKeyring(t, dekPlatformSecrets)}
	ct, err := c.Encrypt([]byte("refresh-token"))
	require.NoError(t, err)
	assert.Contains(t, ct, dekPlatformSecrets)
	pt, err := c.Decrypt(ct)
	require.NoError(t, err)
	assert.Equal(t, "refresh-token", string(pt))
}

func TestAssistantSettingsFromPlatformSettings(t *testing.T) {
	k := testKeyring(t, dekPlatformSecrets)
	enc, err := k.Encrypt(dekPlatformSecrets, []byte("sk-1"))
	require.NoError(t, err)
	encJSON, _ := json.Marshal(enc)
	all := map[string]json.RawMessage{
		"assistant.provider": json.RawMessage(`"anthropic"`), "assistant.base_url": json.RawMessage(`"https://llm.example.com"`),
		"assistant.model": json.RawMessage(`"m1"`), "assistant.max_tokens_per_day": json.RawMessage(`1000`),
		"assistant.api_key": encJSON, "site.name": json.RawMessage(`"x"`), "assistant.max_fix_rounds": json.RawMessage(`2`),
		"assistant.max_output_tokens": json.RawMessage(`32000`),
	}
	s, err := assistantSettingsFrom(all, k.Decrypt)
	require.NoError(t, err)
	two, out := 2, 32000
	assert.Equal(t, assistant.Settings{Provider: "anthropic", BaseURL: "https://llm.example.com", APIKey: "sk-1", Model: "m1", MaxTokensPerDay: 1000,
		MaxFixRounds: &two, MaxOutputTokens: &out, Vision: true}, s)
	_, err = assistantSettingsFrom(map[string]json.RawMessage{"assistant.max_output_tokens": json.RawMessage(`"x"`)}, k.Decrypt)
	assert.Error(t, err, "max_output_tokens 必须是整数")
	_, err = assistantSettingsFrom(map[string]json.RawMessage{"assistant.max_fix_rounds": json.RawMessage(`"x"`)}, k.Decrypt)
	assert.Error(t, err, "max_fix_rounds 必须是整数")

	// "支持读图"（ADR-430）：显式设置优先，否则按协议与型号推断。
	vis := func(extra map[string]string) bool {
		m := map[string]json.RawMessage{"assistant.provider": json.RawMessage(`"openai_compatible"`), "assistant.model": json.RawMessage(`"qwen-max"`)}
		for k, v := range extra {
			m[k] = json.RawMessage(v)
		}
		s, err := assistantSettingsFrom(m, k.Decrypt)
		require.NoError(t, err)
		return s.Vision
	}
	assert.False(t, vis(nil), "qwen-max 推断不支持")
	assert.True(t, vis(map[string]string{"assistant.model": `"qwen-vl-max"`}), "qwen-vl-max 推断支持")
	assert.True(t, vis(map[string]string{"assistant.supports_vision": `true`}), "显式开启")
	assert.False(t, vis(map[string]string{"assistant.model": `"gpt-4o"`, "assistant.supports_vision": `false`}), "显式关闭")
	_, err = assistantSettingsFrom(map[string]json.RawMessage{"assistant.supports_vision": json.RawMessage(`"x"`)}, k.Decrypt)
	assert.Error(t, err, "supports_vision 必须是布尔")

	// 未设置时为空值（status 返回 configured: false，不报错）。
	s, err = assistantSettingsFrom(map[string]json.RawMessage{}, k.Decrypt)
	require.NoError(t, err)
	assert.Equal(t, assistant.Settings{}, s)

	// 密文无法解密时报错。
	_, err = assistantSettingsFrom(map[string]json.RawMessage{"assistant.api_key": json.RawMessage(`"v1:bad"`)}, k.Decrypt)
	assert.Error(t, err)
}

func TestAssistantCapabilityInfo(t *testing.T) {
	c, err := registry.Build(contract.CapabilitySpec{
		ID: "crm.customer.query", Scope: contract.ScopeApp, App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery,
		Title: "查询客户", Description: "查询客户记录", Input: json.RawMessage(`{"type":"object"}`), Output: json.RawMessage(`{"type":"object"}`),
		Examples: []contract.Example{{Title: "全部", Input: json.RawMessage(`{}`)}}, Tier: contract.TierCore, Expose: contract.Exposure{MCP: true, UI: true},
		Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil },
	})
	require.NoError(t, err)
	infos := assistantInfos([]*registry.Capability{c})
	require.Len(t, infos, 1)
	assert.Equal(t, "crm.customer.query", infos[0].ID)
	assert.Equal(t, contract.KindQuery, infos[0].Kind)
	assert.JSONEq(t, string(c.InputDoc), string(infos[0].Input))
}

const extTestDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: crm, title: 客户关系管理}
spec: {timezone: Asia/Shanghai}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
      secret: {type: string, title: 备注}
      parent: {type: string, format: uuid, title: 上级, x-zeokeel-ref: {object: customer}}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: all_customers, title: 全部客户}
spec: {object: customer, type: table}
---
apiVersion: paas.example.com/v1
kind: Prompt
metadata: {name: weekly, title: 周报, description: 汇总本周}
spec:
  arguments:
    - {name: week, description: 起始日期, required: true}
    - {name: owner}
  messages:
    - {role: user, text: "从 {{week}} 开始"}
`

func extTestApp(t *testing.T) *dsl.App {
	t.Helper()
	src, _, ds := dsl.AssignIDs([]byte(extTestDSL))
	require.False(t, ds.HasErrors(), ds.Error())
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
	require.True(t, r.OK(), r.Diagnostics.Error())
	return r.App
}

func TestPromptSpecsFromDSL(t *testing.T) {
	ps := promptSpecs(extTestApp(t))
	require.Len(t, ps, 1)
	assert.Equal(t, mcpserver.PromptSpec{Name: "weekly", Title: "周报", Description: "汇总本周",
		Arguments: []mcpserver.PromptArgument{{Name: "week", Description: "起始日期", Required: true}, {Name: "owner"}},
		Messages:  []mcpserver.PromptMessage{{Role: "user", Text: "从 {{week}} 开始"}}}, ps[0])
	assert.Empty(t, promptSpecs(nil))
}

func TestObjectSpecsOnlyReadable(t *testing.T) {
	m := &model.App{Objects: []*model.Object{
		{Name: "customer", Title: "客户", Description: "d", RecordOutput: json.RawMessage(`{"type":"object"}`)},
		{Name: "secret", Title: "机密"},
	}}
	got := objectSpecs(m, func(o string) bool { return o == "customer" })
	require.Len(t, got, 1)
	assert.Equal(t, mcpserver.ObjectSpec{Name: "customer", Title: "客户", Description: "d", Schema: json.RawMessage(`{"type":"object"}`)}, got[0])
	// 没有 RecordOutput 时用宽松 Schema。
	got = objectSpecs(m, func(o string) bool { return o == "secret" })
	assert.JSONEq(t, `{"type":"object"}`, string(got[0].Schema))
}

func TestViewObjectFromSnapshot(t *testing.T) {
	a := extTestApp(t)
	o := a.Object("customer")
	vo := viewObject(a, "customer", true, func(f string) bool { return f != "secret" })
	require.NotNil(t, vo)
	assert.Equal(t, o.Metadata.ID, vo.ID)
	assert.Equal(t, "customer", vo.Name)
	assert.True(t, vo.Readable)
	assert.Equal(t, map[string]string{"all_customers": a.Views[0].Metadata.ID}, vo.Views)
	ids := map[string]string{}
	for _, p := range o.Spec.Schema.Properties {
		ids[p.Name] = p.Schema.XID
	}
	assert.Equal(t, map[string]bool{ids["name"]: true, ids["parent"]: true}, vo.Fields, "不可读字段不在 Fields 中")
	assert.Equal(t, map[string]bool{ids["parent"]: true}, vo.Refs)

	// 按稳定 ID 查找；不存在时返回 nil。
	require.NotNil(t, viewObject(a, o.Metadata.ID, true, func(string) bool { return true }))
	assert.Nil(t, viewObject(a, "nope", true, func(string) bool { return true }))
	assert.Nil(t, viewObject(nil, "customer", true, func(string) bool { return true }))
}

func TestAdoptSpec(t *testing.T) {
	var got adopt.Request
	spec := adoptSpec("crm", dsl.ExampleAPIGroup, func(_ context.Context, app string, req adopt.Request) (*adopt.Report, error) {
		got = req
		return &adopt.Report{Objects: []*adopt.Result{{Table: "customer_master", Name: "customer", YAML: []byte("kind: Object\n"),
			Skipped: []adopt.Skipped{{Name: "blob", Reason: "bytea"}}, Warnings: []string{"w"}}},
			Skipped: []adopt.Skipped{{Name: "logs", Reason: "没有主键"}}}, nil
	}, func(context.Context, *contract.Principal, json.RawMessage) error { return nil })
	assert.Equal(t, "crm.dsl.adopt", spec.ID)
	assert.Equal(t, contract.KindQuery, spec.Kind)
	_, err := registry.Build(spec)
	require.NoError(t, err)
	registrytest.CheckExamples(t, spec)

	res, err := spec.Handler(context.Background(), &contract.Call{CapabilityID: spec.ID, Principal: &contract.Principal{},
		Args: json.RawMessage(`{"connection":"local","schema":"erp","tables":["customer_master"],"names":{"customer_master":"customer"}}`)})
	require.NoError(t, err)
	assert.Equal(t, adopt.Request{APIGroup: dsl.ExampleAPIGroup, Connection: "local", Schema: "erp", Tables: []string{"customer_master"},
		Names: map[string]string{"customer_master": "customer"}}, got)
	b, _ := json.Marshal(res.Value)
	assert.JSONEq(t, `{"objects":[{"table":"customer_master","name":"customer","yaml":"kind: Object\n","skipped":[{"column":"blob","reason":"bytea"}],"warnings":["w"]}],
		"skipped":[{"table":"logs","reason":"没有主键"}]}`, string(b))
}

func TestLazyCipherLoadsMissingKey(t *testing.T) {
	k := testKeyring(t)
	var loaded []string
	c := lazyCipher{k: k, load: func(_ context.Context, id string) error {
		loaded = append(loaded, id)
		return k.Add(id, make([]byte, 32))
	}}
	ct, err := c.Encrypt("dek_app_crm", []byte("13800000000"))
	require.NoError(t, err)
	assert.Equal(t, []string{"dek_app_crm"}, loaded, "缺少的数据密钥从平台库加载（其他实例刚生成）")
	pt, err := c.Decrypt(ct)
	require.NoError(t, err)
	assert.Equal(t, "13800000000", string(pt))
	assert.Len(t, loaded, 1)

	// 加载失败时返回错误。
	c2 := lazyCipher{k: testKeyring(t), load: func(context.Context, string) error { return errors.New("boom") }}
	_, err = c2.Encrypt("dek_app_x", []byte("1"))
	assert.Error(t, err)
	_, err = c2.Decrypt(ct)
	assert.Error(t, err)
}

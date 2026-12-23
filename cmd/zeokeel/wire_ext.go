package main

// 本文件是 M4/M5 与 P2 功能的适配器（第 3.3 节注入边）：联邦、助手、保存的视图、MCP 资源与提示词、
// 外部对象接入（adopt）、加密字段的数据密钥。只做类型转换与组合，不含业务规则。装配见 wire_ext_setup.go。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/adopt"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// capabilityInfoOf 把注册表能力转换为确认页需要的信息（含一次性密钥字段，第 10.6.3 节）。
func capabilityInfoOf(cp *registry.Capability) platform.CapabilityInfo {
	return platform.CapabilityInfo{Title: cp.Title, App: cp.App, Input: cp.InputDoc, SecretOutput: cp.SecretOutput}
}

// ---- federation.Cipher ← crypto.Keyring（dek_platform_secrets，第 4.4 节）----

type fedCipher struct{ k *crypto.Keyring }

func (c fedCipher) Encrypt(plaintext []byte) (string, error) {
	return c.k.Encrypt(dekPlatformSecrets, plaintext)
}
func (c fedCipher) Decrypt(ciphertext string) ([]byte, error) { return c.k.Decrypt(ciphertext) }

// ---- assistant.SettingsSource ← platform.setting（第 14.2 节）----

// assistantSettingsFrom 从全部平台设置中取出 assistant.* 并解密 api_key。未设置的键为零值。
func assistantSettingsFrom(all map[string]json.RawMessage, decrypt func(string) ([]byte, error)) (assistant.Settings, error) {
	var s assistant.Settings
	str := func(key string, dst *string) error {
		raw, ok := all[key]
		if !ok {
			return nil
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return fmt.Errorf("设置 %s 必须是字符串: %w", key, err)
		}
		return nil
	}
	var enc string
	for k, dst := range map[string]*string{"assistant.provider": &s.Provider, "assistant.base_url": &s.BaseURL,
		"assistant.model": &s.Model, "assistant.api_key": &enc} {
		if err := str(k, dst); err != nil {
			return assistant.Settings{}, err
		}
	}
	if raw, ok := all["assistant.max_tokens_per_day"]; ok {
		if err := json.Unmarshal(raw, &s.MaxTokensPerDay); err != nil {
			return assistant.Settings{}, fmt.Errorf("设置 assistant.max_tokens_per_day 必须是整数: %w", err)
		}
	}
	if raw, ok := all["assistant.max_fix_rounds"]; ok {
		var n int
		if err := json.Unmarshal(raw, &n); err != nil {
			return assistant.Settings{}, fmt.Errorf("设置 assistant.max_fix_rounds 必须是整数: %w", err)
		}
		s.MaxFixRounds = &n
	}
	if raw, ok := all["assistant.max_output_tokens"]; ok {
		var n int
		if err := json.Unmarshal(raw, &n); err != nil {
			return assistant.Settings{}, fmt.Errorf("设置 assistant.max_output_tokens 必须是整数: %w", err)
		}
		s.MaxOutputTokens = &n
	}
	if raw, ok := all[platform.SettingAssistantContextWindow]; ok { // 默认模型的上下文长度（ADR-465）
		var n int
		if err := json.Unmarshal(raw, &n); err != nil {
			return assistant.Settings{}, fmt.Errorf("设置 %s 必须是整数: %w", platform.SettingAssistantContextWindow, err)
		}
		s.ContextWindow = &n
	}
	if raw, ok := all[platform.SettingAssistantModelParams]; ok { // 默认模型的模型参数（ADR-520）
		if err := json.Unmarshal(raw, &s.Params); err != nil {
			return assistant.Settings{}, fmt.Errorf("设置 %s 必须是 JSON 对象: %w", platform.SettingAssistantModelParams, err)
		}
	}
	// "支持读图"（ADR-430）：显式设置优先，否则按协议与型号推断。
	if raw, ok := all[platform.SettingAssistantVision]; ok {
		if err := json.Unmarshal(raw, &s.Vision); err != nil {
			return assistant.Settings{}, fmt.Errorf("设置 %s 必须是布尔: %w", platform.SettingAssistantVision, err)
		}
	} else if s.Provider != "" {
		s.Vision = platform.InferAIModelVision(s.Provider, s.Model)
	}
	if enc != "" {
		pt, err := decrypt(enc)
		if err != nil {
			return assistant.Settings{}, fmt.Errorf("解密 assistant.api_key: %w", err)
		}
		s.APIKey = string(pt)
	}
	return s, nil
}

// assistantInfos 把 registry.ListFor 的结果转换为助手的能力描述。
func assistantInfos(cs []*registry.Capability) []assistant.CapabilityInfo {
	out := make([]assistant.CapabilityInfo, 0, len(cs))
	for _, c := range cs {
		out = append(out, assistant.CapabilityInfo{ID: c.ID, Title: c.Title, Description: c.Description, Kind: c.Kind, Input: c.InputDoc,
			Output: c.OutputDoc, Examples: c.Examples, Risk: c.Risk, Confirm: c.Confirm, Idempotent: c.Idempotent, Source: c.Source})
	}
	return out
}

// assistantCatalog 实现 assistant.Catalog。
type assistantCatalog struct{ reg func() *registry.Registry }

func (c assistantCatalog) ListFor(ctx context.Context, p *contract.Principal, app string) ([]assistant.CapabilityInfo, error) {
	r := c.reg()
	if r == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "注册表尚未就绪")
	}
	cs, err := r.ListFor(ctx, p, app)
	if err != nil {
		return nil, err
	}
	return assistantInfos(cs), nil
}

// lateInvoker 在调用时取注册表（助手、联邦、流程引擎先于注册表创建）。
type lateInvoker struct{ reg func() *registry.Registry }

func (l lateInvoker) Invoke(ctx context.Context, p *contract.Principal, capabilityID string, args json.RawMessage) (*contract.Result, error) {
	r := l.reg()
	if r == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "注册表尚未就绪")
	}
	return r.Invoke(ctx, p, capabilityID, args)
}

// ---- mcpserver.EndpointView.Prompts / Objects ← DSL 与数据模型 ----

// promptSpecs 把 DSL 的 Prompt（第 5.13 节）映射为 MCP 提示词。
func promptSpecs(a *dsl.App) []mcpserver.PromptSpec {
	if a == nil {
		return nil
	}
	var out []mcpserver.PromptSpec
	for _, p := range a.Prompts {
		ps := mcpserver.PromptSpec{Name: p.Metadata.Name, Title: p.Metadata.Title, Description: p.Metadata.Description}
		for _, arg := range p.Spec.Arguments {
			ps.Arguments = append(ps.Arguments, mcpserver.PromptArgument{Name: arg.Name, Description: arg.Description,
				Required: arg.Required != nil && *arg.Required})
		}
		for _, m := range p.Spec.Messages {
			ps.Messages = append(ps.Messages, mcpserver.PromptMessage{Role: m.Role, Text: m.Text})
		}
		out = append(out, ps)
	}
	return out
}

// objectSpecs 返回用户可读对象的 Schema 资源（第 10.9.2 节），内容为记录的 outputSchema。
func objectSpecs(m *model.App, readable func(object string) bool) []mcpserver.ObjectSpec {
	if m == nil {
		return nil
	}
	var out []mcpserver.ObjectSpec
	for _, o := range m.Objects {
		if !readable(o.Name) {
			continue
		}
		s := o.RecordOutput
		if len(s) == 0 {
			s = json.RawMessage(`{"type":"object"}`)
		}
		out = append(out, mcpserver.ObjectSpec{Name: o.Name, Title: o.Title, Description: o.Description, Schema: s})
	}
	return out
}

// ---- platform.ViewCatalog ← 快照 + authz 字段读规则 ----

// viewObject 按 api_name 或稳定 ID 查找对象；fieldReadable 按字段 api_name 判定当前用户可读。
func viewObject(a *dsl.App, ref string, readable bool, fieldReadable func(name string) bool) *platform.ViewObject {
	if a == nil {
		return nil
	}
	var o *dsl.Object
	for _, x := range a.Objects {
		if x.Metadata.Name == ref || x.Metadata.ID == ref {
			o = x
			break
		}
	}
	if o == nil {
		return nil
	}
	vo := &platform.ViewObject{ID: o.Metadata.ID, Name: o.Metadata.Name, Readable: readable,
		Views: map[string]string{}, Fields: map[string]bool{}, Refs: map[string]bool{}}
	for _, v := range a.Views {
		if v.Spec.Object == o.Metadata.Name {
			vo.Views[v.Metadata.Name] = v.Metadata.ID
		}
	}
	if s := o.Spec.Schema; s != nil {
		for _, p := range s.Properties {
			if p.Schema == nil || p.Schema.XID == "" || !fieldReadable(p.Name) {
				continue
			}
			vo.Fields[p.Schema.XID] = true
			if p.Schema.XRef != nil {
				vo.Refs[p.Schema.XID] = true
			}
		}
	}
	return vo
}

// ---- <app>.dsl.adopt（第 10.4.2 节、第 10.9.6 节）----

type adoptFunc func(ctx context.Context, app string, req adopt.Request) (*adopt.Report, error)

type adoptSkipped struct {
	Column string `json:"column"`
	Reason string `json:"reason"`
}

type adoptObject struct {
	Table    string         `json:"table"`
	Name     string         `json:"name"`
	YAML     string         `json:"yaml"`
	Skipped  []adoptSkipped `json:"skipped"`
	Warnings []string       `json:"warnings"`
}

type adoptTableSkipped struct {
	Table  string `json:"table"`
	Reason string `json:"reason"`
}

type adoptOutput struct {
	Objects []adoptObject       `json:"objects"`
	Skipped []adoptTableSkipped `json:"skipped"`
}

func adoptOutputOf(r *adopt.Report) adoptOutput {
	out := adoptOutput{Objects: []adoptObject{}, Skipped: []adoptTableSkipped{}}
	for _, o := range r.Objects {
		ao := adoptObject{Table: o.Table, Name: o.Name, YAML: string(o.YAML), Skipped: []adoptSkipped{}, Warnings: o.Warnings}
		if ao.Warnings == nil {
			ao.Warnings = []string{}
		}
		for _, s := range o.Skipped {
			ao.Skipped = append(ao.Skipped, adoptSkipped{Column: s.Name, Reason: s.Reason})
		}
		out.Objects = append(out.Objects, ao)
	}
	for _, s := range r.Skipped {
		out.Skipped = append(out.Skipped, adoptTableSkipped{Table: s.Name, Reason: s.Reason})
	}
	return out
}

// adoptSpec 返回 <app>.dsl.adopt：读取已有表的结构并生成外部对象草稿（只生成文本，不保存；需要应用管理员）。
func adoptSpec(app, apiGroup string, run adoptFunc, authorize func(context.Context, *contract.Principal, json.RawMessage) error) contract.CapabilitySpec {
	name := `{"type":"string","minLength":1,"maxLength":63}`
	in := `{"type":"object","properties":{"connection":{"type":"string","minLength":1,"maxLength":63,"description":"连接名；local 表示平台库本身（本期只支持 local）"},` +
		`"schema":` + name + `,"tables":{"type":"array","items":` + name + `,"maxItems":200,"uniqueItems":true,"description":"省略时接入 schema 中全部可接入的表"},` +
		`"names":{"type":"object","additionalProperties":{"type":"string","minLength":1,"maxLength":64},"description":"表名 → 对象名"}},` +
		`"required":["connection","schema"],"additionalProperties":false}`
	skipped := func(k string) string {
		return `{"type":"array","items":{"type":"object","properties":{"` + k + `":{"type":"string"},"reason":{"type":"string"}},"required":["` + k + `","reason"]}}`
	}
	out := `{"type":"object","properties":{"objects":{"type":"array","items":{"type":"object","properties":{"table":{"type":"string"},"name":{"type":"string"},` +
		`"yaml":{"type":"string"},"skipped":` + skipped("column") + `,"warnings":{"type":"array","items":{"type":"string"}}},` +
		`"required":["table","name","yaml","skipped","warnings"]}},"skipped":` + skipped("table") + `},"required":["objects","skipped"]}`
	return contract.CapabilitySpec{
		ID: app + ".dsl.adopt", Scope: contract.ScopeApp, App: app, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: "接入已有数据表",
		Description: "读取平台库中由 DBA 维护的业务表结构，为每张表生成只读外部对象的 DSL 草稿（YAML）。只生成文本，不保存；" +
			"审阅并补充标题、描述后用 dsl.draft.save 保存再发布。没有单列主键或类型不支持的表、列会跳过并说明原因。",
		Input: json.RawMessage(in), Output: json.RawMessage(out),
		Examples: []contract.Example{{Title: "接入 erp schema 中的客户表",
			Input: json.RawMessage(`{"connection":"local","schema":"erp","tables":["customer_master"],"names":{"customer_master":"customer"}}`)}},
		Annotations: contract.Annotations{ReadOnly: true, Idempotent: true},
		Risk:        contract.RiskLow, Confirm: contract.ConfirmNone, Authorize: authorize,
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var a struct {
				Connection string            `json:"connection"`
				Schema     string            `json:"schema"`
				Tables     []string          `json:"tables"`
				Names      map[string]string `json:"names"`
			}
			if err := json.Unmarshal(c.Args, &a); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "参数格式错误: %v", err)
			}
			rep, err := run(ctx, app, adopt.Request{APIGroup: apiGroup, Connection: a.Connection, Schema: a.Schema, Tables: a.Tables, Names: a.Names})
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: adoptOutputOf(rep)}, nil
		},
	}
}

// ---- sensitive.Cipher：缺少的数据密钥从平台库加载 ----

// lazyCipher 包装 Keyring：其他实例刚生成的 dek_app_<key> 本实例尚未加载时，从 platform.data_key 加载后重试。
type lazyCipher struct {
	k    *crypto.Keyring
	load func(ctx context.Context, id string) error
}

func (c lazyCipher) Encrypt(dekID string, plaintext []byte) (string, error) {
	s, err := c.k.Encrypt(dekID, plaintext)
	if err == nil {
		return s, nil
	}
	if lerr := c.load(context.Background(), dekID); lerr != nil {
		return "", fmt.Errorf("%w（加载数据密钥 %s: %v）", err, dekID, lerr)
	}
	return c.k.Encrypt(dekID, plaintext)
}

func (c lazyCipher) Decrypt(s string) ([]byte, error) {
	pt, err := c.k.Decrypt(s)
	if err == nil {
		return pt, nil
	}
	// 密文格式 v1:<dek_id>:<nonce>:<ciphertext>（第 4.4 节）。
	parts := strings.SplitN(s, ":", 3)
	if len(parts) < 3 {
		return nil, err
	}
	if lerr := c.load(context.Background(), parts[1]); lerr != nil {
		return nil, fmt.Errorf("%w（加载数据密钥 %s: %v）", err, parts[1], lerr)
	}
	return c.k.Decrypt(s)
}

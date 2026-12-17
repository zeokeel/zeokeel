package federation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 限制（规格第 10.4.3、10.14.2 节）。
const (
	maxDescRunes       = 1024
	maxInputSchemaSize = 8 * 1024
	idemKey            = "idempotency_key"
)

// Hints 是外部 MCP 工具注解（不可信，只用于推断 Kind 与 Risk 的下限）。
type Hints struct {
	ReadOnly    *bool `json:"readOnlyHint,omitempty"`
	Destructive *bool `json:"destructiveHint,omitempty"`
	Idempotent  *bool `json:"idempotentHint,omitempty"`
	OpenWorld   *bool `json:"openWorldHint,omitempty"`
}

// HTTPParam 是 OpenAPI 操作的参数（只支持 path、query）。
type HTTPParam struct {
	Name     string `json:"name"`
	In       string `json:"in"`
	Required bool   `json:"required,omitempty"`
}

// HTTPBinding 描述 OpenAPI 操作如何发出 HTTP 请求。
type HTTPBinding struct {
	Method string      `json:"method"` // 大写
	Path   string      `json:"path"`   // 路径模板，如 /issues/{id}
	Params []HTTPParam `json:"params,omitempty"`
	Body   bool        `json:"body,omitempty"`
	// Base 是文档给出的调用基地址（servers[0].url 解析后）；服务登记了 baseUrl 时以登记值为准。
	Base         string `json:"base,omitempty"`
	BodyRequired bool   `json:"bodyRequired,omitempty"`
}

// ToolDef 是规范化后的外部工具定义（规格第 10.14.2 节）。批准后锁定，变化需要重新批准。
type ToolDef struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations *Hints          `json:"annotations,omitempty"`
	HTTP        *HTTPBinding    `json:"http,omitempty"`
}

// canonicalJSON 重新编码 JSON（对象键排序），用于稳定哈希；无法解析时原样返回。
func canonicalJSON(raw json.RawMessage) json.RawMessage {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return b
}

// normalizeDef 截短描述并规范化 Schema 编码。
func normalizeDef(d ToolDef) ToolDef {
	if r := []rune(d.Description); len(r) > maxDescRunes {
		d.Description = string(r[:maxDescRunes])
	}
	if len(d.InputSchema) == 0 {
		d.InputSchema = json.RawMessage(`{"type":"object"}`)
	}
	d.InputSchema = canonicalJSON(d.InputSchema)
	return d
}

// Hash 返回定义的 SHA-256（规范化 JSON）。
func (d ToolDef) Hash() string {
	d.InputSchema = canonicalJSON(d.InputSchema)
	b, _ := json.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Kind 推断能力类别（规格第 10.14.3 节）。
func (d ToolDef) Kind() contract.Kind {
	if d.HTTP != nil {
		if d.HTTP.Method == "GET" {
			return contract.KindQuery
		}
		return contract.KindMutation
	}
	if d.Annotations != nil && d.Annotations.ReadOnly != nil && *d.Annotations.ReadOnly {
		return contract.KindQuery
	}
	return contract.KindMutation
}

// Risk 推断风险等级，不低于 medium（规格第 10.14.3 节）。
func (d ToolDef) Risk() contract.Risk {
	if d.Kind() == contract.KindQuery {
		return contract.RiskMedium
	}
	if d.HTTP != nil {
		switch d.HTTP.Method {
		case "PUT", "PATCH", "DELETE":
			return contract.RiskHigh
		}
		return contract.RiskMedium
	}
	if d.Annotations == nil || d.Annotations.Destructive == nil || *d.Annotations.Destructive {
		return contract.RiskHigh
	}
	return contract.RiskMedium
}

// hasRemoteRef 报告 Schema 中是否有不以 # 开头的 $ref。
func hasRemoteRef(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if k == "$ref" || k == "$dynamicRef" {
				if s, ok := x.(string); !ok || !strings.HasPrefix(s, "#") {
					return true
				}
			}
			if hasRemoteRef(x) {
				return true
			}
		}
	case []any:
		for _, x := range t {
			if hasRemoteRef(x) {
				return true
			}
		}
	}
	return false
}

// unsupportedReason 返回定义不可批准的原因；可批准时为空（规格第 10.14.2 节）。
func unsupportedReason(d ToolDef) string {
	var top map[string]any
	if err := json.Unmarshal(d.InputSchema, &top); err != nil {
		return "inputSchema 不是合法的 JSON 对象"
	}
	if top["type"] != "object" {
		return "inputSchema 顶层必须是 type: object"
	}
	if props, ok := top["properties"].(map[string]any); ok {
		if _, dup := props[idemKey]; dup {
			return "inputSchema 已声明保留属性 idempotency_key"
		}
	}
	if hasRemoteRef(top) {
		return "inputSchema 含非本文档内的 $ref"
	}
	if err := compileSchema(d.InputSchema); err != nil {
		return "inputSchema 无法按 JSON Schema 2020-12 编译"
	}
	if n := len(inputSchemaFor(d, contract.KindMutation)); n > maxInputSchemaSize {
		return fmt.Sprintf("inputSchema 超过 8 KB（%d 字节）", n)
	}
	return ""
}

func compileSchema(raw json.RawMessage) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	const url = "urn:zeokeel:federation:input"
	if err := c.AddResource(url, doc); err != nil {
		return err
	}
	_, err = c.Compile(url)
	return err
}

// inputSchemaFor 返回能力的 inputSchema：mutation 另加可选的 idempotency_key（规格第 10.4.3 节）。
func inputSchemaFor(d ToolDef, kind contract.Kind) json.RawMessage {
	if kind == contract.KindQuery {
		return d.InputSchema
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(d.InputSchema, &top); err != nil {
		return d.InputSchema
	}
	props := map[string]json.RawMessage{}
	if raw, ok := top["properties"]; ok {
		if err := json.Unmarshal(raw, &props); err != nil {
			return d.InputSchema
		}
	}
	props[idemKey] = json.RawMessage(`{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}`)
	b, _ := json.Marshal(props)
	top["properties"] = b
	out, _ := json.Marshal(top)
	return out
}

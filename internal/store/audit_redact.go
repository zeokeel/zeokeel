package store

import (
	"encoding/json"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// sensitiveKeys 是审计中替换为 "***" 的参数名（第 10.8 节：密码、密钥、令牌、授权码等）。
//
// 历史上 platform 与 federation 各自维护一份清单，且互有缺项（platform 缺 access_token /
// refresh_token / code / authorization / clientsecret，federation 缺 new_password / newpassword /
// totp_secret），同一份参数在两个模块的审计记录里可能一处脱敏、一处明文。现统一取两处并集维护于此。
// bounded: 只读常量表，初始化后不再写入。
var sensitiveKeys = map[string]struct{}{
	"password":      {},
	"new_password":  {},
	"newpassword":   {},
	"secret":        {},
	"client_secret": {},
	"clientsecret":  {},
	"api_key":       {},
	"apikey":        {},
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"totp_secret":   {},
	"code":          {},
	"authorization": {},
}

// IsSensitiveKey 报告参数名（忽略大小写）是否属于审计脱敏字段。
func IsSensitiveKey(k string) bool {
	_, ok := sensitiveKeys[strings.ToLower(k)]
	return ok
}

// RedactJSON 把 JSON 参数中敏感键的值替换为 "***"（递归，第 10.8 节）。
// 空输入返回 {}；非法 JSON 返回 "***"（不把原始内容写进审计）。
func RedactJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return json.RawMessage(`"***"`)
	}
	b, _ := json.Marshal(redactValue(v))
	return b
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if IsSensitiveKey(k) {
				t[k] = "***"
			} else {
				t[k] = redactValue(x)
			}
		}
	case []any:
		for i, x := range t {
			t[i] = redactValue(x)
		}
	}
	return v
}

// AuditArgs 返回写入审计的参数：Call.SecretInput 列出的一次性输入（第 10.1.1 节）与敏感键的值替换为 "***"。
func AuditArgs(c *contract.Call) json.RawMessage {
	raw := RedactJSON(c.Args)
	if len(c.SecretInput) == 0 {
		return raw
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	for _, f := range c.SecretInput {
		if _, ok := m[f]; ok {
			m[f] = json.RawMessage(`"***"`)
		}
	}
	b, _ := json.Marshal(m)
	return b
}

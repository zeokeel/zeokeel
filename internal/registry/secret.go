package registry

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// SecretMask 替换重放结果中的一次性密钥字段（第 10.7 节）。
const SecretMask = "***"

// SecretReplayText 是含一次性密钥的能力被重放时的提示。
const SecretReplayText = "这是重复请求；密钥只返回一次，重放结果中已隐藏。如需新的密钥，请重新生成（不带原 idempotency_key 再次调用）"

// RedactSecrets 返回 v 的 JSON 对象形式，其中 fields 列出且存在的顶层字段替换为 SecretMask。
// v 不是 JSON 对象时原样返回。
func RedactSecrets(v any, fields []string) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m == nil {
		return v
	}
	for _, f := range fields {
		if _, ok := m[f]; ok {
			m[f] = SecretMask
		}
	}
	return m
}

// redactReplay 对重放结果隐藏 SecretOutput 字段并附加提示（第 10.7 节）；首次结果原样返回。
func redactReplay(c *Capability, res *contract.Result) *contract.Result {
	if res == nil || !res.Replayed || len(c.SecretOutput) == 0 {
		return res
	}
	cp := *res
	cp.Value = RedactSecrets(res.Value, c.SecretOutput)
	cp.Text = SecretReplayText
	meta := make(map[string]any, len(res.Meta)+1)
	for k, v := range res.Meta {
		meta[k] = v
	}
	meta["secretOmitted"] = append([]string(nil), c.SecretOutput...)
	cp.Meta = meta
	return &cp
}

// SealedPrefix 标记待确认记录中加密保存的一次性输入（SecretInput，第 10.1.1 节）：值为 SealedPrefix + Seal(参数值的 JSON)。
var SealedPrefix = contract.SealedArgPrefix

// Sealer 加密、解密待确认记录中的一次性输入（由 cmd/zeokeel 以 crypto.Keyring + dek_platform_secrets 实现）。
type Sealer interface {
	Seal(plaintext string) (string, error)
	Open(ciphertext string) (string, error)
}

// sealArgs 把冻结参数中 fields 列出的顶层参数替换为密文。
func sealArgs(s Sealer, frozen json.RawMessage, fields []string) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(frozen, &m); err != nil {
		return nil, fmt.Errorf("解析冻结参数: %w", err)
	}
	for _, f := range fields {
		v, ok := m[f]
		if !ok {
			continue
		}
		ct, err := s.Seal(string(v))
		if err != nil {
			return nil, fmt.Errorf("加密参数 %s: %w", f, err)
		}
		b, _ := json.Marshal(SealedPrefix + ct)
		m[f] = b
	}
	return json.Marshal(m)
}

// openArgs 解密冻结参数中由 sealArgs 加密的参数（确认执行时）。
func openArgs(s Sealer, raw json.RawMessage, fields []string) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return raw, nil // 交给第 ④ 步报告参数错误
	}
	changed := false
	for _, f := range fields {
		var str string
		if json.Unmarshal(m[f], &str) != nil || !strings.HasPrefix(str, SealedPrefix) {
			continue
		}
		if s == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "密钥解密不可用")
		}
		pt, err := s.Open(strings.TrimPrefix(str, SealedPrefix))
		if err != nil {
			return nil, fmt.Errorf("解密参数 %s: %w", f, err)
		}
		m[f] = json.RawMessage(pt)
		changed = true
	}
	if !changed {
		return raw, nil
	}
	return json.Marshal(m)
}

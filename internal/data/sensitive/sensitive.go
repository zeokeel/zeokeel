// Package sensitive 实现敏感字段的加密与盲索引（规格第 5.5.10 节，P2 / M5）。
//
// 只提供纯函数：写入管道用 Seal 得到密文列与盲索引列的值，读取解码用 Open 解密，
// 查询编译器用 Predicate 把等值过滤改写为对盲索引列的比较。加解密与 HMAC 经调用方定义的接口
// Cipher（crypto.Keyring 满足）与 MAC（crypto.Signer 满足）完成，由 cmd/zeokeel 注入。
package sensitive

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// PurposeBlindIndex 是盲索引的签名用途标签（第 4.4 节）。
const PurposeBlindIndex = crypto.PurposeSensitiveBlindIndex

// DataKeyPurpose 是应用 DEK 在 platform.data_key.purpose 中的值（第 4.4 节）。
const DataKeyPurpose = "app_fields"

// MaxInItems 是 in / nin 的值个数上限（与第 7.2.1 节一致）。
const MaxInItems = 500

// Cipher 按第 4.4 节密文格式加解密（crypto.Keyring 满足）。
type Cipher interface {
	Encrypt(dekID string, plaintext []byte) (string, error)
	Decrypt(s string) ([]byte, error)
}

// MAC 以平台签名密钥计算带用途前缀的 HMAC-SHA256（crypto.Signer 满足）。
type MAC interface {
	Sign(purpose crypto.Purpose, msg []byte) []byte
}

// DataKeyID 返回应用 DEK 的 ID：dek_app_<key>。
func DataKeyID(appKey string) string { return "dek_app_" + appKey }

// encryptable 是允许 x-zeokeel-encrypted 的逻辑类型（第 5.5.10 节）。
// bounded: 只读常量表，初始化后不再写入。
var encryptable = map[string]bool{"text": true, "longtext": true, "email": true, "phone": true, "url": true}

// TypeAllowed 报告逻辑类型 t（x-zeokeel-type）是否允许加密。
func TypeAllowed(t string) bool { return encryptable[t] }

var stableIDRe = regexp.MustCompile(`^[a-z]+_([0-9A-Za-z]{10,})$`)

// shortCode 返回稳定 ID 的短码：ULID 部分的后 10 位小写（第 00 章）。
func shortCode(id string) (string, error) {
	m := stableIDRe.FindStringSubmatch(id)
	if m == nil {
		return "", fmt.Errorf("稳定 ID %q 格式不正确", id)
	}
	u := m[1]
	return strings.ToLower(u[len(u)-10:]), nil
}

// BlindIndexColumn 返回字段的盲索引列名 _bidx_<字段短码>（第 6.4 节）。
func BlindIndexColumn(fieldID string) (string, error) {
	sc, err := shortCode(fieldID)
	if err != nil {
		return "", err
	}
	return "_bidx_" + sc, nil
}

// BlindIndexIndexName 返回盲索引列上的索引名 bx_<对象短码>_<字段短码>（第 6.4 节）。
func BlindIndexIndexName(objectID, fieldID string) (string, error) {
	o, err := shortCode(objectID)
	if err != nil {
		return "", err
	}
	f, err := shortCode(fieldID)
	if err != nil {
		return "", err
	}
	return "bx_" + o + "_" + f, nil
}

// Codec 是一个应用的加密字段编解码器。并发安全（只读状态）。
type Codec struct {
	dekID string
	c     Cipher
	m     MAC
}

// NewCodec 为应用 appKey 构造编解码器；加密使用应用 DEK dek_app_<key>。
func NewCodec(appKey string, c Cipher, m MAC) (*Codec, error) {
	if err := store.ValidateAppKey(appKey); err != nil {
		return nil, err
	}
	if c == nil || m == nil {
		return nil, fmt.Errorf("敏感字段编解码器缺少 Cipher 或 MAC")
	}
	return &Codec{dekID: DataKeyID(appKey), c: c, m: m}, nil
}

// DataKeyID 返回该应用的 DEK ID。
func (c *Codec) DataKeyID() string { return c.dekID }

// BlindIndex 返回 HMAC-SHA256(平台签名密钥, "sensitive_bidx:" ‖ fieldID ‖ ":" ‖ value)。
// value 必须是写入管道第 4 步规范化之后的值。
func (c *Codec) BlindIndex(fieldID, value string) []byte {
	return c.m.Sign(PurposeBlindIndex, []byte(fieldID+":"+value))
}

// Reindex 解密密文并重算盲索引（从回收站恢复加密字段后的回填，第 5.5.10 节）。
func (c *Codec) Reindex(fieldID, ciphertext string) ([]byte, error) {
	v, err := c.Open(ciphertext)
	if err != nil {
		return nil, err
	}
	s, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("解密结果不是字符串：%T", v)
	}
	return c.BlindIndex(fieldID, s), nil
}

// Seal 加密字段值 v（JSON 表示，必须是字符串或 nil），返回密文列与盲索引列的值。
// v 为 nil 时两者都为 nil（SQL NULL）；否则密文为 string，盲索引为 []byte。
func (c *Codec) Seal(fieldID string, v any) (ciphertext, blindIndex any, err error) {
	if fieldID == "" {
		return nil, nil, fmt.Errorf("加密字段缺少稳定 ID")
	}
	if v == nil {
		return nil, nil, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, nil, fmt.Errorf("加密字段 %s 的值必须是字符串，得到 %T", fieldID, v)
	}
	ct, err := c.c.Encrypt(c.dekID, []byte(s))
	if err != nil {
		return nil, nil, fmt.Errorf("加密字段 %s: %w", fieldID, err)
	}
	return ct, c.BlindIndex(fieldID, s), nil
}

// Open 解密密文列的值（nil 返回 nil）。只接受本应用 DEK 的密文。
func (c *Codec) Open(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("密文必须是字符串，得到 %T", v)
	}
	if !strings.HasPrefix(s, "v1:"+c.dekID+":") {
		return nil, fmt.Errorf("密文不是由本应用的数据密钥 %s 加密的", c.dekID)
	}
	pt, err := c.c.Decrypt(s)
	if err != nil {
		return nil, fmt.Errorf("解密字段值: %w", err)
	}
	return string(pt), nil
}

// bounded: 只读常量表，初始化后不再写入。
var allowedOps = map[string]bool{"eq": true, "ne": true, "in": true, "nin": true, "is_null": true}

// FilterOpAllowed 报告加密字段是否支持过滤操作符 op（第 5.5.10 节）。
func FilterOpAllowed(op string) bool { return allowedOps[op] }

func invalid(format string, a ...any) error {
	return contract.Errorf(contract.CodeInvalidInput, format, a...)
}

// Predicate 把对加密字段的过滤条件改写为 SQL 谓词（第 5.5.10 节）。
// column 与 bidxColumn 是已引用的列表达式（如 t."phone"、t."_bidx_t9q2w7e4r6"）；
// param 由查询编译器提供，登记一个绑定参数并返回占位符（如 $3）。
// v 是 JSON 解码后的过滤值；字符串值必须已按字段类型规范化（与写入管道第 4 步一致）。
// 不支持的操作符或值返回 invalid_input。
func (c *Codec) Predicate(fieldID, column, bidxColumn, op string, v any, param func(any) string) (string, error) {
	if !FilterOpAllowed(op) {
		return "", invalid("加密字段只支持等值过滤（eq、ne、in、nin、is_null），不支持 %s", op)
	}
	switch op {
	case "is_null":
		b, ok := v.(bool)
		if !ok {
			return "", invalid("is_null 的值必须是 true 或 false")
		}
		if b {
			return column + " IS NULL", nil
		}
		return column + " IS NOT NULL", nil
	case "eq", "ne":
		s, ok := v.(string)
		if !ok {
			return "", invalid("加密字段的过滤值必须是字符串")
		}
		p := param(c.BlindIndex(fieldID, s)) + "::bytea"
		if op == "eq" {
			return bidxColumn + " = " + p, nil
		}
		return bidxColumn + " IS DISTINCT FROM " + p, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return "", invalid("%s 的值必须是数组", op)
	}
	if len(arr) > MaxInItems {
		return "", invalid("%s 的值最多 %d 项", op, MaxInItems)
	}
	idx := make([][]byte, len(arr))
	for i, e := range arr {
		s, ok := e.(string)
		if !ok {
			return "", invalid("加密字段的过滤值必须是字符串")
		}
		idx[i] = c.BlindIndex(fieldID, s)
	}
	p := param(idx) + "::bytea[]"
	if op == "in" {
		return bidxColumn + " = ANY(" + p + ")", nil
	}
	return "(" + bidxColumn + " IS NULL OR " + bidxColumn + " <> ALL(" + p + "))", nil
}

package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
)

// 平台签名密钥（规格第 4.4 节）。
const (
	PlatformHMACKeyID   = "dek_platform_hmac"
	PlatformHMACPurpose = "platform_hmac"
)

// Purpose 是签名用途标签；签名输入以 "<用途>:" 开头，一种用途的签名不能用于另一种。
type Purpose string

// 规格第 4.4 节列出的用途。
const (
	PurposeCursor       Purpose = "cursor"        // 查询游标（第 7.2.2 节）
	PurposeFile         Purpose = "file"          // 上传下载令牌（第 13.1.3 节）
	PurposeRequestState Purpose = "request_state" // MRTR requestState（第 10.6.3 节）
	// PurposeSensitiveBlindIndex 是加密字段的盲索引（P2，第 5.5.10 节）；存库，不是令牌。
	PurposeSensitiveBlindIndex Purpose = "sensitive_bidx"
	// PurposeSQLLogin 派生 SQL 工具登录角色 zeokeel_sql_<key> 的密码（P2，第 10.4.5 节）；不存库。
	PurposeSQLLogin Purpose = "sql_login"
)

// Signer 用平台签名密钥计算 HMAC-SHA256。
type Signer struct{ key []byte }

// NewSigner 由 32 字节密钥构造。
func NewSigner(key []byte) (*Signer, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("签名密钥长度必须为 %d 字节", KeySize)
	}
	return &Signer{key: append([]byte(nil), key...)}, nil
}

// PlatformSigner 返回以 dek_platform_hmac 为密钥的 Signer。
func (k *Keyring) PlatformSigner() (*Signer, error) {
	dek, err := k.get(PlatformHMACKeyID)
	if err != nil {
		return nil, err
	}
	return NewSigner(dek)
}

// Sign 返回 HMAC-SHA256(key, purpose ‖ ":" ‖ msg)。
func (s *Signer) Sign(purpose Purpose, msg []byte) []byte {
	h := hmac.New(sha256.New, s.key)
	h.Write([]byte(purpose))
	h.Write([]byte{':'})
	h.Write(msg)
	return h.Sum(nil)
}

// Verify 以常数时间比较签名；用途为空时一律失败。
func (s *Signer) Verify(purpose Purpose, msg, mac []byte) bool {
	if purpose == "" {
		return false
	}
	return hmac.Equal(s.Sign(purpose, msg), mac)
}

package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// 长期访问令牌的前缀（ADR-080）。
const (
	APITokenPersonal = "zkp_" // 个人访问令牌
	APITokenService  = "zks_" // 服务账号密钥
)

// apiTokenID 是令牌中 ID 部分的编码（RFC 4648 base32，无填充，26 个字符）。
var apiTokenID = base32.StdEncoding.WithPadding(base32.NoPadding)

const (
	apiTokenIDLen     = 26
	apiTokenSecretLen = 43 // base64url(32 字节)，无填充
)

// NewAPIToken 生成长期令牌 <前缀><base32(id)>_<base64url(32 字节随机)>，并返回 sha256（十六进制，存库用）。
func NewAPIToken(prefix string, id uuid.UUID) (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("生成随机令牌: %w", err)
	}
	token = prefix + apiTokenID.EncodeToString(id[:]) + "_" + base64.RawURLEncoding.EncodeToString(b)
	return token, HashAPIToken(token), nil
}

// HashAPIToken 返回完整令牌的 SHA-256（十六进制）。
func HashAPIToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// APITokenHashEqual 常量时间比较两个哈希。
func APITokenHashEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// IsAPIToken 按前缀判断是否为平台自签的长期令牌（其余按 JWT 处理）。
func IsAPIToken(s string) bool {
	return strings.HasPrefix(s, APITokenPersonal) || strings.HasPrefix(s, APITokenService)
}

// ParseAPIToken 解析令牌的前缀与 ID；格式不符时 ok 为 false。不校验随机部分（由哈希比较决定）。
func ParseAPIToken(s string) (prefix string, id uuid.UUID, ok bool) {
	switch {
	case strings.HasPrefix(s, APITokenPersonal):
		prefix = APITokenPersonal
	case strings.HasPrefix(s, APITokenService):
		prefix = APITokenService
	default:
		return "", uuid.Nil, false
	}
	rest := s[len(prefix):]
	if len(rest) != apiTokenIDLen+1+apiTokenSecretLen || rest[apiTokenIDLen] != '_' {
		return "", uuid.Nil, false
	}
	raw, err := apiTokenID.DecodeString(rest[:apiTokenIDLen])
	if err != nil || len(raw) != 16 {
		return "", uuid.Nil, false
	}
	if _, err := base64.RawURLEncoding.DecodeString(rest[apiTokenIDLen+1:]); err != nil {
		return "", uuid.Nil, false
	}
	copy(id[:], raw)
	return prefix, id, true
}

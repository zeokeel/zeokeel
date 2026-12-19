package platform

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/crypto"
)

// 工作区文件下载令牌（第 21.11.3 节，ADR-299）：复用第 13.1.3 节的无状态 HMAC 格式与签名用途 file，
// Base64URL(内容).Base64URL(HMAC-SHA256)。内容的 k 只取 ws / wszip，与附件令牌的 upload / download 互不通用。

const (
	workspaceTokenFile = "ws"    // 单个文件
	workspaceTokenZip  = "wszip" // 打包

	// workspaceDownloadTTL 是下载令牌有效期：浏览器 "继续下载" 以同一地址发 Range 请求，60 秒太短。
	workspaceDownloadTTL = 10 * time.Minute
)

// errBadWorkspaceToken 表示令牌无效或已过期（HTTP 401）。
var errBadWorkspaceToken = errors.New("下载地址无效或已过期，请回到页面重新下载")

// workspaceTokenClaims 是令牌内容。
type workspaceTokenClaims struct {
	User  uuid.UUID `json:"u"`
	Kind  string    `json:"k"`
	Path  string    `json:"p,omitempty"`
	Paths []string  `json:"ps,omitempty"`
	Name  string    `json:"n,omitempty"` // 打包文件名
	// Version 是预览侧栏内联查看的历史版本 ID（k = wsview，ADR-347）
	Version string `json:"v,omitempty"`
	// Dir、Size 是分片上传令牌（k = wsup，ADR-477）的目标目录与声明的总字节数；Path 为临时文件
	Dir  string `json:"d,omitempty"`
	Size int64  `json:"b,omitempty"`
	Exp  int64  `json:"exp"`
}

// issueWorkspaceToken 签发令牌，返回令牌与过期时间。
func issueWorkspaceToken(s *crypto.Signer, c workspaceTokenClaims, now time.Time) (string, time.Time) {
	return issueWorkspaceTokenTTL(s, c, now, workspaceDownloadTTL)
}

// issueWorkspaceTokenTTL 按给定有效期签发令牌。
func issueWorkspaceTokenTTL(s *crypto.Signer, c workspaceTokenClaims, now time.Time, ttl time.Duration) (string, time.Time) {
	exp := now.Add(ttl).Truncate(time.Second)
	c.Exp = exp.Unix()
	body, _ := json.Marshal(c)
	b := base64.RawURLEncoding.EncodeToString(body)
	sig := base64.RawURLEncoding.EncodeToString(s.Sign(crypto.PurposeFile, []byte(b)))
	return b + "." + sig, exp
}

// verifyWorkspaceToken 校验签名、种类与有效期。
func verifyWorkspaceToken(s *crypto.Signer, tok string, now time.Time) (*workspaceTokenClaims, error) {
	c, err := decodeWorkspaceToken(s, tok, now)
	if err != nil {
		return nil, err
	}
	if c.Kind != workspaceTokenFile && c.Kind != workspaceTokenZip && c.Kind != workspaceTokenView {
		return nil, errBadWorkspaceToken
	}
	return c, nil
}

// decodeWorkspaceToken 校验签名与有效期（不限种类，由调用方检查 Kind）。
func decodeWorkspaceToken(s *crypto.Signer, tok string, now time.Time) (*workspaceTokenClaims, error) {
	b, sigText, ok := strings.Cut(tok, ".")
	if !ok || b == "" || sigText == "" {
		return nil, errBadWorkspaceToken
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigText)
	if err != nil || !s.Verify(crypto.PurposeFile, []byte(b), sig) {
		return nil, errBadWorkspaceToken
	}
	body, err := base64.RawURLEncoding.DecodeString(b)
	if err != nil {
		return nil, errBadWorkspaceToken
	}
	var c workspaceTokenClaims
	if err := json.Unmarshal(body, &c); err != nil {
		return nil, errBadWorkspaceToken
	}
	if c.User == uuid.Nil || now.Unix() > c.Exp {
		return nil, errBadWorkspaceToken
	}
	return &c, nil
}

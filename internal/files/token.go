package files

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/crypto"
)

// Kind 是传输令牌的种类（第 13.1.3 节）。
type Kind string

const (
	KindUpload   Kind = "upload"
	KindDownload Kind = "download"
)

// 令牌有效期（第 13.1.3 节）：有效期内可以重复使用。
const (
	UploadTokenTTL   = time.Hour
	DownloadTokenTTL = 60 * time.Second
)

// ErrBadToken 表示令牌无效（签名、kind、过期或文件 ID 不符）；/files/* 返回 401。
var ErrBadToken = errors.New("文件令牌无效或已过期")

// TokenClaims 是令牌内容 {fileId, userId, kind, exp}（exp 为 Unix 秒）。
type TokenClaims struct {
	FileID uuid.UUID `json:"fileId"`
	UserID uuid.UUID `json:"userId"`
	Kind   Kind      `json:"kind"`
	Exp    int64     `json:"exp"`
}

func ttlOf(k Kind) time.Duration {
	if k == KindUpload {
		return UploadTokenTTL
	}
	return DownloadTokenTTL
}

// IssueToken 签发无状态令牌：Base64URL(内容).Base64URL(HMAC-SHA256)，签名用途为 file（第 4.4 节）。
func IssueToken(s *crypto.Signer, fileID, userID uuid.UUID, kind Kind, now time.Time) (string, time.Time) {
	exp := now.Add(ttlOf(kind)).Truncate(time.Second)
	body, _ := json.Marshal(TokenClaims{FileID: fileID, UserID: userID, Kind: kind, Exp: exp.Unix()})
	b := base64.RawURLEncoding.EncodeToString(body)
	sig := base64.RawURLEncoding.EncodeToString(s.Sign(crypto.PurposeFile, []byte(b)))
	return b + "." + sig, exp
}

// VerifyToken 校验签名、kind、exp 以及 URL 中的文件 ID 等于令牌中的 fileId。
func VerifyToken(s *crypto.Signer, tok string, fileID uuid.UUID, kind Kind, now time.Time) (*TokenClaims, error) {
	b, sigText, ok := strings.Cut(tok, ".")
	if !ok || b == "" || sigText == "" {
		return nil, ErrBadToken
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigText)
	if err != nil || !s.Verify(crypto.PurposeFile, []byte(b), sig) {
		return nil, ErrBadToken
	}
	body, err := base64.RawURLEncoding.DecodeString(b)
	if err != nil {
		return nil, ErrBadToken
	}
	var c TokenClaims
	if err := json.Unmarshal(body, &c); err != nil {
		return nil, ErrBadToken
	}
	if c.Kind != kind || c.FileID != fileID || now.Unix() > c.Exp {
		return nil, ErrBadToken
	}
	return &c, nil
}

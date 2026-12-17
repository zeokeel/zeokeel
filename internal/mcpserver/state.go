package mcpserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// StateSigner 为 MRTR 的 requestState 签名与验签（规格第 10.6.3 节第 5 步：平台签名密钥 HMAC）。
// 由 cmd/zeokeel 注入平台签名密钥（第 4.4 节）；轮换期间 Verify 应接受仍有效的旧密钥。
type StateSigner interface {
	Sign(payload []byte) []byte
	Verify(payload, sig []byte) bool
}

type hmacSigner struct{ keys [][]byte }

// NewHMACSigner 返回 HMAC-SHA256 签名器：用第一个密钥签名，用任一密钥验签。
func NewHMACSigner(current []byte, retiring ...[]byte) StateSigner {
	return &hmacSigner{keys: append([][]byte{current}, retiring...)}
}

func (s *hmacSigner) Sign(payload []byte) []byte {
	m := hmac.New(sha256.New, s.keys[0])
	m.Write(payload)
	return m.Sum(nil)
}

func (s *hmacSigner) Verify(payload, sig []byte) bool {
	for _, k := range s.keys {
		m := hmac.New(sha256.New, k)
		m.Write(payload)
		if hmac.Equal(m.Sum(nil), sig) {
			return true
		}
	}
	return false
}

// stateCodec 编解码 requestState：base64url(JSON{confirmationId, exp}) + "." + base64url(HMAC)。
type stateCodec struct{ signer StateSigner }

type statePayload struct {
	ConfirmationID uuid.UUID `json:"confirmationId"`
	Exp            int64     `json:"exp"`
}

var b64 = base64.RawURLEncoding

func (c stateCodec) encode(id uuid.UUID, exp time.Time) (string, error) {
	p, err := json.Marshal(statePayload{ConfirmationID: id, Exp: exp.Unix()})
	if err != nil {
		return "", fmt.Errorf("编码 requestState: %w", err)
	}
	return b64.EncodeToString(p) + "." + b64.EncodeToString(c.signer.Sign(p)), nil
}

var errBadState = errors.New("requestState 无效")

func (c stateCodec) decode(s string, now time.Time) (uuid.UUID, error) {
	ps, ss, ok := strings.Cut(s, ".")
	if !ok {
		return uuid.Nil, errBadState
	}
	p, err1 := b64.DecodeString(ps)
	sig, err2 := b64.DecodeString(ss)
	if err1 != nil || err2 != nil || !c.signer.Verify(p, sig) {
		return uuid.Nil, errBadState
	}
	var sp statePayload
	if err := json.Unmarshal(p, &sp); err != nil {
		return uuid.Nil, errBadState
	}
	if now.Unix() >= sp.Exp {
		return uuid.Nil, fmt.Errorf("%w：已过期", errBadState)
	}
	return sp.ConfirmationID, nil
}

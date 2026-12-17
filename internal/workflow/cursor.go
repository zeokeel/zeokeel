package workflow

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
)

// CursorSigner 签名与校验列表游标（平台签名密钥，用途 cursor，第 4.4 节）；*crypto.Signer 满足此接口。
type CursorSigner interface {
	Sign(purpose crypto.Purpose, msg []byte) []byte
	Verify(purpose crypto.Purpose, msg, mac []byte) bool
}

// listCursor 是审批列表的游标（与查询游标同一结构，第 7.2.2 节）：最后一行的排序值（created_at）+ id，
// 以及列表定义（查询名与过滤条件）的摘要。
type listCursor struct {
	Sort   string            `json:"s"`
	Values []json.RawMessage `json:"v"`
	ID     string            `json:"id"`
}

// cursorPos 是解码后的游标位置。
type cursorPos struct {
	At time.Time
	ID uuid.UUID
}

// encodeListCursor 编码并签名游标：Base64(JSON) "." Base64(HMAC)。
func encodeListCursor(s CursorSigner, digest string, at time.Time, id uuid.UUID) (string, error) {
	if s == nil {
		return "", errors.New("未配置游标签名密钥")
	}
	v, _ := json.Marshal(at.UTC().Format(time.RFC3339Nano))
	b, err := json.Marshal(listCursor{Sort: digest, Values: []json.RawMessage{v}, ID: id.String()})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString(b) + "." + enc.EncodeToString(s.Sign(crypto.PurposeCursor, b)), nil
}

// decodeListCursor 校验签名并解析游标；列表定义与本次请求不一致时返回 invalid_input。
func decodeListCursor(s CursorSigner, tok, digest string) (*cursorPos, error) {
	bad := contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
	enc := base64.RawURLEncoding
	body, sig, ok := strings.Cut(tok, ".")
	if !ok || s == nil {
		return nil, bad
	}
	b, err1 := enc.DecodeString(body)
	mac, err2 := enc.DecodeString(sig)
	if err1 != nil || err2 != nil || !s.Verify(crypto.PurposeCursor, b, mac) {
		return nil, bad
	}
	var c listCursor
	if err := json.Unmarshal(b, &c); err != nil || len(c.Values) != 1 {
		return nil, bad
	}
	if c.Sort != digest {
		return nil, contract.Errorf(contract.CodeInvalidInput, "cursor 与本次请求的过滤条件不一致")
	}
	var ts string
	if err := json.Unmarshal(c.Values[0], &ts); err != nil {
		return nil, bad
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	id, err2 := uuid.Parse(c.ID)
	if err != nil || err2 != nil {
		return nil, bad
	}
	return &cursorPos{At: at, ID: id}, nil
}

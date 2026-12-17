package workflow

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
)

func testSigner(t *testing.T) *crypto.Signer {
	t.Helper()
	s, err := crypto.NewSigner(bytes.Repeat([]byte{7}, crypto.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// 游标与查询游标同一格式：Base64(JSON) "." Base64(HMAC)，签名用途 cursor（第 7.2.2 节）。
func TestListCursorRoundTrip(t *testing.T) {
	s := testSigner(t)
	at := time.Date(2026, 12, 11, 8, 30, 0, 123456000, time.UTC)
	id := uuid.New()
	tok, err := encodeListCursor(s, "task_list_pending|obj_a", at, id)
	if err != nil {
		t.Fatal(err)
	}
	body, sig, ok := strings.Cut(tok, ".")
	if !ok {
		t.Fatalf("格式 = %q", tok)
	}
	b, _ := base64.RawURLEncoding.DecodeString(body)
	mac, _ := base64.RawURLEncoding.DecodeString(sig)
	if !s.Verify(crypto.PurposeCursor, b, mac) {
		t.Fatal("应以 cursor 用途签名")
	}
	c, err := decodeListCursor(s, tok, "task_list_pending|obj_a")
	if err != nil {
		t.Fatal(err)
	}
	if !c.At.Equal(at) || c.ID != id {
		t.Fatalf("游标 = %+v", c)
	}
}

func TestListCursorRejects(t *testing.T) {
	s := testSigner(t)
	tok, _ := encodeListCursor(s, "a", time.Now(), uuid.New())
	cases := map[string]struct {
		s      CursorSigner
		tok    string
		digest string
	}{
		"篡改":    {s, "x" + tok, "a"},
		"无分隔符":  {s, "abc", "a"},
		"请求不一致": {s, tok, "b"},
		"未配置签名": {nil, tok, "a"},
	}
	for name, c := range cases {
		if _, err := decodeListCursor(c.s, c.tok, c.digest); contract.AsError(err).Code != contract.CodeInvalidInput {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := encodeListCursor(nil, "a", time.Now(), uuid.New()); err == nil {
		t.Error("未配置签名时不能生成游标")
	}
}

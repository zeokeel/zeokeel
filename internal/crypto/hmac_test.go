package crypto

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"testing"
)

func TestSignerPurposeSeparation(t *testing.T) {
	s, err := NewSigner(bytes.Repeat([]byte{5}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("payload")
	mac := s.Sign(PurposeCursor, msg)
	if !s.Verify(PurposeCursor, msg, mac) {
		t.Fatal("同用途应验证通过")
	}
	if s.Verify(PurposeFile, msg, mac) {
		t.Fatal("一种用途的签名不能用于另一种")
	}
	if s.Verify(PurposeCursor, []byte("payload2"), mac) {
		t.Fatal("消息被改应失败")
	}
	// 签名输入以用途标签开头：HMAC-SHA256(key, "cursor:" ‖ msg)
	h := hmac.New(sha256.New, bytes.Repeat([]byte{5}, KeySize))
	h.Write([]byte("cursor:payload"))
	if !bytes.Equal(h.Sum(nil), mac) {
		t.Fatal("签名输入必须是 <用途>: 前缀加消息")
	}
}

func TestSignerPurposes(t *testing.T) {
	if PurposeCursor != "cursor" || PurposeFile != "file" || PurposeRequestState != "request_state" {
		t.Fatal("用途标签与规格第 4.4 节不一致")
	}
	if PurposeSensitiveBlindIndex != "sensitive_bidx" || PurposeSQLLogin != "sql_login" {
		t.Fatal("P2 用途标签与规格第 4.4 节不一致")
	}
	if PlatformHMACKeyID != "dek_platform_hmac" || PlatformHMACPurpose != "platform_hmac" {
		t.Fatal("平台签名密钥 ID/用途与规格不一致")
	}
	if _, err := NewSigner(make([]byte, 8)); err == nil {
		t.Fatal("密钥长度必须 32")
	}
	s, _ := NewSigner(make([]byte, KeySize))
	if s.Verify("", []byte("x"), s.Sign("", []byte("x"))) {
		t.Fatal("空用途不得通过验证")
	}
}

func TestSignerFromKeyring(t *testing.T) {
	k := NewKeyring()
	if _, err := k.PlatformSigner(); err == nil {
		t.Fatal("缺少 dek_platform_hmac 时应报错")
	}
	_ = k.Add(PlatformHMACKeyID, bytes.Repeat([]byte{1}, KeySize))
	s, err := k.PlatformSigner()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Sign(PurposeFile, []byte("a"))) != sha256.Size {
		t.Fatal("HMAC-SHA256 输出 32 字节")
	}
}

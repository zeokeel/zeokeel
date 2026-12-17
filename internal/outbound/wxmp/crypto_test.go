package wxmp

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"testing"
)

// 测试用的 EncodingAESKey（43 位，Base64 去掉末尾 "="）。
const testAESKey = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"

func sha1Hex(parts ...string) string {
	sort.Strings(parts)
	h := sha1.Sum([]byte(strings.Join(parts, "")))
	return hex.EncodeToString(h[:])
}

func TestSignature(t *testing.T) {
	want := sha1Hex("tok", "1700000000", "nonce1")
	if got := Signature("tok", "1700000000", "nonce1"); got != want {
		t.Fatalf("Signature = %s，want %s", got, want)
	}
	if !VerifySignature("tok", "1700000000", "nonce1", want) {
		t.Fatal("正确的签名应通过")
	}
	if !VerifySignature("tok", "1700000000", "nonce1", strings.ToUpper(want)) {
		t.Fatal("大写的签名也应通过")
	}
	if VerifySignature("tok2", "1700000000", "nonce1", want) || VerifySignature("tok", "1700000000", "nonce1", "") {
		t.Fatal("令牌不对或签名为空不应通过")
	}
	if got := MsgSignature("tok", "1", "n", "ENC"); got != sha1Hex("tok", "1", "n", "ENC") {
		t.Fatalf("MsgSignature = %s", got)
	}
}

func TestValidKeys(t *testing.T) {
	if err := ValidateAESKey(testAESKey); err != nil {
		t.Fatalf("合法密钥被拒：%v", err)
	}
	for _, k := range []string{"", "short", testAESKey + "A", strings.Repeat("!", 43)} {
		if ValidateAESKey(k) == nil {
			t.Errorf("密钥 %q 应不合法", k)
		}
	}
	if err := ValidateToken("Token_123"); err == nil {
		t.Error("令牌只能是英文或数字")
	}
	for _, ok := range []string{"abc", "Abc123", strings.Repeat("a", 32)} {
		if err := ValidateToken(ok); err != nil {
			t.Errorf("令牌 %q 应合法：%v", ok, err)
		}
	}
	for _, bad := range []string{"", "ab", strings.Repeat("a", 33)} {
		if ValidateToken(bad) == nil {
			t.Errorf("令牌 %q 应不合法", bad)
		}
	}
}

// decryptReference 按官方文档的算法独立实现解密，核对 Encrypt 的输出。
func decryptReference(t *testing.T, aesKey, b64 string) (msg, appID string) {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(aesKey + "=")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw)%32 != 0 {
		t.Fatalf("密文长度 %d 应按 32 字节补位", len(raw))
	}
	blk, _ := aes.NewCipher(key)
	out := make([]byte, len(raw))
	cipher.NewCBCDecrypter(blk, key[:16]).CryptBlocks(out, raw)
	pad := int(out[len(out)-1])
	if pad < 1 || pad > 32 || !bytes.Equal(out[len(out)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		t.Fatalf("补位不合法：%d", pad)
	}
	out = out[:len(out)-pad]
	n := binary.BigEndian.Uint32(out[16:20])
	return string(out[20 : 20+n]), string(out[20+n:])
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	c, err := NewCrypter(testAESKey, "wx1234567890")
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range []string{"", "<xml>你好</xml>", strings.Repeat("长", 5000)} {
		enc, err := c.Encrypt(msg)
		if err != nil {
			t.Fatal(err)
		}
		gotMsg, gotApp := decryptReference(t, testAESKey, enc)
		if gotMsg != msg || gotApp != "wx1234567890" {
			t.Fatalf("参考解密得到 %q / %q", gotMsg, gotApp)
		}
		back, err := c.Decrypt(enc)
		if err != nil || back != msg {
			t.Fatalf("Decrypt = %q, %v", back, err)
		}
	}
	// 两次加密结果不同（随机前缀）
	a, _ := c.Encrypt("x")
	b, _ := c.Encrypt("x")
	if a == b {
		t.Fatal("每次加密应使用不同的随机前缀")
	}
}

func TestDecryptRejects(t *testing.T) {
	c, _ := NewCrypter(testAESKey, "wxA")
	other, _ := NewCrypter(testAESKey, "wxB")
	enc, _ := other.Encrypt("<xml/>")
	if _, err := c.Decrypt(enc); !errors.Is(err, ErrAppIDMismatch) {
		t.Fatalf("AppID 不符应报 ErrAppIDMismatch，得到 %v", err)
	}
	// 未配置 AppID 时不核对
	loose, _ := NewCrypter(testAESKey, "")
	if got, err := loose.Decrypt(enc); err != nil || got != "<xml/>" {
		t.Fatalf("不核对 AppID 时应能解密：%q %v", got, err)
	}
	wrongKey, _ := NewCrypter(strings.Repeat("A", 43), "wxB")
	if _, err := wrongKey.Decrypt(enc); err == nil {
		t.Fatal("密钥不对应解密失败")
	}
	for _, bad := range []string{"", "!!!", base64.StdEncoding.EncodeToString([]byte("short")), base64.StdEncoding.EncodeToString(make([]byte, 32))} {
		if _, err := c.Decrypt(bad); err == nil {
			t.Errorf("非法密文 %q 应解密失败", bad)
		}
	}
	if _, err := NewCrypter("bad", "wx"); err == nil {
		t.Fatal("非法密钥应报错")
	}
}

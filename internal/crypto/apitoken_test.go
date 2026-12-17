package crypto

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// ADR-080：长期令牌格式 <前缀><base32(ID 16 字节)>_<base64url(32 字节随机)>，只存 sha256(完整令牌)。
func TestAPITokenRoundTrip(t *testing.T) {
	id := uuid.Must(uuid.NewV7())
	for _, prefix := range []string{APITokenPersonal, APITokenService} {
		tok, hash, err := NewAPIToken(prefix, id)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(tok, prefix) || len(tok) != len(prefix)+26+1+43 {
			t.Fatalf("格式: %s", tok)
		}
		if hash != HashAPIToken(tok) || len(hash) != 64 {
			t.Fatal("哈希")
		}
		p, got, ok := ParseAPIToken(tok)
		if !ok || p != prefix || got != id {
			t.Fatalf("解析: %v %v %v", p, got, ok)
		}
		if !APITokenHashEqual(hash, HashAPIToken(tok)) || APITokenHashEqual(hash, HashAPIToken(tok+"x")) {
			t.Fatal("常量时间比较")
		}
	}
	tok2, _, _ := NewAPIToken(APITokenPersonal, id)
	tok1, _, _ := NewAPIToken(APITokenPersonal, id)
	if tok1 == tok2 {
		t.Fatal("随机部分不同")
	}
}

func TestParseAPITokenRejects(t *testing.T) {
	id := uuid.Must(uuid.NewV7())
	good, _, _ := NewAPIToken(APITokenPersonal, id)
	bad := []string{
		"", "zkp_", "eyJhbGciOi.x.y", "zkx_" + good[4:], // 未知前缀
		good[:len(good)-1], // 长度不符
		good + "A",         // 长度不符
		"zkp_" + strings.Repeat("1", 26) + good[30:], // base32 非法字符
		good[:30] + "-" + good[31:],                  // 分隔符错误
	}
	for _, s := range bad {
		if _, _, ok := ParseAPIToken(s); ok {
			t.Errorf("应拒绝 %q", s)
		}
	}
	if !IsAPIToken(good) || IsAPIToken("eyJ.x.y") {
		t.Fatal("IsAPIToken 按前缀判断")
	}
}

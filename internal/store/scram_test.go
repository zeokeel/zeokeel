package store

import (
	"encoding/base64"
	"regexp"
	"testing"
)

func TestScramVerifierFormat(t *testing.T) {
	v, err := ScramVerifier("pencil")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^SCRAM-SHA-256\$4096:[A-Za-z0-9+/=]+\$[A-Za-z0-9+/=]+:[A-Za-z0-9+/=]+$`)
	if !re.MatchString(v) {
		t.Fatalf("校验串格式错误: %s", v)
	}
	v2, _ := ScramVerifier("pencil")
	if v == v2 {
		t.Fatal("盐必须随机")
	}
}

// RFC 7677 示例：password=pencil, salt=W22ZaJ0SNY7soEsUEjb6gQ==, i=4096。
// 预期的 StoredKey/ServerKey 由独立实现（Python hashlib.pbkdf2_hmac）计算；集成测试另以真实登录验证。
func TestScramVerifierKnownVector(t *testing.T) {
	got := scramVerifierWithSalt("pencil", mustB64("W22ZaJ0SNY7soEsUEjb6gQ=="), 4096)
	want := "SCRAM-SHA-256$4096:W22ZaJ0SNY7soEsUEjb6gQ==$WG5d8oPm3OtcPnkdi4Uo7BkeZkBFzpcXkuLmtbsT4qY=:wfPLwcE6nTWhTAmQ7tl2KeoiWGPlZqQxSrmfPwDl2dU="
	if got != want {
		t.Fatalf("got %s", got)
	}
}

func TestRandomPassword(t *testing.T) {
	a, err := RandomPassword()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := RandomPassword()
	if len(a) < 40 || a == b {
		t.Fatalf("随机密码太短或重复: %q", a)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(a) {
		t.Fatalf("随机密码应只含 URL 安全字符: %q", a)
	}
}

func mustB64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

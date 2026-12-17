package workflow

import (
	"crypto/sha256"
	"strconv"
	"testing"
	"time"
)

func TestPublicTokenRoundTrip(t *testing.T) {
	s := testSigner(t)
	tok := signToken(s, purposePublicForm, formClaims{App: "itsm", Form: "repair", Issued: 100, Challenge: "abc", Bits: 8})
	var c formClaims
	if !verifyToken(s, purposePublicForm, tok, &c) || c.App != "itsm" || c.Challenge != "abc" || c.Bits != 8 {
		t.Fatalf("往返：%+v", c)
	}
	if verifyToken(s, purposePublicStatus, tok, &c) {
		t.Fatal("不同用途的签名不能通用")
	}
	if verifyToken(s, purposePublicForm, tok+"x", &c) || verifyToken(s, purposePublicForm, "no-dot", &c) {
		t.Fatal("篡改的令牌应拒绝")
	}
}

func TestProofOfWork(t *testing.T) {
	challenge := "ch-1"
	// 找一个满足 8 位前导零的 nonce
	nonce := ""
	for i := 0; ; i++ {
		sum := sha256.Sum256([]byte(challenge + strconv.Itoa(i)))
		if sum[0] == 0 {
			nonce = strconv.Itoa(i)
			break
		}
	}
	if !checkPoW(challenge, nonce, 8) || !checkPoW(challenge, nonce, 0) {
		t.Fatal("满足条件的 nonce 应通过")
	}
	if checkPoW(challenge, nonce+"0", 8) && leadingZeroBits(sha256.Sum256([]byte(challenge+nonce+"0"))) < 8 {
		t.Fatal("不满足条件的 nonce 应拒绝")
	}
	if checkPoW(challenge, "", 8) || checkPoW(challenge, string(make([]byte, 65)), 1) {
		t.Fatal("空或过长的 nonce 应拒绝")
	}
	if leadingZeroBits([32]byte{0, 0x10}) != 11 || leadingZeroBits([32]byte{0x80}) != 0 {
		t.Fatal("前导零位计算错误")
	}
}

func TestPublicHelpers(t *testing.T) {
	if !validEmail("a.b@example.com") || validEmail("a@") || validEmail("x") || validEmail("A <a@b.c>") {
		t.Fatal("邮箱校验")
	}
	rec := map[string]any{"number": "T-001", "status": "new", "n": 3.0}
	info := map[string]publicFieldInfo{"status": {Title: "状态", Enum: map[string]string{"new": "新建"}}}
	if got := fillTemplate("已收到，编号 {number}，状态 {status}，{nope}{n}", rec, info); got != "已收到，编号 T-001，状态 新建，3" {
		t.Fatalf("模板 %q", got)
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	start := dayStart(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC), loc)
	if start.UTC().Format(time.RFC3339) != "2026-12-12T16:00:00Z" {
		t.Fatalf("应用时区的当天起点 %v", start.UTC())
	}
}

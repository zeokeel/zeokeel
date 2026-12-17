package files

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/crypto"
)

func testSigner(t *testing.T) *crypto.Signer {
	t.Helper()
	s, err := crypto.NewSigner([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTokenRoundTrip(t *testing.T) {
	s := testSigner(t)
	now := time.Unix(1_800_000_000, 0)
	fid, uid := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tok, exp := IssueToken(s, fid, uid, KindUpload, now)
	if !exp.Equal(now.Add(UploadTokenTTL)) {
		t.Fatalf("上传令牌有效期应为 1 小时: %v", exp)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 2 {
		t.Fatalf("令牌格式应为 内容.签名: %q", tok)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || !strings.Contains(string(raw), `"kind":"upload"`) || !strings.Contains(string(raw), fid.String()) {
		t.Fatalf("内容: %s %v", raw, err)
	}
	c, err := VerifyToken(s, tok, fid, KindUpload, now.Add(59*time.Minute))
	if err != nil || c.UserID != uid {
		t.Fatalf("校验: %+v %v", c, err)
	}
	// 有效期内可重复使用。
	if _, err := VerifyToken(s, tok, fid, KindUpload, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	d, dexp := IssueToken(s, fid, uid, KindDownload, now)
	if !dexp.Equal(now.Add(60 * time.Second)) {
		t.Fatalf("下载令牌有效期应为 60 秒: %v", dexp)
	}
	if _, err := VerifyToken(s, d, fid, KindDownload, now.Add(59*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestTokenRejects(t *testing.T) {
	s := testSigner(t)
	now := time.Unix(1_800_000_000, 0)
	fid, uid := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	up, _ := IssueToken(s, fid, uid, KindUpload, now)
	down, _ := IssueToken(s, fid, uid, KindDownload, now)
	other, _ := crypto.NewSigner([]byte("ffffffffffffffffffffffffffffffff"))
	foreign, _ := IssueToken(other, fid, uid, KindDownload, now)
	// 同一密钥、其他用途（游标）的签名不能当作文件令牌。
	body := base64.RawURLEncoding.EncodeToString([]byte(`{"fileId":"` + fid.String() + `","userId":"` + uid.String() + `","kind":"download","exp":1900000000}`))
	cursorSig := base64.RawURLEncoding.EncodeToString(s.Sign(crypto.PurposeCursor, []byte(body)))
	p := strings.Split(down, ".")
	tampered := base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(mustDecode(t, p[0]), `"download"`, `"upload"`, 1))) + "." + p[1]
	cases := map[string]struct {
		tok  string
		kind Kind
		fid  uuid.UUID
		at   time.Time
	}{
		"过期":      {down, KindDownload, fid, now.Add(61 * time.Second)},
		"上传过期":    {up, KindUpload, fid, now.Add(time.Hour + time.Second)},
		"kind 错":  {up, KindDownload, fid, now},
		"文件 ID 错": {down, KindDownload, uuid.Must(uuid.NewV7()), now},
		"篡改内容":    {tampered, KindUpload, fid, now},
		"其他密钥":    {foreign, KindDownload, fid, now},
		"其他用途":    {body + "." + cursorSig, KindDownload, fid, now},
		"格式错":     {"abc", KindDownload, fid, now},
		"空":       {"", KindDownload, fid, now},
		"签名非法":    {p[0] + ".!!", KindDownload, fid, now},
	}
	for name, c := range cases {
		if _, err := VerifyToken(s, c.tok, c.fid, c.kind, c.at); err == nil {
			t.Errorf("%s: 应拒绝", name)
		}
	}
}

func mustDecode(t *testing.T, s string) string {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

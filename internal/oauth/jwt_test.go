package oauth

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/crypto"
)

const testDEK = "dek_oauth_signing"

func testKeyring(t testing.TB) *crypto.Keyring {
	t.Helper()
	kr := crypto.NewKeyring()
	dek := make([]byte, crypto.KeySize)
	if _, err := rand.Read(dek); err != nil {
		t.Fatal(err)
	}
	if err := kr.Add(testDEK, dek); err != nil {
		t.Fatal(err)
	}
	return kr
}

func TestGenerateSigningKey(t *testing.T) {
	kr := testKeyring(t)
	row, err := GenerateSigningKey(kr, testDEK)
	if err != nil {
		t.Fatal(err)
	}
	if row.Alg != "ES256" || row.Status != KeyActive || row.KID == "" {
		t.Fatalf("签名密钥字段错误: %+v", row)
	}
	if !strings.HasPrefix(row.PrivateKey, "v1:"+testDEK+":") {
		t.Fatalf("私钥必须按第 4.4 节格式加密: %s", row.PrivateKey)
	}
	var jwk map[string]string
	if err := json.Unmarshal(row.PublicJWK, &jwk); err != nil {
		t.Fatal(err)
	}
	if jwk["kty"] != "EC" || jwk["crv"] != "P-256" || jwk["kid"] != row.KID || jwk["alg"] != "ES256" || jwk["use"] != "sig" || jwk["d"] != "" {
		t.Fatalf("公钥 JWK 错误: %v", jwk)
	}
	k, err := openSigningKey(kr, row)
	if err != nil {
		t.Fatal(err)
	}
	if k.kid != row.KID || k.priv == nil {
		t.Fatal("解密私钥失败")
	}
	if _, err := openSigningKey(crypto.NewKeyring(), row); err == nil {
		t.Fatal("缺少 DEK 时应失败")
	}
}

func TestJWTSignVerify(t *testing.T) {
	kr := testKeyring(t)
	row, _ := GenerateSigningKey(kr, testDEK)
	k, _ := openSigningKey(kr, row)
	other, _ := GenerateSigningKey(kr, testDEK)
	ok, _ := openSigningKey(kr, other)
	keys := map[string]*signingKey{k.kid: k, ok.kid: ok}
	lookup := func(kid string) *signingKey { return keys[kid] }

	now := time.Unix(1_800_000_000, 0)
	in := accessClaims{Issuer: "https://h", Subject: "u1", Audience: "https://h/mcp/platform", Expiry: now.Add(10 * time.Minute).Unix(),
		IssuedAt: now.Unix(), JTI: "j1", ClientID: "c1", Scope: "platform:read", AuthTime: now.Add(-time.Hour).Unix()}
	tok, err := signJWT(k, in)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatal(tok)
	}
	hdr, _ := base64.RawURLEncoding.DecodeString(parts[0])
	var h map[string]string
	_ = json.Unmarshal(hdr, &h)
	if h["alg"] != "ES256" || h["kid"] != k.kid || h["typ"] != "at+jwt" {
		t.Fatalf("JWT 头错误: %v", h)
	}
	var out accessClaims
	if err := verifyJWT(tok, lookup, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("声明不一致: %+v", out)
	}

	// 篡改载荷
	bad := parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"u2"}`)) + "." + parts[2]
	if err := verifyJWT(bad, lookup, &out); err == nil {
		t.Fatal("篡改的令牌应失败")
	}
	// 未知 kid
	if err := verifyJWT(tok, func(string) *signingKey { return nil }, &out); err == nil {
		t.Fatal("未知 kid 应失败")
	}
	// 用其他密钥的 kid 冒充
	keys2 := map[string]*signingKey{k.kid: ok}
	if err := verifyJWT(tok, func(kid string) *signingKey { return keys2[kid] }, &out); err == nil {
		t.Fatal("签名与密钥不符应失败")
	}
	// alg=none
	noneHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"` + k.kid + `"}`))
	if err := verifyJWT(noneHdr+"."+parts[1]+".", lookup, &out); err == nil {
		t.Fatal("alg=none 应失败")
	}
	if err := verifyJWT("abc", lookup, &out); err == nil {
		t.Fatal("格式错误应失败")
	}
}

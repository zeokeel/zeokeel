package oauth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 签名密钥状态（第 4.5.4 节 platform.signing_key.status）。
const (
	KeyActive   = "active"
	KeyRetiring = "retiring"
	KeyRetired  = "retired"
)

const algES256 = "ES256"

// signingKey 是解密后的签名密钥。
type signingKey struct {
	kid    string
	status string
	priv   *ecdsa.PrivateKey // 可为 nil（只用于校验）
	pub    *ecdsa.PublicKey
	jwk    json.RawMessage
}

// GenerateSigningKey 生成 ES256 签名密钥：私钥以 PKCS#8 DER 用 dekID 加密（第 4.4 节格式），
// 返回可写入 platform.signing_key 的行（zeokeel init 传给 store.Bootstrap，轮换时写入新行）。
func GenerateSigningKey(kr *crypto.Keyring, dekID string) (store.SigningKey, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return store.SigningKey{}, fmt.Errorf("生成签名密钥: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return store.SigningKey{}, fmt.Errorf("编码签名私钥: %w", err)
	}
	enc, err := kr.Encrypt(dekID, der)
	if err != nil {
		return store.SigningKey{}, fmt.Errorf("加密签名私钥: %w", err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		return store.SigningKey{}, fmt.Errorf("编码签名公钥: %w", err)
	}
	sum := sha256.Sum256(pubDER)
	kid := base64.RawURLEncoding.EncodeToString(sum[:16])
	jwk, err := publicJWK(kid, &priv.PublicKey)
	if err != nil {
		return store.SigningKey{}, err
	}
	return store.SigningKey{KID: kid, Alg: algES256, PrivateKey: enc, PublicJWK: jwk, Status: KeyActive}, nil
}

func publicJWK(kid string, pub *ecdsa.PublicKey) (json.RawMessage, error) {
	raw, err := pub.Bytes() // 0x04 ‖ X ‖ Y
	if err != nil {
		return nil, fmt.Errorf("编码签名公钥: %w", err)
	}
	b, err := json.Marshal(map[string]string{
		"kty": "EC", "crv": "P-256", "alg": algES256, "use": "sig", "kid": kid,
		"x": base64.RawURLEncoding.EncodeToString(raw[1:33]),
		"y": base64.RawURLEncoding.EncodeToString(raw[33:65]),
	})
	if err != nil {
		return nil, fmt.Errorf("编码 JWK: %w", err)
	}
	return b, nil
}

// openSigningKey 解密 platform.signing_key 的一行。
func openSigningKey(kr *crypto.Keyring, row store.SigningKey) (*signingKey, error) {
	if row.Alg != algES256 {
		return nil, fmt.Errorf("签名密钥 %s 的算法 %s 不受支持", row.KID, row.Alg)
	}
	der, err := kr.Decrypt(row.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("解密签名密钥 %s: %w", row.KID, err)
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("解析签名密钥 %s: %w", row.KID, err)
	}
	priv, ok := key.(*ecdsa.PrivateKey)
	if !ok || priv.Curve != elliptic.P256() {
		return nil, fmt.Errorf("签名密钥 %s 不是 P-256 ECDSA 密钥", row.KID)
	}
	return &signingKey{kid: row.KID, status: row.Status, priv: priv, pub: &priv.PublicKey, jwk: row.PublicJWK}, nil
}

// accessClaims 是 access token 的声明（第 9.3.5 节）。
type accessClaims struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Audience string `json:"aud"`
	Expiry   int64  `json:"exp"`
	IssuedAt int64  `json:"iat"`
	JTI      string `json:"jti"`
	ClientID string `json:"client_id"`
	Scope    string `json:"scope"`
	AuthTime int64  `json:"auth_time"`
}

var errBadToken = errors.New("令牌无效")

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ,omitempty"`
}

// signJWT 以 ES256 签名（JWS Compact，typ = at+jwt，RFC 9068）。
func signJWT(k *signingKey, claims any) (string, error) {
	h, err := json.Marshal(jwtHeader{Alg: algES256, Kid: k.kid, Typ: "at+jwt"})
	if err != nil {
		return "", err
	}
	p, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("编码令牌声明: %w", err)
	}
	input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, digest[:])
	if err != nil {
		return "", fmt.Errorf("签名令牌: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// verifyJWT 校验 ES256 签名并解码声明（不检查声明的值）。
func verifyJWT(tok string, lookup func(kid string) *signingKey, out any) error {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return fmt.Errorf("%w: 格式错误", errBadToken)
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return fmt.Errorf("%w: 头部编码错误", errBadToken)
	}
	var h jwtHeader
	if err := json.Unmarshal(hb, &h); err != nil {
		return fmt.Errorf("%w: 头部格式错误", errBadToken)
	}
	if h.Alg != algES256 {
		return fmt.Errorf("%w: 不支持的算法 %q", errBadToken, h.Alg)
	}
	k := lookup(h.Kid)
	if k == nil {
		return fmt.Errorf("%w: 未知的 kid", errBadToken)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		return fmt.Errorf("%w: 签名格式错误", errBadToken)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(k.pub, digest[:], r, s) {
		return fmt.Errorf("%w: 签名不正确", errBadToken)
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fmt.Errorf("%w: 载荷编码错误", errBadToken)
	}
	if err := json.Unmarshal(pb, out); err != nil {
		return fmt.Errorf("%w: 载荷格式错误", errBadToken)
	}
	return nil
}

package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
)

// isPKCEChar 判断字符属于 RFC 7636 的 unreserved 字符集。
func isPKCEChar(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~'
}

func validPKCEString(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isPKCEChar(s[i]) {
			return false
		}
	}
	return true
}

// validCodeChallenge 校验 S256 code_challenge 的格式（43–128 个 unreserved 字符）。
func validCodeChallenge(c string) bool { return validPKCEString(c) }

// verifyPKCE 校验 BASE64URL(SHA256(verifier)) == challenge（只支持 S256）。
func verifyPKCE(challenge, verifier string) bool {
	if !validPKCEString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

// subset 判断 a 的每个元素都在 b 中。
func subset(a, b []string) bool {
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// newOpaqueToken 生成随机 32 字节令牌（Base64URL），并返回其 SHA-256（十六进制，存库用）。
func newOpaqueToken() (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("生成随机令牌: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

// hashToken 返回令牌的 SHA-256（十六进制）。
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

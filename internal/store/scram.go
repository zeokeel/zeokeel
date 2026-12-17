package store

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

const scramIterations = 4096

// ScramVerifier 在客户端计算 PostgreSQL 的 SCRAM-SHA-256 校验串，作为 PASSWORD 发送，
// 使明文密码不出现在 SQL 与服务器日志中（第 4.2.1 节）。
func ScramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("生成 SCRAM 盐: %w", err)
	}
	return scramVerifierWithSalt(password, salt, scramIterations), nil
}

func scramVerifierWithSalt(password string, salt []byte, iter int) string {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iter, sha256.Size)
	if err != nil { // 参数固定，不会失败
		panic(err)
	}
	clientKey := hmacSHA256(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := hmacSHA256(salted, "Server Key")
	enc := base64.StdEncoding
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iter, enc.EncodeToString(salt),
		enc.EncodeToString(storedKey[:]), enc.EncodeToString(serverKey))
}

func hmacSHA256(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}

// RandomPassword 生成 32 字节随机密码（URL 安全 Base64，无填充）。
func RandomPassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成随机密码: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// passwordClause 返回 "PASSWORD '<SCRAM 校验串>'"。
func passwordClause(password string) (string, error) {
	v, err := ScramVerifier(password)
	if err != nil {
		return "", err
	}
	return "PASSWORD " + quoteLiteral(v), nil
}

// quoteLiteral 以标准 SQL 字符串字面量引用（standard_conforming_strings 在 PG 19 强制开启）。
func quoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

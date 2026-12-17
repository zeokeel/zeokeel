// Package wxmp 实现微信服务号（公众号）的服务器配置协议（规格第 23.6.3.2 节，ADR-410）：
// 回调签名校验、消息加解密（明文 / 兼容 / 安全模式，AES-256-CBC + PKCS#7，按 32 字节补位）、
// 消息 XML 的解析与被动回复、客服消息接口（stable_token 换取访问令牌）。只负责协议，不含业务。
// 依据：developers.weixin.qq.com 服务号文档「接入概述」「消息加解密说明」「被动回复用户消息」「客服消息」（只读核对，2026-12-16）。
package wxmp

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// 解密失败的原因。
var (
	// ErrAppIDMismatch 表示消息里的 AppID 与配置的不一致（不是发给这个服务号的消息）。
	ErrAppIDMismatch = errors.New("消息不是发给这个服务号的（AppID 不一致）")
	// ErrDecrypt 表示密文无法解开（多半是 EncodingAESKey 与公众平台不一致）。
	ErrDecrypt = errors.New("消息解密失败")
)

func sortedSHA1(parts ...string) string {
	sort.Strings(parts)
	h := sha1.Sum([]byte(strings.Join(parts, "")))
	return hex.EncodeToString(h[:])
}

// Signature 是回调 URL 上的 signature：sha1(字典序排序后拼接的 token、timestamp、nonce)。
func Signature(token, timestamp, nonce string) string { return sortedSHA1(token, timestamp, nonce) }

// MsgSignature 是安全模式下的 msg_signature：sha1(排序拼接的 token、timestamp、nonce、密文)。
func MsgSignature(token, timestamp, nonce, encrypt string) string {
	return sortedSHA1(token, timestamp, nonce, encrypt)
}

// VerifySignature 校验 URL 签名（不区分大小写，常数时间比较）。
func VerifySignature(token, timestamp, nonce, signature string) bool {
	return equalHex(Signature(token, timestamp, nonce), signature)
}

func equalHex(want, got string) bool {
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(strings.ToLower(got))) == 1
}

// VerifyMsgSignature 校验安全模式的消息签名。
func VerifyMsgSignature(token, timestamp, nonce, encrypt, signature string) bool {
	return equalHex(MsgSignature(token, timestamp, nonce, encrypt), signature)
}

func isAlnum(s string) bool {
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// ValidateToken 校验令牌（Token）：公众平台要求 3–32 位英文或数字。
func ValidateToken(token string) error {
	if len(token) < 3 || len(token) > 32 || !isAlnum(token) {
		return errors.New("令牌（Token）应为 3–32 位英文字母或数字，与公众平台填写的一致")
	}
	return nil
}

// ValidateAESKey 校验 EncodingAESKey：43 位英文或数字，Base64 解码（补一个 "="）后为 32 字节。
func ValidateAESKey(k string) error {
	_, err := aesKey(k)
	return err
}

func aesKey(k string) ([]byte, error) {
	if len(k) != 43 || !isAlnum(k) {
		return nil, errors.New("消息加解密密钥（EncodingAESKey）应为 43 位英文字母或数字，请从公众平台复制")
	}
	key, err := base64.StdEncoding.DecodeString(k + "=")
	if err != nil || len(key) != 32 {
		return nil, errors.New("消息加解密密钥（EncodingAESKey）不合法，请从公众平台重新复制")
	}
	return key, nil
}

// blockPad 是微信消息加解密的 PKCS#7 补位块长（32 字节，与 AES 块长不同）。
const blockPad = 32

// Crypter 是安全模式的加解密器。
type Crypter struct {
	key   []byte
	appID string
}

// NewCrypter 用 EncodingAESKey 与服务号 AppID 创建加解密器；appID 为空时解密不核对 AppID。
func NewCrypter(encodingAESKey, appID string) (*Crypter, error) {
	key, err := aesKey(encodingAESKey)
	if err != nil {
		return nil, err
	}
	return &Crypter{key: key, appID: appID}, nil
}

// Encrypt 加密一条消息：随机 16 字节 + 4 字节网络序长度 + 消息 + AppID，PKCS#7（32）补位，AES-256-CBC（IV 为密钥前 16 字节），Base64。
func (c *Crypter) Encrypt(msg string) (string, error) {
	var buf bytes.Buffer
	prefix := make([]byte, 16)
	if _, err := rand.Read(prefix); err != nil {
		return "", fmt.Errorf("生成随机数: %w", err)
	}
	buf.Write(prefix)
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(msg)))
	buf.Write(n[:])
	buf.WriteString(msg)
	buf.WriteString(c.appID)
	pad := blockPad - buf.Len()%blockPad
	buf.Write(bytes.Repeat([]byte{byte(pad)}, pad))
	blk, err := aes.NewCipher(c.key)
	if err != nil {
		return "", fmt.Errorf("初始化加密: %w", err)
	}
	out := make([]byte, buf.Len())
	cipher.NewCBCEncrypter(blk, c.key[:16]).CryptBlocks(out, buf.Bytes())
	return base64.StdEncoding.EncodeToString(out), nil
}

// Decrypt 解开一条消息并核对 AppID（配置了时）。
func (c *Crypter) Decrypt(b64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return "", ErrDecrypt
	}
	blk, err := aes.NewCipher(c.key)
	if err != nil {
		return "", ErrDecrypt
	}
	out := make([]byte, len(raw))
	cipher.NewCBCDecrypter(blk, c.key[:16]).CryptBlocks(out, raw)
	pad := int(out[len(out)-1])
	if pad < 1 || pad > blockPad || pad > len(out) {
		return "", ErrDecrypt
	}
	for _, b := range out[len(out)-pad:] {
		if int(b) != pad {
			return "", ErrDecrypt
		}
	}
	out = out[:len(out)-pad]
	if len(out) < 20 {
		return "", ErrDecrypt
	}
	n := int(binary.BigEndian.Uint32(out[16:20]))
	if n < 0 || 20+n > len(out) {
		return "", ErrDecrypt
	}
	msg, appID := string(out[20:20+n]), string(out[20+n:])
	if c.appID != "" && appID != c.appID {
		return "", ErrAppIDMismatch
	}
	return msg, nil
}

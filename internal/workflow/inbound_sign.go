package workflow

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 入站请求的签名与令牌校验（ADR-081 第 2 条）：纯函数，便于表驱动测试。

// InboundAuth 是 Inbound.spec.auth。
type InboundAuth struct {
	Type      string `json:"type"` // hmac | token
	SecretRef string `json:"secretRef"`
	// Header 是签名头（hmac）或令牌头（token，默认 X-Token）；Query 是令牌所在的查询参数（token，与 Header 二选一）。
	Header string `json:"header,omitempty"`
	Query  string `json:"query,omitempty"`
	// Algorithm：sha1 | sha256（默认）| sha512；Encoding：hex（默认）| base64。
	Algorithm string `json:"algorithm,omitempty"`
	Encoding  string `json:"encoding,omitempty"`
	// Prefix 是签名值（或令牌）前的固定前缀，如 "sha256=" 或 "Bearer "。
	Prefix string `json:"prefix,omitempty"`
	// Payload：body（默认）| timestamp_body（签名内容为 "<时间戳>.<body>"，时间戳取自 TimestampHeader，允许 ±300 秒）。
	Payload         string `json:"payload,omitempty"`
	TimestampHeader string `json:"timestampHeader,omitempty"`
}

// inboundTimestampSkew 是 timestamp_body 允许的时钟偏差。
const inboundTimestampSkew = 300

func authFailed(format string, a ...any) *contract.Error {
	return contract.Errorf(contract.CodeUnauthenticated, format, a...)
}

// verifyInboundAuth 校验入站请求的签名或令牌；headers 的键为小写。失败返回 unauthenticated。
func verifyInboundAuth(a InboundAuth, secret []byte, headers, query map[string]string, body []byte, now time.Time) error {
	if len(secret) == 0 {
		return authFailed("入站接口的密钥未设置")
	}
	switch a.Type {
	case "token":
		var got string
		var ok bool
		if a.Query != "" {
			got, ok = query[a.Query]
		} else {
			h := a.Header
			if h == "" {
				h = "X-Token"
			}
			got, ok = headers[strings.ToLower(h)]
		}
		if !ok || got == "" {
			return authFailed("缺少访问令牌")
		}
		if a.Prefix != "" {
			if !strings.HasPrefix(got, a.Prefix) {
				return authFailed("访问令牌无效")
			}
			got = got[len(a.Prefix):]
		}
		if subtle.ConstantTimeCompare([]byte(got), secret) != 1 {
			return authFailed("访问令牌无效")
		}
		return nil
	case "hmac":
		sig, ok := headers[strings.ToLower(a.Header)]
		sig = strings.TrimSpace(sig)
		if !ok || sig == "" {
			return authFailed("缺少签名")
		}
		if a.Prefix != "" {
			if !strings.HasPrefix(sig, a.Prefix) {
				return authFailed("签名格式不正确")
			}
			sig = sig[len(a.Prefix):]
		}
		var got []byte
		var err error
		if a.Encoding == "base64" {
			got, err = base64.StdEncoding.DecodeString(sig)
			if err != nil {
				got, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(sig, "="))
			}
		} else {
			got, err = hex.DecodeString(strings.ToLower(sig))
		}
		if err != nil {
			return authFailed("签名格式不正确")
		}
		var h func() hash.Hash
		switch a.Algorithm {
		case "sha1":
			h = sha1.New
		case "", "sha256":
			h = sha256.New
		case "sha512":
			h = sha512.New
		default:
			return authFailed("签名算法 %s 不受支持", a.Algorithm)
		}
		m := hmac.New(h, secret)
		if a.Payload == "timestamp_body" {
			ts := strings.TrimSpace(headers[strings.ToLower(a.TimestampHeader)])
			n, err := strconv.ParseInt(ts, 10, 64)
			if err != nil {
				return authFailed("缺少或无效的时间戳")
			}
			if math.Abs(float64(now.Unix()-n)) > inboundTimestampSkew {
				return authFailed("请求时间戳超出允许范围")
			}
			m.Write([]byte(ts + "."))
		}
		m.Write(body)
		if !hmac.Equal(m.Sum(nil), got) {
			return authFailed("签名不匹配")
		}
		return nil
	}
	return authFailed("入站接口的鉴权方式 %q 无效", a.Type)
}

// inboundIPAllowed 报告 ip 是否在白名单（CIDR 或单个地址）中；白名单为空时全部允许。
func inboundIPAllowed(list []string, ip string) bool {
	if len(list) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, s := range list {
		if p, err := netip.ParsePrefix(s); err == nil {
			if p.Contains(addr) {
				return true
			}
			continue
		}
		if a, err := netip.ParseAddr(s); err == nil && a.Unmap() == addr {
			return true
		}
	}
	return false
}

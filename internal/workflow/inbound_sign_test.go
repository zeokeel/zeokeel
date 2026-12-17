package workflow

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"hash"
	"strconv"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func mac(h func() hash.Hash, key, msg string) []byte {
	m := hmac.New(h, []byte(key))
	m.Write([]byte(msg))
	return m.Sum(nil)
}

func TestVerifyInboundHMAC(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := `{"action":"opened"}`
	secret := []byte("s3cret")
	ts := strconv.FormatInt(now.Unix(), 10)
	cases := []struct {
		name    string
		auth    InboundAuth
		headers map[string]string
		ok      bool
	}{
		{"GitHub sha256= 前缀", InboundAuth{Type: "hmac", Header: "X-Hub-Signature-256", Prefix: "sha256="},
			map[string]string{"x-hub-signature-256": "sha256=" + hex.EncodeToString(mac(sha256.New, "s3cret", body))}, true},
		{"十六进制大写也接受", InboundAuth{Type: "hmac", Header: "X-Sign"},
			map[string]string{"x-sign": "  " + hexUpper(mac(sha256.New, "s3cret", body))}, true},
		{"sha1 hex", InboundAuth{Type: "hmac", Header: "X-Sign", Algorithm: "sha1"},
			map[string]string{"x-sign": hex.EncodeToString(mac(sha1.New, "s3cret", body))}, true},
		{"sha512 base64", InboundAuth{Type: "hmac", Header: "X-Sign", Algorithm: "sha512", Encoding: "base64"},
			map[string]string{"x-sign": base64.StdEncoding.EncodeToString(mac(sha512.New, "s3cret", body))}, true},
		{"timestamp_body 窗口内", InboundAuth{Type: "hmac", Header: "X-Sign", Payload: "timestamp_body", TimestampHeader: "X-Ts"},
			map[string]string{"x-sign": hex.EncodeToString(mac(sha256.New, "s3cret", ts+"."+body)), "x-ts": ts}, true},
		{"timestamp_body 超出 300 秒", InboundAuth{Type: "hmac", Header: "X-Sign", Payload: "timestamp_body", TimestampHeader: "X-Ts"},
			map[string]string{"x-sign": hex.EncodeToString(mac(sha256.New, "s3cret", "1699999000."+body)), "x-ts": "1699999000"}, false},
		{"timestamp_body 缺少时间戳", InboundAuth{Type: "hmac", Header: "X-Sign", Payload: "timestamp_body", TimestampHeader: "X-Ts"},
			map[string]string{"x-sign": hex.EncodeToString(mac(sha256.New, "s3cret", ts+"."+body))}, false},
		{"签名错误", InboundAuth{Type: "hmac", Header: "X-Sign"},
			map[string]string{"x-sign": hex.EncodeToString(mac(sha256.New, "wrong", body))}, false},
		{"缺少签名头", InboundAuth{Type: "hmac", Header: "X-Sign"}, map[string]string{}, false},
		{"前缀不符", InboundAuth{Type: "hmac", Header: "X-Sign", Prefix: "sha256="},
			map[string]string{"x-sign": "sha1=" + hex.EncodeToString(mac(sha256.New, "s3cret", body))}, false},
		{"编码无效", InboundAuth{Type: "hmac", Header: "X-Sign"}, map[string]string{"x-sign": "zz"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := verifyInboundAuth(c.auth, secret, c.headers, nil, []byte(body), now)
			if c.ok && err != nil {
				t.Fatalf("应通过：%v", err)
			}
			if !c.ok {
				var ce *contract.Error
				if !errors.As(err, &ce) || ce.Code != contract.CodeUnauthenticated {
					t.Fatalf("应返回 unauthenticated，得到 %v", err)
				}
			}
		})
	}
}

func hexUpper(b []byte) string {
	const digits = "0123456789ABCDEF"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&0xf])
	}
	return string(out)
}

func TestVerifyInboundToken(t *testing.T) {
	secret := []byte("tok-123")
	cases := []struct {
		name    string
		auth    InboundAuth
		headers map[string]string
		query   map[string]string
		ok      bool
	}{
		{"请求头", InboundAuth{Type: "token", Header: "X-Gitlab-Token"}, map[string]string{"x-gitlab-token": "tok-123"}, nil, true},
		{"Bearer 前缀", InboundAuth{Type: "token", Header: "Authorization", Prefix: "Bearer "}, map[string]string{"authorization": "Bearer tok-123"}, nil, true},
		{"查询参数", InboundAuth{Type: "token", Query: "token"}, nil, map[string]string{"token": "tok-123"}, true},
		{"默认头 X-Token", InboundAuth{Type: "token"}, map[string]string{"x-token": "tok-123"}, nil, true},
		{"错误", InboundAuth{Type: "token", Header: "X-Token"}, map[string]string{"x-token": "tok-124"}, nil, false},
		{"缺少", InboundAuth{Type: "token", Header: "X-Token"}, nil, nil, false},
		{"空密钥不接受空令牌", InboundAuth{Type: "token", Header: "X-Token"}, map[string]string{"x-token": ""}, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := verifyInboundAuth(c.auth, secret, c.headers, c.query, nil, time.Now())
			if (err == nil) != c.ok {
				t.Fatalf("ok = %v，err = %v", c.ok, err)
			}
		})
	}
	if err := verifyInboundAuth(InboundAuth{Type: "token"}, nil, map[string]string{"x-token": ""}, nil, nil, time.Now()); err == nil {
		t.Fatal("空密钥应拒绝")
	}
	if err := verifyInboundAuth(InboundAuth{Type: "none"}, secret, nil, nil, nil, time.Now()); err == nil {
		t.Fatal("未知鉴权方式应拒绝")
	}
}

func TestInboundIPAllowed(t *testing.T) {
	list := []string{"10.0.0.0/8", "192.168.1.5", "2001:db8::/32"}
	for ip, want := range map[string]bool{"10.1.2.3": true, "192.168.1.5": true, "192.168.1.6": false, "2001:db8::1": true, "8.8.8.8": false, "": false, "bad": false} {
		if got := inboundIPAllowed(list, ip); got != want {
			t.Errorf("%q: got %v want %v", ip, got, want)
		}
	}
	if !inboundIPAllowed(nil, "8.8.8.8") {
		t.Error("未配置白名单时全部允许")
	}
}

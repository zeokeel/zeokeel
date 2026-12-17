package wxmp

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

const textXML = `<xml><ToUserName><![CDATA[gh_abc]]></ToUserName><FromUserName><![CDATA[oUser1]]></FromUserName>` +
	`<CreateTime>1700000000</CreateTime><MsgType><![CDATA[text]]></MsgType><Content><![CDATA[年假有几天？]]></Content><MsgId>1234567890123456</MsgId></xml>`

func TestParseMessageKinds(t *testing.T) {
	m, err := ParseMessage([]byte(textXML))
	if err != nil {
		t.Fatal(err)
	}
	if m.ToUser != "gh_abc" || m.FromUser != "oUser1" || m.Type != "text" || m.Content != "年假有几天？" || m.MsgID != "1234567890123456" || m.CreateTime != 1700000000 {
		t.Fatalf("解析结果不对：%+v", m)
	}
	voice := `<xml><ToUserName>gh</ToUserName><FromUserName>o</FromUserName><CreateTime>1</CreateTime><MsgType>voice</MsgType>` +
		`<MediaId>m</MediaId><Format>amr</Format><Recognition><![CDATA[请假流程]]></Recognition><MsgId>9</MsgId></xml>`
	m, _ = ParseMessage([]byte(voice))
	if m.Type != "voice" || m.Recognition != "请假流程" || m.MsgID != "9" {
		t.Fatalf("语音：%+v", m)
	}
	ev := `<xml><ToUserName>gh</ToUserName><FromUserName>o</FromUserName><CreateTime>1</CreateTime><MsgType>event</MsgType><Event>subscribe</Event></xml>`
	m, _ = ParseMessage([]byte(ev))
	if m.Type != "event" || m.Event != "subscribe" {
		t.Fatalf("事件：%+v", m)
	}
	if _, err := ParseMessage([]byte("not xml")); err == nil {
		t.Fatal("非法 XML 应报错")
	}
}

func TestEnvelopeAndEncryptedReply(t *testing.T) {
	c, _ := NewCrypter(testAESKey, "wxAPP")
	enc, _ := c.Encrypt(textXML)
	body := `<xml><ToUserName><![CDATA[gh_abc]]></ToUserName><Encrypt><![CDATA[` + enc + `]]></Encrypt></xml>`
	got, err := ParseEncrypt([]byte(body))
	if err != nil || got != enc {
		t.Fatalf("ParseEncrypt = %q, %v", got, err)
	}
	if _, err := ParseEncrypt([]byte(`<xml><ToUserName>x</ToUserName></xml>`)); err == nil {
		t.Fatal("没有 Encrypt 字段应报错")
	}

	reply := TextReply("oUser1", "gh_abc", "正在查询…", time.Unix(1700000001, 0))
	out, err := EncryptReply(c, "tok", reply, "1700000002", "nonceX")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Encrypt, MsgSignature, TimeStamp, Nonce string
	}
	if err := decodeXML(out, &env); err != nil {
		t.Fatal(err)
	}
	if env.TimeStamp != "1700000002" || env.Nonce != "nonceX" || !VerifyMsgSignature("tok", env.TimeStamp, env.Nonce, env.Encrypt, env.MsgSignature) {
		t.Fatalf("加密回复的签名不对：%+v", env)
	}
	plain, err := c.Decrypt(env.Encrypt)
	if err != nil || string(plain) != string(reply) {
		t.Fatalf("加密回复解开后 %q, %v", plain, err)
	}
}

func TestTextReplyEscapesCDATA(t *testing.T) {
	r := TextReply("o", "gh", "a]]>b<c>&", time.Unix(5, 0))
	s := string(r)
	if !strings.Contains(s, "<MsgType><![CDATA[text]]></MsgType>") || !strings.Contains(s, "<CreateTime>5</CreateTime>") {
		t.Fatalf("回复格式不对：%s", s)
	}
	m, err := ParseMessage(r)
	if err != nil || m.Content != "a]]>b<c>&" || m.ToUser != "o" || m.FromUser != "gh" {
		t.Fatalf("回复内容往返不一致：%+v %v（%s）", m, err, s)
	}
}

func TestCallbackParams(t *testing.T) {
	q := url.Values{"signature": {"s"}, "timestamp": {"1"}, "nonce": {"n"}, "echostr": {"e"}, "encrypt_type": {"aes"}, "msg_signature": {"ms"}, "openid": {"o"}}
	p := ParamsFrom(q)
	if p.Signature != "s" || p.Timestamp != "1" || p.Nonce != "n" || p.EchoStr != "e" || !p.Encrypted() || p.MsgSignature != "ms" || p.OpenID != "o" {
		t.Fatalf("参数：%+v", p)
	}
	if ParamsFrom(url.Values{"encrypt_type": {"raw"}}).Encrypted() {
		t.Fatal("raw 不是安全模式")
	}
}

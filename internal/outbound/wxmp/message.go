package wxmp

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Params 是回调 URL 上的查询参数。
type Params struct {
	Signature    string
	Timestamp    string
	Nonce        string
	EchoStr      string // 服务器配置校验（GET）时原样返回
	OpenID       string
	EncryptType  string // aes 为安全模式（兼容模式同样带 aes）；空或 raw 为明文
	MsgSignature string
}

// ParamsFrom 读取回调查询参数。
func ParamsFrom(q url.Values) Params {
	return Params{Signature: q.Get("signature"), Timestamp: q.Get("timestamp"), Nonce: q.Get("nonce"), EchoStr: q.Get("echostr"),
		OpenID: q.Get("openid"), EncryptType: q.Get("encrypt_type"), MsgSignature: q.Get("msg_signature")}
}

// Encrypted 表示消息体是密文（安全模式或兼容模式）。
func (p Params) Encrypted() bool { return p.EncryptType == "aes" }

// Message 是一条用户消息或事件（只取问答用到的字段）。
type Message struct {
	ToUser      string // 服务号原始 ID（gh_…）
	FromUser    string // 用户 OpenID
	CreateTime  int64
	Type        string // text / image / voice / video / shortvideo / location / link / event
	Content     string
	MsgID       string
	Event       string // subscribe / unsubscribe / CLICK …
	Recognition string // 语音识别结果（服务号开启了语音识别时）
}

type xmlMessage struct {
	XMLName      xml.Name `xml:"xml"`
	ToUserName   string   `xml:"ToUserName"`
	FromUserName string   `xml:"FromUserName"`
	CreateTime   int64    `xml:"CreateTime"`
	MsgType      string   `xml:"MsgType"`
	Content      string   `xml:"Content"`
	MsgID        string   `xml:"MsgId"`
	Event        string   `xml:"Event"`
	Recognition  string   `xml:"Recognition"`
	Encrypt      string   `xml:"Encrypt"`
}

func decodeXML(b []byte, v any) error {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = true
	return d.Decode(v)
}

// ParseMessage 解析明文消息 XML。
func ParseMessage(b []byte) (Message, error) {
	var x xmlMessage
	if err := decodeXML(b, &x); err != nil {
		return Message{}, fmt.Errorf("解析服务号消息: %w", err)
	}
	return Message{ToUser: x.ToUserName, FromUser: x.FromUserName, CreateTime: x.CreateTime, Type: x.MsgType, Content: x.Content,
		MsgID: x.MsgID, Event: x.Event, Recognition: x.Recognition}, nil
}

// ParseEncrypt 取出安全模式消息体中的密文。
func ParseEncrypt(b []byte) (string, error) {
	var x xmlMessage
	if err := decodeXML(b, &x); err != nil {
		return "", fmt.Errorf("解析服务号消息: %w", err)
	}
	if x.Encrypt == "" {
		return "", errors.New("消息体中没有密文")
	}
	return x.Encrypt, nil
}

type cdata struct {
	Text string `xml:",cdata"`
}

type xmlTextReply struct {
	XMLName      xml.Name `xml:"xml"`
	ToUserName   cdata    `xml:"ToUserName"`
	FromUserName cdata    `xml:"FromUserName"`
	CreateTime   int64    `xml:"CreateTime"`
	MsgType      cdata    `xml:"MsgType"`
	Content      cdata    `xml:"Content"`
}

// TextReply 生成被动回复的文本消息 XML（to 为用户 OpenID，from 为服务号原始 ID）。
func TextReply(to, from, content string, now time.Time) []byte {
	b, _ := xml.Marshal(xmlTextReply{ToUserName: cdata{to}, FromUserName: cdata{from}, CreateTime: now.Unix(),
		MsgType: cdata{"text"}, Content: cdata{content}})
	return b
}

type xmlEncryptedReply struct {
	XMLName      xml.Name `xml:"xml"`
	Encrypt      cdata    `xml:"Encrypt"`
	MsgSignature cdata    `xml:"MsgSignature"`
	TimeStamp    string   `xml:"TimeStamp"`
	Nonce        cdata    `xml:"Nonce"`
}

// EncryptReply 把被动回复加密成安全模式的回复体。
func EncryptReply(c *Crypter, token string, reply []byte, timestamp, nonce string) ([]byte, error) {
	enc, err := c.Encrypt(string(reply))
	if err != nil {
		return nil, err
	}
	return xml.Marshal(xmlEncryptedReply{Encrypt: cdata{enc}, MsgSignature: cdata{MsgSignature(token, timestamp, nonce, enc)},
		TimeStamp: timestamp, Nonce: cdata{nonce}})
}

// Timestamp 把时间格式化为回调用的秒级时间戳。
func Timestamp(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

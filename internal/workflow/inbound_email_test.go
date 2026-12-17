package workflow

import (
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func crlf(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }

func TestParseEmailPlainUTF8(t *testing.T) {
	raw := crlf(`From: =?UTF-8?B?5byg5LiJ?= <zhangsan@example.com>
To: helpdesk@example.com, "IT" <it@example.com>
Cc: boss@example.com
Subject: =?UTF-8?B?5omT5Y2w5py65Z2P5LqG?=
Message-ID: <abc123@mail.example.com>
In-Reply-To: <orig-1@example.com>
References: <orig-0@example.com> <orig-1@example.com>
Date: Mon, 07 Dec 2026 10:00:00 +0800
Content-Type: text/plain; charset=utf-8
Content-Transfer-Encoding: quoted-printable

=E4=B8=89=E6=A5=BC=E6=89=93=E5=8D=B0=E6=9C=BA=E5=8D=A1=E7=BA=B8
`)
	m, err := parseInboundEmail(raw)
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "打印机坏了" || m.From.Name != "张三" || m.From.Address != "zhangsan@example.com" {
		t.Fatalf("标题或发件人：%+v", m)
	}
	if m.MessageID != "abc123@mail.example.com" || m.InReplyTo != "orig-1@example.com" || len(m.References) != 2 {
		t.Fatalf("消息 ID：%+v", m)
	}
	if len(m.To) != 2 || m.To[1].Name != "IT" || len(m.Cc) != 1 {
		t.Fatalf("收件人：%+v %+v", m.To, m.Cc)
	}
	if strings.TrimSpace(m.Text) != "三楼打印机卡纸" {
		t.Fatalf("正文 %q", m.Text)
	}
	if m.Date != "2026-12-07T02:00:00Z" {
		t.Fatalf("日期 %q", m.Date)
	}
}

func gbk(t *testing.T, s string) []byte {
	t.Helper()
	b, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseEmailGBKMultipartAlternative(t *testing.T) {
	subj := "=?GBK?B?" + base64.StdEncoding.EncodeToString(gbk(t, "报修：投影仪")) + "?="
	text := base64.StdEncoding.EncodeToString(gbk(t, "会议室投影仪无法开机"))
	raw := crlf(`From: user@example.com
Subject: ` + subj + `
Message-ID: <m2@example.com>
MIME-Version: 1.0
Content-Type: multipart/alternative; boundary="b1"

--b1
Content-Type: text/plain; charset=GBK
Content-Transfer-Encoding: base64

` + text + `
--b1
Content-Type: text/html; charset=utf-8

<p>HTML 版本</p><script>alert(1)</script>
--b1--
`)
	m, err := parseInboundEmail(raw)
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "报修：投影仪" {
		t.Fatalf("标题 %q", m.Subject)
	}
	if strings.TrimSpace(m.Text) != "会议室投影仪无法开机" {
		t.Fatalf("应优先取 text/plain：%q", m.Text)
	}
	if strings.Contains(m.HTML, "script") || !strings.Contains(m.HTML, "HTML 版本") {
		t.Fatalf("html 应经清洗：%q", m.HTML)
	}
	if _, ok := m.toMap()["inReplyTo"]; ok {
		t.Fatal("没有 In-Reply-To 时不应出现该键（CEL has() 判断）")
	}
}

func TestParseEmailHTMLOnlyAndAttachments(t *testing.T) {
	raw := crlf(`From: "Li Si" <lisi@example.com>
Subject: plain subject
Content-Type: multipart/mixed; boundary=mix

--mix
Content-Type: text/html; charset=utf-8

<div>第一行<br>第二行</div><p>第三&amp;行</p><img src=x onerror=alert(1)>
--mix
Content-Type: image/png
Content-Disposition: attachment; filename*=UTF-8''%E7%85%A7%E7%89%87.png
Content-Transfer-Encoding: base64

iVBORw0KGgo=
--mix
Content-Type: application/pdf; name="=?UTF-8?B?5oql5ZGKLnBkZg==?="
Content-Transfer-Encoding: base64

JVBERi0=
--mix--
`)
	m, err := parseInboundEmail(raw)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(m.Text), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "第一行" || strings.TrimSpace(lines[1]) != "第二行" || !strings.Contains(m.Text, "第三&行") {
		t.Fatalf("html 转文本：%q", m.Text)
	}
	if strings.Contains(m.HTML, "onerror") {
		t.Fatalf("html 未清洗：%q", m.HTML)
	}
	if len(m.Attachments) != 2 || m.Attachments[0].Name != "照片.png" || m.Attachments[0].Size != 8 ||
		m.Attachments[1].Name != "报告.pdf" || m.Attachments[1].ContentType != "application/pdf" {
		t.Fatalf("附件：%+v", m.Attachments)
	}
}

func TestParseEmailTruncate(t *testing.T) {
	raw := crlf("From: a@example.com\nSubject: x\nContent-Type: text/plain; charset=utf-8\n\n" + strings.Repeat("字", 6000) + "\n")
	m, err := parseInboundEmail(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Truncated || len([]rune(m.Text)) != emailTextMax {
		t.Fatalf("截断：%v %d", m.Truncated, len([]rune(m.Text)))
	}
}

// 主题过长（转发链、自动通知）时截断为 200 字并以省略号结尾，避免建单时标题超长校验失败（ADR-089）；
// 按字符截断，不切断多字节字符。
func TestParseEmailSubjectTruncate(t *testing.T) {
	raw := crlf("From: a@example.com\nSubject: " + strings.Repeat("长", 300) + "\nContent-Type: text/plain; charset=utf-8\n\nbody\n")
	m, err := parseInboundEmail(raw)
	if err != nil {
		t.Fatal(err)
	}
	r := []rune(m.Subject)
	if len(r) != emailSubjectMax || !strings.HasSuffix(m.Subject, "…") || !utf8.ValidString(m.Subject) {
		t.Fatalf("主题截断：%d %q", len(r), m.Subject)
	}
	short := crlf("From: a@example.com\nSubject: 打印机卡纸\n\nbody\n")
	if m, _ := parseInboundEmail(short); m.Subject != "打印机卡纸" {
		t.Fatalf("短主题不变：%q", m.Subject)
	}
}

func TestParseEmailInvalid(t *testing.T) {
	if _, err := parseInboundEmail([]byte("not an email")); err == nil {
		t.Fatal("无效邮件应报错")
	}
}

package workflow

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/text/encoding/htmlindex"
)

// 邮件转单（ADR-082）：把 RFC 5322 原始邮件解析为 CEL 变量 request.email。只用标准库与 x/text（字符集），
// 不保存附件内容，只给出附件元数据。

// emailTextMax 是 request.email.text 的字符上限，超出时截断并标记 truncated。
const emailTextMax = 5000

// emailSubjectMax 是 request.email.subject 的字符上限（含结尾省略号）：转发链、自动通知的主题可能很长，
// 截断后可直接作为记录标题（常见上限 200 字），避免建单时标题超长校验失败（ADR-089）。
const emailSubjectMax = 200

// emailMaxParts 是 multipart 嵌套解析的部件上限，防止恶意构造的邮件耗尽资源。
const emailMaxParts = 100

// EmailAddress 是邮件地址。
type EmailAddress struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// EmailAttachment 是附件元数据。
type EmailAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int    `json:"size"`
}

// InboundEmail 是 request.email。
type InboundEmail struct {
	MessageID   string            `json:"messageId"`
	InReplyTo   string            `json:"inReplyTo,omitempty"`
	References  []string          `json:"references"`
	From        EmailAddress      `json:"from"`
	To          []EmailAddress    `json:"to"`
	Cc          []EmailAddress    `json:"cc"`
	Subject     string            `json:"subject"`
	Text        string            `json:"text"`
	HTML        string            `json:"html"`
	Date        string            `json:"date,omitempty"`
	Truncated   bool              `json:"truncated"`
	Attachments []EmailAttachment `json:"attachments"`
}

// toMap 返回 CEL 使用的通用表示（空的可选键不出现，便于 has() 判断）。
func (m *InboundEmail) toMap() map[string]any {
	return normalizeJSON(m).(map[string]any)
}

// charsetReader 按字符集名（含 GBK、GB18030、Big5 等）返回解码读取器。
func charsetReader(charset string, r io.Reader) (io.Reader, error) {
	cs := strings.ToLower(strings.TrimSpace(charset))
	if cs == "" || cs == "utf-8" || cs == "utf8" || cs == "us-ascii" || cs == "ascii" {
		return r, nil
	}
	if cs == "gb2312" { // 实际邮件中 GB2312 常含 GBK 扩展字符
		cs = "gbk"
	}
	enc, err := htmlindex.Get(cs)
	if err != nil {
		return nil, fmt.Errorf("不支持的字符集 %s", charset)
	}
	return enc.NewDecoder().Reader(r), nil
}

var wordDecoder = &mime.WordDecoder{CharsetReader: charsetReader}

func decodeHeader(s string) string {
	out, err := wordDecoder.DecodeHeader(s)
	if err != nil {
		return s
	}
	return out
}

var addrParser = &mail.AddressParser{WordDecoder: wordDecoder}

func parseAddrList(s string) []EmailAddress {
	out := []EmailAddress{}
	if strings.TrimSpace(s) == "" {
		return out
	}
	list, err := addrParser.ParseList(s)
	if err != nil {
		return out
	}
	for _, a := range list {
		out = append(out, EmailAddress{Name: a.Name, Address: strings.ToLower(a.Address)})
	}
	return out
}

// msgID 去掉消息 ID 两侧的尖括号与空白。
func msgID(s string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(s), "<>"))
}

var htmlSanitizer = bluemonday.UGCPolicy()

// parseInboundEmail 解析原始邮件。
func parseInboundEmail(raw []byte) (*InboundEmail, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("邮件格式无效：%w", err)
	}
	h := msg.Header
	from := parseAddrList(h.Get("From"))
	if len(from) == 0 {
		return nil, errors.New("邮件缺少有效的发件人")
	}
	m := &InboundEmail{MessageID: msgID(h.Get("Message-Id")), InReplyTo: msgID(h.Get("In-Reply-To")), References: []string{},
		From: from[0], To: parseAddrList(h.Get("To")), Cc: parseAddrList(h.Get("Cc")), Subject: truncSubject(decodeHeader(h.Get("Subject"))),
		Attachments: []EmailAttachment{}}
	if i := strings.IndexByte(m.InReplyTo, '>'); i >= 0 { // 少数客户端在 In-Reply-To 中带多个 ID
		m.InReplyTo = m.InReplyTo[:i]
	}
	for _, r := range strings.Fields(h.Get("References")) {
		if id := msgID(r); id != "" {
			m.References = append(m.References, id)
		}
	}
	if d, err := h.Date(); err == nil {
		m.Date = d.UTC().Format(time.RFC3339)
	}
	var text, htmlBody string
	parts := 0
	var walk func(ct string, cte string, disp string, body io.Reader) error
	walk = func(ct, cte, disp string, body io.Reader) error {
		parts++
		if parts > emailMaxParts {
			return errors.New("邮件部件过多")
		}
		mt, params, err := mime.ParseMediaType(ct)
		if err != nil {
			mt, params = "text/plain", map[string]string{}
		}
		if strings.HasPrefix(mt, "multipart/") {
			mr := multipart.NewReader(body, params["boundary"])
			for {
				p, err := mr.NextRawPart()
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return fmt.Errorf("邮件结构无效：%w", err)
				}
				if err := walk(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p.Header.Get("Content-Disposition"), p); err != nil {
					return err
				}
			}
		}
		decoded := transferDecoder(cte, body)
		dispType, dparams, _ := mime.ParseMediaType(disp)
		name := dparams["filename"]
		if name == "" {
			name = params["name"]
		}
		name = decodeHeader(name)
		if dispType == "attachment" || name != "" || (!strings.HasPrefix(mt, "text/plain") && !strings.HasPrefix(mt, "text/html")) {
			n, _ := io.Copy(io.Discard, decoded)
			m.Attachments = append(m.Attachments, EmailAttachment{Name: name, ContentType: mt, Size: int(n)})
			return nil
		}
		r, err := charsetReader(params["charset"], decoded)
		if err != nil {
			r = decoded
		}
		b, err := io.ReadAll(io.LimitReader(r, 4<<20))
		if err != nil {
			return fmt.Errorf("读取邮件正文：%w", err)
		}
		if mt == "text/html" {
			if htmlBody == "" {
				htmlBody = string(b)
			}
		} else if text == "" {
			text = string(b)
		}
		return nil
	}
	if err := walk(h.Get("Content-Type"), h.Get("Content-Transfer-Encoding"), h.Get("Content-Disposition"), msg.Body); err != nil {
		return nil, err
	}
	if htmlBody != "" {
		m.HTML = htmlSanitizer.Sanitize(htmlBody)
	}
	if strings.TrimSpace(text) == "" && htmlBody != "" {
		text = htmlToText(htmlBody)
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if r := []rune(text); len(r) > emailTextMax {
		text, m.Truncated = string(r[:emailTextMax]), true
	}
	m.Text = text
	return m, nil
}

func transferDecoder(cte string, r io.Reader) io.Reader {
	switch strings.ToLower(strings.TrimSpace(cte)) {
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, &spaceStripper{r: r})
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	}
	return r
}

// spaceStripper 去掉 base64 正文中的换行与空白。
type spaceStripper struct{ r io.Reader }

func (s *spaceStripper) Read(p []byte) (int, error) {
	for {
		n, err := s.r.Read(p)
		j := 0
		for _, c := range p[:n] {
			if c != '\r' && c != '\n' && c != ' ' && c != '\t' {
				p[j] = c
				j++
			}
		}
		if j > 0 || err != nil {
			return j, err
		}
	}
}

var (
	htmlBreak  = regexp.MustCompile(`(?i)<br\s*/?>|</(p|div|li|tr|h[1-6]|blockquote)>`)
	htmlStrip  = bluemonday.StrictPolicy()
	blankLines = regexp.MustCompile(`\n{3,}`)
)

// htmlToText 把 HTML 正文转为纯文本：块级元素与 <br> 换行，其余标签去掉，实体解码。
func htmlToText(s string) string {
	s = htmlBreak.ReplaceAllString(s, "$0\n")
	s = html.UnescapeString(htmlStrip.Sanitize(s))
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// truncSubject 按字符把主题截断到 emailSubjectMax（超出时最后一个字符为 "…"）。
func truncSubject(s string) string {
	r := []rune(s)
	if len(r) <= emailSubjectMax {
		return s
	}
	return string(r[:emailSubjectMax-1]) + "…"
}

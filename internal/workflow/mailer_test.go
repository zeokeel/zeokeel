package workflow

import (
	"bytes"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/config"
)

func TestSMTPMailerConfig(t *testing.T) {
	if _, err := NewSMTPMailer(config.Mail{}, ""); err == nil {
		t.Fatal("未配置 smtp_host 应报错")
	}
	if _, err := NewSMTPMailer(config.Mail{SMTPHost: "mail.local", SMTPPort: 25, From: "x", TLS: "bogus"}, ""); err == nil {
		t.Fatal("未知的 tls 模式应报错")
	}
	for _, mode := range []string{"starttls", "tls", "none", ""} {
		if _, err := NewSMTPMailer(config.Mail{SMTPHost: "mail.local", SMTPPort: 587, From: "ZeoKeel <noreply@example.com>", TLS: mode, Username: "u"}, "p"); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
	}
}

func TestSMTPMailerMessage(t *testing.T) {
	m, _ := NewSMTPMailer(config.Mail{SMTPHost: "mail.local", SMTPPort: 587, From: "ZeoKeel <noreply@example.com>", TLS: "starttls"}, "")
	msg, err := m.message([]string{"a@example.com", "b@example.com"}, "待审批：报价", "请处理")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := msg.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	s := buf.String()
	if !strings.Contains(s, "noreply@example.com") || !strings.Contains(s, "=?UTF-8?q?") {
		t.Fatal(s)
	}
	if _, err := m.message([]string{"not an address"}, "x", "y"); err == nil {
		t.Fatal("无效收件人应报错")
	}
}

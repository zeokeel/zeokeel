package workflow

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/wneessen/go-mail"

	"github.com/zeokeel/zeokeel/internal/config"
)

// SMTPMailer 通过 SMTP 发送邮件通知（mail.* 配置，第 11.5 节的通知渠道）。
type SMTPMailer struct {
	from string
	opts []mail.Option
	host string
}

// NewSMTPMailer 按 mail.* 配置创建；password 为 password_file 的内容（调用方用 config.ReadSecretFile 读取）。
// tls：starttls（默认，必须升级）、tls（隐式 TLS）、none（不加密，只用于内网中继）。
func NewSMTPMailer(c config.Mail, password string) (*SMTPMailer, error) {
	if c.SMTPHost == "" {
		return nil, errors.New("mail.smtp_host 未配置")
	}
	if c.From == "" {
		return nil, errors.New("mail.from 未配置")
	}
	port := c.SMTPPort
	if port == 0 {
		port = 587
	}
	opts := []mail.Option{mail.WithPort(port), mail.WithTimeout(30 * time.Second)}
	switch c.TLS {
	case "", "starttls":
		opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory))
	case "tls":
		opts = append(opts, mail.WithSSL())
	case "none":
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	default:
		return nil, fmt.Errorf("mail.tls 无效：%q（starttls | tls | none）", c.TLS)
	}
	if c.Username != "" {
		opts = append(opts, mail.WithSMTPAuth(mail.SMTPAuthAutoDiscover), mail.WithUsername(c.Username), mail.WithPassword(password))
	}
	return &SMTPMailer{from: c.From, opts: opts, host: c.SMTPHost}, nil
}

func (m *SMTPMailer) message(to []string, subject, body string) (*mail.Msg, error) {
	msg := mail.NewMsg()
	if err := msg.From(m.from); err != nil {
		return nil, fmt.Errorf("发件人无效: %w", err)
	}
	// 多个收件人时用密送，避免互相看到地址
	set := msg.To
	if len(to) > 1 {
		set = msg.Bcc
	}
	if err := set(to...); err != nil {
		return nil, fmt.Errorf("收件人无效: %w", err)
	}
	msg.Subject(subject)
	msg.SetBodyString(mail.TypeTextPlain, body)
	return msg, nil
}

// Send 发送一封纯文本邮件。
func (m *SMTPMailer) Send(ctx context.Context, to []string, subject, body string) error {
	if len(to) == 0 {
		return nil
	}
	msg, err := m.message(to, subject, body)
	if err != nil {
		return err
	}
	c, err := mail.NewClient(m.host, m.opts...)
	if err != nil {
		return fmt.Errorf("SMTP 客户端: %w", err)
	}
	if err := c.DialAndSendWithContext(ctx, msg); err != nil {
		return fmt.Errorf("发送邮件: %w", err)
	}
	return nil
}

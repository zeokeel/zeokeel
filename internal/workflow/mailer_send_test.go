package workflow

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/run"
)

// fakeSMTP 是只支持明文会话的最小 SMTP 服务器，记录收件人与报文。
type fakeSMTP struct {
	ln    net.Listener
	mu    sync.Mutex
	rcpts []string
	data  string
	dials int
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeSMTP{ln: ln}
	t.Cleanup(func() { ln.Close() })
	run.Go(context.Background(), "fake-smtp", func(context.Context) error { s.serve(); return nil }, func(string, error) {})
	return s
}

func (s *fakeSMTP) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *fakeSMTP) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.dials++
		s.mu.Unlock()
		run.Go(context.Background(), "fake-smtp-conn", func(context.Context) error { s.handle(c); return nil }, func(string, error) {})
	}
}

func (s *fakeSMTP) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(c)
	w := func(l string) { _, _ = c.Write([]byte(l + "\r\n")) }
	w("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			w("250-fake")
			w("250 8BITMIME")
		case strings.HasPrefix(cmd, "MAIL FROM"):
			w("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO"):
			s.mu.Lock()
			s.rcpts = append(s.rcpts, strings.TrimSpace(line[len("RCPT TO:"):]))
			s.mu.Unlock()
			w("250 ok")
		case cmd == "DATA":
			w("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			s.mu.Lock()
			s.data = b.String()
			s.mu.Unlock()
			w("250 queued")
		case cmd == "QUIT":
			w("221 bye")
			return
		default:
			w("250 ok")
		}
	}
}

func TestSMTPMailerSend(t *testing.T) {
	srv := newFakeSMTP(t)
	m, err := NewSMTPMailer(config.Mail{SMTPHost: "127.0.0.1", SMTPPort: srv.port(), From: "noreply@example.com", TLS: "none"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(context.Background(), nil, "x", "y"); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	if srv.dials != 0 {
		t.Fatal("没有收件人时不连接 SMTP")
	}
	srv.mu.Unlock()
	if err := m.Send(context.Background(), []string{"a@example.com", "b@example.com"}, "待审批：报价单", "请处理"); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.rcpts) != 2 || !strings.Contains(srv.data, "Subject:") || !strings.Contains(srv.data, "noreply@example.com") {
		t.Fatalf("%v\n%s", srv.rcpts, srv.data)
	}
	// 多个收件人用密送：报文头中不出现收件人地址
	if strings.Contains(srv.data, "a@example.com") || strings.Contains(srv.data, "b@example.com") {
		t.Fatalf("多个收件人应密送:\n%s", srv.data)
	}
}

func TestSMTPMailerSingleRecipientUsesTo(t *testing.T) {
	m, _ := NewSMTPMailer(config.Mail{SMTPHost: "mail.local", From: "noreply@example.com"}, "")
	msg, err := m.message([]string{"a@example.com"}, "s", "b")
	if err != nil {
		t.Fatal(err)
	}
	if to := msg.GetToString(); len(to) != 1 || !strings.Contains(to[0], "a@example.com") {
		t.Fatal(to)
	}
	if len(msg.GetBccString()) != 0 {
		t.Fatal("单个收件人不用密送")
	}
}

func TestSMTPMailerSendDialError(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	m, _ := NewSMTPMailer(config.Mail{SMTPHost: "127.0.0.1", SMTPPort: port, From: "noreply@example.com", TLS: "none"}, "")
	if err := m.Send(context.Background(), []string{"a@example.com"}, "s", "b"); err == nil {
		t.Fatal("连接失败应返回错误")
	}
}

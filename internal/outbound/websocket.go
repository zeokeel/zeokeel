package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"
)

// wsWriteTimeout 是单次写帧的超时，避免对端不读时写入永久阻塞。
const wsWriteTimeout = 10 * time.Second

// wsMaxPayload 是单个入站帧的上限（企业 IM 的事件远小于此）。
const wsMaxPayload = 4 << 20

// rawFrame 是一帧的原始内容与类型。
type rawFrame struct {
	data   []byte
	binary bool
}

// rawCodec 读写原始帧并保留帧类型（websocket.Message 不区分文本与二进制）。
var rawCodec = websocket.Codec{
	Marshal: func(v any) ([]byte, byte, error) {
		f, ok := v.(rawFrame)
		if !ok {
			return nil, 0, errors.New("websocket: 不支持的帧")
		}
		if f.binary {
			return f.data, websocket.BinaryFrame, nil
		}
		return f.data, websocket.TextFrame, nil
	},
	Unmarshal: func(data []byte, pt byte, v any) error {
		f, ok := v.(*rawFrame)
		if !ok {
			return errors.New("websocket: 不支持的帧")
		}
		f.data, f.binary = data, pt == websocket.BinaryFrame
		return nil
	},
}

// WebSocket 是出站 WebSocket 客户端连接（第 23.6.3.1 节，ADR-397）：读写整帧，可发 ping，
// 并记录最近一次从对端收到数据的时间（含 pong 等控制帧），供调用方做存活检测。
// ReadMessage 只能由一个 goroutine 调用；写方法可并发调用。
type WebSocket struct {
	ws   *websocket.Conn
	raw  *activityConn
	pmu  sync.Mutex // 保护 ws.PayloadType（Ping 借用 Conn.Write）
	once sync.Once
}

// activityConn 包装底层连接，记录最近一次读到数据的时间。
type activityConn struct {
	net.Conn
	last atomic.Int64 // UnixNano
}

func (c *activityConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.last.Store(time.Now().UnixNano())
	}
	return n, err
}

// DialWebSocket 建立 ws / wss 连接：TCP 走出站客户端的拨号（与 HTTP 请求一致，记录实际 IP），
// wss 使用 Options.TLSConfig；握手请求带 header 与 User-Agent。握手（含 TLS）受客户端默认超时约束。
func (c *Client) DialWebSocket(ctx context.Context, rawURL string, header http.Header) (*WebSocket, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("WebSocket 地址无效: %w", err)
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return nil, fmt.Errorf("WebSocket 地址只支持 ws / wss，当前为 %q", u.Scheme)
	}
	host, port := u.Hostname(), u.Port()
	if host == "" {
		return nil, errors.New("WebSocket 地址缺少主机名")
	}
	if port == "" {
		port = "80"
		if u.Scheme == "wss" {
			port = "443"
		}
	}
	origin := "http://" + u.Host
	if u.Scheme == "wss" {
		origin = "https://" + u.Host
	}
	cfg, err := websocket.NewConfig(rawURL, origin)
	if err != nil {
		return nil, fmt.Errorf("WebSocket 地址无效: %w", err)
	}
	cfg.Header = http.Header{}
	for k, vs := range header {
		cfg.Header[k] = append([]string(nil), vs...)
	}
	cfg.Header.Set("User-Agent", c.userAgent)

	dctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	start := time.Now()
	conn, err := c.dialContext(dctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		c.log.Info("出站 WebSocket", "host", u.Host, "err", err.Error())
		return nil, fmt.Errorf("连接 %s: %w", u.Host, err)
	}
	if u.Scheme == "wss" {
		tc := &tls.Config{MinVersion: tls.VersionTLS12}
		if c.opts.TLSConfig != nil {
			tc = c.opts.TLSConfig.Clone()
		}
		tc.ServerName = host
		tlsConn := tls.Client(conn, tc)
		if err := tlsConn.HandshakeContext(dctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("TLS 握手 %s: %w", u.Host, err)
		}
		conn = tlsConn
	}
	ac := &activityConn{Conn: conn}
	ac.last.Store(time.Now().UnixNano())
	if dl, ok := dctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(dctx, func() { _ = conn.SetDeadline(time.Now()) })
	ws, err := websocket.NewClient(cfg, ac)
	stop()
	if err != nil {
		_ = conn.Close()
		c.log.Info("出站 WebSocket", "host", u.Host, "err", err.Error())
		return nil, fmt.Errorf("WebSocket 握手 %s: %w", u.Host, err)
	}
	_ = conn.SetDeadline(time.Time{})
	ws.MaxPayloadBytes = wsMaxPayload
	c.log.Info("出站 WebSocket", "host", u.Host, "duration_ms", time.Since(start).Milliseconds())
	return &WebSocket{ws: ws, raw: ac}, nil
}

// ReadMessage 读取下一帧数据（自动应答 ping、跳过 pong），返回内容与是否为二进制帧。
func (w *WebSocket) ReadMessage() ([]byte, bool, error) {
	var f rawFrame
	if err := rawCodec.Receive(w.ws, &f); err != nil {
		return nil, false, err
	}
	return f.data, f.binary, nil
}

// WriteText 发送一个文本帧。
func (w *WebSocket) WriteText(b []byte) error { return w.write(rawFrame{data: b}) }

// WriteBinary 发送一个二进制帧。
func (w *WebSocket) WriteBinary(b []byte) error { return w.write(rawFrame{data: b, binary: true}) }

func (w *WebSocket) write(f rawFrame) error {
	_ = w.raw.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	return rawCodec.Send(w.ws, f)
}

// Ping 发送一个 ping 控制帧（对端回 pong，计入最近活动时间）。
func (w *WebSocket) Ping() error {
	w.pmu.Lock()
	defer w.pmu.Unlock()
	_ = w.raw.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	w.ws.PayloadType = websocket.PingFrame
	_, err := w.ws.Write(nil)
	w.ws.PayloadType = websocket.TextFrame
	return err
}

// LastActivity 返回最近一次从对端收到数据的时间（连接建立时为握手完成时）。
func (w *WebSocket) LastActivity() time.Time { return time.Unix(0, w.raw.last.Load()) }

// Close 关闭连接（可重复调用）；会让阻塞中的 ReadMessage 返回错误。
func (w *WebSocket) Close() error {
	var err error
	w.once.Do(func() { err = w.ws.Close() })
	return err
}

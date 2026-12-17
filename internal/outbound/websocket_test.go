package outbound

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/websocket"
)

// echoWS 是回显服务器：文本帧原样回文本，二进制帧原样回二进制；记录握手请求头。
func echoWS(t *testing.T, gotHeader chan<- http.Header) http.Handler {
	t.Helper()
	return websocket.Server{
		Handshake: func(_ *websocket.Config, r *http.Request) error {
			if gotHeader != nil {
				gotHeader <- r.Header.Clone()
			}
			return nil
		},
		Handler: func(ws *websocket.Conn) {
			for {
				var m rawFrame
				if err := rawCodec.Receive(ws, &m); err != nil {
					return
				}
				if m.binary {
					_ = websocket.Message.Send(ws, m.data)
				} else {
					_ = websocket.Message.Send(ws, string(m.data))
				}
			}
		},
	}
}

func TestDialWebSocket_EchoTextAndBinary(t *testing.T) {
	hdr := make(chan http.Header, 1)
	srv := httptest.NewServer(echoWS(t, hdr))
	defer srv.Close()
	c, err := New(Options{Version: "t1"})
	require.NoError(t, err)

	ws, err := c.DialWebSocket(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/path?x=1", http.Header{"X-Test": {"1"}})
	require.NoError(t, err)
	defer ws.Close()
	h := <-hdr
	assert.Equal(t, "1", h.Get("X-Test"))
	assert.Equal(t, "zeokeel/t1", h.Get("User-Agent"))

	before := time.Now()
	require.NoError(t, ws.WriteText([]byte(`{"a":1}`)))
	b, binary, err := ws.ReadMessage()
	require.NoError(t, err)
	assert.False(t, binary)
	assert.Equal(t, `{"a":1}`, string(b))
	assert.False(t, ws.LastActivity().Before(before), "收到数据后应更新最近活动时间")

	require.NoError(t, ws.WriteBinary([]byte{0, 1, 2}))
	b, binary, err = ws.ReadMessage()
	require.NoError(t, err)
	assert.True(t, binary)
	assert.Equal(t, []byte{0, 1, 2}, b)

	require.NoError(t, ws.Ping(), "发送 ping 帧不应出错（服务端自动回 pong）")
	require.NoError(t, ws.WriteText([]byte("after-ping")))
	b, _, err = ws.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "after-ping", string(b), "ping 之后数据帧仍正常")
}

func TestDialWebSocket_TLS(t *testing.T) {
	srv := httptest.NewTLSServer(echoWS(t, nil))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	c, err := New(Options{TLSConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}})
	require.NoError(t, err)
	ws, err := c.DialWebSocket(context.Background(), "wss"+strings.TrimPrefix(srv.URL, "https"), nil)
	require.NoError(t, err)
	defer ws.Close()
	require.NoError(t, ws.WriteText([]byte("hi")))
	b, _, err := ws.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "hi", string(b))
}

func TestDialWebSocket_RejectsOtherSchemes(t *testing.T) {
	c, err := New(Options{})
	require.NoError(t, err)
	_, err = c.DialWebSocket(context.Background(), "http://example.com/", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ws")
}

func TestDialWebSocket_HandshakeRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	c, err := New(Options{})
	require.NoError(t, err)
	_, err = c.DialWebSocket(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.Error(t, err)
}

func TestDialWebSocket_ClosedByPeer(t *testing.T) {
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) { _ = ws.Close() }))
	defer srv.Close()
	c, err := New(Options{})
	require.NoError(t, err)
	ws, err := c.DialWebSocket(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer ws.Close()
	_, _, err = ws.ReadMessage()
	require.Error(t, err)
}

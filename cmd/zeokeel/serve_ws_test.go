package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/websocket"

	"github.com/zeokeel/zeokeel/internal/obs"
	"github.com/zeokeel/zeokeel/internal/web"
)

// 浏览器插件桥（/browser/bridge）经与 serve 相同的处理链（读超时 → 访问日志 → 安全头 → 路由）完成 WebSocket 握手：
// v1.0.2 的访问日志包装层不支持 Hijack，握手 panic，插件始终连不上（bridge 自身的测试直接用它的 Handler，没有覆盖）。
func TestServeChainWebSocketUpgrade(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	headers, err := web.SecurityHeaders("")
	require.NoError(t, err)
	inner := http.NewServeMux()
	inner.Handle("/browser/bridge", websocket.Server{
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
		Handler: func(ws *websocket.Conn) {
			var s string
			if websocket.Message.Receive(ws, &s) == nil {
				_ = websocket.Message.Send(ws, "echo:"+s)
			}
		},
	})
	outer := http.NewServeMux()
	outer.Handle("/", headers(inner))
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = newHTTPServer(obs.HTTPMiddleware(log, nil, outer), log)
	srv.Start()
	defer srv.Close()

	ws, err := websocket.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/browser/bridge", "", "chrome-extension://zeokeel")
	require.NoError(t, err, "WebSocket 握手")
	defer ws.Close()
	require.NoError(t, websocket.Message.Send(ws, "hi"))
	var got string
	require.NoError(t, websocket.Message.Receive(ws, &got))
	require.Equal(t, "echo:hi", got)
}

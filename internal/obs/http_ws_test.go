package obs

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/websocket"
)

// 访问日志中间件包装的 ResponseWriter 必须支持 Hijack：浏览器插件桥接（/browser/ws）等 WebSocket 升级
// 直接对 ResponseWriter 做 http.Hijacker 类型断言，不支持时握手 panic、插件始终连不上。
func TestHTTPMiddleware_WebSocketUpgrade(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	echo := websocket.Handler(func(ws *websocket.Conn) {
		var s string
		if err := websocket.Message.Receive(ws, &s); err == nil {
			_ = websocket.Message.Send(ws, "echo:"+s)
		}
	})
	srv := httptest.NewServer(HTTPMiddleware(log, nil, echo))
	defer srv.Close()

	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	ws, err := websocket.Dial(url, "", srv.URL)
	require.NoError(t, err)
	require.NoError(t, websocket.Message.Send(ws, "hi"))
	var got string
	require.NoError(t, websocket.Message.Receive(ws, &got))
	require.Equal(t, "echo:hi", got)
	require.NoError(t, ws.Close())
}

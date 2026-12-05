// DevTools WebSocket tunnel from the authenticated Host route to the Worker's
// CDP endpoint (DSH host/plugin.ts `registerUpgrade` handler, which forwards the
// upgrade over a raw TCP socket with the `sec-websocket-*` headers).
//
// 偏差: DSH re-implements the HTTP upgrade by hand on a socket pair. Go accepts
// the browser socket and dials the Worker endpoint as a client, then relays
// frames, which yields the same observable tunnel without header rewriting.

package inspector

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/coder/websocket"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// timeSleepMs is DSH's `setTimeout(fn, ms)` for polling waits.
func timeSleepMs(ms int) {
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

// proxyWebSocket tunnels one authenticated DevTools socket to the Worker CDP
// endpoint.
func proxyWebSocket(socket *webserver.UpgradeSocket, request *http.Request, target *url.URL) error {
	client, err := websocket.Accept(socket, request, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return nil
	}
	defer func() { _ = client.CloseNow() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream, _, err := websocket.Dial(ctx, target.String(), &websocket.DialOptions{
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		_ = client.Close(websocket.StatusTryAgainLater, "inspector CDP endpoint is unavailable")
		return nil
	}
	defer func() { _ = upstream.CloseNow() }()
	client.SetReadLimit(int64(MaxCdpFrameBytes))
	upstream.SetReadLimit(int64(MaxCdpFrameBytes))

	relay := func(from *websocket.Conn, to *websocket.Conn, done chan<- struct{}) {
		defer func() { done <- struct{}{} }()
		for {
			kind, data, err := from.Read(ctx)
			if err != nil {
				cancel()
				return
			}
			if err := to.Write(ctx, kind, data); err != nil {
				cancel()
				return
			}
		}
	}
	done := make(chan struct{}, 2)
	go relay(client, upstream, done)
	go relay(upstream, client, done)
	<-done
	return nil
}

// MaxCdpFrameBytes bounds one DevTools or Worker frame in the tunnel.
const MaxCdpFrameBytes = 32 * 1024 * 1024

package browser

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// dialRaw 与 dial 相同，另外返回底层连接，用来按帧手写分片消息（浏览器会把大消息拆成多帧发送）。
func (e *bridgeEnv) dialRaw(sessionID string) (*testExtension, net.Conn) {
	e.t.Helper()
	cfg, err := websocket.NewConfig(e.wsURL(sessionID), "chrome-extension://test-extension-id")
	if err != nil {
		e.t.Fatalf("NewConfig: %v", err)
	}
	u, _ := url.Parse(e.srv.URL)
	raw, err := tls.Dial("tcp", u.Host, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		e.t.Fatalf("tls.Dial: %v", err)
	}
	ws, err := websocket.NewClient(cfg, raw)
	if err != nil {
		e.t.Fatalf("NewClient: %v", err)
	}
	e.t.Cleanup(func() { _ = ws.Close() })
	return &testExtension{t: e.t, conn: ws}, raw
}

// sendFragmented 把一条文本消息按 chunk 字节拆成首帧（text）+ 续帧（continuation），最后一帧置 FIN；客户端帧必须带掩码。
func (x *testExtension) sendFragmented(raw net.Conn, msg string, chunk int) {
	x.t.Helper()
	x.writeMu.Lock()
	defer x.writeMu.Unlock()
	data := []byte(msg)
	for i := 0; i < len(data); i += chunk {
		end := min(i+chunk, len(data))
		var b0 byte
		if i == 0 {
			b0 = 0x1
		}
		if end == len(data) {
			b0 |= 0x80
		}
		hdr := []byte{b0}
		n := end - i
		switch {
		case n < 126:
			hdr = append(hdr, 0x80|byte(n))
		case n <= 0xffff:
			hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
		default:
			hdr = append(hdr, 0x80|127)
			hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
		}
		key := make([]byte, 4)
		_, _ = rand.Read(key)
		hdr = append(hdr, key...)
		payload := make([]byte, n)
		for j := range payload {
			payload[j] = data[i+j] ^ key[j%4]
		}
		if _, err := raw.Write(append(hdr, payload...)); err != nil {
			return // 服务端已断开（如超大消息被拒），由调用方断言结果
		}
	}
}

// issue #5：截图结果约 2MB，浏览器会拆成多帧发送；服务端必须按 FIN 拼回整条消息，不能当成非法消息吊销会话。
func TestWSSFragmentedInboundMessage(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info := env.startSession("")
	ext, raw := env.dialRaw(info.SessionID)
	ext.auth(info.Token)
	call := startPageAction(t, env.bridge, PageActionRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-1",
		TabID: testTabID, ExpectedOrigin: testOrigin + "/", Action: "read", Args: json.RawMessage(`{"mode":"outline"}`)})
	m := ext.expectType("pageAction", 2*time.Second)
	big := strings.Repeat("A", 2*1024*1024)
	b, _ := json.Marshal(map[string]any{"type": "pageActionResult", "requestId": m["requestId"], "ok": true, "action": "read",
		"tabId": testTabID, "url": testPageURL, "title": "CRM", "data": map[string]any{"image": big}})
	ext.sendFragmented(raw, string(b), 128*1024)
	res, err := call.wait(t)
	if err != nil {
		t.Fatalf("分片消息应拼回后正常处理: %v", err)
	}
	if !strings.Contains(string(res.Data), big[:1000]) || len(res.Data) < len(big) {
		t.Fatalf("结果数据不完整: %d 字节", len(res.Data))
	}
	// 连接仍可用：再来一条小的分片消息
	call2 := startPageAction(t, env.bridge, PageActionRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-1",
		TabID: testTabID, ExpectedOrigin: testOrigin + "/", Action: "read", Args: json.RawMessage(`{}`)})
	m2 := ext.expectType("pageAction", 2*time.Second)
	b2, _ := json.Marshal(map[string]any{"type": "pageActionResult", "requestId": m2["requestId"], "ok": true, "action": "read",
		"tabId": testTabID, "url": testPageURL, "data": map[string]any{}})
	ext.sendFragmented(raw, string(b2), 7)
	if _, err := call2.wait(t); err != nil {
		t.Fatal(err)
	}
}

// 分片拼接后总长超过 4MB 仍按超大消息处理（吊销会话）。
func TestWSSFragmentedOversizedMessage(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info := env.startSession("")
	ext, raw := env.dialRaw(info.SessionID)
	ext.auth(info.Token)
	huge := `{"type":"ping","pad":"` + strings.Repeat("a", MaxMessageBytes+1024) + `"}`
	ext.sendFragmented(raw, huge, 1024*1024)
	ext.expectClosed(3 * time.Second)
	waitFor(t, 3*time.Second, "超大分片消息吊销会话", func() bool { return env.bridge.sessionCount() == 0 })
}

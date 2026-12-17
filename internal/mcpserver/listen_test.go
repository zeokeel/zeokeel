package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/run"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("超时等待：%s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDiscover_ListChangedOnlyForTools(t *testing.T) {
	e := newEnv(t)
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "server/discover", nil, nil)
	caps, _ := json.Marshal(r.rpc["result"].(map[string]any)["capabilities"])
	var c struct {
		Tools     map[string]any `json:"tools"`
		Prompts   map[string]any `json:"prompts"`
		Resources map[string]any `json:"resources"`
	}
	_ = json.Unmarshal(caps, &c)
	if c.Tools["listChanged"] != true || c.Prompts == nil || c.Prompts["listChanged"] == true ||
		c.Resources == nil || c.Resources["listChanged"] == true || c.Resources["subscribe"] == true {
		t.Fatalf("capabilities = %s", caps)
	}
}

func TestSubscriptionsListen_ToolsListChanged(t *testing.T) {
	e := newEnv(t)
	got := make(chan struct{}, 4)
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { got <- struct{}{} },
	})
	waitFor(t, "listen 注册", func() bool { return e.h.listeners.count("crm") == 1 })

	e.h.SnapshotChanged(t.Context(), "erp", 9) // 其他应用不通知
	select {
	case <-got:
		t.Fatal("收到其他应用的通知")
	case <-time.After(100 * time.Millisecond):
	}
	e.h.SnapshotChanged(t.Context(), "crm", 42)
	select {
	case <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("未收到 notifications/tools/list_changed")
	}
	_ = cs.Close()
	waitFor(t, "listen 注销", func() bool { return e.h.listeners.count("crm") == 0 })
}

// listenRaw 发送 subscriptions/listen，返回读取 SSE 消息的函数与关闭函数。
func listenRaw(t *testing.T, e *env, filter map[string]any) (next func() map[string]any, closeFn func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	params := map[string]any{"notifications": filter, "_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion":    v2026,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "raw", "version": "1"},
	}}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "subscriptions/listen", "params": params})
	req, _ := http.NewRequestWithContext(ctx, "POST", e.srv.URL+"/mcp/apps/crm", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer t-read")
	req.Header.Set("MCP-Protocol-Version", v2026)
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	msgs := make(chan map[string]any, 8)
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	run.Go(ctx, "sse-reader", func(context.Context) error {
		defer close(done)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data:"); ok {
				var m map[string]any
				if json.Unmarshal([]byte(strings.TrimSpace(d)), &m) == nil {
					msgs <- m
				}
			}
		}
		close(msgs)
		return nil
	}, nil)
	next = func() map[string]any {
		select {
		case m := <-msgs:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("等待 SSE 消息超时")
		}
		return nil
	}
	return next, cancel
}

func TestSubscriptionsListen_Raw(t *testing.T) {
	e := newEnv(t)
	next, closeFn := listenRaw(t, e, map[string]any{"toolsListChanged": true, "promptsListChanged": true})
	ack := next()
	if ack["method"] != "notifications/subscriptions/acknowledged" {
		t.Fatalf("first message = %v", ack)
	}
	n, _ := json.Marshal(ack["params"].(map[string]any)["notifications"])
	if string(n) != `{"toolsListChanged":true}` {
		t.Fatalf("acknowledged = %s（只接受 toolsListChanged）", n)
	}
	waitFor(t, "listen 注册", func() bool { return e.h.listeners.count("crm") == 1 })
	e.h.SnapshotChanged(t.Context(), "crm", 43)
	m := next()
	if m["method"] != "notifications/tools/list_changed" {
		t.Fatalf("message = %v", m)
	}
	closeFn()
	waitFor(t, "listen 注销", func() bool { return e.h.listeners.count("crm") == 0 })
}

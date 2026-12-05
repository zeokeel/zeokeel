// Real-payload evidence for scoped-waterfall forwarding: the dispatch is the
// production `agent.Waterfall` (the same call user-approval's answerer chain
// makes), the payload is the real `ApprovalRequestEvent` struct, and the frame
// crosses the real Gateway and Remote mux. DSH forwards the live request
// object; the Go projection is asserted field by field here.

package remotes

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
)

// forwardedStream dials the mux with the session cookie and opens `$events`.
func forwardedStream(t *testing.T, c *e2eComposition) (send func(string), read func() string, clientID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	ws := "ws" + strings.TrimPrefix(strings.TrimSuffix(c.info.BaseURL, "/"), "http") + gateway.RemoteStreamMuxPath
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {c.cookie}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	send = func(text string) {
		t.Helper()
		if err := conn.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	read = func() string {
		t.Helper()
		kind, data, err := conn.Read(ctx)
		if err != nil || kind != websocket.MessageText {
			t.Fatalf("read: %v", err)
		}
		return string(data)
	}
	send(`{"type":"open","streamId":"events","endpoint":"$events","payload":{"args":{}}}`)
	ready := read()
	match := regexp.MustCompile(`"clientId":"([0-9a-f-]{36})"`).FindStringSubmatch(ready)
	if match == nil {
		t.Fatalf("ready: %s", ready)
	}
	return send, read, match[1]
}

// TestForwardsARealApprovalRequest is the live-shape replacement for the
// hand-built request map: a real scoped dispatch of the real payload reaches a
// Remote client with the DSH request fields, and the Host chain continues when
// the client delegates.
func TestForwardsARealApprovalRequest(t *testing.T) {
	c := composeE2E(t)
	subject := agenttest.New(c.root, "approval-agent", "")
	_, read, clientID := forwardedStream(t, c)
	answered := make(chan error, 1)
	outcome := make(chan userapproval.ApprovalOutcome, 1)
	go func() {
		result, err := agent.Waterfall(agent.AgentEvents(c.root, subject, nil), context.Background(),
			userapproval.EventRequest,
			userapproval.ApprovalRequestEvent{Agent: subject, ToolName: "shell", CallID: "call-7"},
			func(context.Context) (userapproval.ApprovalOutcome, error) {
				return userapproval.OutcomeUnavailable, nil
			})
		outcome <- result
		answered <- err
	}()
	frame := read()
	match := regexp.MustCompile(`^\{"type":"item","streamId":"events","value":\{"type":"waterfall","event":"approval/request","eventId":"([0-9a-f-]{36})","agentId":"approval-agent","request":(\{.*\})\}\}$`).FindStringSubmatch(frame)
	if match == nil {
		t.Fatalf("waterfall frame: %s", frame)
	}
	request := match[2]
	for _, want := range []string{`"toolName":"shell"`, `"callId":"call-7"`} {
		if !strings.Contains(request, want) {
			t.Fatalf("request %s lacks %s", request, want)
		}
	}
	if strings.Contains(request, "Agent") || strings.Contains(request, "Signal") {
		t.Fatalf("request %s leaks the Go payload fields", request)
	}
	status, _, body := c.post(t, "/api/$events/result", envelope("$events/result",
		`{"clientId":"`+clientID+`","eventId":"`+match[1]+`","outcome":{"kind":"next"}}`), nil)
	if status != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("$events/result: %d %s", status, body)
	}
	select {
	case err := <-answered:
		if err != nil {
			t.Fatal(err)
		}
		if value := <-outcome; value != userapproval.OutcomeUnavailable {
			t.Fatalf("waterfall outcome %q", value)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waterfall never settled")
	}
}

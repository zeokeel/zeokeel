// Go-only test fixture for the manager: a local stdio MCP server (the same
// shape as the mcp-client e2e fixture, kept independent so this package's tests
// need no test-only export from it).

package mcpmanager

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestMain runs the fake server when this process is the child of a test.
func TestMain(m *testing.M) {
	if os.Getenv("ZEOKEEL_FAKE_MCP") == "1" {
		serveFakeServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// serveFakeServer answers the handful of methods the manager path needs.
func serveFakeServer() {
	writer := bufio.NewWriter(os.Stdout)
	reader := bufio.NewReaderSize(os.Stdin, 1<<16)
	flush := func() { _ = writer.Flush() }
	reply := func(id json.RawMessage, result any) {
		encoded, err := json.Marshal(result)
		if err != nil {
			return
		}
		frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": json.RawMessage(encoded)})
		if err != nil {
			return
		}
		_, _ = writer.Write(append(frame, '\n'))
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			continue
		}
		switch message.Method {
		case "initialize":
			var request struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(message.Params, &request)
			reply(message.ID, map[string]any{
				"protocolVersion": request.ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "manager-fake", "version": "1.0.0"},
			})
		case "notifications/initialized", "notifications/cancelled":
		case "tools/list":
			reply(message.ID, map[string]any{"tools": []any{
				map[string]any{"name": "ping", "description": "Ping.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
			}})
		case "tools/call":
			reply(message.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": "pong"}}})
		case "ping":
			reply(message.ID, map[string]any{})
		default:
			if len(message.ID) > 0 {
				frame, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(message.ID),
					"error": map[string]any{"code": -32601, "message": "Method not found: " + message.Method}})
				_, _ = writer.Write(append(frame, '\n'))
			}
		}
		flush()
	}
}

// TestFakeServerNeverRuns is the child's -test.run target (intercepted above).
func TestFakeServerNeverRuns(t *testing.T) {}

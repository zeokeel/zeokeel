// Go-only test fixture: a local stdio MCP server that stands in for
// @modelcontextprotocol/server-everything (the server DSH's e2e uses),
// simplified to the methods this port speaks.
//
// The test binary re-executes itself with ZEOKEEL_FAKE_MCP set; TestMain routes
// that invocation into serveFakeServer and never returns to the test runner.

package mcpclient

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// Fake server modes (ZEOKEEL_FAKE_MCP_MODE).
const (
	fakeModeBasic     = "basic"
	fakeModePaginated = "paginated"
	fakeModeCrash     = "crash"
	fakeModeNoTools   = "no-tools"
)

// fakePNG is the 1x1 transparent PNG the image tool returns.
const fakePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg=="

type fakeServer struct {
	mode string

	mu        sync.Mutex
	cancelled map[string]bool
	extra     bool
	writer    *bufio.Writer
}

// TestMain runs the fake server when this process is the child of a test.
func TestMain(m *testing.M) {
	if os.Getenv("ZEOKEEL_FAKE_MCP") == "1" {
		serveFakeServer(os.Getenv("ZEOKEEL_FAKE_MCP_MODE"))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// serveFakeServer runs the fake server loop on stdin/stdout until EOF.
func serveFakeServer(mode string) {
	if mode == "" {
		mode = fakeModeBasic
	}
	server := &fakeServer{mode: mode, cancelled: map[string]bool{}, writer: bufio.NewWriter(os.Stdout)}
	reader := bufio.NewReaderSize(os.Stdin, 1<<16)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			server.flush()
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var message struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			continue
		}
		server.handle(message.Method, message.ID, message.Params)
		server.flush()
	}
}

func (s *fakeServer) flush() { _ = s.writer.Flush() }

func (s *fakeServer) reply(id json.RawMessage, result any) {
	encoded, err := json.Marshal(result)
	if err != nil {
		return
	}
	frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": json.RawMessage(encoded)})
	if err != nil {
		return
	}
	_, _ = s.writer.Write(append(frame, '\n'))
}

func (s *fakeServer) replyError(id json.RawMessage, code int, message string) {
	frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id),
		"error": map[string]any{"code": code, "message": message}})
	if err != nil {
		return
	}
	_, _ = s.writer.Write(append(frame, '\n'))
}

func (s *fakeServer) notify(method string, params any) {
	frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return
	}
	_, _ = s.writer.Write(append(frame, '\n'))
}

func (s *fakeServer) handle(method string, id json.RawMessage, params json.RawMessage) {
	switch method {
	case "initialize":
		var request struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &request)
		capabilities := map[string]any{"tools": map[string]any{"listChanged": true},
			"resources": map[string]any{}, "prompts": map[string]any{}}
		if s.mode == fakeModeNoTools {
			capabilities = map[string]any{"resources": map[string]any{}}
		}
		s.reply(id, map[string]any{
			"protocolVersion": request.ProtocolVersion,
			"capabilities":    capabilities,
			"serverInfo":      map[string]any{"name": "fake-everything", "version": "2026.8.31"},
			"instructions":    "Fake server instructions.",
		})
	case "notifications/initialized":
	case "notifications/cancelled":
		var cancellation struct {
			RequestID json.RawMessage `json:"requestId"`
			Reason    string          `json:"reason"`
		}
		_ = json.Unmarshal(params, &cancellation)
		s.mu.Lock()
		s.cancelled[string(cancellation.RequestID)] = true
		s.mu.Unlock()
	case "ping":
		s.reply(id, map[string]any{})
	case "tools/list":
		s.toolsList(id, params)
	case "tools/call":
		s.toolsCall(id, params)
	case "resources/list":
		s.reply(id, map[string]any{"resources": []any{
			map[string]any{"uri": "fake://hello", "name": "hello", "mimeType": "text/plain"},
		}})
	case "resources/templates/list":
		s.reply(id, map[string]any{"resourceTemplates": []any{
			map[string]any{"uriTemplate": "fake://{name}", "name": "fake"},
		}})
	case "resources/read":
		var request struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(params, &request)
		if request.URI != "fake://hello" {
			s.replyError(id, -32602, "unknown resource: "+request.URI)
			return
		}
		s.reply(id, map[string]any{"contents": []any{map[string]any{"uri": request.URI, "mimeType": "text/plain", "text": "hello from fake"}}})
	case "prompts/list":
		s.reply(id, map[string]any{"prompts": []any{map[string]any{"name": "greet", "description": "Greet"}}})
	case "prompts/get":
		s.reply(id, map[string]any{"description": "Greet", "messages": []any{
			map[string]any{"role": "user", "content": map[string]any{"type": "text", "text": "hello"}},
		}})
	default:
		if len(id) > 0 {
			s.replyError(id, -32601, "Method not found: "+method)
		}
	}
}

func (s *fakeServer) toolsList(id json.RawMessage, params json.RawMessage) {
	var request struct {
		Cursor string `json:"cursor"`
	}
	_ = json.Unmarshal(params, &request)
	s.mu.Lock()
	extra := s.extra
	s.mu.Unlock()
	tools := []any{
		map[string]any{"name": "echo", "description": "Echo the message.\nSecond line.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"message": map[string]any{"type": "string"}}, "required": []string{"message"}}},
		map[string]any{"name": "fail", "description": "Always fails.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
		map[string]any{"name": "slow", "description": "Sleeps until cancelled.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
		map[string]any{"name": "picture", "description": "Returns an image.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
		map[string]any{"name": "crash", "description": "Exits the server process.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
		map[string]any{"name": "structured", "description": "Returns structured content.",
			"inputSchema":  map[string]any{"type": "object", "properties": map[string]any{}},
			"outputSchema": map[string]any{"type": "object", "properties": map[string]any{"count": map[string]any{"type": "number"}}, "required": []string{"count"}}},
	}
	if extra {
		tools = append(tools, map[string]any{"name": "added", "description": "Appears after a list change.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}})
	}
	if s.mode == fakeModePaginated && request.Cursor == "" {
		s.reply(id, map[string]any{"tools": tools[:2], "nextCursor": "page-2"})
		return
	}
	if s.mode == fakeModePaginated {
		s.reply(id, map[string]any{"tools": tools[2:]})
		return
	}
	s.reply(id, map[string]any{"tools": tools})
}

func (s *fakeServer) toolsCall(id json.RawMessage, params json.RawMessage) {
	var request struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(params, &request)
	switch request.Name {
	case "echo":
		var arguments struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(request.Arguments, &arguments)
		s.reply(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo: " + arguments.Message}}})
	case "fail":
		s.reply(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "boom"}}, "isError": true})
	case "slow":
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s.mu.Lock()
			cancelled := s.cancelled[string(id)]
			s.mu.Unlock()
			if cancelled {
				s.replyError(id, -32800, "Request cancelled")
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		s.reply(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "slow done"}}})
	case "picture":
		s.reply(id, map[string]any{"content": []any{
			map[string]any{"type": "image", "mimeType": "image/png", "data": fakePNG},
		}})
	case "structured":
		s.reply(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"count":1}`}},
			"structuredContent": map[string]any{"count": 1}})
	case "crash":
		os.Exit(9)
	case "add":
		s.mu.Lock()
		s.extra = true
		s.mu.Unlock()
		s.notify("notifications/tools/list_changed", map[string]any{})
		s.reply(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "added"}}})
	default:
		s.replyError(id, -32602, fmt.Sprintf("unknown tool: %s", request.Name))
	}
}

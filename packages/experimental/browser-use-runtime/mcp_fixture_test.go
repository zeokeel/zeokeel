// Go-only test fixture: the private stdio MCP browser server the DSH spec
// ships as `tests/mcp-fixture.mjs`. Every process owns independent state, and
// it appends one NDJSON record per lifecycle event so a test can observe the
// processes that started and stopped.
//
// The fixture is this test binary re-executed (`-test.run=TestMcpFixtureProcess`),
// which keeps the tests Node-free and avoids a second build step.

package browseruseruntime

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fixtureEnv marks a re-executed test binary as the fixture server.
const fixtureEnv = "ZEOKEEL_BROWSER_MCP_TEST_FIXTURE"

// fixtureRecord is one NDJSON lifecycle record.
type fixtureRecord struct {
	Event string `json:"event"`
	PID   int    `json:"pid"`
	Name  string `json:"name,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
}

// TestMcpFixtureProcess is the fixture server: it serves MCP over stdin/stdout
// until stdin closes. It is not a real test and is skipped in a normal run.
func TestMcpFixtureProcess(t *testing.T) {
	root := os.Getenv(fixtureEnv)
	if root == "" {
		t.Skip("fixture server: only runs when re-executed by the browser tests")
	}
	mode := os.Getenv(fixtureEnv + "_MODE")
	server := &fixtureServer{root: root, mode: mode, counter: map[string]int{}}
	server.run()
}

// fixtureServer is the MCP state of one fixture process.
type fixtureServer struct {
	root string
	mode string

	mu       sync.Mutex
	counter  map[string]int
	recorded []fixtureRecord
	out      *bufio.Writer
}

// record appends one lifecycle record.
func (s *fixtureServer) record(event string, values ...fixtureRecord) {
	s.mu.Lock()
	entry := fixtureRecord{Event: event, PID: os.Getpid()}
	if len(values) > 0 {
		entry.Name = values[0].Name
	}
	cwd, _ := os.Getwd()
	entry.Cwd = cwd
	s.mu.Unlock()
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	file, err := os.OpenFile(filepath.Join(s.root, "events.ndjson"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.Write(append(line, '\n'))
}

// run serves requests until stdin closes.
func (s *fixtureServer) run() {
	s.out = bufio.NewWriter(os.Stdout)
	s.record("start")
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			continue
		}
		if len(request.ID) == 0 {
			// Notifications carry no answer.
			continue
		}
		s.handle(request.ID, request.Method, request.Params)
	}
	s.record("exit")
}

// reply writes one JSON-RPC result.
func (s *fixtureServer) reply(id json.RawMessage, result any) {
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": result})
	if err != nil {
		return
	}
	s.mu.Lock()
	_, _ = s.out.Write(append(payload, '\n'))
	_ = s.out.Flush()
	s.mu.Unlock()
}

// replyError writes one JSON-RPC error.
func (s *fixtureServer) replyError(id json.RawMessage, code int, message string) {
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id),
		"error": map[string]any{"code": code, "message": message}})
	if err != nil {
		return
	}
	s.mu.Lock()
	_, _ = s.out.Write(append(payload, '\n'))
	_ = s.out.Flush()
	s.mu.Unlock()
}

// handle serves one request.
func (s *fixtureServer) handle(id json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case "initialize":
		s.record("initialize")
		if s.mode == "fail" {
			os.Exit(1)
		}
		if s.mode == "hold" {
			return
		}
		s.reply(id, map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
			"serverInfo":      map[string]any{"name": "browser-fixture", "version": "1"},
			"instructions":    "BROWSER_FIXTURE_INSTRUCTION: use this Session browser.",
		})
	case "ping":
		s.reply(id, map[string]any{})
	case "tools/list":
		s.reply(id, map[string]any{"tools": []any{
			map[string]any{
				"name":        "visit",
				"description": "Visit the fixture page.",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"label": map[string]any{"type": "string"}},
					"required":   []any{"label"}, "additionalProperties": false,
				},
			},
			map[string]any{
				"name": "disconnect", "description": "Disconnect the fixture.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			},
			map[string]any{
				"name": "pid", "description": "Report this fixture process and its counter.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			},
		}})
	case "tools/call":
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(params, &call)
		s.record("call", fixtureRecord{Name: call.Name})
		if call.Name == "disconnect" {
			os.Exit(0)
		}
		if call.Name == "pid" {
			s.mu.Lock()
			counter := s.counter["visit"]
			s.mu.Unlock()
			s.reply(id, map[string]any{
				"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("pid %d: %d", os.Getpid(), counter)}},
			})
			return
		}
		s.mu.Lock()
		s.counter["visit"]++
		counter := s.counter["visit"]
		s.mu.Unlock()
		label, _ := call.Arguments["label"].(string)
		s.reply(id, map[string]any{
			"content":           []any{map[string]any{"type": "text", "text": fmt.Sprintf("Visit %d: %s", counter, label)}},
			"structuredContent": map[string]any{"counter": counter, "pid": os.Getpid()},
		})
	case "resources/list":
		s.record("resource", fixtureRecord{Name: method})
		s.reply(id, map[string]any{"resources": []any{
			map[string]any{"uri": "browser-fixture://state", "name": "Browser state"},
		}})
	case "resources/templates/list":
		s.record("resource", fixtureRecord{Name: method})
		s.reply(id, map[string]any{"resourceTemplates": []any{}})
	case "resources/read":
		s.record("resource", fixtureRecord{Name: method})
		s.mu.Lock()
		counter := s.counter["visit"]
		s.mu.Unlock()
		payload, _ := json.Marshal(map[string]any{"counter": counter, "pid": os.Getpid()})
		s.reply(id, map[string]any{"contents": []any{
			map[string]any{"uri": "browser-fixture://state", "text": string(payload)},
		}})
	default:
		s.replyError(id, -32601, "Legacy browser fixture does not implement "+method)
	}
}

// fixtureEvents reads the fixture's NDJSON lifecycle log.
func fixtureEvents(t *testing.T, root string) []fixtureRecord {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "events.ndjson"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	records := []fixtureRecord{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var record fixtureRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("fixture record %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

// allFixtureProcessesExited reports whether every started fixture process is
// gone. A closed transport may reap its child by signal, which never records
// an `exit` line, so liveness is probed instead.
func allFixtureProcessesExited(t *testing.T, root string) bool {
	t.Helper()
	if !fixtureProcessLivenessAvailable() {
		t.Skip("POSIX process liveness (kill(pid, 0) and /proc) is unavailable on this platform")
	}
	for _, record := range fixtureEvents(t, root) {
		if record.Event != "start" {
			continue
		}
		if processAlive(record.PID) {
			return false
		}
	}
	return true
}

// countEvents counts the lifecycle records of one event name.
func countEvents(t *testing.T, root, event string) int {
	t.Helper()
	count := 0
	for _, record := range fixtureEvents(t, root) {
		if record.Event == event {
			count++
		}
	}
	return count
}

// Port of DSH packages/lsp/lsp-stdio/tests/fixture-server.ts: a scriptable
// fake LSP server over stdio. The test binary re-executes itself with
// LSP_FAKE_SERVER=1 to act as the server (Node is not required). Behavior is
// driven by the same LSP_FAKE_* env vars as DSH's fixture, plus
// LSP_FAKE_IGNORE_TERM (ignore SIGTERM; DSH uses a separate script).

package lspstdio

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("LSP_FAKE_SERVER") == "1" {
		runFakeServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var contentLengthPattern = regexp.MustCompile(`(?i)content-length:\s*(\d+)`)

type fakeServer struct {
	mu              sync.Mutex
	serverRequestID int
	pending         map[int]string
}

func envJSON(name string, fallback any) any {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return fallback
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return fallback
	}
	return value
}

func markExit(event string) {
	if marker := os.Getenv("LSP_FAKE_EXIT_MARKER"); marker != "" {
		appendFile(marker, event+"\n")
	}
}

func appendFile(path, text string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = f.WriteString(text)
		_ = f.Close()
	}
}

func (s *fakeServer) send(message map[string]any) {
	message["jsonrpc"] = "2.0"
	body, _ := json.Marshal(message)
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(body), body)
}

func runFakeServer() {
	s := &fakeServer{serverRequestID: 10_000, pending: map[int]string{}}
	terms := make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)
	go func() {
		for range terms {
			if os.Getenv("LSP_FAKE_IGNORE_TERM") == "1" {
				markExit("IGNORED_TERM")
				continue
			}
			markExit("TERM")
			os.Exit(0)
		}
	}()
	reader := bufio.NewReader(os.Stdin)
	for {
		header := ""
		for !strings.HasSuffix(header, "\r\n\r\n") {
			b, err := reader.ReadByte()
			if err != nil {
				// stdin ended: Node's event loop empties and the process exits.
				os.Exit(0)
			}
			header += string(b)
		}
		match := contentLengthPattern.FindStringSubmatch(header)
		if match == nil {
			continue
		}
		length, _ := strconv.Atoi(match[1])
		body := make([]byte, length)
		if _, err := io.ReadFull(reader, body); err != nil {
			os.Exit(0)
		}
		var message map[string]any
		_ = json.Unmarshal(body, &message)
		if s.handle(message) {
			// Pause stdin: stop consuming but stay alive (DSH keeps an interval).
			for {
				time.Sleep(time.Hour)
			}
		}
	}
}

func resultFor(method string) any {
	switch method {
	case "textDocument/definition":
		return envJSON("LSP_FAKE_DEF", nil)
	case "textDocument/references":
		return envJSON("LSP_FAKE_REFS", nil)
	case "textDocument/implementation":
		return envJSON("LSP_FAKE_IMPL", nil)
	case "textDocument/hover":
		if echo, ok := os.LookupEnv("LSP_FAKE_ECHO_ENV"); ok {
			if value, ok := os.LookupEnv(echo); ok {
				return map[string]any{"contents": value}
			}
			return map[string]any{"contents": "<" + echo + " unset>"}
		}
		return envJSON("LSP_FAKE_HOVER", nil)
	}
	return nil
}

// handle processes one frame; it returns true when stdin should pause.
func (s *fakeServer) handle(message map[string]any) bool {
	id, hasID := message["id"]
	method, hasMethod := message["method"].(string)
	if !hasMethod && hasID {
		n, _ := id.(float64)
		s.mu.Lock()
		kind, ok := s.pending[int(n)]
		delete(s.pending, int(n))
		s.mu.Unlock()
		if ok {
			reply, _ := json.Marshal(map[string]any{"result": message["result"], "error": message["error"]})
			fmt.Fprintf(os.Stderr, "REPLY %s %s\n", kind, reply)
		}
		return false
	}
	switch {
	case method == "initialize":
		if os.Getenv("LSP_FAKE_GARBAGE") == "1" {
			s.mu.Lock()
			fmt.Fprint(os.Stdout, "this is not a framed message\r\n")
			s.mu.Unlock()
		}
		enc := "utf-16"
		if v, ok := os.LookupEnv("LSP_FAKE_ENCODING"); ok {
			enc = v
		}
		capabilities := map[string]any{
			"positionEncoding":       enc,
			"textDocumentSync":       envJSON("LSP_FAKE_SYNC", 1.0),
			"definitionProvider":     true,
			"referencesProvider":     true,
			"implementationProvider": true,
			"hoverProvider":          true,
		}
		if extra, ok := envJSON("LSP_FAKE_CAPS", map[string]any{}).(map[string]any); ok {
			for k, v := range extra {
				capabilities[k] = v
			}
		}
		s.send(map[string]any{"id": id, "result": map[string]any{"capabilities": capabilities}})
	case method == "shutdown":
		if os.Getenv("LSP_FAKE_NO_SHUTDOWN") == "1" {
			return false
		}
		s.send(map[string]any{"id": id, "result": nil})
	case method == "exit":
		markExit("EXIT")
		if delay, _ := strconv.Atoi(os.Getenv("LSP_FAKE_EXIT_DELAY_MS")); delay > 0 {
			time.Sleep(time.Duration(delay) * time.Millisecond)
		}
		markExit("CLEAN")
		os.Exit(0)
	case method == "textDocument/didOpen":
		if os.Getenv("LSP_FAKE_CRASH_ON_OPEN") == "1" {
			os.Exit(1)
		}
		if marker := os.Getenv("LSP_FAKE_OPEN_MARKER"); marker != "" {
			params, _ := message["params"].(map[string]any)
			doc, _ := params["textDocument"].(map[string]any)
			text, _ := json.Marshal(doc["text"])
			appendFile(marker, string(text)+"\n")
		}
		if kind, ok := os.LookupEnv("LSP_FAKE_ON_OPEN"); ok {
			s.emitServerRequest(kind)
		}
	case method == "initialized":
		pause := os.Getenv("LSP_FAKE_PAUSE_STDIN_AFTER_INITIALIZED") == "1"
		if marker := os.Getenv("LSP_FAKE_INITIALIZED_MARKER"); marker != "" {
			appendFile(marker, "INITIALIZED\n")
		}
		return pause
	case method == "textDocument/didClose":
	case strings.HasPrefix(method, "textDocument/"):
		if os.Getenv("LSP_FAKE_HANG") == "1" {
			return false
		}
		if os.Getenv("LSP_FAKE_ERROR") == "1" {
			s.send(map[string]any{"id": id, "error": map[string]any{"code": -32000, "message": "server refused the request"}})
		} else {
			if marker := os.Getenv("LSP_FAKE_REQUEST_MARKER"); marker != "" {
				params, _ := json.Marshal(message["params"])
				appendFile(marker, string(params)+"\n")
			}
			s.send(map[string]any{"id": id, "result": resultFor(method)})
		}
		if os.Getenv("LSP_FAKE_EXIT_AFTER_REPLY") == "1" {
			go func() {
				time.Sleep(20 * time.Millisecond)
				os.Exit(0)
			}()
		}
	default:
		if hasID {
			s.send(map[string]any{"id": id, "result": nil})
		}
	}
	return false
}

func (s *fakeServer) emitServerRequest(kind string) {
	if kind == "notification" {
		s.send(map[string]any{"method": "window/logMessage", "params": map[string]any{"type": 3, "message": "hello"}})
		return
	}
	s.mu.Lock()
	id := s.serverRequestID
	s.serverRequestID++
	s.mu.Unlock()
	method := "window/showMessageRequest"
	switch kind {
	case "configuration":
		method = "workspace/configuration"
	case "applyEdit":
		method = "workspace/applyEdit"
	case "lifecycle":
		method = "client/registerCapability"
	}
	params := map[string]any{}
	if kind == "configuration" {
		params = map[string]any{"items": []any{map[string]any{"section": "a"}, map[string]any{"section": "b"}}}
	}
	s.mu.Lock()
	s.pending[id] = method
	s.mu.Unlock()
	s.send(map[string]any{"id": id, "method": method, "params": params})
}

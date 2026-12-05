// Go-only: the MCP stdio server the two browser providers can use instead of
// the pinned Node packages. It speaks MCP over stdin/stdout and offers the
// subset of the upstream chrome-devtools-mcp (or Playwright MCP) catalog this
// port implements, driving Chromium through the CDP client in `cdp.go`.

package browsermcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
)

// Protocol and server identity.
const (
	// LatestProtocolVersion is the newest revision this server negotiates.
	LatestProtocolVersion = "2025-06-18"
	// ServerName is the `serverInfo.name` reported to clients.
	ServerName = "zeokeel-browser-mcp"
	// ServerVersion is the `serverInfo.version` reported to clients.
	ServerVersion = "0.2.3-alpha.3"
)

// SupportedProtocolVersions are the revisions `initialize` accepts.
var SupportedProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05", "2024-10-07"}

// JSON-RPC error codes (MCP SDK ProtocolErrorCode).
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Dialect selects the upstream tool catalog and its names.
type Dialect string

// The supported dialects.
const (
	// DialectChromeDevTools serves the chrome-devtools-mcp names.
	DialectChromeDevTools Dialect = "chrome-devtools"
	// DialectPlaywright serves the Playwright MCP names.
	DialectPlaywright Dialect = "playwright"
)

// Options configure one server run.
type Options struct {
	// Dialect selects the tool catalog.
	Dialect Dialect
	// Headless launches Chromium without a window.
	Headless bool
	// Isolated accepts the upstream `--isolated` flag (this server always
	// launches a disposable profile when it launches at all).
	Isolated bool
	// ExecutablePath is the configured Chromium.
	ExecutablePath string
	// Endpoint attaches to an externally owned browser instead of launching.
	Endpoint string
}

// Config is the resolved server configuration.
type Config struct {
	Options Options
	// In and Out are the transport streams.
	In  io.Reader
	Out io.Writer
}

// Server is one MCP connection with its lazily started browser.
type Server struct {
	options Options

	writeMu sync.Mutex
	out     io.Writer

	browserMu sync.Mutex
	browser   *Browser

	mu       sync.Mutex
	inflight map[string]context.CancelCauseFunc
	closed   bool
}

// NewServer builds a server for one transport.
func NewServer(options Options) *Server {
	return &Server{options: options, inflight: map[string]context.CancelCauseFunc{}}
}

// ParseArgs reads the upstream flags this server understands. Both providers'
// argv shapes are accepted so the built-in server can replace either pinned
// package: chrome-devtools' `--isolated --headless=<bool> --executable-path
// --browser-url --ws-endpoint --no-usage-statistics` and Playwright's
// `--browser chromium --isolated --headless --executable-path --cdp-endpoint`.
func ParseArgs(args []string) (Options, error) {
	options := Options{Dialect: DialectChromeDevTools, Headless: true}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		next := func() (string, error) {
			if index+1 >= len(args) {
				return "", fmt.Errorf("the flag %s requires a value", arg)
			}
			index++
			return args[index], nil
		}
		switch {
		case arg == "--dialect":
			value, err := next()
			if err != nil {
				return Options{}, err
			}
			if Dialect(value) != DialectChromeDevTools && Dialect(value) != DialectPlaywright {
				return Options{}, fmt.Errorf("the dialect %q is not supported", value)
			}
			options.Dialect = Dialect(value)
		case arg == "--headless":
			options.Headless = true
		case arg == "--headless=true":
			options.Headless = true
		case arg == "--headless=false":
			options.Headless = false
		case arg == "--isolated":
			options.Isolated = true
		case arg == "--no-usage-statistics":
			// The built-in server never reports usage statistics.
		case arg == "--executable-path":
			value, err := next()
			if err != nil {
				return Options{}, err
			}
			options.ExecutablePath = value
		case strings.HasPrefix(arg, "--executable-path="):
			options.ExecutablePath = strings.TrimPrefix(arg, "--executable-path=")
		case arg == "--browser-url", arg == "--ws-endpoint", arg == "--cdp-endpoint":
			value, err := next()
			if err != nil {
				return Options{}, err
			}
			options.Endpoint = value
		case strings.HasPrefix(arg, "--browser-url="), strings.HasPrefix(arg, "--ws-endpoint="), strings.HasPrefix(arg, "--cdp-endpoint="):
			if equals := strings.Index(arg, "="); equals >= 0 {
				options.Endpoint = arg[equals+1:]
			}
		case arg == "--browser":
			// Playwright's engine selection: only Chromium is served.
			if _, err := next(); err != nil {
				return Options{}, err
			}
		default:
			return Options{}, fmt.Errorf("the option %q is not supported by the built-in browser MCP server", arg)
		}
	}
	return options, nil
}

// Serve runs the MCP loop until stdin closes: newline-delimited JSON-RPC, one
// goroutine per request, and every in-flight request settled before the
// transport ends.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	s.out = out
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), maxFrameBytes)
	var wait sync.WaitGroup
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		// A line that is not JSON is skipped, as the MCP SDK's reader does.
		if !json.Valid(line) {
			continue
		}
		frame := append(json.RawMessage(nil), line...)
		wait.Add(1)
		go func() {
			defer wait.Done()
			s.dispatch(frame)
		}()
	}
	wait.Wait()
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		s.shutdown()
		return err
	}
	s.shutdown()
	return nil
}

// maxFrameBytes bounds one unterminated inbound line.
const maxFrameBytes = 4 * 1024 * 1024

// shutdown closes the browser after the transport ends.
func (s *Server) shutdown() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.browserMu.Lock()
	browser := s.browser
	s.browser = nil
	s.browserMu.Unlock()
	if browser != nil {
		browser.Close()
	}
}

// dispatch handles one inbound message.
func (s *Server) dispatch(raw json.RawMessage) {
	var request struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		s.writeError(nil, CodeParseError, "Parse error")
		return
	}
	if request.Method == "" {
		return
	}
	if len(request.ID) == 0 {
		s.notify(request.Method, request.Params)
		return
	}
	s.answer(request.ID, request.Method, request.Params)
}

// notify handles one client notification.
func (s *Server) notify(method string, params json.RawMessage) {
	if method != "notifications/cancelled" {
		return
	}
	var cancelled struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if err := json.Unmarshal(params, &cancelled); err != nil {
		return
	}
	key := string(cancelled.RequestID)
	s.mu.Lock()
	cancel := s.inflight[key]
	s.mu.Unlock()
	if cancel != nil {
		cancel(errors.New("request cancelled"))
	}
}

// answer serves one request.
func (s *Server) answer(id json.RawMessage, method string, params json.RawMessage) {
	key := string(id)
	ctx, cancel := context.WithCancelCause(context.Background())
	s.mu.Lock()
	s.inflight[key] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inflight, key)
		s.mu.Unlock()
		cancel(nil)
	}()

	switch method {
	case "initialize":
		s.writeResult(id, s.initialize(params))
	case "ping":
		s.writeResult(id, map[string]any{})
	case "tools/list":
		s.writeResult(id, map[string]any{"tools": s.catalog()})
	case "tools/call":
		s.callTool(ctx, id, params)
	case "resources/list":
		s.writeResult(id, map[string]any{"resources": []any{}, "resourceTemplates": []any{}})
	case "prompts/list":
		s.writeResult(id, map[string]any{"prompts": []any{}})
	default:
		s.writeError(id, CodeMethodNotFound, "Method not found: "+method)
	}
}

// initialize answers the handshake.
func (s *Server) initialize(params json.RawMessage) map[string]any {
	var request struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &request)
	version := request.ProtocolVersion
	supported := false
	for _, candidate := range SupportedProtocolVersions {
		if candidate == version {
			supported = true
			break
		}
	}
	if !supported {
		version = LatestProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": ServerName, "version": ServerVersion},
	}
}

// toolCall is one `tools/call` request.
type toolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// callTool serves one tool call.
func (s *Server) callTool(ctx context.Context, id json.RawMessage, params json.RawMessage) {
	var call toolCall
	if err := json.Unmarshal(params, &call); err != nil || call.Name == "" {
		s.writeError(id, CodeInvalidParams, "Invalid params: a tool name is required")
		return
	}
	definition, ok := catalogFor(s.options.Dialect)[call.Name]
	if !ok {
		s.writeToolError(id, fmt.Sprintf("unknown tool %q", call.Name))
		return
	}
	text, err := s.invoke(ctx, definition, call.Arguments)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			// A cancelled request is never answered (MCP SDK semantics).
			return
		}
		s.writeToolError(id, err.Error())
		return
	}
	s.writeResult(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
}

// invoke runs one tool.
func (s *Server) invoke(ctx context.Context, definition toolDefinition, arguments json.RawMessage) (string, error) {
	browser, err := s.browserFor(ctx)
	if err != nil {
		return "", err
	}
	return definition.run(ctx, browser, arguments)
}

// browserFor returns the browser, starting it on first use.
func (s *Server) browserFor(ctx context.Context) (*Browser, error) {
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	if s.browser != nil {
		return s.browser, nil
	}
	var browser *Browser
	var err error
	if s.options.Endpoint != "" {
		browser, err = Attach(ctx, s.options.Endpoint)
	} else {
		browser, err = Start(ctx, LaunchOptions{
			Headless:       s.options.Headless,
			ExecutablePath: s.options.ExecutablePath,
			Isolated:       s.options.Isolated,
		})
	}
	if err != nil {
		return nil, err
	}
	s.browser = browser
	return browser, nil
}

// writeResult writes one JSON-RPC result frame.
func (s *Server) writeResult(id json.RawMessage, result any) {
	s.writeFrame(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": result})
}

// writeError writes one JSON-RPC error frame.
func (s *Server) writeError(id json.RawMessage, code int, message string) {
	frame := map[string]any{"jsonrpc": "2.0", "error": map[string]any{"code": code, "message": message}}
	if len(id) > 0 {
		frame["id"] = json.RawMessage(id)
	} else {
		frame["id"] = nil
	}
	s.writeFrame(frame)
}

// writeToolError writes a tool-level failure (an `isError` result, as the MCP
// SDK's tools do).
func (s *Server) writeToolError(id json.RawMessage, message string) {
	s.writeResult(id, map[string]any{
		"content": []any{map[string]any{"type": "text", "text": "Error: " + message}},
		"isError": true,
	})
}

// writeFrame writes one newline-delimited JSON frame.
func (s *Server) writeFrame(frame map[string]any) {
	encoded, err := json.Marshal(frame)
	if err != nil {
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.out == nil {
		return
	}
	_, _ = s.out.Write(append(encoded, '\n'))
	if flusher, ok := s.out.(interface{ Flush() error }); ok {
		_ = flusher.Flush()
	}
}

// catalog lists this server's tools in a stable order.
func (s *Server) catalog() []any {
	catalog := catalogFor(s.options.Dialect)
	names := make([]string, 0, len(catalog))
	for name := range catalog {
		names = append(names, name)
	}
	sort.Strings(names)
	tools := make([]any, 0, len(names))
	for _, name := range names {
		definition := catalog[name]
		tools = append(tools, map[string]any{
			"name":        name,
			"description": definition.description,
			"inputSchema": definition.schema,
		})
	}
	return tools
}

// HiddenCommand serves the hidden `__browser-mcp` subcommand: it runs the
// built-in MCP server over stdin/stdout.
func HiddenCommand(args []string, in io.Reader, out io.Writer, errOut io.Writer) (int, bool) {
	if len(args) == 0 || args[0] != Subcommand {
		return 0, false
	}
	options, err := ParseArgs(args[1:])
	if err != nil {
		fmt.Fprintln(errOut, "zeokeel __browser-mcp: "+err.Error())
		return 2, true
	}
	server := NewServer(options)
	if err := server.Serve(in, out); err != nil {
		fmt.Fprintln(errOut, "zeokeel __browser-mcp: "+err.Error())
		return 1, true
	}
	return 0, true
}

// Subcommand is the hidden entry point name (DSH has no equivalent: its
// browser servers are npm executables).
const Subcommand = "__browser-mcp"

// stdinFromCmdline is the launcher-provided stdin end signal the server does
// not need: the decode loop ends on EOF.
var _ = cmdline.AppReadyName

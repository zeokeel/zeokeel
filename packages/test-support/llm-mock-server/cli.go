// Port of DSH packages/test-support/llm-mock-server/src/cli.ts and src/bin.ts.
//
// Dependency-free CLI parsing for the standalone mock LLM server, plus the
// process wrapper's JSONL telemetry loop. DSH's bin.ts is a thin
// process/signal shim, so the Go counterpart lives here as RunCLI instead of a
// separate executable sub-package (the package exports no installable binary,
// as DSH's README states).

package llmmockserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// ConnectionRefusedBehavior is the listener-lifecycle behavior understood
// only by the standalone CLI.
const ConnectionRefusedBehavior = "connection_refused"

// DefaultListenDelayMs is the CLI's default unavailable interval when
// `connection_refused` starts the sequence.
const DefaultListenDelayMs = 750

// CLIConfig is the parsed CLI configuration, including a pre-listen
// unavailable interval.
type CLIConfig struct {
	// Server are the server options after removing the lifecycle-only
	// `connection_refused` entry.
	Server Options
	// ListenDelayMs is the delay before binding the model port.
	ListenDelayMs int
	// StartsUnavailable reports whether the original sequence requested a
	// true pre-listen refusal phase.
	StartsUnavailable bool
}

// CLI parse result kinds.
const (
	// CLIKindHelp is `dsh-llm-mock-server --help`.
	CLIKindHelp = "help"
	// CLIKindRun is a validated run configuration.
	CLIKindRun = "run"
)

// CLIParseResult is the result of parsing the standalone server arguments.
type CLIParseResult struct {
	Kind   string
	Config CLIConfig
}

// MockLlmCLIUsage is DSH's command usage text.
const MockLlmCLIUsage = `Usage: dsh-llm-mock-server [options]

Required:
  --sequence <a,b,...>       Ordered behaviors; connection_refused is allowed first

Listener:
  --host <host>              Default 127.0.0.1
  --port <port>              Default 8000; required and nonzero for connection_refused
  --api-key <token>          Validate exact Bearer token when present
  --listen-delay-ms <ms>     Unavailable interval (default 750 with connection_refused)
  --repeat-last              Repeat the final request behavior after exhaustion
  --seed <uint32>            Reproduce random selections
  --random-weights <a=n,...> Relative weights for concrete behaviors

Response:
  --success-text <text>
  --partial-text <text>
  --reasoning-text <text>
  --chunk-size <count>
  --chunk-delay-ms <ms>
  --disconnect-delay-ms <ms>
  --retry-after-ms <ms>
  --request-id <id>
  --tool-name <name>
  --tool-arguments <json>

Other:
  --help
`

// cliStringOptions are the value-taking flags, in DSH's documented order.
var cliStringOptions = map[string]bool{
	"sequence": true, "host": true, "port": true, "api-key": true,
	"listen-delay-ms": true, "seed": true, "random-weights": true,
	"success-text": true, "partial-text": true, "reasoning-text": true,
	"chunk-size": true, "chunk-delay-ms": true, "disconnect-delay-ms": true,
	"retry-after-ms": true, "request-id": true, "tool-name": true,
	"tool-arguments": true,
}

// numberValue parses a finite number.
func numberValue(option, value string) (float64, error) {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return 0, fmt.Errorf("dsh-llm-mock-server: %s must be a finite number", option)
	}
	return parsed, nil
}

// boundedIntegerValue parses an integer within [min, max].
func boundedIntegerValue(option, value string, min, max int) (int, error) {
	parsed, err := numberValue(option, value)
	if err != nil {
		return 0, err
	}
	if parsed != math.Trunc(parsed) || parsed < float64(min) || parsed > float64(max) {
		return 0, fmt.Errorf("dsh-llm-mock-server: %s must be an integer between %d and %d", option, min, max)
	}
	return int(parsed), nil
}

// parseSequence splits `--sequence` and validates the lifecycle entry.
func parseSequence(raw string) (bool, []string, error) {
	parts := strings.Split(raw, ",")
	entries := make([]string, 0, len(parts))
	for _, part := range parts {
		entry := strings.TrimSpace(part)
		if entry == "" {
			return false, nil, errors.New("dsh-llm-mock-server: --sequence must contain non-empty comma-separated behaviors")
		}
		entries = append(entries, entry)
	}
	startsUnavailable := entries[0] == ConnectionRefusedBehavior
	for _, entry := range entries[1:] {
		if entry == ConnectionRefusedBehavior {
			return false, nil, errors.New("dsh-llm-mock-server: connection_refused is allowed only as the first behavior")
		}
	}
	requestEntries := entries
	if startsUnavailable {
		requestEntries = entries[1:]
	}
	if len(requestEntries) == 0 {
		return false, nil, errors.New("dsh-llm-mock-server: connection_refused must be followed by a request behavior")
	}
	known := behaviorSet()
	for _, entry := range requestEntries {
		if !known[entry] {
			return false, nil, fmt.Errorf("dsh-llm-mock-server: unknown behavior %q", entry)
		}
	}
	return startsUnavailable, requestEntries, nil
}

// parseRandomWeights splits `--random-weights`.
func parseRandomWeights(raw string) (RandomWeights, error) {
	weights := RandomWeights{}
	seen := map[string]bool{}
	known := behaviorSet()
	for _, entry := range strings.Split(raw, ",") {
		parts := strings.Split(entry, "=")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return nil, errors.New("dsh-llm-mock-server: --random-weights expects behavior=weight comma-separated entries")
		}
		behavior := parts[0]
		if !known[behavior] || behavior == BehaviorRandom {
			return nil, fmt.Errorf("dsh-llm-mock-server: random weight requires a concrete behavior, got %q", behavior)
		}
		if seen[behavior] {
			return nil, fmt.Errorf("dsh-llm-mock-server: duplicate random weight for %q", behavior)
		}
		seen[behavior] = true
		weight, err := numberValue("--random-weights", parts[1])
		if err != nil {
			return nil, err
		}
		weights = append(weights, RandomWeight{Behavior: behavior, Weight: weight})
	}
	return weights, nil
}

// cliTokens parses argv into option values, reproducing the observable parts
// of node:util `parseArgs`'s strict mode messages.
func cliTokens(argv []string) (map[string]string, map[string]bool, error) {
	values := map[string]string{}
	flags := map[string]bool{}
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		if !strings.HasPrefix(token, "--") {
			return nil, nil, fmt.Errorf("Unexpected argument '%s'", token)
		}
		name := strings.TrimPrefix(token, "--")
		inline := ""
		hasInline := false
		if cut, rest, found := strings.Cut(name, "="); found {
			name, inline, hasInline = cut, rest, true
		}
		switch {
		case name == "help":
			flags["help"] = true
		case name == "repeat-last":
			if hasInline {
				return nil, nil, fmt.Errorf("Option '--repeat-last' does not take an argument")
			}
			flags["repeat-last"] = true
		case cliStringOptions[name]:
			if !hasInline {
				if index+1 >= len(argv) || strings.HasPrefix(argv[index+1], "--") {
					return nil, nil, fmt.Errorf("Option '--%s <value>' argument missing", name)
				}
				index++
				inline = argv[index]
			}
			values[name] = inline
		default:
			return nil, nil, fmt.Errorf("Unknown option '--%s'", name)
		}
	}
	return values, flags, nil
}

// ParseCLIArgs parses standalone server arguments without starting a process
// or listener.
func ParseCLIArgs(argv []string) (CLIParseResult, error) {
	for _, token := range argv {
		if token == "--help" {
			return CLIParseResult{Kind: CLIKindHelp}, nil
		}
	}
	values, flags, err := cliTokens(argv)
	if err != nil {
		return CLIParseResult{}, err
	}
	server := Options{}
	port := 8000
	if raw, ok := values["port"]; ok {
		parsed, err := numberValue("--port", raw)
		if err != nil {
			return CLIParseResult{}, err
		}
		port = int(parsed)
	}
	server.Port = port
	if raw, ok := values["host"]; ok {
		server.Host = raw
	}
	if raw, ok := values["api-key"]; ok {
		server.APIKey = raw
	}
	listenDelayMs := 0
	hasListenDelay := false
	if raw, ok := values["listen-delay-ms"]; ok {
		listenDelayMs, err = boundedIntegerValue("--listen-delay-ms", raw, 0, MaxTimerDelayMS)
		if err != nil {
			return CLIParseResult{}, err
		}
		hasListenDelay = true
	}
	server.RepeatLast = flags["repeat-last"]
	if raw, ok := values["seed"]; ok {
		parsed, err := numberValue("--seed", raw)
		if err != nil {
			return CLIParseResult{}, err
		}
		seed, err := boundedIntegerValue("--seed", strconv.FormatFloat(parsed, 'f', -1, 64), 0, 0xffff_ffff)
		if err != nil {
			return CLIParseResult{}, err
		}
		value := uint32(seed)
		server.RandomSeed = &value
	}
	if raw, ok := values["random-weights"]; ok {
		weights, err := parseRandomWeights(raw)
		if err != nil {
			return CLIParseResult{}, err
		}
		server.RandomWeights = weights
	}
	textOption := func(name string, target *string) {
		if raw, ok := values[name]; ok {
			*target = raw
		}
	}
	textOption("success-text", &server.SuccessText)
	textOption("partial-text", &server.PartialText)
	textOption("reasoning-text", &server.ReasoningText)
	textOption("request-id", &server.RequestID)
	textOption("tool-name", &server.ToolName)
	textOption("tool-arguments", &server.ToolArguments)
	if raw, ok := values["chunk-size"]; ok {
		parsed, err := numberValue("--chunk-size", raw)
		if err != nil {
			return CLIParseResult{}, err
		}
		server.ChunkSize = int(parsed)
	}
	if raw, ok := values["chunk-delay-ms"]; ok {
		parsed, err := numberValue("--chunk-delay-ms", raw)
		if err != nil {
			return CLIParseResult{}, err
		}
		server.ChunkDelayMs, server.ChunkDelaySet = int(parsed), true
	}
	if raw, ok := values["disconnect-delay-ms"]; ok {
		parsed, err := numberValue("--disconnect-delay-ms", raw)
		if err != nil {
			return CLIParseResult{}, err
		}
		server.DisconnectDelayMs, server.DisconnectDelaySet = int(parsed), true
	}
	if raw, ok := values["retry-after-ms"]; ok {
		parsed, err := numberValue("--retry-after-ms", raw)
		if err != nil {
			return CLIParseResult{}, err
		}
		server.RetryAfterMs, server.RetryAfterSet = int(parsed), true
	}

	rawSequence, ok := values["sequence"]
	if !ok {
		return CLIParseResult{}, errors.New("dsh-llm-mock-server: --sequence is required")
	}
	startsUnavailable, sequence, err := parseSequence(rawSequence)
	if err != nil {
		return CLIParseResult{}, err
	}
	server.Sequence = sequence
	if startsUnavailable && server.Port == 0 {
		return CLIParseResult{}, errors.New("dsh-llm-mock-server: connection_refused requires an explicit nonzero --port")
	}
	if !startsUnavailable && hasListenDelay {
		return CLIParseResult{}, errors.New("dsh-llm-mock-server: --listen-delay-ms requires connection_refused first in --sequence")
	}
	hasRandom := false
	for _, entry := range sequence {
		if entry == BehaviorRandom {
			hasRandom = true
		}
	}
	if !hasRandom && (server.RandomSeed != nil || server.RandomWeights != nil) {
		return CLIParseResult{}, errors.New("dsh-llm-mock-server: --seed and --random-weights require random in --sequence")
	}
	config := CLIConfig{Server: server, StartsUnavailable: startsUnavailable}
	if startsUnavailable {
		if hasListenDelay {
			config.ListenDelayMs = listenDelayMs
		} else {
			config.ListenDelayMs = DefaultListenDelayMs
		}
	}
	return CLIParseResult{Kind: CLIKindRun, Config: config}, nil
}

// RunCLI parses argv and runs the standalone server, writing DSH's JSONL
// telemetry to stdout until ctx is cancelled (bin.ts's SIGINT/SIGTERM
// handling). It returns the process exit code.
func RunCLI(ctx context.Context, argv []string, stdout, stderr io.Writer) int {
	parsed, err := ParseCLIArgs(argv)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n\n%s", err, MockLlmCLIUsage)
		return 1
	}
	if parsed.Kind == CLIKindHelp {
		fmt.Fprint(stdout, MockLlmCLIUsage)
		return 0
	}
	config := parsed.Config
	host := config.Server.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := config.Server.Port
	if port == 0 {
		port = 8000
	}
	encode := func(value any) {
		encoded, err := json.Marshal(value)
		if err != nil {
			return
		}
		fmt.Fprintf(stdout, "%s\n", encoded)
	}
	if config.StartsUnavailable {
		encode(map[string]any{
			"type": "unavailable", "baseURL": fmt.Sprintf("http://%s:%d/v1", host, port),
			"listenDelayMs": config.ListenDelayMs,
		})
		timer := time.NewTimer(time.Duration(config.ListenDelayMs) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 130
		case <-timer.C:
		}
	}
	options := config.Server
	options.OnEvent = func(event ServerEvent) { encode(event) }
	server, err := Start(options)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	encode(map[string]any{
		"type": "ready", "baseURL": server.BaseURL + "/v1", "randomSeed": server.RandomSeed,
	})
	<-ctx.Done()
	_ = server.Close()
	return 0
}

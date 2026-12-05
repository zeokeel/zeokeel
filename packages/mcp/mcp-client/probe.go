// Port of DSH packages/mcp/mcp-client/src/probe.ts: one-shot MCP server probe
// (connect, read the server identity, list tools, close). Nothing registers on
// the tool registry and no serverName is reserved.

package mcpclient

import (
	"context"
	"encoding/json"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// Default probe budgets.
const (
	// DefaultProbeTimeoutMs bounds the whole probe.
	DefaultProbeTimeoutMs = 10_000
	// ProbeMaxPages bounds a cursor loop.
	ProbeMaxPages = 16
	// ProbeMaxToolNames caps the returned list.
	ProbeMaxToolNames = 512
)

// McpProbeOptions are one probe's options.
type McpProbeOptions struct {
	// TimeoutMs bounds the whole probe (connect + listing).
	TimeoutMs *float64
	// MaxPages caps listing pages before the result is truncated.
	MaxPages *int
	// MaxToolNames caps the retained raw tool names.
	MaxToolNames *int
	// Signal aborts the in-flight probe.
	Signal context.Context
}

// resolveProbeOptions validates the options.
func resolveProbeOptions(options McpProbeOptions) (float64, int, int, context.Context, error) {
	timeoutMs := float64(DefaultProbeTimeoutMs)
	if options.TimeoutMs != nil {
		timeoutMs = *options.TimeoutMs
	}
	maxPages := ProbeMaxPages
	if options.MaxPages != nil {
		maxPages = *options.MaxPages
	}
	maxToolNames := ProbeMaxToolNames
	if options.MaxToolNames != nil {
		maxToolNames = *options.MaxToolNames
	}
	if timeoutMs <= 0 || timeoutMs > float64(1<<53) {
		return 0, 0, 0, nil, NewMcpLocalError("probeServer: timeoutMs must be a positive finite number", CodeRequestFailed, nil)
	}
	if maxPages < 1 {
		return 0, 0, 0, nil, NewMcpLocalError("probeServer: maxPages must be a positive safe integer", CodeRequestFailed, nil)
	}
	if maxToolNames < 1 {
		return 0, 0, 0, nil, NewMcpLocalError("probeServer: maxToolNames must be a positive safe integer", CodeRequestFailed, nil)
	}
	signal := options.Signal
	if signal == nil {
		signal = context.Background()
	}
	return timeoutMs, maxPages, maxToolNames, signal, nil
}

// ProbeServer probes a server without registering tools or reserving its
// namespace.
func ProbeServer(ctx cordis.Context, config Config, options McpProbeOptions) (McpProbeResult, error) {
	timeoutMs, maxPages, maxToolNames, signal, err := resolveProbeOptions(options)
	if err != nil {
		return McpProbeResult{}, err
	}
	binding, err := NewMcpTemplateBinding(ctx, config)
	if err != nil {
		return McpProbeResult{}, err
	}
	startedAt := time.Now()
	remaining := func() *float64 {
		left := timeoutMs - float64(time.Since(startedAt).Milliseconds())
		return &left
	}
	client := NewClient(ProbeClientName, ProbeClientVersion)
	probeCtx, cancel := context.WithCancel(signal)
	defer cancel()
	generation := NewMcpGeneration(client, probeCtx, config.CloseTimeoutMs, func(err error) string {
		return binding.Diagnostic(err, "cleanup")
	})
	stage := ProbeStageConnect
	var authorizationFailure *McpAuthorizationRequired
	if config.Transport == TransportHTTP && config.OAuth != nil {
		client.SetOnError(func(err error) {
			if failure, ok := OAuthFailure(err); ok {
				authorizationFailure = failure
				cancel()
			}
		})
	}
	var result McpProbeResult
	fail := func(err error, stage string) {
		message := binding.Diagnostic(err, stage)
		if signal.Err() != nil {
			message = "probe aborted"
		}
		result.Failure = &McpProbeFailure{OK: false, Stage: stage, Message: message,
			DurationMs: float64(time.Since(startedAt).Milliseconds())}
	}
	resolved, err := RunValue(generation, func(ctx context.Context) (Config, error) {
		return binding.Resolve(ctx)
	}, remaining())
	if err != nil {
		fail(err, stage)
	} else if config.Transport == TransportHTTP && resolved.OAuth != nil {
		creds, err := NewMcpOAuthCredentials(ctx, *resolved.OAuth)
		if err != nil {
			fail(err, stage)
		} else {
			grant, grantErr := creds.Read(generation.Ctx, resolved.URL)
			if grantErr != nil {
				fail(grantErr, stage)
			} else {
				binding.Remember(grant.Tokens.AccessToken)
				resolved.Headers["Authorization"] = "Bearer " + grant.Tokens.AccessToken
				result, err = probeConnected(generation, client, resolved, binding, stage, remaining, maxPages, maxToolNames, startedAt, authorizationFailure)
				if err != nil {
					fail(err, stage)
				}
			}
		}
	} else {
		result, err = probeConnected(generation, client, resolved, binding, stage, remaining, maxPages, maxToolNames, startedAt, authorizationFailure)
		if err != nil {
			fail(err, stage)
		}
	}
	result.Close = generation.Close(nil)
	return result, nil
}

// probeConnected connects, reads the identity, and lists the tools.
func probeConnected(generation *McpGeneration, client *Client, resolved Config, binding *McpTemplateBinding,
	stage string, remaining func() *float64, maxPages, maxToolNames int, startedAt time.Time,
	authorizationFailure *McpAuthorizationRequired) (McpProbeResult, error) {
	var result McpProbeResult
	if err := generation.Connect(resolved, remaining()); err != nil {
		return result, err
	}
	info := client.ServerInfo()
	stage = ProbeStageList
	toolNames := []string{}
	truncated := false
	if client.ServerCapabilities().Tools != nil {
		cursor := ""
		for page := 0; page < maxPages; page++ {
			params, err := cursorParams(cursor)
			if err != nil {
				return result, err
			}
			raw, err := RunValue(generation, func(ctx context.Context) (json.RawMessage, error) {
				return client.Request(ctx, "tools/list", params)
			}, remaining())
			if err != nil {
				return result, err
			}
			var listed ListToolsResult
			if err := json.Unmarshal(raw, &listed); err != nil {
				return result, &InvalidResultError{Message: "tools/list result is invalid: " + err.Error()}
			}
			for _, tool := range listed.Tools {
				if len(toolNames) >= maxToolNames {
					truncated = true
					break
				}
				toolNames = append(toolNames, tool.Name)
			}
			cursor = listed.NextCursor
			if cursor == "" || truncated {
				break
			}
			if page == maxPages-1 {
				truncated = true
			}
		}
	}
	if authorizationFailure != nil {
		return result, authorizationFailure
	}
	result.Success = &McpProbeSuccess{OK: true, ToolNames: toolNames, Truncated: truncated,
		DurationMs: float64(time.Since(startedAt).Milliseconds())}
	if info != nil {
		result.Success.ServerInfo = &McpServerInfo{Name: info.Name, Version: info.Version}
	}
	_ = stage
	_ = binding
	return result, nil
}

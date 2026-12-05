// Port of DSH packages/experimental/tool-session-query/src/index.ts.
//
// Model-facing, workspace-authorized session-history search and read tools.

package toolsessionquery

import (
	"context"
	"errors"
	"strconv"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by Loader diagnostics.
const Name = "tool-session-query"

// Inject is the capability services required by the model-facing consumer.
var Inject = []string{tools.ServiceName, systemprompt.ServiceName, sq.ServiceName, agent.ServiceName}

// DEFAULT_MAX_SEARCH_RESULTS is the default maximum number of authorized
// search hits returned by one call.
const DEFAULT_MAX_SEARCH_RESULTS = 100

// DEFAULT_SEARCH_TIMEOUT_MS is the default cooperative deadline for either
// full-text search tool.
const DEFAULT_SEARCH_TIMEOUT_MS = 30_000

// Config is the deployment-owned search count and timeout bounds (nil =
// default).
type Config struct {
	// MaxSearchResults is the maximum authorized hits returned by one search
	// call. Defaults to 100.
	MaxSearchResults *float64 `json:"maxSearchResults,omitempty"`
	// SearchTimeoutMs is the cooperative full-text search deadline in
	// milliseconds. Defaults to 30000.
	SearchTimeoutMs *float64 `json:"searchTimeoutMs,omitempty"`
}

// ConfigSchema is the Schemastery config for Loader defaults and generated
// configuration docs.
var ConfigSchema = z.Object(
	z.Field("maxSearchResults", z.Number().Step(1).Min(1).Default(float64(DEFAULT_MAX_SEARCH_RESULTS))),
	z.Field("searchTimeoutMs", z.Number().Step(1).Min(1).Max(timeout.MaxTimerDelayMs).Default(float64(DEFAULT_SEARCH_TIMEOUT_MS))),
)

type resolvedConfig struct {
	maxSearchResults int
	searchTimeoutMs  int
}

// PromptText is the shared model guidance section.
const PromptText = "Use session_search to find relevant work from prior sessions, or session_event_search to search earlier " +
	"events in one session. Search results are cursor-free and workspace-scoped. Follow a useful hit with " +
	"session_trace, session_event_trace, or session_event_read when you need lineage, relationships, or exact data."

// queryService is the subset of `ctx.sessionQuery` the tools consume; the
// concrete *sessionquery.SessionQueryEngine implements it.
type queryService interface {
	FilterSessions(signal context.Context, filters []sq.SessionResultFilter) ([]sq.SessionRecord, error)
	SearchSessions(signal context.Context, request sq.SessionSearchRequest) (sq.SessionSearchPage[sq.SessionSearchHit], error)
	SearchEvents(signal context.Context, request sq.SessionEventSearchRequest) (sq.SessionEventSearchPage, error)
	TraceSession(signal context.Context, sessionID session.SessionID) (*sq.SessionLineageTrace, error)
	TraceEvent(signal context.Context, request sq.SessionEventTraceRequest) (*sq.SessionEventTraceObservation, error)
	ReadEvent(signal context.Context, request sq.SessionEventReadRequest) (*sq.SessionEventWindow, error)
	ReadTitleSnapshots(signal context.Context, sessionIDs []session.SessionID) ([]sq.SessionTitleObservationResult, error)
}

var _ queryService = (*sq.SessionQueryEngine)(nil)

// Plugin is the Loader row `@deepseek-ai/dsh-tool-session-query` (a DSH
// namespace plugin: `name`, `inject`, `Config`, `apply`).
type Plugin struct {
	// wrap, when set, decorates the live service for each call (Go-only test
	// seam standing in for DSH specs that spy on `ctx.sessionQuery` methods).
	wrap func(*sq.SessionQueryEngine) queryService
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements DSH `export const inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate decodes the Loader config and applies it.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if value != nil {
		if err := z.Decode(value, &config); err != nil {
			return err
		}
	}
	return apply(ctx, config, p.wrap)
}

// Apply registers all five tools and their shared model guidance (DSH
// `apply`). Invalid configuration fails before anything is registered.
func Apply(ctx cordis.Context, config Config) error { return apply(ctx, config, nil) }

func textOutput[A any]() tools.DefineToolOutput[A, string] {
	return tools.DefineToolOutput[A, string]{
		Schema: tools.ValueSchemaSpec{Type: "string"},
		Render: func(_ A, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
	}
}

func alwaysConcurrent[A any](A) bool { return true }

func apply(ctx cordis.Context, config Config, wrap func(*sq.SessionQueryEngine) queryService) error {
	resolved, err := resolveConfig(config)
	if err != nil {
		return err
	}
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok || prompt == nil {
		return errors.New("tool-session-query: the systemPrompt service is unavailable")
	}
	registry, ok := cordis.Get(ctx, tools.Key)
	if !ok || registry == nil {
		return errors.New("tool-session-query: the tools service is unavailable")
	}
	retirement := "The session-query tool is no longer available. Its guidance no longer applies."
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:       "tool:session-query",
		Order:      prompt.GetSectionOrder("TOOL_SESSION_QUERY"),
		Text:       PromptText,
		Retirement: &retirement,
	}); err != nil {
		return err
	}
	ops := &operations{ctx: ctx, service: func() (queryService, error) {
		engine, ok := cordis.Get(ctx, sq.Key)
		if !ok || engine == nil {
			return nil, genericFailure()
		}
		if wrap != nil {
			return wrap(engine), nil
		}
		return engine, nil
	}}
	timeoutMs := float64(resolved.searchTimeoutMs)
	sessionSearch, err := tools.DefineTool(tools.DefineToolOptions[SessionSearchArgs, string]{
		Name:        "session_search",
		Description: "Search prior sessions in the caller workspace and return the strongest matching event from each session.",
		Parameters:  sessionSearchParameters,
		Output:      textOutput[SessionSearchArgs](),
		TimeoutMs:   timeoutMs,
		Execute: func(args SessionSearchArgs, exec *tools.ToolExecution) (string, error) {
			return ops.executeSessionSearch(args, exec, resolved.maxSearchResults)
		},
		PresentCall: presentSessionSearchCall,
	})
	if err != nil {
		return err
	}
	eventSearch, err := tools.DefineTool(tools.DefineToolOptions[EventSearchArgs, string]{
		Name:        "session_event_search",
		Description: "Search prior events in one authorized session; the current session excludes the step performing this call.",
		Parameters:  eventSearchParameters,
		Output:      textOutput[EventSearchArgs](),
		TimeoutMs:   timeoutMs,
		Execute: func(args EventSearchArgs, exec *tools.ToolExecution) (string, error) {
			return ops.executeEventSearch(args, exec, resolved.maxSearchResults)
		},
		PresentCall: presentEventSearchCall,
	})
	if err != nil {
		return err
	}
	sessionTrace, err := tools.DefineTool(tools.DefineToolOptions[SessionTargetArgs, string]{
		Name:              "session_trace",
		Description:       "Read the authorized session lineage around one session, including complete visible ancestor and descendant relationships.",
		Parameters:        tools.ParameterSchemaSpec{targetSessionParameter()},
		Output:            textOutput[SessionTargetArgs](),
		IsConcurrencySafe: alwaysConcurrent[SessionTargetArgs],
		Execute:           ops.executeSessionTrace,
		PresentCall:       presentSessionTraceCall,
	})
	if err != nil {
		return err
	}
	seqParameter := tools.Prop("seq", tools.ValueSchemaSpec{Type: "integer", Required: true, Description: "Target event sequence number."})
	eventTrace, err := tools.DefineTool(tools.DefineToolOptions[EventTargetArgs, string]{
		Name:              "session_event_trace",
		Description:       "Read every direct replacement and relationship to a cited source event for one event in an authorized session.",
		Parameters:        tools.ParameterSchemaSpec{targetSessionParameter(), seqParameter},
		Output:            textOutput[EventTargetArgs](),
		IsConcurrencySafe: alwaysConcurrent[EventTargetArgs],
		Execute:           ops.executeEventTrace,
		PresentCall: func(args EventTargetArgs) tools.ToolCallView {
			return presentEventTargetCall("Trace event", args.SessionID, args.Seq)
		},
	})
	if err != nil {
		return err
	}
	eventRead, err := tools.DefineTool(tools.DefineToolOptions[EventReadArgs, string]{
		Name:        "session_event_read",
		Description: "Read one full unabridged event and optional neighboring raw-event summaries from an authorized session.",
		Parameters: tools.ParameterSchemaSpec{
			targetSessionParameter(),
			seqParameter,
			tools.Prop("before", tools.ValueSchemaSpec{Type: "integer", Description: "Number of preceding raw events to summarize. Omit for none."}),
			tools.Prop("after", tools.ValueSchemaSpec{Type: "integer", Description: "Number of following raw events to summarize. Omit for none."}),
		},
		Output:            textOutput[EventReadArgs](),
		IsConcurrencySafe: alwaysConcurrent[EventReadArgs],
		Execute:           ops.executeEventRead,
		PresentCall: func(args EventReadArgs) tools.ToolCallView {
			return presentEventTargetCall("Read event", args.SessionID, args.Seq)
		},
	})
	if err != nil {
		return err
	}
	for _, definition := range []*tools.ToolDefinition{sessionSearch, eventSearch, sessionTrace, eventTrace, eventRead} {
		if _, err := registry.Register(ctx, definition); err != nil {
			return err
		}
	}
	return nil
}

func resolveConfig(config Config) (resolvedConfig, error) {
	maxSearchResults := float64(DEFAULT_MAX_SEARCH_RESULTS)
	if config.MaxSearchResults != nil {
		maxSearchResults = *config.MaxSearchResults
	}
	searchTimeoutMs := float64(DEFAULT_SEARCH_TIMEOUT_MS)
	if config.SearchTimeoutMs != nil {
		searchTimeoutMs = *config.SearchTimeoutMs
	}
	if !isSafeInteger(maxSearchResults) || maxSearchResults < 1 {
		return resolvedConfig{}, errors.New("tool-session-query: maxSearchResults must be a positive safe integer")
	}
	if !isSafeInteger(searchTimeoutMs) || searchTimeoutMs < 1 || searchTimeoutMs > timeout.MaxTimerDelayMs {
		return resolvedConfig{}, errors.New("tool-session-query: searchTimeoutMs must be a positive integer no greater than " +
			strconv.Itoa(timeout.MaxTimerDelayMs))
	}
	return resolvedConfig{maxSearchResults: int(maxSearchResults), searchTimeoutMs: int(searchTimeoutMs)}, nil
}

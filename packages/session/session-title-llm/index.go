// Port of DSH packages/session/session-title-llm/src/index.ts.

package sessiontitlellm

import (
	"context"
	"errors"
	"fmt"
	"math"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// RequestPurpose is the `LlmRequestPurposeMap` member for title calls.
const RequestPurpose = "session-title"

// MessageSourceKind is the `MessageSourceMap` member of the auxiliary user
// message.
const MessageSourceKind = "dsh-session-title-llm"

// EventTitleLlmRequest is the log-only pre-dispatch record of one
// session-title model request.
const EventTitleLlmRequest = "session/title-llm-request"

// SessionTitleTimeoutCode is the capability-owned timeout reason code for
// auxiliary title requests.
const SessionTitleTimeoutCode = "SESSION_TITLE_TIMEOUT"

// SessionTitleLlmRequestEventData is the exact model-visible request recorded
// before one auxiliary title dispatch. JSON member order matches DSH.
type SessionTitleLlmRequestEventData struct {
	// TitleProvider is the registered title-provider identity responsible for the request.
	TitleProvider sessiontitle.SessionTitleProviderId `json:"titleProvider"`
	// MessageSeqs are the exact human `user/message` seqs represented in Messages.
	MessageSeqs []session.SessionSeq `json:"messageSeqs"`
	// Route is the exact auxiliary LLM route.
	Route sessiontitle.SessionTitleModelIdentity `json:"route"`
	// System is the exact auxiliary system prompt.
	System string `json:"system"`
	// Messages is the exact auxiliary message list.
	Messages []llm.Message `json:"messages"`
	// MaxTokens is the exact auxiliary output-token cap.
	MaxTokens int `json:"maxTokens"`
	// ReasoningEffort is the resolved effort when recorded ("" = omitted).
	ReasoningEffort llm.ReasoningEffortID `json:"reasoningEffort,omitempty"`
}

// ResolvedSessionTitleLlmConfig is the validated immutable execution
// controls (DSH SessionTitleLlmConfig).
type ResolvedSessionTitleLlmConfig struct {
	// MaxInputBytes is the maximum UTF-8 bytes in the provider-prepared user input.
	MaxInputBytes int `json:"maxInputBytes"`
	// MaxOutputTokens is the output-token cap, independent of conversation requests.
	MaxOutputTokens int `json:"maxOutputTokens"`
	// TimeoutMs is the end-to-end auxiliary request deadline in milliseconds.
	TimeoutMs int `json:"timeoutMs"`
	// Provider is the optional explicit route; paired with Model (nil = absent).
	Provider *string `json:"provider,omitempty"`
	// Model is the optional explicit model id; paired with Provider (nil = absent).
	Model *string `json:"model,omitempty"`
}

// SessionTitleLlmConfigFields are the shared Loader field schemas with no
// library defaults, in DSH order.
func SessionTitleLlmConfigFields() []z.Prop {
	return []z.Prop{
		z.Field("maxInputBytes", z.Number().Step(1).Min(1).Required()),
		z.Field("maxOutputTokens", z.Number().Step(1).Min(1).Required()),
		z.Field("timeoutMs", z.Number().Step(1).Min(1).Max(timeout.MaxTimerDelayMs).Required()),
		z.Field("provider", z.String()),
		z.Field("model", z.String()),
	}
}

// SessionTitleLlmConfigSchema is the shared Loader schema with no library
// defaults.
var SessionTitleLlmConfigSchema = z.Object(SessionTitleLlmConfigFields()...)

// configKeys is the complete execution-control key set for direct
// construction validation.
var configKeys = map[string]bool{"maxInputBytes": true, "maxOutputTokens": true, "timeoutMs": true, "provider": true, "model": true}

// ConfigKeys lists the execution-control keys in DSH order.
var ConfigKeys = []string{"maxInputBytes", "maxOutputTokens", "timeoutMs", "provider", "model"}

func positiveInteger(config map[string]any, name string) (int, error) {
	var value float64
	ok := true
	switch number := config[name].(type) {
	case float64:
		value = number
	case int:
		value = float64(number)
	case int64:
		value = float64(number)
	default:
		ok = false
	}
	if !ok || value != math.Trunc(value) || value <= 0 || value > float64(math.MaxInt) {
		return 0, fmt.Errorf("session-title-llm: %s must be a positive integer", name)
	}
	return int(value), nil
}

// ResolveSessionTitleLlmConfig validates and detaches required execution
// controls from an untrusted plain configuration object (DSH
// resolveSessionTitleLlmConfig: unknown keys, non-integers, half route pairs,
// and empty overrides are rejected).
func ResolveSessionTitleLlmConfig(config map[string]any) (ResolvedSessionTitleLlmConfig, error) {
	if config == nil {
		return ResolvedSessionTitleLlmConfig{}, errors.New("session-title-llm: configuration is required")
	}
	for key := range config {
		if !configKeys[key] {
			return ResolvedSessionTitleLlmConfig{}, fmt.Errorf("session-title-llm: unknown config key \"%s\"", key)
		}
	}
	var resolved ResolvedSessionTitleLlmConfig
	var err error
	if resolved.MaxInputBytes, err = positiveInteger(config, "maxInputBytes"); err != nil {
		return ResolvedSessionTitleLlmConfig{}, err
	}
	if resolved.MaxOutputTokens, err = positiveInteger(config, "maxOutputTokens"); err != nil {
		return ResolvedSessionTitleLlmConfig{}, err
	}
	if resolved.TimeoutMs, err = positiveInteger(config, "timeoutMs"); err != nil {
		return ResolvedSessionTitleLlmConfig{}, err
	}
	if resolved.TimeoutMs > timeout.MaxTimerDelayMs {
		return ResolvedSessionTitleLlmConfig{}, fmt.Errorf("session-title-llm: timeoutMs must not exceed %d", timeout.MaxTimerDelayMs)
	}
	provider, hasProvider := config["provider"]
	model, hasModel := config["model"]
	hasProvider = hasProvider && provider != nil
	hasModel = hasModel && model != nil
	if hasProvider != hasModel {
		return ResolvedSessionTitleLlmConfig{}, errors.New("session-title-llm: provider and model must be supplied together")
	}
	if hasProvider {
		providerText, ok1 := provider.(string)
		modelText, ok2 := model.(string)
		if !ok1 || !ok2 || providerText == "" || modelText == "" {
			return ResolvedSessionTitleLlmConfig{}, errors.New("session-title-llm: provider and model overrides must be non-empty strings")
		}
		resolved.Provider, resolved.Model = &providerText, &modelText
	}
	return resolved, nil
}

// SessionTitleLlmPreparedRequest is provider-prepared model input,
// source-message attribution, and the provider-owned reasoning selector
// forwarded to PrepareCall.
type SessionTitleLlmPreparedRequest struct {
	// System is the exact system prompt supplied by the provider.
	System string
	// Input is the exact user message text, including any framing.
	Input string
	// MessageSeqs are the exact human `user/message` seqs represented by Input, in log order.
	MessageSeqs []session.SessionSeq
	// SelectReasoningEffort selects a supported effort id for the captured
	// route, or "" to use the route's normal default.
	SelectReasoningEffort func(model llm.LlmResolvedModelInfo) llm.ReasoningEffortID
}

// SessionTitleLlmResponse is the assembled auxiliary model response for one
// provider to interpret.
type SessionTitleLlmResponse struct {
	// Blocks are the assembled content blocks in stream order.
	Blocks []llm.ContentBlock
	// Finish is the terminal finish reason: stop, tool-calls, or max-tokens.
	Finish llm.FinishReason
	// Model is the exact auxiliary model route that produced the response.
	Model sessiontitle.SessionTitleModelIdentity
}

// FinishError is an operational terminal finish (`error` / `aborted`)
// raised with the failure's message and code.
type FinishError struct {
	Message string
	Code    string
}

func (e *FinishError) Error() string { return e.Message }

// resolveRoute resolves the explicit pair or the exact route captured from
// `request/header`.
func resolveRoute(config ResolvedSessionTitleLlmConfig, request sessiontitle.SessionTitleProviderRequest) (sessiontitle.SessionTitleModelIdentity, error) {
	if config.Provider != nil && config.Model != nil {
		return sessiontitle.SessionTitleModelIdentity{Provider: *config.Provider, Model: *config.Model}, nil
	}
	if request.Route == nil {
		return sessiontitle.SessionTitleModelIdentity{}, errors.New("session-title-llm: no logged request route is available; configure provider and model together")
	}
	return *request.Route, nil
}

// terminalFinish classifies one terminal finish reason: operational failures
// are errors; every other terminal kind is returned for the provider.
func terminalFinish(finish llm.FinishReason) (llm.FinishReason, error) {
	switch finish.Kind {
	case llm.FinishStop, llm.FinishToolCalls, llm.FinishMaxTokens:
		return finish, nil
	case llm.FinishError, llm.FinishAborted:
		failure := llm.LlmFailure{}
		if finish.Failure != nil {
			failure = *finish.Failure
		}
		return llm.FinishReason{}, &FinishError{Message: failure.Message, Code: failure.Code}
	}
	return llm.FinishReason{}, fmt.Errorf("unexpected FinishReason: %s", finish.Kind)
}

func aborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// ExecuteSessionTitleLlm executes one prepared auxiliary title request.
//
// The provider owns the system prompt, user input, reasoning selection, and
// output interpretation. This function owns route preparation, the final
// input byte limit, the output-token cap, the end-to-end deadline,
// cancellation, the exact `session/title-llm-request` record, and stream
// assembly. ctx must expose the `llm` service.
func ExecuteSessionTitleLlm(
	ctx cordis.Context,
	config ResolvedSessionTitleLlmConfig,
	request sessiontitle.SessionTitleProviderRequest,
	titleProvider sessiontitle.SessionTitleProviderId,
	prepared SessionTitleLlmPreparedRequest,
) (*SessionTitleLlmResponse, error) {
	if err := aborted(request.Signal); err != nil {
		return nil, err
	}
	if len(prepared.MessageSeqs) == 0 {
		return nil, errors.New("session-title-llm: at least one source message is required")
	}
	if inputBytes := len(prepared.Input); inputBytes > config.MaxInputBytes {
		return nil, fmt.Errorf("session-title-llm: input is %d bytes, exceeding maxInputBytes %d", inputBytes, config.MaxInputBytes)
	}
	route, err := resolveRoute(config, request)
	if err != nil {
		return nil, err
	}
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return nil, errors.New("session-title-llm: the llm service is unavailable")
	}
	messages := []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(prepared.Input)}, llm.MessageSource{Kind: MessageSourceKind})}
	callDeadline, err := timeout.NewDeadline(request.Signal, float64(config.TimeoutMs), SessionTitleTimeoutCode)
	if err != nil {
		return nil, err
	}
	defer callDeadline.Dispose()
	signal := callDeadline.Signal
	maxTokens := config.MaxOutputTokens
	call, err := runtime.PrepareCall(signal, llm.LlmCallConfig{
		Provider: route.Provider, Model: route.Model,
		LlmCallControls: llm.LlmCallControls{MaxTokens: &maxTokens},
	}, func(controls llm.LlmCallControls, model llm.LlmResolvedModelInfo) (llm.LlmCallControls, error) {
		if prepared.SelectReasoningEffort != nil {
			if effort := prepared.SelectReasoningEffort(model); effort != "" {
				controls.ReasoningEffort = effort
			}
		}
		return controls, nil
	})
	if err != nil {
		return nil, err
	}
	system := prepared.System
	options := &llm.GenerateOptions{
		Provider: call.Config.Provider, Model: call.Config.Model, ReasoningEffort: call.Config.ReasoningEffort,
		Temperature: call.Config.Temperature, MaxTokens: call.Config.MaxTokens, Stop: call.Config.Stop,
		Messages: messages, System: &system, SessionID: string(request.Session.ID()), Purpose: RequestPurpose, Signal: signal,
	}
	if _, err := request.Session.Append(EventTitleLlmRequest, SessionTitleLlmRequestEventData{
		TitleProvider: titleProvider, MessageSeqs: append([]session.SessionSeq{}, prepared.MessageSeqs...), Route: route,
		System: prepared.System, Messages: messages, MaxTokens: maxTokens, ReasoningEffort: call.Config.ReasoningEffort,
	}, nil); err != nil {
		return nil, err
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	stream, err := call.Stream(options)
	if err != nil {
		return nil, err
	}
	assembler := llm.NewBlockAssembler()
	for chunk, err := range stream {
		if err != nil {
			if cause := aborted(signal); cause != nil {
				return nil, cause
			}
			return nil, err
		}
		if err := aborted(signal); err != nil {
			return nil, err
		}
		if err := assembler.Push(chunk); err != nil {
			return nil, err
		}
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	finish, err := terminalFinish(assembler.Finish())
	if err != nil {
		return nil, err
	}
	blocks, err := assembler.Blocks()
	if err != nil {
		return nil, err
	}
	return &SessionTitleLlmResponse{Blocks: blocks, Finish: finish, Model: route}, nil
}

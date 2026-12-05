// Port of DSH packages/llm/llm/src/call-config.ts.
//
// Conversation call configuration. Provider routing, model, reasoning
// effort, and sampling values are request-header state that can affect cache
// reuse; the loop logs changed snapshots instead of allowing per-call drift.

package llm

import (
	"runtime"
	"sync"
	"weak"
)

// LlmCallControls are concrete generation settings; nil/"" controls use the
// selected route's defaults.
type LlmCallControls struct {
	ReasoningEffort ReasoningEffortID `json:"reasoningEffort,omitempty"`
	Temperature     *float64          `json:"temperature,omitempty"`
	MaxTokens       *int              `json:"maxTokens,omitempty"`
	Stop            []string          `json:"stop,omitempty"`
}

// LlmCallConfig is the provider, model, reasoning effort, and sampling
// scalars of one conversation's requests.
type LlmCallConfig struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	LlmCallControls
}

// Clone returns a detached copy.
func (c LlmCallConfig) Clone() LlmCallConfig {
	c.LlmCallControls = c.LlmCallControls.Clone()
	return c
}

// Clone returns a detached copy.
func (c LlmCallControls) Clone() LlmCallControls {
	if c.Temperature != nil {
		value := *c.Temperature
		c.Temperature = &value
	}
	if c.MaxTokens != nil {
		value := *c.MaxTokens
		c.MaxTokens = &value
	}
	if c.Stop != nil {
		c.Stop = append([]string{}, c.Stop...)
	}
	return c
}

// ConfigureCall is synchronous, pure configuration of one call before
// defaults and validation. It receives detached proposed controls and the
// captured model metadata and returns concrete controls; it cannot change
// the captured route. An error rejects preparation before dispatch.
type ConfigureCall func(controls LlmCallControls, model LlmResolvedModelInfo) (LlmCallControls, error)

// LlmCallConfigAdapterDefaults marks config fields supplied by exact-model
// adapter resolution rather than by the caller.
type LlmCallConfigAdapterDefaults struct {
	ReasoningEffort bool `json:"reasoningEffort,omitempty"`
	MaxTokens       bool `json:"maxTokens,omitempty"`
}

// CallConfigEquals is field-wise equality over LlmCallConfig, including the
// stop list element-wise.
func CallConfigEquals(a, b LlmCallConfig) bool {
	if a.Provider != b.Provider || a.Model != b.Model || a.ReasoningEffort != b.ReasoningEffort ||
		!equalPtr(a.Temperature, b.Temperature) || !equalPtr(a.MaxTokens, b.MaxTokens) {
		return false
	}
	if a.Stop == nil || b.Stop == nil {
		return a.Stop == nil && b.Stop == nil
	}
	if len(a.Stop) != len(b.Stop) {
		return false
	}
	for i := range a.Stop {
		if a.Stop[i] != b.Stop[i] {
			return false
		}
	}
	return true
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// agentLoopRequests holds the process-local identities of request objects
// assembled by dsh-agent-loop (DSH WeakSet).
var agentLoopRequests sync.Map // weak.Pointer[GenerateOptions] → struct{}

// MarkAgentLoopRequest marks one exact request object as assembled by
// dsh-agent-loop and returns it.
func MarkAgentLoopRequest(request *GenerateOptions) *GenerateOptions {
	key := weak.Make(request)
	if _, loaded := agentLoopRequests.LoadOrStore(key, struct{}{}); !loaded {
		runtime.AddCleanup(request, func(key weak.Pointer[GenerateOptions]) { agentLoopRequests.Delete(key) }, key)
	}
	return request
}

// IsAgentLoopRequest reports whether MarkAgentLoopRequest recorded this exact
// request object.
func IsAgentLoopRequest(request *GenerateOptions) bool {
	if request == nil {
		return false
	}
	_, ok := agentLoopRequests.Load(weak.Make(request))
	return ok
}

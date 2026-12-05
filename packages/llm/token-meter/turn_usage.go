// Port of DSH packages/llm/token-meter/src/turn-usage.ts.
//
// Exact provider-reported token accounting for one completed Turn, folded from
// its durable attempt lifecycle. No attempt is inferred from a usage sample:
// any missing lifecycle boundary, incomplete attempt usage, unsafe count, or
// contradictory exact total makes the whole disclosure unavailable.

package tokenmeter

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TurnTokenUsageRoute is one provider/model route that contributed a billed
// request attempt.
type TurnTokenUsageRoute struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// TurnTokenUsage is exact provider-reported token accounting for every attempt
// in one completed Turn.
type TurnTokenUsage struct {
	// UncachedInputTokens is the sum of uncached prompt input across all attempts.
	UncachedInputTokens int `json:"uncachedInputTokens"`
	OutputTokens        int `json:"outputTokens"`
	// TotalTokens is the exact aggregate prompt plus output total.
	TotalTokens int `json:"totalTokens"`
	// CacheReadTokens is present only when every attempt reported the bucket.
	CacheReadTokens *int `json:"cacheReadTokens,omitempty"`
	// CacheWriteTokens is present only when every attempt reported the bucket.
	CacheWriteTokens *int `json:"cacheWriteTokens,omitempty"`
	// ReasoningTokens is the output subset, present only when every attempt
	// reported it.
	ReasoningTokens *int `json:"reasoningTokens,omitempty"`
	// Routes is present only when every billed attempt has provider/model
	// attribution.
	Routes []TurnTokenUsageRoute `json:"routes,omitempty"`
}

// normalizedAttempt is one attempt's validated usage.
type normalizedAttempt struct {
	InputTokens      int
	OutputTokens     int
	TotalTokens      int
	CacheReadTokens  *int
	CacheWriteTokens *int
	ReasoningTokens  *int
	Route            *TurnTokenUsageRoute
}

// attemptStateKind is the attempt lifecycle position.
type attemptStateKind int

const (
	attemptIdle attemptStateKind = iota
	attemptOpen
	attemptFinishClosed
	attemptSettled
)

// attemptState is DSH's AttemptState union.
type attemptState struct {
	Kind   attemptStateKind
	Turn   int
	Step   int
	Sample *llm.TokenUsage
	By     string // "message" or "retry" for attemptSettled
}

// isCount reports a non-negative safe integer.
func isCount(value int) bool {
	return value >= 0 && int64(value) <= session.MaxSafeInteger
}

// safeSum sums counts, reporting success only while the total stays safe.
func safeSum(values []int) (int, bool) {
	total := 0
	for _, value := range values {
		total += value
		if int64(total) > session.MaxSafeInteger {
			return 0, false
		}
	}
	return total, true
}

// messageRoute is the assistant message's provider/model attribution.
func messageRoute(message llm.Message) *TurnTokenUsageRoute {
	provider, model := message.Source.Provider, message.Source.Model
	if len(provider) > 0 && len(model) > 0 {
		return &TurnTokenUsageRoute{Provider: provider, Model: model}
	}
	return nil
}

// streamUsage is the last usage chunk of one durable assistant stream.
func streamUsage(stream []llm.AssistantStreamRecord) *llm.TokenUsage {
	chunk, ok := llm.LastAssistantStreamChunk(stream, llm.ChunkUsage)
	if !ok {
		return nil
	}
	return chunk.Usage
}

// intValue reads an optional bucket as a count.
func intValue(value *int) (int, bool) {
	if value == nil {
		return 0, false
	}
	return *value, isCount(*value)
}

// normalizeUsage validates one attempt's provider usage.
func normalizeUsage(usage llm.TokenUsage, route *TurnTokenUsageRoute) (normalizedAttempt, bool) {
	if !isCount(usage.InputTokens) || !isCount(usage.OutputTokens) {
		return normalizedAttempt{}, false
	}
	if _, ok := intValue(usage.CacheReadTokens); usage.CacheReadTokens != nil && !ok {
		return normalizedAttempt{}, false
	}
	if _, ok := intValue(usage.CacheWriteTokens); usage.CacheWriteTokens != nil && !ok {
		return normalizedAttempt{}, false
	}
	if usage.ReasoningTokens != nil {
		reasoning, ok := intValue(usage.ReasoningTokens)
		if !ok || reasoning > usage.OutputTokens {
			return normalizedAttempt{}, false
		}
	}

	promptParts := []int{usage.InputTokens}
	if usage.CacheReadTokens != nil {
		promptParts = append(promptParts, *usage.CacheReadTokens)
	}
	if usage.CacheWriteTokens != nil {
		promptParts = append(promptParts, *usage.CacheWriteTokens)
	}
	knownPrompt, ok := safeSum(promptParts)
	if !ok {
		return normalizedAttempt{}, false
	}

	var exactTotal int
	if usage.TotalTokens != nil {
		if !isCount(*usage.TotalTokens) {
			return normalizedAttempt{}, false
		}
		exactPrompt := *usage.TotalTokens - usage.OutputTokens
		if !isCount(exactPrompt) || exactPrompt < knownPrompt {
			return normalizedAttempt{}, false
		}
		if usage.CacheReadTokens != nil && usage.CacheWriteTokens != nil && exactPrompt != knownPrompt {
			return normalizedAttempt{}, false
		}
		exactTotal = *usage.TotalTokens
	} else {
		if usage.CacheReadTokens == nil || usage.CacheWriteTokens == nil {
			return normalizedAttempt{}, false
		}
		derived, ok := safeSum([]int{knownPrompt, usage.OutputTokens})
		if !ok {
			return normalizedAttempt{}, false
		}
		exactTotal = derived
	}

	return normalizedAttempt{
		InputTokens:      usage.InputTokens,
		OutputTokens:     usage.OutputTokens,
		TotalTokens:      exactTotal,
		CacheReadTokens:  usage.CacheReadTokens,
		CacheWriteTokens: usage.CacheWriteTokens,
		ReasoningTokens:  usage.ReasoningTokens,
		Route:            route,
	}, true
}

// aggregateAttempts sums validated attempts, dropping optional aggregates that
// not every attempt reported.
func aggregateAttempts(attempts []normalizedAttempt) *TurnTokenUsage {
	if len(attempts) == 0 {
		return nil
	}
	inputs := make([]int, len(attempts))
	outputs := make([]int, len(attempts))
	totals := make([]int, len(attempts))
	for index, attempt := range attempts {
		inputs[index], outputs[index], totals[index] = attempt.InputTokens, attempt.OutputTokens, attempt.TotalTokens
	}
	inputTokens, okInput := safeSum(inputs)
	outputTokens, okOutput := safeSum(outputs)
	totalTokens, okTotal := safeSum(totals)
	if !okInput || !okOutput || !okTotal {
		return nil
	}

	sumOptional := func(values []*int) *int {
		parts := make([]int, len(values))
		for index, value := range values {
			if value == nil || !isCount(*value) {
				return nil
			}
			parts[index] = *value
		}
		total, ok := safeSum(parts)
		if !ok {
			return nil
		}
		return &total
	}
	cacheReads := make([]*int, len(attempts))
	cacheWrites := make([]*int, len(attempts))
	reasoning := make([]*int, len(attempts))
	for index, attempt := range attempts {
		cacheReads[index], cacheWrites[index], reasoning[index] = attempt.CacheReadTokens, attempt.CacheWriteTokens, attempt.ReasoningTokens
	}
	// A present cache bucket is bounded by exact prompt, and reasoning is
	// bounded by output. Safe required aggregates therefore imply safe
	// optional sums.
	cacheReadTokens := sumOptional(cacheReads)
	cacheWriteTokens := sumOptional(cacheWrites)
	reasoningTokens := sumOptional(reasoning)

	var routes []TurnTokenUsageRoute
	attributed := true
	seen := map[TurnTokenUsageRoute]bool{}
	for _, attempt := range attempts {
		if attempt.Route == nil {
			attributed = false
			break
		}
		if !seen[*attempt.Route] {
			seen[*attempt.Route] = true
			routes = append(routes, *attempt.Route)
		}
	}
	if !attributed {
		routes = nil
	}

	return &TurnTokenUsage{
		UncachedInputTokens: inputTokens,
		OutputTokens:        outputTokens,
		TotalTokens:         totalTokens,
		CacheReadTokens:     cacheReadTokens,
		CacheWriteTokens:    cacheWriteTokens,
		ReasoningTokens:     reasoningTokens,
		Routes:              routes,
	}
}

// sameAttempt reports whether the state's coordinates match turn/step.
func sameAttempt(state attemptState, turn, step int) bool {
	return state.Turn == turn && state.Step == step
}

// turnCoordinates is the `{turn, step}` subset of an assistant event.
type turnCoordinates struct {
	Turn int `json:"turn"`
	Step int `json:"step"`
}

// DeriveTurnTokenUsage folds one complete Turn's durable attempt lifecycle
// into exact token accounting. events are the Turn-local durable events from
// `turn/start` through `turn/end`.
func DeriveTurnTokenUsage(events []session.SessionEvent) *TurnTokenUsage {
	state := attemptState{Kind: attemptIdle}
	attempts := []normalizedAttempt{}
	turn := 0
	haveTurn := false
	sawEnd := false
	invalid := false

	closeOpen := func(route *TurnTokenUsageRoute) bool {
		if state.Kind != attemptOpen || state.Sample == nil {
			return false
		}
		normalized, ok := normalizeUsage(*state.Sample, route)
		if !ok {
			return false
		}
		attempts = append(attempts, normalized)
		return true
	}

	for _, event := range events {
		if invalid {
			break
		}
		switch event.Type {
		case session.EventTurnStart:
			data, err := session.DecodeData[session.TurnStartData](event)
			if err != nil || haveTurn || state.Kind != attemptIdle {
				invalid = true
				continue
			}
			turn, haveTurn = data.Turn, true
			continue
		}
		if !haveTurn {
			invalid = true
			break
		}
		switch event.Type {
		case session.EventTurnEnd:
			data, err := session.DecodeData[session.TurnEndData](event)
			if err != nil || data.Turn != turn || state.Kind != attemptIdle || sawEnd {
				invalid = true
				continue
			}
			sawEnd = true
			continue
		}
		if sawEnd {
			invalid = true
			break
		}
		switch event.Type {
		case session.EventStepStart:
			data, err := session.DecodeData[session.StepData](event)
			if err != nil || data.Turn != turn || state.Kind != attemptIdle {
				invalid = true
				continue
			}
			state = attemptState{Kind: attemptOpen, Turn: turn, Step: data.Step}
			continue
		case "llm/retry-started":
			data, err := session.DecodeData[RetryStartedData](event)
			if err != nil || data.Turn != turn || state.Kind != attemptSettled || state.By != "retry" ||
				!sameAttempt(state, data.Turn, data.Step) {
				invalid = true
				continue
			}
			state = attemptState{Kind: attemptOpen, Turn: turn, Step: data.Step}
			continue
		case session.EventAssistantAttempt:
			data, err := session.DecodeData[session.AssistantAttemptData](event)
			if err != nil || data.Turn != turn || state.Kind != attemptOpen || !sameAttempt(state, data.Turn, data.Step) {
				invalid = true
				continue
			}
			sample := state.Sample
			if streamed := streamUsage(data.Stream); streamed != nil {
				sample = streamed
			}
			state = attemptState{Kind: attemptOpen, Turn: turn, Step: data.Step, Sample: sample}
			if !closeOpen(nil) {
				invalid = true
				continue
			}
			state = attemptState{Kind: attemptFinishClosed, Turn: turn, Step: data.Step}
			continue
		case session.EventAssistantMessage:
			data, err := session.DecodeData[session.AssistantMessageData](event)
			if err != nil || data.Turn != turn || state.Kind != attemptOpen || !sameAttempt(state, data.Turn, data.Step) {
				invalid = true
				continue
			}
			sample := state.Sample
			if data.Usage != nil {
				sample = data.Usage
			} else if streamed := streamUsage(data.Stream); streamed != nil {
				sample = streamed
			}
			state = attemptState{Kind: attemptOpen, Turn: turn, Step: data.Step, Sample: sample}
			if !closeOpen(messageRoute(data.Message)) {
				invalid = true
				continue
			}
			state = attemptState{Kind: attemptSettled, Turn: turn, Step: data.Step, By: "message"}
			continue
		case "llm/retry":
			data, err := session.DecodeData[turnCoordinates](event)
			if err != nil || data.Turn != turn || state.Kind == attemptIdle || !sameAttempt(state, data.Turn, data.Step) {
				invalid = true
				continue
			}
			if state.Kind == attemptSettled || (state.Kind == attemptOpen && !closeOpen(nil)) {
				invalid = true
			}
			if !invalid {
				state = attemptState{Kind: attemptSettled, Turn: turn, Step: data.Step, By: "retry"}
			}
			continue
		case session.EventStepEnd:
			data, err := session.DecodeData[session.StepData](event)
			if err != nil || data.Turn != turn || state.Kind == attemptIdle || !sameAttempt(state, data.Turn, data.Step) {
				invalid = true
				continue
			}
			if state.Kind == attemptOpen && !closeOpen(nil) {
				invalid = true
			}
			if !invalid {
				state = attemptState{Kind: attemptIdle}
			}
			continue
		}
	}

	if invalid || !sawEnd || state.Kind != attemptIdle {
		return nil
	}
	return aggregateAttempts(attempts)
}

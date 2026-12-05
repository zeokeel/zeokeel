// Port of DSH packages/test-support/loader-smoke/src/agent-turn.ts.
//
// Test-only direct-agent turn driver shared by assembled Loader fixtures.

package loadersmoke

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// FixtureTurnResult is the result envelope consumed only by snapshot and
// composition tests.
type FixtureTurnResult struct {
	// Type is always "result" (DSH's discriminated-union tag).
	Type string
	// SessionID is the driven Session's identity.
	SessionID session.SessionID
	// Output is the final assistant text.
	Output string
	// Usage is the accumulated model usage (nil = none observed).
	Usage *llm.TokenUsage
}

// FixtureTurnOptions configure one fixture turn.
type FixtureTurnOptions struct {
	// Task is the user task text.
	Task string
	// OnEvent observes canonical events once the task reaches the inbox.
	OnEvent func(sessionID session.SessionID, event session.SessionEvent)
}

// AddUsage adds one step's usage into a running total (DSH `addUsage`): an
// optional counter stays present when either side has it.
func AddUsage(total *llm.TokenUsage, step llm.TokenUsage) *llm.TokenUsage {
	next := &llm.TokenUsage{
		InputTokens:  step.InputTokens,
		OutputTokens: step.OutputTokens,
	}
	if total != nil {
		next.InputTokens += total.InputTokens
		next.OutputTokens += total.OutputTokens
	}
	sum := func(current, nextValue *int) *int {
		if current == nil && nextValue == nil {
			return nil
		}
		value := 0
		if current != nil {
			value += *current
		}
		if nextValue != nil {
			value += *nextValue
		}
		return &value
	}
	var totalCacheRead, totalCacheWrite, totalReasoning *int
	if total != nil {
		totalCacheRead, totalCacheWrite, totalReasoning = total.CacheReadTokens, total.CacheWriteTokens, total.ReasoningTokens
	}
	next.CacheReadTokens = sum(totalCacheRead, step.CacheReadTokens)
	next.CacheWriteTokens = sum(totalCacheWrite, step.CacheWriteTokens)
	next.ReasoningTokens = sum(totalReasoning, step.ReasoningTokens)
	return next
}

// assistantText joins an Assistant message's text blocks.
func assistantText(data session.AssistantMessageData) string {
	text := ""
	found := false
	for _, block := range data.Message.Content {
		if block.Type != llm.BlockText {
			continue
		}
		text += block.Text
		found = true
	}
	if !found {
		return ""
	}
	return text
}

// OnlyRootAgent returns the one top-level agent configured in ctx.
func OnlyRootAgent(ctx cordis.Context) (coreagent.Agent, error) {
	registry, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || registry == nil {
		return nil, errors.New("fixture turn requires exactly one top-level agent, found 0")
	}
	topLevel := func() []coreagent.Agent {
		agents := make([]coreagent.Agent, 0)
		for _, agent := range registry.List() {
			if agent.Session().Header().Origin != session.OriginSubagent {
				agents = append(agents, agent)
			}
		}
		return agents
	}
	if len(topLevel()) == 0 {
		// Configured agents publish asynchronously (persistence create/resume
		// runs before publication), so wait for the first publication.
		created := make(chan struct{}, 1)
		disposer, err := coreagent.OnCreated(ctx, func(_ context.Context, _ coreagent.CreatedPayload) error {
			select {
			case created <- struct{}{}:
			default:
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		<-created
		disposer.Dispose()
	}
	agents := topLevel()
	if len(agents) != 1 {
		return nil, fmt.Errorf("fixture turn requires exactly one top-level agent, found %d", len(agents))
	}
	return agents[0], nil
}

// RunFixtureTurn drives one task from its durable inbox receipt through
// whole-agent idle, forwarding canonical events to the observer, flushing the
// session, and returning the final assistant text plus accumulated usage.
func RunFixtureTurn(ctx cordis.Context, options FixtureTurnOptions) (FixtureTurnResult, error) {
	agent, err := OnlyRootAgent(ctx)
	if err != nil {
		return FixtureTurnResult{}, err
	}
	if err := agent.WhenIdle(context.Background()); err != nil {
		return FixtureTurnResult{}, err
	}
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(options.Task)}, llm.MessageSource{Kind: llm.SourceUser})
	var mutex sync.Mutex
	received := false
	output := ""
	usageByStep := map[string]llm.TokenUsage{}
	disposer, err := session.OnEvent(ctx, func(target *session.Session, event session.SessionEvent) {
		if target != agent.Session() {
			return
		}
		mutex.Lock()
		defer mutex.Unlock()
		if !received {
			if event.Type != coreagent.EventInboxSpliced {
				return
			}
			data, decodeErr := session.DecodeData[coreagent.InboxSplicedData](event)
			if decodeErr != nil {
				return
			}
			found := false
			for _, inserted := range data.Inserted {
				if inserted.ID == message.ID {
					found = true
				}
			}
			if !found {
				return
			}
			received = true
		}
		if options.OnEvent != nil {
			options.OnEvent(target.ID(), event)
		}
		switch event.Type {
		case session.EventAssistantMessage:
			data, decodeErr := session.DecodeData[session.AssistantMessageData](event)
			if decodeErr != nil {
				return
			}
			if text := assistantText(data); text != "" {
				output = text
			}
			if data.Usage != nil {
				usageByStep[fmt.Sprintf("%d/%d", data.Turn, data.Step)] = *data.Usage
			}
		case session.EventAssistantAttempt:
			data, decodeErr := session.DecodeData[session.AssistantAttemptData](event)
			if decodeErr != nil {
				return
			}
			records, expandErr := llm.ExpandAssistantStream(data.Stream)
			if expandErr != nil {
				return
			}
			for index := len(records) - 1; index >= 0; index-- {
				chunk := records[index].Chunk
				if chunk.Type == llm.ChunkUsage && chunk.Usage != nil {
					usageByStep[fmt.Sprintf("%d/%d", data.Turn, data.Step)] = *chunk.Usage
					break
				}
			}
		}
	})
	if err != nil {
		return FixtureTurnResult{}, err
	}
	// Both the followup and the idle wait surface their error, as DSH's
	// `followup`/`whenIdle` do: a failed turn must not look like an empty one.
	turnErr := func() error {
		defer disposer.Dispose()
		if err := agent.Followup(message); err != nil {
			return err
		}
		return agent.WhenIdle(context.Background())
	}()
	if turnErr != nil {
		return FixtureTurnResult{}, turnErr
	}
	if store, ok := cordis.Get(ctx, session.Key); ok && store != nil {
		if _, err := store.Flush(context.Background(), agent.Session()); err != nil {
			return FixtureTurnResult{}, err
		}
	}
	mutex.Lock()
	defer mutex.Unlock()
	var usage *llm.TokenUsage
	for _, step := range usageByStep {
		usage = AddUsage(usage, step)
	}
	return FixtureTurnResult{Type: "result", SessionID: agent.Session().ID(), Output: output, Usage: usage}, nil
}

// Port of DSH packages/test-support/llm-replay/src/index.ts (replay half):
// the replay adapter, per-session positional binding, chunk pacing, and the
// teardown consumption check.

package llmreplay

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// anonymousSession is the binding key for a call that carries no session id.
const anonymousSession = "\x00anon\x00"

// ReplayHandle is the removal plus the end-of-run consumption check.
type ReplayHandle struct {
	// Dispose removes the registered adapter or waterfall listener.
	Dispose func()
	// AssertConsumed fails unless every recorded script was bound to a live
	// session and every bound cursor consumed its full entry list.
	AssertConsumed func() error
}

// sessionBinding is one live session's script and cursor.
type sessionBinding struct {
	entries []ReplayEntry
	cursor  int
}

// replayState is the shared binding state of one installation.
type replayState struct {
	ctx      cordis.Context
	scripts  []SessionScript
	paceMs   int
	bound    map[string]*sessionBinding
	sessions []string
	next     int
}

// replayAdapter makes a configured provider catalog discoverable without
// provider I/O.
type replayAdapter struct {
	providers []ReplayProviderConfig
	stream    func(*llm.GenerateOptions) llm.ChunkStream
}

// ProviderInfo implements llm.ProviderInfoAdapter.
func (a *replayAdapter) ProviderInfo(provider string) llm.LlmProviderInfo {
	for _, configured := range a.providers {
		if configured.ID == provider {
			name := configured.Name
			if name == "" {
				name = provider
			}
			return llm.LlmProviderInfo{ID: provider, Name: name}
		}
	}
	return llm.LlmProviderInfo{ID: provider, Name: provider}
}

// ProviderRetryPolicy implements llm.RetryPolicyAdapter.
func (a *replayAdapter) ProviderRetryPolicy(provider string) *llm.ResolvedRetryPolicy {
	for _, configured := range a.providers {
		if configured.ID != provider {
			continue
		}
		if configured.RetryPolicy == nil {
			return nil
		}
		resolved, err := llm.ResolveRetryPolicy(configured.RetryPolicy, fmt.Sprintf("llm-replay: provider %q retryPolicy", provider))
		if err != nil {
			return nil
		}
		return &resolved
	}
	return nil
}

// ImageRequestPricing implements llm.ImagePricingAdapter.
func (a *replayAdapter) ImageRequestPricing(provider, model string) llm.LlmImageRequestPricing {
	for _, configured := range a.providers {
		if configured.ID != provider {
			continue
		}
		for _, candidate := range configured.Models {
			if candidate.ID != model || candidate.ImageRequestTokens == nil {
				continue
			}
			visualTokens := *candidate.ImageRequestTokens
			return imageRequestPrice{tokens: visualTokens}
		}
	}
	return nil
}

// imageRequestPrice prices every retained request image at one flat rate.
type imageRequestPrice struct{ tokens int }

// PriceImages implements llm.LlmImageRequestPricing.
func (p imageRequestPrice) PriceImages(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
	prices := make([]llm.LlmImageRequestPrice, 0, len(images))
	for _, block := range images {
		if block.Image == nil {
			prices = append(prices, llm.LlmImageRequestPrice{})
			continue
		}
		ref := *block.Image
		if block.Offloaded {
			prices = append(prices, llm.LlmImageRequestPrice{VisualTokens: 0, Text: llm.OffloadedImageText(ref, nil)})
			continue
		}
		prices = append(prices, llm.LlmImageRequestPrice{
			VisualTokens: p.tokens,
			Text:         llm.RequestImageHandleText(ref, ref.Width, ref.Height, nil),
		})
	}
	return prices
}

// ListModels implements llm.ModelCatalogAdapter.
func (a *replayAdapter) ListModels(provider string) ([]llm.LlmModelInfo, error) {
	for _, configured := range a.providers {
		if configured.ID != provider {
			continue
		}
		models := make([]llm.LlmModelInfo, 0, len(configured.Models))
		for _, model := range configured.Models {
			name := model.Name
			if name == "" {
				name = model.ID
			}
			info := llm.LlmModelInfo{Provider: provider, ID: model.ID, Name: name, Description: model.Description}
			if model.InputModalities != nil {
				info.InputModalities = append([]llm.ModelModality{}, model.InputModalities...)
			}
			info.Badge = model.Badge
			models = append(models, info)
		}
		return models, nil
	}
	return nil, nil
}

// ResolveModel implements llm.ModelResolverAdapter.
func (a *replayAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info := llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}
	for _, configured := range a.providers {
		if configured.ID != provider {
			continue
		}
		for _, candidate := range configured.Models {
			if candidate.ID != model {
				continue
			}
			if candidate.Name != "" {
				info.Name = candidate.Name
			}
			info.Description = candidate.Description
			if candidate.InputModalities != nil {
				info.InputModalities = append([]llm.ModelModality{}, candidate.InputModalities...)
			}
			if candidate.ContextWindow != nil {
				info.Context = &llm.LlmModelContext{ContextWindow: *candidate.ContextWindow}
			}
			info.DefaultMaxTokens = candidate.DefaultMaxTokens
			info.SystemPromptUpdate = candidate.SystemPromptUpdate
			info.ToolUpdate = candidate.ToolUpdate
			if len(candidate.ReasoningEfforts) > 0 {
				reasoning := &llm.LlmModelReasoningInfo{Efforts: make([]llm.LlmReasoningEffortInfo, 0, len(candidate.ReasoningEfforts))}
				for _, effort := range candidate.ReasoningEfforts {
					reasoning.Efforts = append(reasoning.Efforts, llm.LlmReasoningEffortInfo{ID: llm.ReasoningEffortID(effort), Name: effort})
				}
				reasoning.DefaultEffort = llm.ReasoningEffortID(candidate.DefaultReasoningEff)
				info.Reasoning = reasoning
			}
			break
		}
		break
	}
	return info, nil
}

// Stream implements llm.LlmAdapter.
func (a *replayAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return a.stream(options)
}

// InstallLlmReplay installs per-session positional replay. A newly seen live
// session takes the next ordered recorded script, then advances its own cursor
// synchronously at invocation time; calls without a session id share one
// anonymous session. A non-empty provider catalog registers a routed replay
// adapter; otherwise a catch-all `llm/stream` waterfall intercepts requests.
func InstallLlmReplay(ctx cordis.Context, config ReplayConfig) (*ReplayHandle, error) {
	if config.PaceMs < 0 {
		return nil, fmt.Errorf("llm-replay: paceMs must be a non-negative integer, got %d", config.PaceMs)
	}
	scripts, err := LoadSessionScripts(config)
	if err != nil {
		return nil, err
	}
	state := &replayState{
		ctx: ctx, scripts: scripts, paceMs: config.PaceMs,
		bound: map[string]*sessionBinding{}, sessions: make([]string, len(scripts)),
	}
	replay := func(options *llm.GenerateOptions) llm.ChunkStream {
		return state.replay(options)
	}
	var dispose func()
	if len(config.Providers) > 0 {
		providers := make([]string, 0, len(config.Providers))
		for _, provider := range config.Providers {
			providers = append(providers, provider.ID)
		}
		runtime, ok := cordis.Get(ctx, llm.Key)
		if !ok || runtime == nil {
			return nil, errors.New("llm-replay: the llm service is missing")
		}
		handle, err := runtime.RegisterAdapter(ctx, providers, &replayAdapter{providers: config.Providers, stream: replay})
		if err != nil {
			return nil, err
		}
		dispose = handle.Dispose
	} else {
		// The catch-all intercepts every streaming call: the listener returns
		// the replay stream without advancing to the fallback route.
		disposer, err := ctx.OnWaterfall(llm.EventStream, func(args []cordis.Value, _ *cordis.WaterfallNext) cordis.Value {
			if len(args) == 0 {
				return nil
			}
			options, ok := args[0].(*llm.GenerateOptions)
			if !ok || options == nil {
				return nil
			}
			return replay(options)
		})
		if err != nil {
			return nil, err
		}
		dispose = disposer.Dispose
	}
	return &ReplayHandle{Dispose: dispose, AssertConsumed: state.assertConsumed}, nil
}

// replay binds the calling session and returns its next scripted stream.
func (s *replayState) replay(options *llm.GenerateOptions) llm.ChunkStream {
	key := anonymousSession
	if options.SessionID != "" {
		key = string(options.SessionID)
	}
	binding, bound := s.bound[key]
	unrecorded := false
	if !bound {
		if s.next >= len(s.scripts) {
			// More distinct live sessions made calls than the scenario
			// recorded — an unrecorded subagent appeared. Defer the failure
			// into the returned stream (the listener must return a stream).
			unrecorded = true
			binding = &sessionBinding{}
		} else {
			script := s.scripts[s.next]
			boundKey := s.next
			s.next++
			binding = &sessionBinding{entries: script.Entries}
			s.bound[key] = binding
			if key != anonymousSession {
				s.sessions[boundKey] = key
			}
		}
	}
	index := binding.cursor
	binding.cursor++
	entry := ReplayEntry{}
	hasEntry := index < len(binding.entries)
	if hasEntry {
		entry = binding.entries[index]
	}
	seenSessions := s.next
	totalScripts := len(s.scripts)
	return func(yield func(llm.StreamChunk, error) bool) {
		if unrecorded {
			yield(llm.StreamChunk{}, fmt.Errorf(
				"llm-replay: a model call arrived from an unrecorded session (#%d); the scenario recorded only %d session(s) — re-record it",
				seenSessions+1, totalScripts))
			return
		}
		if !hasEntry {
			yield(llm.StreamChunk{}, fmt.Errorf(
				"llm-replay: script exhausted — session requested model call #%d but its script has only %d; re-record the scenario",
				index+1, len(binding.entries)))
			return
		}
		resolved, err := MaterializeSessionTokens(entry, s.sessions)
		if err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		resolved, err = ResolveScriptedEntry(resolved, options.Messages)
		if err != nil {
			yield(llm.StreamChunk{}, err)
			return
		}
		if options.Provider == "deepseek-official" && providerAccepted(resolved) {
			if extensions, ok := cordis.Get(s.ctx, deepseekllmapiextensions.Key); ok && extensions != nil {
				signal := options.Signal
				if signal == nil {
					signal = context.Background()
				}
				prepared, err := extensions.Prepare(deepseekllmapiextensions.DeepSeekLlmApiExtensionRequest{
					Body:      map[string]deepseekllmapiextensions.DeepSeekLlmApiJson{"messages": []any{}},
					Signal:    signal,
					SessionID: string(options.SessionID),
					Purpose:   options.Purpose,
				})
				if err != nil {
					yield(llm.StreamChunk{}, err)
					return
				}
				if err := prepared.Accept(); err != nil {
					yield(llm.StreamChunk{}, err)
					return
				}
			}
		}
		s.yieldEntry(yield, resolved, options.Signal)
	}
}

// yieldEntry replays one entry, honoring abort and pacing.
func (s *replayState) yieldEntry(yield func(llm.StreamChunk, error) bool, entry ReplayEntry, signal context.Context) {
	aborted := func() bool {
		if signal == nil {
			return false
		}
		return signal.Err() != nil
	}
	pace := func() bool {
		if s.paceMs <= 0 {
			return true
		}
		timer := time.NewTimer(time.Duration(s.paceMs) * time.Millisecond)
		defer timer.Stop()
		if signal == nil {
			<-timer.C
			return true
		}
		select {
		case <-timer.C:
			return true
		case <-signal.Done():
			return false
		}
	}
	switch entry.Kind {
	case EntryChunks:
		for _, chunk := range entry.Chunks {
			if aborted() {
				yield(llm.StreamChunk{}, errors.New("aborted"))
				return
			}
			if !pace() {
				yield(llm.StreamChunk{}, errors.New("aborted"))
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
	case EntryThrow:
		for _, chunk := range entry.Chunks {
			if aborted() {
				yield(llm.StreamChunk{}, errors.New("aborted"))
				return
			}
			if !pace() {
				yield(llm.StreamChunk{}, errors.New("aborted"))
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
		yield(llm.StreamChunk{}, llm.LlmErrorFromFailure(llm.LlmFailure{Message: entry.Message, Code: entry.Code}, nil))
	case EntryHang:
		if !yield(llm.BlockStartChunk(0, llm.BlockText), nil) {
			return
		}
		if !yield(llm.TextDeltaChunk(0, "partial"), nil) {
			return
		}
		if entry.ReadyFile != "" {
			_ = os.WriteFile(entry.ReadyFile, nil, 0o644)
		}
		if signal == nil {
			return
		}
		<-signal.Done()
		yield(llm.StreamChunk{}, errors.New("aborted"))
	}
}

// providerAccepted reports whether the scripted call reached the live
// adapter's post-2xx commit point.
func providerAccepted(entry ReplayEntry) bool {
	switch entry.Kind {
	case EntryChunks, EntryHang:
		return true
	case EntryThrow:
		if entry.Accepted != nil {
			return *entry.Accepted
		}
		return len(entry.Chunks) > 0
	}
	return false
}

// assertConsumed fails unless every script was bound and every cursor drained.
func (s *replayState) assertConsumed() error {
	problems := make([]string, 0)
	if s.next < len(s.scripts) {
		problems = append(problems, fmt.Sprintf("%d recorded script(s) never bound to a live session", len(s.scripts)-s.next))
	}
	keys := make([]string, 0, len(s.bound))
	for key := range s.bound {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		binding := s.bound[key]
		if binding.cursor < len(binding.entries) {
			who := "the anonymous session"
			if key != anonymousSession {
				who = "session " + key
			}
			problems = append(problems, fmt.Sprintf("%s consumed %d/%d recorded call(s)", who, binding.cursor, len(binding.entries)))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("llm-replay: fixture not fully consumed — %s; the scenario drove fewer model calls than recorded",
			strings.Join(problems, "; "))
	}
	return nil
}

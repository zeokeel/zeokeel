// Port of DSH packages/llm/llm-retry/src/index.ts.
//
// Provider-routed model-request retry policy on the agent loop's request
// recovery extension point. Each scheduled retry is durable before its
// cancellable wait.

package llmretry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "llm-retry"

// Inject is DSH's `inject`.
var Inject = []string{agent.ServiceName, sp.ServiceName}

// Config is the runtime schema: this policy executor has no config;
// providers own `retryPolicy`.
var Config = schemastery.Object()

// Resolved retry policy modes.
const (
	retryModeNormal = "normal"
	retryModeAlways = "always"
)

// fiberGone is DSH `ctx.fiber.uid === null`.
func fiberGone(fiber *cordis.Fiber) bool {
	_, ok := fiber.UID()
	return !ok
}

// validateConfig rejects any executor key.
func validateConfig(config map[string]any) error {
	if len(config) == 0 {
		return nil
	}
	keys := make([]string, 0, len(config))
	for key := range config {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	key := keys[0]
	if _, ok := config["retryPolicy"]; ok {
		key = "retryPolicy"
	}
	if key == "retryPolicy" {
		return errors.New("llm-retry: retryPolicy belongs under each provider configuration")
	}
	return fmt.Errorf("llm-retry: unknown key %q", key)
}

// RetryInternals are non-serializable hooks used to make timing policy
// deterministic in tests.
type RetryInternals struct {
	// Random is a sample in the inclusive zero-to-one range used for jitter.
	Random func() float64
	// After is the timer used for backoff waits (default time.After).
	After func(d time.Duration) <-chan time.Time
}

type downstreamOutcome struct {
	decision *agent.RequestErrorAction
	err      error
}

func settleDownstream(next func() (*agent.RequestErrorAction, error)) (outcome downstreamOutcome) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if err, ok := recovered.(error); ok {
				outcome = downstreamOutcome{err: err}
			} else {
				outcome = downstreamOutcome{err: fmt.Errorf("%v", recovered)}
			}
		}
	}()
	decision, err := next()
	if err != nil {
		return downstreamOutcome{err: err}
	}
	return downstreamOutcome{decision: decision}
}

func localDelay(config llm.ResolvedRetryPolicy, retry int, random func() float64) float64 {
	exponent := math.Min(float64(retry-1), 1024)
	exponential := math.Min(config.InitialDelayMs*math.Pow(2, exponent), config.MaxDelayMs)
	jitter := 1 - config.JitterRatio + 2*config.JitterRatio*random()
	return math.Min(exponential*jitter, config.MaxDelayMs)
}

func jsonString(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func retryPolicyKey(policy llm.ResolvedRetryPolicy) string {
	if policy.Mode == retryModeAlways {
		return jsonString([]any{policy.Mode, policy.InitialDelayMs, policy.MaxDelayMs, policy.JitterRatio})
	}
	codes := slices.Clone(policy.RetryableCodes)
	if codes == nil {
		codes = []string{}
	}
	sort.Strings(codes)
	return jsonString([]any{policy.Mode, policy.MaxRetries, codes, policy.InitialDelayMs, policy.MaxDelayMs, policy.JitterRatio})
}

func retryStateKey(provider, policyKey string) string {
	return jsonString([]string{provider, policyKey})
}

// RetryStateEntry is one provider/policy retry chain position.
type RetryStateEntry struct {
	Retry   int     `json:"retry"`
	RetryID RetryId `json:"retryId"`
}

// LlmRetryState is the `llmRetry` projection state, keyed by
// JSON.stringify([provider, policyKey]). States are immutable once returned.
type LlmRetryState = map[string]RetryStateEntry

type retryEventFacts struct {
	Provider  string  `json:"provider"`
	PolicyKey string  `json:"policyKey"`
	Retry     int     `json:"retry"`
	RetryID   RetryId `json:"retryId"`
}

func applyRetryState(state LlmRetryState, event session.SessionEvent) LlmRetryState {
	if event.Type == session.EventStepStart || event.Type == session.EventTurnEnd {
		if len(state) == 0 {
			return state
		}
		return LlmRetryState{}
	}
	if event.Type != EventRetry {
		return state
	}
	data, err := session.DecodeData[retryEventFacts](event)
	if err != nil {
		return state
	}
	key := retryStateKey(data.Provider, data.PolicyKey)
	if entry, ok := state[key]; ok && entry.Retry == data.Retry && entry.RetryID == data.RetryID {
		return state
	}
	next := make(LlmRetryState, len(state)+1)
	for k, v := range state {
		next[k] = v
	}
	next[key] = RetryStateEntry{Retry: data.Retry, RetryID: data.RetryID}
	return next
}

// RetryProjectionDefinition is the `llmRetry` unit.
var RetryProjectionDefinition = sp.ProjectionDefinition[LlmRetryState]{
	Key:          "llmRetry",
	StateVersion: 1,
	StateSchema: sp.DecodeJSONState(func(state LlmRetryState) error {
		if state == nil {
			return errors.New("invalid llmRetry state")
		}
		for _, entry := range state {
			if entry.Retry < 0 {
				return errors.New("invalid llmRetry state")
			}
		}
		return nil
	}),
	Init:  func(session.SessionHeader, session.SessionLogOffset) LlmRetryState { return LlmRetryState{} },
	Apply: applyRetryState,
}

// fused is a context cancelled when either input is.
func fused(a, b context.Context) (context.Context, context.CancelFunc) {
	c, cancel := context.WithCancelCause(a)
	stop := context.AfterFunc(b, func() { cancel(context.Cause(b)) })
	return c, func() { stop(); cancel(nil) }
}

// Apply installs provider-routed normal or unbounded request recovery on
// ctx. A config key (the executor has none) fails activation. Cancellation
// or disposal suppresses retries; disposal aborts and drains active
// recovery.
func Apply(ctx cordis.Context, config map[string]any, internals RetryInternals) error {
	if err := validateConfig(config); err != nil {
		return err
	}
	handle, err := sp.Register(ctx, RetryProjectionDefinition)
	if err != nil {
		return err
	}
	random := internals.Random
	if random == nil {
		random = rand.Float64
	}
	after := internals.After
	if after == nil {
		after = time.After
	}
	lifetime, abort := context.WithCancelCause(context.Background())
	var active sync.WaitGroup
	logger := ctx.Logger()
	fiber := ctx.Fiber()

	backoff := func(c context.Context, payload agent.RequestErrorPayload, policy llm.ResolvedRetryPolicy, policyKey string, retry int, retryID RetryId, delayMs float64) (*agent.RequestErrorAction, error) {
		signal, release := fused(c, lifetime)
		defer release()
		data := LlmRetryEventData{
			RetryID: retryID, Turn: payload.Turn, Step: payload.Step, Provider: payload.Provider, Mode: policy.Mode,
			PolicyKey: policyKey, Retry: retry, DelayMs: delayMs, Failure: payload.Failure,
		}
		if policy.Mode == retryModeNormal {
			maxRetries := policy.MaxRetries
			data.MaxRetries = &maxRetries
		}
		s := payload.Agent.Session()
		if _, err := s.Append(EventRetry, data, nil); err != nil {
			return nil, err
		}
		if signal.Err() != nil {
			return nil, nil
		}
		select {
		case <-after(time.Duration(delayMs * float64(time.Millisecond))):
		case <-signal.Done():
			return nil, nil
		}
		if signal.Err() != nil {
			return nil, nil
		}
		if _, err := s.Append(EventRetryStarted, LlmRetryStartedEventData{RetryID: retryID, Turn: payload.Turn, Step: payload.Step, Retry: retry}, nil); err != nil {
			return nil, err
		}
		return &agent.RequestErrorAction{Kind: agent.RequestErrorRetry}, nil
	}

	recoverRequest := func(c context.Context, payload agent.RequestErrorPayload, next func() (*agent.RequestErrorAction, error)) (*agent.RequestErrorAction, error) {
		if payload.RetryPolicy == nil {
			return next()
		}
		policy := payload.RetryPolicy.Clone()
		if c.Err() != nil || fiberGone(fiber) || lifetime.Err() != nil {
			return nil, nil
		}
		if policy.Mode == retryModeAlways {
			signal, release := fused(c, lifetime)
			// The loop and plugin lifetime stay open until delegated recovery settles.
			// An abort then wins before the decision or fallback can mutate later state.
			downstream := settleDownstream(next)
			aborted := signal.Err() != nil
			release()
			if aborted {
				return nil, nil
			}
			if downstream.err != nil {
				logger.Warn(fmt.Sprintf("llm-retry: provider %q always policy ignored a downstream recovery failure: %v", payload.Provider, downstream.err),
					map[string]any{"error": downstream.err})
			}
			if downstream.err == nil && downstream.decision != nil && downstream.decision.Kind == agent.RequestErrorRetry {
				return downstream.decision, nil
			}
		} else if !slices.Contains(policy.RetryableCodes, payload.Failure.Code) {
			return next()
		}

		policyKey := retryPolicyKey(policy)
		retryState := handle.StateOf(payload.Agent.Session())
		previous, hasPrevious := retryState[retryStateKey(payload.Provider, policyKey)]
		previousRetry := 0
		if hasPrevious {
			previousRetry = previous.Retry
		}
		if policy.Mode == retryModeNormal && previousRetry >= policy.MaxRetries {
			return next()
		}
		retry := previousRetry + 1
		retryID := previous.RetryID
		if !hasPrevious {
			retryID = RetryId(crypto.RandomUUID())
		}
		var delayMs float64
		if after := payload.Failure.ProviderRetryAfterMs; after != nil && !math.IsInf(*after, 0) && !math.IsNaN(*after) && *after > 0 {
			if *after > policy.MaxDelayMs {
				if policy.Mode == retryModeNormal {
					return next()
				}
				delayMs = localDelay(policy, retry, random)
			} else {
				delayMs = *after
			}
		} else {
			delayMs = localDelay(policy, retry, random)
		}
		return backoff(c, payload, policy, policyKey, retry, retryID, delayMs)
	}

	var mu sync.Mutex
	listener, err := agent.OnRequestError(ctx, func(c context.Context, payload agent.RequestErrorPayload, next func() (*agent.RequestErrorAction, error)) (*agent.RequestErrorAction, error) {
		// A waterfall may have captured this callback before its registration was
		// removed. Lifetime cancellation must prevent that stale callback from
		// entering a downstream policy after disposal.
		mu.Lock()
		if lifetime.Err() != nil {
			mu.Unlock()
			return nil, nil
		}
		active.Add(1)
		mu.Unlock()
		defer active.Done()
		return recoverRequest(c, payload, next)
	})
	if err != nil {
		abort(nil)
		return err
	}
	_, err = ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			listener.Dispose()
			mu.Lock()
			abort(errors.New("llm-retry plugin disposed"))
			mu.Unlock()
			active.Wait()
		})}
	})
	return err
}

// Plugin mounts the retry executor (DSH module plugin `name`/`inject`/`apply`).
type Plugin struct {
	// Internals are deterministic test hooks (nil fields use the defaults).
	Internals RetryInternals
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the Cordis inject declaration.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, _ := dshsettings.PlainConfig(value).(map[string]any)
	return Apply(ctx, config, p.Internals)
}

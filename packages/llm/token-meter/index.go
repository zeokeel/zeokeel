// Port of DSH packages/llm/token-meter/src/index.ts.
//
// Single replay-aware token-meter service for request and surface pressure.
// The Go port keeps DSH's structure: one service-wide estimator, per-session
// rebuildable replay state, and the four projection units registered on this
// plugin's fiber.

package tokenmeter

import (
	"fmt"
	"runtime"
	"slices"
	"sync"
	"weak"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction-image-offload"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "token-meter"

// ServiceName is the Cordis service name (`ctx.tokenMeter`).
const ServiceName = "tokenMeter"

// Key is the `tokenMeter` service.
var Key = cordis.NewServiceKey[*TokenMeter](ServiceName)

// headerSnapshot is one retained request envelope and the seq that logged it.
type headerSnapshot struct {
	Seq   session.SessionSeq
	Value session.EpochHeader
}

// ReplayState is the rebuildable positional prices of one Session, excluded
// from projection checkpoints.
type ReplayState struct {
	ConsumedEvents     session.SessionLogOffset
	Surface            []MeterSurfaceNode
	Header             *headerSnapshot
	AnchorHeader       *headerSnapshot
	AnchorNodes        []MeterSurfaceNode
	PendingMeasurement *MeasurementState
}

// TokenMeter is the replay owner for one service-wide estimator and isolated
// per-session folds.
type TokenMeter struct {
	ctx cordis.Context

	mu                    sync.Mutex
	states                map[weak.Pointer[session.Session]]*ReplayState
	measurementHandle     *sp.ProjectionHandle[*MeasurementState]
	contextPressureHandle *sp.ProjectionHandle[*ContextPressureState]
}

// NewTokenMeter creates the service value; Activate wires the projections.
func NewTokenMeter(ctx cordis.Context) *TokenMeter {
	return &TokenMeter{ctx: ctx, states: map[weak.Pointer[session.Session]]*ReplayState{}}
}

// ContextPressure reads the latest logged provider prompt size and route
// capacity; fields remain absent until their source events are recorded.
func (m *TokenMeter) ContextPressure(s *session.Session) ContextPressureWire {
	state := &ContextPressureState{}
	if m.contextPressureHandle != nil {
		state = m.contextPressureHandle.StateOf(s)
	}
	if state == nil {
		return ContextPressureWire{}
	}
	return ContextPressureWire{PressureTokens: state.PressureTokens, ContextWindow: state.ContextWindow}
}

// Measure measures current request pressure and surface through the durable
// tail. requestHeader replaces the latest logged envelope for pressure and
// node pricing; the node set always describes the current session surface.
func (m *TokenMeter) Measure(s *session.Session, requestHeader *session.EpochHeader) (TokenMeasurement, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, measurement, err := m.sync(s, true)
	if err != nil {
		return TokenMeasurement{}, err
	}
	var header *session.EpochHeader
	if requestHeader == nil {
		header = cachedHeader(state, measurement.HeaderSeq)
	} else {
		canonical := session.CanonicalHeader(*requestHeader)
		header = &canonical
	}
	pricing := m.routeImagePricing(header)
	fileText := m.fileRequestText()
	surface, err := PriceSurface(state.Surface, pricing, fileText)
	if err != nil {
		return TokenMeasurement{}, err
	}
	anchor := measurement.Anchor

	var baseline TokenMeasurementBaseline
	var surfaceDeltaTokens int
	if anchor != nil && optionalHeaderEquals(cachedHeader(state, anchor.HeaderSeq), header) {
		// Matching headers share one route, so the anchored snapshot reprices
		// under the same pricing as the current surface and the signed delta
		// compares like with like.
		anchorSurface, err := PriceSurface(state.AnchorNodes, pricing, fileText)
		if err != nil {
			return TokenMeasurement{}, err
		}
		anchorSurfaceTokens := anchorSurface.SurfaceTokens + int(anchor.AssistantTokens)
		estimatedAnchorTokens := EstimateToolsTokens(header) + anchorSurfaceTokens
		baseline = TokenMeasurementBaseline{Kind: BaselineEstimated, Tokens: estimatedAnchorTokens}
		if anchor.Usage != nil {
			if usageTotal, usageErr := usageTokensFromRaw(anchor.Usage); usageErr == nil && usageTotal >= estimatedAnchorTokens {
				baseline = TokenMeasurementBaseline{Kind: BaselineUsage, Tokens: usageTotal, Usage: anchor.Usage}
			}
		}
		surfaceDeltaTokens = surface.SurfaceTokens - anchorSurfaceTokens
	} else if header == nil && surface.SurfaceTokens == 0 {
		baseline = TokenMeasurementBaseline{Kind: BaselineNone}
		surfaceDeltaTokens = 0
	} else {
		baseline = TokenMeasurementBaseline{Kind: BaselineEstimated, Tokens: EstimateToolsTokens(header) + surface.SurfaceTokens}
		surfaceDeltaTokens = 0
	}

	total := baseline.Tokens + surfaceDeltaTokens
	if total < 0 {
		total = 0
	}
	return TokenMeasurement{
		LogRevision:        state.ConsumedEvents,
		Baseline:           baseline,
		SurfaceDeltaTokens: surfaceDeltaTokens,
		TotalTokens:        total,
		SurfaceTokens:      surface.SurfaceTokens,
		Nodes:              surface.Nodes,
	}, nil
}

// EstimateMessage heuristically prices one model-visible message (the
// instance face of the pure EstimateMessage export).
func (m *TokenMeter) EstimateMessage(message llm.Message) int { return EstimateMessage(message) }

// routeImagePricing resolves the routed model's image pricing, when the llm
// service and route declare one.
func (m *TokenMeter) routeImagePricing(header *session.EpochHeader) llm.LlmImageRequestPricing {
	if header == nil {
		return nil
	}
	llmRuntime, ok := m.ctx.Get(llm.Key)
	if !ok || llmRuntime == nil {
		return nil
	}
	return llmRuntime.ImageRequestPricing(header.Config.Provider, header.Config.Model)
}

// fileRequestText resolves request-time file projection when an LLM service is
// mounted.
func (m *TokenMeter) fileRequestText() func(llm.FileAttachmentRef) string {
	llmRuntime, ok := m.ctx.Get(llm.Key)
	if !ok || llmRuntime == nil {
		return nil
	}
	return func(ref llm.FileAttachmentRef) string { return llmRuntime.FileRequestText(ref) }
}

// cachedHeader resolves one of the two header payloads retained by the
// rebuildable price cache.
func cachedHeader(state *ReplayState, seq *session.SessionSeq) *session.EpochHeader {
	if seq == nil {
		return nil
	}
	if state.Header != nil && state.Header.Seq == *seq {
		value := state.Header.Value
		return &value
	}
	if state.AnchorHeader != nil {
		value := state.AnchorHeader.Value
		return &value
	}
	return nil
}

// optionalHeaderEquals compares optional envelopes so a headerless estimate
// can track later surface deltas.
func optionalHeaderEquals(left, right *session.EpochHeader) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return session.HeaderEquals(*left, *right)
}

// stateOf reads one Session's replay state (DSH `states.get`).
func (m *TokenMeter) stateOf(s *session.Session) *ReplayState {
	return m.states[weak.Make(s)]
}

// setState installs one Session's replay state; the cell is released when the
// Session is collected (DSH WeakMap).
func (m *TokenMeter) setState(s *session.Session, state *ReplayState) {
	key := weak.Make(s)
	if _, exists := m.states[key]; !exists {
		runtime.AddCleanup(s, func(key weak.Pointer[session.Session]) {
			m.mu.Lock()
			defer m.mu.Unlock()
			delete(m.states, key)
		}, key)
	}
	m.states[key] = state
}

// sync catches rebuildable prices up to the current durable tail.
func (m *TokenMeter) sync(s *session.Session, useProjection bool) (*ReplayState, *MeasurementState, error) {
	state := m.stateOf(s)
	if state == nil {
		state = &ReplayState{PendingMeasurement: &MeasurementState{}}
		m.setState(s, state)
	}
	var projected *MeasurementState
	if useProjection && m.measurementHandle != nil {
		projected = m.measurementHandle.StateOf(s)
	}
	for state.ConsumedEvents < s.Seq() {
		// Cold price caches may replay resident history.
		event, ok := s.EventAt(session.SessionSeq(state.ConsumedEvents))
		if !ok {
			return nil, nil, fmt.Errorf("token meter: session event %d is missing", state.ConsumedEvents)
		}
		var next *MeasurementState
		if projected == nil {
			next = MeasurementProjectionDefinition.Apply(state.PendingMeasurement, event)
		}
		measurement := projected
		if next != nil {
			measurement = next
		}
		if measurement != nil && measurement.InvalidSeq != nil && *measurement.InvalidSeq == event.Seq {
			// Match the original assistant validation order before committing
			// any prices.
			if event.Type == session.EventAssistantMessage {
				if _, err := PlanSurfaceTokens(state.Surface, event); err != nil {
					return nil, nil, err
				}
			}
			if _, err := AdvanceMeasurement(measurement, event); err != nil {
				return nil, nil, err
			}
		}
		if err := m.foldEvent(state, event); err != nil {
			return nil, nil, err
		}
		if next != nil {
			state.PendingMeasurement = next
		}
		state.ConsumedEvents = session.SessionLogOffset(int(state.ConsumedEvents) + 1)
	}
	if projected != nil && (seqMismatch(projected.HeaderSeq, state.Header) ||
		(projected.Anchor != nil && seqMismatch(projected.Anchor.HeaderSeq, state.AnchorHeader))) {
		// A checkpoint reference must match the original journal. Discard the
		// rebuildable cache and use the same calculation from the beginning.
		delete(m.states, weak.Make(s))
		return m.sync(s, false)
	}
	if projected != nil {
		return state, projected, nil
	}
	return state, state.PendingMeasurement, nil
}

// seqMismatch reports `seq !== (snapshot?.seq ?? null)`.
func seqMismatch(seq *session.SessionSeq, snapshot *headerSnapshot) bool {
	if seq == nil {
		return snapshot != nil
	}
	return snapshot == nil || snapshot.Seq != *seq
}

// foldEvent updates only discardable positional prices and the pre-assistant
// view.
func (m *TokenMeter) foldEvent(state *ReplayState, event session.SessionEvent) error {
	if event.Type == session.EventRequestHeader {
		header, err := decodeHeaderValue(dataMember(event, "header"))
		if err != nil {
			return err
		}
		canonical := session.CanonicalHeader(header)
		state.Header = &headerSnapshot{Seq: event.Seq, Value: canonical}
	}
	if event.Type == compactionimageoffload.EventImageOffload {
		targets, err := session.DecodeData[compactionimageoffload.ImageOffloadData](event)
		if err != nil {
			return err
		}
		offloaded := make(map[session.SessionSeq]map[int]bool, len(targets.Targets))
		for _, target := range targets.Targets {
			indexes := make(map[int]bool, len(target.ImageIndexes))
			for _, index := range target.ImageIndexes {
				indexes[index] = true
			}
			offloaded[target.Seq] = indexes
		}
		for index, node := range state.Surface {
			indexes, ok := offloaded[node.Seq]
			if !ok {
				continue
			}
			images := slices.Clone(node.Images)
			for imageIndex := range images {
				if indexes[imageIndex] {
					images[imageIndex].Offloaded = true
				}
			}
			node.Images = images
			state.Surface[index] = node
		}
	}
	var plan *SurfaceTokenPlan
	if session.IsSurfaceEvent(event) {
		next, err := PlanSurfaceTokens(state.Surface, event)
		if err != nil {
			return err
		}
		plan = &next
	}
	if event.Type == session.EventAssistantMessage {
		state.AnchorNodes = slices.Clone(state.Surface)
		state.AnchorHeader = state.Header
	}
	if plan != nil {
		state.Surface = CommitSurfaceTokens(state.Surface, *plan)
	}
	return nil
}

// ConfigSchema is DSH `TokenMeterService.Config`: the token meter has no
// settings, so the schema is the empty object.
var ConfigSchema = schemastery.Object()

// Plugin is the Loader row (`@deepseek-ai/dsh-token-meter`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (Plugin) Inject() []string { return []string{sp.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	if err := ValidateConfigKeys(configObject(config)); err != nil {
		return err
	}
	meter := NewTokenMeter(ctx)
	measurementHandle, err := sp.Register(ctx, MeasurementProjectionDefinition)
	if err != nil {
		return err
	}
	meter.measurementHandle = measurementHandle
	if _, err := sp.Register(ctx, TokenUsageProjectionDefinition); err != nil {
		return err
	}
	pressureHandle, err := sp.Register(ctx, ContextPressureProjectionDefinition)
	if err != nil {
		return err
	}
	meter.contextPressureHandle = pressureHandle
	if _, err := sp.Register(ctx, ContextBreakdownProjectionDefinition); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, meter); err != nil {
		return err
	}
	// Readers catch up independently, while eager observation bounds ordinary
	// read latency without creating state for sessions no consumer has read.
	_, err = session.OnEvent(ctx, func(s *session.Session, _ session.SessionEvent) {
		meter.mu.Lock()
		defer meter.mu.Unlock()
		if meter.stateOf(s) == nil {
			return
		}
		// A malformed log fails again on the next Measure; the listener cannot
		// report it without aborting the append that produced the event.
		_, _, _ = meter.sync(s, true)
	})
	return err
}

// configObject normalizes the loader config value to the DSH config shape.
func configObject(config cordis.Value) TokenMeterConfig {
	if config == nil {
		return nil
	}
	fields, ok := config.(map[string]any)
	if !ok {
		return nil
	}
	return fields
}

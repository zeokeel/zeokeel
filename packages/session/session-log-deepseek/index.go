// Port of DSH packages/session/session-log-deepseek/src/index.ts.
//
// Incremental session-log contribution for official DeepSeek LLM API
// requests. Accepted sequence watermarks live in the canonical log, so
// restart recovery can conservatively resend uncertain tails without
// maintaining another store. Subagent attribution headers are registered
// independently of log upload.

package sessionlogdeepseek

import (
	"fmt"
	"math"
	"runtime"
	"strconv"
	"sync"
	"weak"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "session-log-deepseek"

// ServiceName is the Cordis service name (`ctx.sessionLogDeepSeek`).
const ServiceName = "sessionLogDeepSeek"

// Key resolves `ctx.sessionLogDeepSeek`.
var Key = cordis.NewServiceKey[*SessionLogDeepSeekService](ServiceName)

// FieldName is the request field this package contributes.
const FieldName = "dsh_session_log"

// Subagent attribution headers (DSH DeepSeekLlmApiHeaderMap members).
const (
	HeaderSessionType           = "x-deepseek-harness-session-type"
	HeaderSubagentParentSession = "x-deepseek-harness-subagent-parent-session-id"
)

// Inject lists the services required to resolve sessions and contribute the
// provider request field.
var Inject = []string{ext.ServiceName, session.ServiceName}

// Config is the DSH Session-log request contribution schema.
var Config = schemastery.Object(
	schemastery.Field("enabled", schemastery.Boolean().Default(true).Volatile()),
	schemastery.Field("maxBytes", schemastery.Number().Step(1).Min(1).Default(float64(8*1024*1024))),
)

// SessionLogDeepSeekConfig is the decoded Config.
type SessionLogDeepSeekConfig struct {
	// Enabled contributes `dsh_session_log` to official DeepSeek requests;
	// read for each request. nil reads as true.
	Enabled *cosmokit.Volatile `json:"enabled"`
	// MaxBytes is the largest serialized field, in UTF-8 bytes, one request
	// carries.
	MaxBytes float64 `json:"maxBytes"`
}

func (c SessionLogDeepSeekConfig) enabled() bool {
	if c.Enabled == nil {
		return true
	}
	enabled, ok := c.Enabled.Get().(bool)
	return !ok || enabled
}

// --- per-Session weak caches (DSH module WeakMaps) ---

type weakCache[V any] struct {
	mu      sync.Mutex
	entries map[weak.Pointer[session.Session]]V
}

func (c *weakCache[V]) get(s *session.Session) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[weak.Make(s)]
	return v, ok
}

func (c *weakCache[V]) set(s *session.Session, v V) {
	key := weak.Make(s)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[weak.Pointer[session.Session]]V{}
	}
	if _, ok := c.entries[key]; !ok {
		runtime.AddCleanup(s, func(key weak.Pointer[session.Session]) {
			c.mu.Lock()
			delete(c.entries, key)
			c.mu.Unlock()
		}, key)
	}
	c.entries[key] = v
}

type acceptanceFold struct {
	scannedEvents session.SessionLogOffset
	throughSeq    session.SessionSeqCursor
}

var (
	acceptanceFolds weakCache[acceptanceFold]
	// blockedWarnings is the event each Session's upload was last reported
	// blocked at; a block is logged once.
	blockedWarnings weakCache[session.SessionSeq]
)

// acceptanceLog is the Session surface the acceptance fold reads (a seam for
// tests that observe reads).
type acceptanceLog interface {
	ID() session.SessionID
	Header() session.SessionHeader
	Seq() session.SessionLogOffset
	EventAt(seq session.SessionSeq) (session.SessionEvent, bool)
}

// AcceptedThrough returns the highest confirmed sequence for this exact
// Session format generation, or -1 before any accepted request. Only events
// appended after the cached scan are folded.
func AcceptedThrough(s *session.Session) (session.SessionSeqCursor, error) {
	previous, ok := acceptanceFolds.get(s)
	var prev *acceptanceFold
	if ok {
		prev = &previous
	}
	fold, err := foldAcceptance(s, prev)
	if err != nil {
		return 0, err
	}
	acceptanceFolds.set(s, fold)
	return fold.throughSeq, nil
}

func foldAcceptance(s acceptanceLog, previous *acceptanceFold) (acceptanceFold, error) {
	throughSeq := session.SessionSeqCursor(-1)
	start := session.SessionLogOffset(0)
	if previous != nil {
		throughSeq = previous.throughSeq
		start = previous.scannedEvents
	}
	length := s.Seq()
	header := s.Header()
	for index := start; index < length; index++ {
		event, ok := s.EventAt(session.SessionSeq(index))
		if !ok {
			return acceptanceFold{}, fmt.Errorf("session-log-deepseek: missing event %d below captured length %d", index, length)
		}
		if event.Type != EventDeliveryAccepted {
			continue
		}
		data, _ := sf.AsObject(event.Data)
		formatVersion := 0.0
		if data != nil {
			if raw, has := data.Get("sessionFormatVersion"); has && raw != nil {
				number, isNumber := raw.(float64)
				if !isNumber || !isSafeInteger(number) || number < 0 || math.Signbit(number) {
					return acceptanceFold{}, fmt.Errorf("session-log-deepseek: malformed acceptance format version at seq %d", event.Seq)
				}
				formatVersion = number
			}
		}
		if int(formatVersion) != header.Version {
			continue
		}
		malformed := fmt.Errorf("session-log-deepseek: malformed acceptance watermark at seq %d", event.Seq)
		if data == nil {
			return acceptanceFold{}, malformed
		}
		rawSeq, _ := data.Get("throughSeq")
		number, isNumber := rawSeq.(float64)
		if !isNumber || !isSafeInteger(number) || number < 0 {
			return acceptanceFold{}, malformed
		}
		acceptedSeq := int(number)
		sessionID, isString := data.At("sessionId").(string)
		if !isString || sessionID == "" || acceptedSeq >= int(event.Seq) {
			return acceptanceFold{}, malformed
		}
		if session.SessionID(sessionID) != s.ID() {
			continue
		}
		if acceptedSeq > throughSeq {
			throughSeq = acceptedSeq
		}
	}
	return acceptanceFold{scannedEvents: length, throughSeq: throughSeq}, nil
}

func isSafeInteger(n float64) bool {
	return !math.IsInf(n, 0) && !math.IsNaN(n) && n == math.Trunc(n) && math.Abs(n) <= session.MaxSafeInteger
}

// wireHeader translates logical Session metadata to raw external request fields.
func wireHeader(s *session.Session) DeepSeekSessionLogWireHeader {
	header := s.Header()
	wire := DeepSeekSessionLogWireHeader{
		Version:         header.Version,
		ID:              string(header.ID),
		CreatedAt:       header.CreatedAt,
		Cwd:             header.Cwd,
		ParentSession:   string(header.ParentSession),
		Origin:          string(header.Origin),
		DelegationDepth: header.DelegationDepth,
		AgentPreset:     header.AgentPreset,
	}
	if header.IsSeeded {
		seed := int(s.InheritedEventCount())
		wire.SeedLength = &seed
	}
	return wire
}

// wireEvent translates compile-time sequence brands to raw numeric request fields.
func wireEvent(event session.SessionEvent) DeepSeekSessionLogWireEvent {
	wire := DeepSeekSessionLogWireEvent{
		Type: event.Type, Seq: int(event.Seq), Time: event.Time, Data: event.Data, Ignorable: event.Ignorable,
	}
	switch event.Type {
	case session.EventDeveloperMessage, session.EventSystemMessage, session.EventUserMessage, session.EventToolResult:
		wire.SurfaceOp, wire.HasSurfaceOp = wireSurfaceOp(event.SurfaceOp), true
		if event.SourceEventSeqs != nil {
			seqs := make([]sf.Value, len(event.SourceEventSeqs))
			for i, seq := range event.SourceEventSeqs {
				seqs[i] = float64(seq)
			}
			wire.SourceEventSeqs, wire.HasSourceEventSeqs = seqs, true
		}
	case session.EventAssistantMessage:
		wire.SurfaceOp, wire.HasSurfaceOp = wireSurfaceOp(event.SurfaceOp), true
	default:
		// Restored unknown ignorable records are opaque, not current surface events.
		if !session.KnownSessionEventTypes[event.Type] && event.Ignorable {
			envelope := event.ToObject()
			wire.SurfaceOp, wire.HasSurfaceOp = envelope.Get("surfaceOp")
			wire.SourceEventSeqs, wire.HasSourceEventSeqs = envelope.Get("sourceEventSeqs")
		}
	}
	return wire
}

func wireSurfaceOp(op *session.SurfaceOp) sf.Value {
	if op == nil {
		// Unreachable for a validated surface event.
		return "append"
	}
	return op.Value()
}

// jsonBytes is the UTF-8 length of one value's JSON text as the request body
// encodes it; ok is false when the value fails to serialize (counts as
// exceeding every limit).
func jsonBytes(value *sf.Object) (int, bool) {
	text, err := sf.MarshalJS(value)
	if err != nil {
		return 0, false
	}
	return len(text), true
}

type exclusionEntry struct {
	exclude SessionLogUploadExclusion
}

// SessionLogDeepSeekService is the incremental Session-log contributor with
// caller-owned upload exclusions (`ctx.sessionLogDeepSeek`).
type SessionLogDeepSeekService struct {
	mu         sync.Mutex
	exclusions []*exclusionEntry
}

// RegisterExclusion excludes matching requests before reading or preparing
// their log contribution. Any matching rule suppresses both the field and its
// acceptance callback; a failing rule fails this contribution (the extension
// registry omits it and reports the error). The registration is an effect
// owned by ctx (the caller); the returned function disposes it.
func (s *SessionLogDeepSeekService) RegisterExclusion(ctx cordis.Context, exclude SessionLogUploadExclusion) (func(), error) {
	entry := &exclusionEntry{exclude: exclude}
	disposer, err := ctx.EffectLabeled("sessionLogDeepSeek.registerExclusion()", func() cordis.Effect {
		s.mu.Lock()
		s.exclusions = append(s.exclusions, entry)
		s.mu.Unlock()
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			for i, current := range s.exclusions {
				if current == entry {
					s.exclusions = append(s.exclusions[:i:i], s.exclusions[i+1:]...)
					break
				}
			}
		})}
	})
	if err != nil {
		return nil, err
	}
	return func() { disposer.Dispose() }, nil
}

func (s *SessionLogDeepSeekService) excluded(request SessionLogUploadRequest) (bool, error) {
	s.mu.Lock()
	entries := append([]*exclusionEntry(nil), s.exclusions...)
	s.mu.Unlock()
	for _, entry := range entries {
		matched, err := entry.exclude(request)
		if err != nil {
			return false, err
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}

// Plugin mounts SessionLogDeepSeekService (DSH `apply` →
// `ctx.plugin(SessionLogDeepSeekService, config)`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the Cordis inject declaration.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config SessionLogDeepSeekConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	registry, err := cordis.Require(ctx, ext.Key)
	if err != nil {
		return err
	}
	sessions, err := cordis.Require(ctx, session.Key)
	if err != nil {
		return err
	}
	service := &SessionLogDeepSeekService{}
	maxBytes := int(config.MaxBytes)
	logger := ctx.Logger()

	// Header attribution reads Session metadata only, so `enabled` does not gate it.
	subagent := func(request ext.DeepSeekLlmApiHeaderRequest) (session.SessionHeader, bool) {
		if request.SessionID == "" {
			return session.SessionHeader{}, false
		}
		s, ok := sessions.Get(session.SessionID(request.SessionID))
		if !ok {
			return session.SessionHeader{}, false
		}
		header := s.Header()
		return header, header.Origin == "subagent"
	}
	if _, err := registry.RegisterHeader(ctx, HeaderSessionType, ext.HeaderProviderFunc(func(request ext.DeepSeekLlmApiHeaderRequest) (string, bool, error) {
		if _, ok := subagent(request); !ok {
			return "", false, nil
		}
		return "subagent", true, nil
	})); err != nil {
		return err
	}
	if _, err := registry.RegisterHeader(ctx, HeaderSubagentParentSession, ext.HeaderProviderFunc(func(request ext.DeepSeekLlmApiHeaderRequest) (string, bool, error) {
		header, ok := subagent(request)
		if !ok || header.ParentSession == "" {
			return "", false, nil
		}
		return string(header.ParentSession), true, nil
	})); err != nil {
		return err
	}
	if _, err := registry.Register(ctx, FieldName, ext.ExtensionProviderFunc(func(request ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtension, error) {
		if !config.enabled() {
			return nil, nil
		}
		if request.SessionID == "" {
			return nil, nil
		}
		s, ok := sessions.Get(session.SessionID(request.SessionID))
		if !ok {
			return nil, nil
		}
		excluded, err := service.excluded(SessionLogUploadRequest{SessionID: s.ID(), Purpose: request.Purpose})
		if err != nil {
			return nil, err
		}
		if excluded {
			return nil, nil
		}
		return prepare(s, maxBytes, logger)
	})); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// prepare builds the longest pending event prefix that fits maxBytes.
func prepare(s *session.Session, maxBytes int, logger *cordis.Logger) (*ext.PreparedDeepSeekLlmApiExtension, error) {
	afterSeq, err := AcceptedThrough(s)
	if err != nil {
		return nil, err
	}
	pending := s.SnapshotEvents(session.SessionLogOffset(afterSeq+1), s.Seq())
	header := s.Header()
	value := DeepSeekSessionLogExtension{
		Version:              1,
		SessionFormatVersion: header.Version,
		Session:              wireHeader(s),
		AfterSeq:             afterSeq,
	}
	// Field bytes without events or throughSeq digits; each candidate prefix adds its own.
	envelopeBytes, _ := jsonBytes(value.Value())
	bytes := envelopeBytes - 1
	events := []DeepSeekSessionLogWireEvent{}
	// Field bytes with the last examined event; when none fits, the first event's own field size.
	candidateBytes, finite := 0, true
	for _, event := range pending {
		wire := wireEvent(event)
		size, ok := jsonBytes(wire.Value())
		if !ok {
			finite = false
			break
		}
		next := bytes + size
		if len(events) > 0 {
			next++
		}
		candidateBytes = next + len(strconv.Itoa(int(event.Seq)))
		if candidateBytes > maxBytes {
			break
		}
		bytes = next
		events = append(events, wire)
	}
	if len(events) == 0 {
		if len(pending) > 0 {
			first := pending[0]
			if last, ok := blockedWarnings.get(s); !ok || last != first.Seq {
				blockedWarnings.set(s, first.Seq)
				seq := strconv.Itoa(int(first.Seq))
				if finite {
					logger.Warn(fmt.Sprintf("session-log-deepseek: event %s of session %q needs a %d-byte dsh_session_log field, above maxBytes %d; this session's upload stays at event %s until maxBytes admits it",
						seq, string(s.ID()), candidateBytes, maxBytes, seq), nil)
				} else {
					logger.Warn(fmt.Sprintf("session-log-deepseek: event %s of session %q is too large to serialize into a dsh_session_log field; this session's upload stays at event %s",
						seq, string(s.ID()), seq), nil)
				}
			}
		}
		return nil, nil
	}
	throughSeq := pending[len(events)-1].Seq
	value.ThroughSeq = int(throughSeq)
	value.Events = events
	return &ext.PreparedDeepSeekLlmApiExtension{
		Value: value,
		Accept: func() error {
			_, err := s.Append(EventDeliveryAccepted, DeliveryAcceptedData{
				SessionID:            s.ID(),
				SessionFormatVersion: header.Version,
				ThroughSeq:           throughSeq,
			}, nil)
			return err
		},
	}, nil
}

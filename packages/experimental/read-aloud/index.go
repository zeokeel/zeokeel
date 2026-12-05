// Port of DSH packages/experimental/read-aloud/src/index.ts.
//
// Authenticated, cancellation-aware Client access to paced read-aloud. The
// Client asks for one segment of a reply at a time, so text the listener has
// not reached is never submitted for synthesis.

package readaloud

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.readAloud`).
const ServiceName = "readAloud"

// Key resolves `ctx.readAloud`: the experimental read-aloud Remote
// controller.
var Key = cordis.NewServiceKey[*ReadAloudController](ServiceName)

// Name is the Cordis plugin name (DSH's default-exported class).
const Name = "ReadAloudController"

// Namespace is the Remote namespace.
const Namespace = "readAloud"

// Inject is DSH `static inject`.
var Inject = []string{texttospeech.ServiceName, typertregistry.ServiceName, session.ServiceName, sessionpersistence.ServiceName}

// ConfigSchema is DSH `ReadAloudController.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("segmentSeconds", schemastery.Number().Min(5).Max(300).Default(30)),
	schemastery.Field("dispatchBelowSeconds", schemastery.Number().Min(1).Max(300).Default(15)),
)

// Config is the pacing of one reading; both values trade cost after an
// early stop against the number of requests.
type Config struct {
	// SegmentSeconds is the estimated spoken length, in seconds, of the text
	// one synthesis request carries.
	SegmentSeconds float64 `json:"segmentSeconds"`
	// DispatchBelowSeconds: the Client requests the next segment once this
	// many seconds of received audio, or fewer, remain unplayed.
	DispatchBelowSeconds float64 `json:"dispatchBelowSeconds"`
}

// frameMs is the audio in one frame sent to the Client, in milliseconds.
const frameMs = 200

// sampleBytes is the bytes per sample of 16-bit mono PCM.
const sampleBytes = 2

// sampleText is the sentence `sample` speaks, by language. The Host owns the
// text, so a Client cannot have other text spoken.
var sampleText = map[string]string{
	"zh": "你好，这是语音朗读的试听。",
	"en": "Hello, this is how read aloud sounds.",
	"ja": "こんにちは、読み上げの試聴です。",
}

// fallbackSample is spoken for a language without a sentence of its own.
const fallbackSample = "Hello, this is how read aloud sounds."

// liveSession is one live Session as read-aloud sees it: its log length and
// its flush (DSH `ctx.sessions.get` / `ctx.sessions.flush`).
type liveSession struct {
	length int
	flush  func(context.Context) error
}

// ReadAloudController owns the `readAloud` Remote methods. Read-aloud calls
// never activate, read from, or submit to an Agent, and append no Session
// event.
type ReadAloudController struct {
	config      Config
	tts         *texttospeech.TextToSpeech
	live        func(id string) *liveSession
	persistence sessionpersistence.SessionPersistence
}

func selected(snapshot texttospeech.SynthesisSnapshot) *texttospeech.SynthesisProviderView {
	for index := range snapshot.Providers {
		if snapshot.Providers[index].ID == snapshot.Selected {
			return &snapshot.Providers[index]
		}
	}
	return nil
}

func stateOf(provider *texttospeech.SynthesisProviderView) string {
	if provider.Availability.Phase == texttospeech.PhaseReady {
		return StateReady
	}
	if provider.Availability.Phase == texttospeech.PhaseUnavailable {
		return StateSignInRequired
	}
	return StateUnavailable
}

func statusOf(snapshot texttospeech.SynthesisSnapshot) ReadAloudStatus {
	provider := selected(snapshot)
	if provider == nil {
		return ReadAloudStatus{State: StateUnavailable}
	}
	return ReadAloudStatus{State: stateOf(provider), Synthesis: &SynthesisFacts{
		Voices: provider.Voices, Voice: provider.Voice, SampleRate: provider.Audio.SampleRate,
	}}
}

// Follow follows whether a reading can start and which voices exist, so the
// Client offers the action only while it can and shows the saved voice: the
// current status, then each change of it.
func (c *ReadAloudController) Follow(signal context.Context, yield func(ReadAloudStatus) error) error {
	last := ""
	return c.tts.Follow(signal, func(snapshot texttospeech.SynthesisSnapshot) error {
		status := statusOf(snapshot)
		key, _ := json.Marshal(status)
		if string(key) == last {
			return nil
		}
		last = string(key)
		return yield(status)
	})
}

// Configure saves the voice that readings started afterwards use.
func (c *ReadAloudController) Configure(selection VoiceSelection) error {
	return c.tts.Configure(texttospeech.SynthesisSelectionPatch{Voice: selection.Voice})
}

// Plan locates one finalized assistant message and cuts its readable text
// into segments: the message's log position, its segments, the voice, and
// the pacing and audio facts; no text leaves the Host.
func (c *ReadAloudController) Plan(target ReadingTarget, signal context.Context) (*ReadingPlan, error) {
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	provider, err := c.provider()
	if err != nil {
		return nil, err
	}
	reply, err := c.reply(target, nil, signal)
	if err != nil {
		return nil, err
	}
	return &ReadingPlan{
		Seq:             reply.Seq,
		Segments:        SegmentSpeech(SpeechText(reply.Markdown), c.rule(provider)),
		DispatchBelowMs: c.config.DispatchBelowSeconds * 1000,
		SampleRate:      provider.Audio.SampleRate,
		Voice:           provider.Voice,
	}, nil
}

// Synthesize synthesizes one planned segment in the plan's voice. The range
// must be a segment of the message under the current configuration, so a
// Client cannot have other text spoken. It yields frames of whole PCM
// samples in playback order; signal ends the provider request.
func (c *ReadAloudController) Synthesize(request SegmentRequest, signal context.Context, yield func(AudioFrame) error) error {
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	provider, err := c.provider()
	if err != nil {
		return err
	}
	seq := int(request.Seq)
	reply, err := c.reply(ReadingTarget{SessionID: request.SessionID, MessageID: request.MessageID}, &seq, signal)
	if err != nil {
		return err
	}
	text := utf16.Encode([]rune(SpeechText(reply.Markdown)))
	matches := false
	for _, segment := range segmentUnits(text, c.rule(provider)) {
		if float64(segment.Start) == request.Start && float64(segment.End) == request.End {
			matches = true
			break
		}
	}
	if !matches {
		return gateway.NewRemoteError(ErrStalePlan, "The range is not a segment of this message", map[string]any{"reason": "range-mismatch"})
	}
	offered := false
	for _, voice := range provider.Voices {
		offered = offered || voice == request.Voice
	}
	if !offered {
		return gateway.NewRemoteError(ErrStalePlan, "The provider does not offer the voice of this plan", map[string]any{"reason": "voice-not-offered"})
	}
	segment := string(utf16.Decode(text[int(request.Start):int(request.End)]))
	return c.speak(provider, segment, request.Voice, signal, yield)
}

// Sample speaks the Host's sample sentence in one voice, so a listener can
// choose between voices: frames of whole PCM samples in playback order, at
// SynthesisFacts.SampleRate.
func (c *ReadAloudController) Sample(request SampleRequest, signal context.Context, yield func(AudioFrame) error) error {
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	provider, err := c.provider()
	if err != nil {
		return err
	}
	text, ok := sampleText[request.Language]
	if !ok {
		text = fallbackSample
	}
	return c.speak(provider, text, request.Voice, signal, yield)
}

// yieldError marks a failure of the consumer, which is not a synthesis
// failure.
type yieldError struct{ err error }

func (e *yieldError) Error() string { return e.err.Error() }

// speak is one synthesis as frames; every failure but the caller's
// cancellation is reported as a synthesis failure.
func (c *ReadAloudController) speak(provider *texttospeech.SynthesisProviderView, text, voice string, signal context.Context, yield func(AudioFrame) error) error {
	frameBytes := int(math.Round(float64(provider.Audio.SampleRate)*frameMs/1000)) * sampleBytes
	err := func() error {
		spec, err := c.tts.Resolve(texttospeech.SynthesisRequest{Text: text, Voice: &voice})
		if err != nil {
			return err
		}
		stream, err := c.tts.Synthesize(spec, signal)
		if err != nil {
			return err
		}
		defer stream.Close()
		return PCMFrames(stream.Next, frameBytes, func(frame []byte) error {
			if err := yield(AudioFrame{PCM: base64.StdEncoding.EncodeToString(frame)}); err != nil {
				return &yieldError{err}
			}
			return nil
		})
	}()
	if err == nil {
		return nil
	}
	var consumer *yieldError
	if errors.As(err, &consumer) {
		return consumer.err
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	return synthesisFailure(err)
}

func (c *ReadAloudController) rule(provider *texttospeech.SynthesisProviderView) SegmentRule {
	return SegmentRule{TargetMs: c.config.SegmentSeconds * 1000, MaxCharacters: provider.MaxCharacters}
}

// provider is the configured provider's facts and current voice;
// segmentation and audio decoding depend on the facts.
func (c *ReadAloudController) provider() (*texttospeech.SynthesisProviderView, error) {
	snapshot := c.tts.Snapshot()
	provider := selected(snapshot)
	if provider == nil {
		unavailable := "Speech synthesis provider is unavailable: " + string(snapshot.Selected)
		return nil, synthesisFailure(texttospeech.NewSpeechSynthesisError(texttospeech.FailureServiceUnavailable, unavailable, nil))
	}
	return provider, nil
}

// reply reads the message from storage. A live Session is flushed first,
// because its newest events may not be stored yet, and reports its own log
// length; a stored one reports the length its backend has at hand.
func (c *ReadAloudController) reply(target ReadingTarget, seq *int, signal context.Context) (*StoredReply, error) {
	live := c.live(target.SessionID)
	var stored *sessionpersistence.SessionPersistenceSnapshot
	if live == nil {
		snapshot, err := c.persistence.Stat(signal, session.SessionID(target.SessionID))
		if err != nil {
			return nil, err
		}
		stored = snapshot
	}
	var reply *StoredReply
	if live != nil || stored != nil {
		if live != nil {
			if err := live.flush(signal); err != nil {
				return nil, err
			}
		}
		handle, err := c.persistence.Open(signal, session.SessionID(target.SessionID), sessionpersistence.AccessRead)
		if err != nil {
			return nil, err
		}
		defer handle.Close()
		if seq == nil {
			var length *int
			if live != nil {
				length = &live.length
			} else if stored.EventCount != nil {
				length = stored.EventCount
			}
			reply, err = FindReply(signal, handle, target.MessageID, length)
		} else {
			reply, err = ReplyAt(signal, handle, target.MessageID, *seq)
		}
		if err != nil {
			return nil, err
		}
	}
	if reply == nil {
		return nil, gateway.NewRemoteError(ErrMessageNotFound, "The Session holds no such assistant message", map[string]any{"reason": "message-not-found"})
	}
	return reply, nil
}

func synthesisFailure(err error) error {
	reason := err.Error()
	details := map[string]any{"reason": reason}
	var classified *texttospeech.SpeechSynthesisError
	if errors.As(err, &classified) && classified == err {
		details["code"] = classified.Code
	}
	return gateway.NewRemoteError(ErrSynthesisFailed, reason, details)
}

// remote argument records (one parameter each, by its DSH name).
type (
	configureArgs struct {
		Selection VoiceSelection `remote:"selection"`
	}
	planArgs struct {
		Target ReadingTarget `remote:"target"`
	}
	synthesizeArgs struct {
		Request SegmentRequest `remote:"request"`
	}
	sampleArgs struct {
		Request SampleRequest `remote:"request"`
	}
)

// sessionOf is a resource reader naming the Session a call touches, so
// access is decided per Session.
func sessionOf(args ...any) (any, error) {
	if len(args) == 0 {
		return nil, nil
	}
	switch value := args[0].(type) {
	case ReadingTarget:
		return value.SessionID, nil
	case SegmentRequest:
		return value.SessionID, nil
	}
	return nil, nil
}

// Plugin mounts ReadAloudController.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate provides `ctx.readAloud` and registers its Remote methods.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	tts, err := cordis.Require(ctx, texttospeech.Key)
	if err != nil {
		return err
	}
	sessions, err := cordis.Require(ctx, session.Key)
	if err != nil {
		return err
	}
	persistence, err := cordis.Require(ctx, sessionpersistence.Key)
	if err != nil {
		return err
	}
	controller := &ReadAloudController{config: config, tts: tts, persistence: persistence, live: func(id string) *liveSession {
		live, ok := sessions.Get(session.SessionID(id))
		if !ok || live == nil {
			return nil
		}
		return &liveSession{length: int(live.Seq()), flush: func(signal context.Context) error {
			_, err := sessions.Flush(signal, live)
			return err
		}}
	}}
	if _, err := ctx.Provide(Key, controller); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, readAloudMethods...)
	return err
}

// readAloudOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func readAloudOf(inv *gateway.Invocation) *ReadAloudController {
	return gateway.MustReceiver[*ReadAloudController](inv)
}

var (
	// service is the option every `readAloud` method carries: the Cordis key
	// checked (and resolved) at call time.
	service = gateway.WithService(ServiceName)
	// resources declares the `session` resource kind (`@Remote({resources})`).
	resources = gateway.WithResources(map[string]gateway.ResourceReader{"session": sessionOf})
)

// readAloudMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var readAloudMethods = []gateway.Method{
	gateway.Stream(Namespace, "follow", func(inv *gateway.Invocation, _ struct{}, yield func(ReadAloudStatus) error) error {
		return readAloudOf(inv).Follow(inv.Signal, yield)
	}, service, gateway.WithCancellation()),
	gateway.Unary(Namespace, "configure", func(inv *gateway.Invocation, args configureArgs) (gateway.Void, error) {
		return gateway.Void{}, readAloudOf(inv).Configure(args.Selection)
	}, service),
	gateway.Unary(Namespace, "plan", func(inv *gateway.Invocation, args planArgs) (*ReadingPlan, error) {
		return readAloudOf(inv).Plan(args.Target, inv.Signal)
	}, service, gateway.WithCancellation(), resources),
	gateway.Stream(Namespace, "synthesize", func(inv *gateway.Invocation, args synthesizeArgs, yield func(AudioFrame) error) error {
		return readAloudOf(inv).Synthesize(args.Request, inv.Signal, yield)
	}, service, gateway.WithCancellation(), resources),
	gateway.Stream(Namespace, "sample", func(inv *gateway.Invocation, args sampleArgs, yield func(AudioFrame) error) error {
		return readAloudOf(inv).Sample(args.Request, inv.Signal, yield)
	}, service, gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, readAloudMethods...) }

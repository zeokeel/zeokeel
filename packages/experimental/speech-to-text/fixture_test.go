// Test fixtures shared by the ports of DSH tests/service.spec.ts and
// tests/automatic.spec.ts: providers, preparation stand-ins, and the
// `liveConfig` mount (the service behind the real Loader with a settings
// stand-in that writes patches back into its live entry config).

package speechtotext

import (
	"context"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

var result = Transcript{Text: "hello", AudioSeconds: 1, InferenceSeconds: 0.1}

var audio = []byte{1, 2}

func str(value string) *string { return &value }

// preparation is a provider-owned readiness the test changes.
type preparation struct {
	mu        sync.Mutex
	state     SpeechPreparationState
	listeners map[int]func()
	next      int
	prepares  []SpeechPreparationOptions
	cancels   int
	unsubs    int
}

func newPreparation(state SpeechPreparationState) *preparation {
	return &preparation{state: state, listeners: map[int]func(){}}
}

func (p *preparation) Snapshot() SpeechPreparationState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

func (p *preparation) Subscribe(listener func()) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := p.next
	p.next++
	p.listeners[id] = listener
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if _, ok := p.listeners[id]; ok {
			p.unsubs++
		}
		delete(p.listeners, id)
	}
}

func (p *preparation) Prepare(options SpeechPreparationOptions) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prepares = append(p.prepares, options)
	return nil
}

func (p *preparation) Cancel() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancels++
	return nil
}

func (p *preparation) set(state SpeechPreparationState) {
	p.mu.Lock()
	p.state = state
	listeners := []func(){}
	for _, listener := range p.listeners {
		listeners = append(listeners, listener)
	}
	p.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// recorder records transcriptions.
type recorder struct {
	mu    sync.Mutex
	calls []SpeechInput
}

func (r *recorder) transcribe(input SpeechInput, _ context.Context) (Transcript, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, input)
	return result, nil
}

func (r *recorder) last() SpeechInput {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[len(r.calls)-1]
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

// provider builds a provider with the given languages and optional
// preparation.
func provider(id string, languages []string, prep *preparation) (*SpeechProvider, *recorder) {
	rec := &recorder{}
	p := &SpeechProvider{Info: SpeechProviderInfo{ID: id, Name: id, Location: LocationCloud, Languages: languages}, Transcribe: rec.transcribe}
	if prep != nil {
		p.Preparation = prep
	}
	return p, rec
}

// localProvider is service.spec's `provider(id)`.
func localProvider(id string) *SpeechProvider {
	return &SpeechProvider{Info: SpeechProviderInfo{ID: id, Name: id, Location: LocationHostLocal, Languages: []string{"auto", "zh", "en", "ja"}},
		Transcribe: func(SpeechInput, context.Context) (Transcript, error) { return result, nil }}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func register(t *testing.T, speech *SpeechToText, p *SpeechProvider) func() {
	t.Helper()
	dispose, err := speech.Register(p)
	must(t, err)
	return dispose
}

// plain mounts the service directly on a root (DSH `ctx.plugin(SpeechToText, config)`).
func plain(t *testing.T, config map[string]any) (*SpeechToText, *cordis.Fiber, cordis.Context) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(&Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	must(t, err)
	speech, _ := cordis.Get(root, Key)
	return speech, fiber, root
}

// settingsStub records the patches and applies them to the live entry.
type settingsStub struct {
	mu     sync.Mutex
	writes []map[string]any
	apply  func(map[string]any) error
}

func (s *settingsStub) Update(_ string, patch any, _ *int) error {
	value := patch.(map[string]any)
	s.mu.Lock()
	s.writes = append(s.writes, value)
	s.mu.Unlock()
	if s.apply == nil {
		return nil
	}
	return s.apply(value)
}

type live struct {
	root     cordis.Context
	loader   *loader.Loader
	entry    *loader.Entry
	id       string
	speech   *SpeechToText
	settings *settingsStub
}

// mounted is DSH `mounted(ctx, config)`: liveConfig plus a settings stub.
func mounted(t *testing.T, config map[string]any) *live {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{Builtins: map[string]registry.Factory{"group": loader.NewGroup}})
	must(t, err)
	l.SetBuiltin("speech", func() cordis.Plugin { return &Plugin{} })
	id, err := l.Create(loader.EntryOptions{"id": "speech-to-text", "name": "cordis:speech", "config": config}, "", -1)
	must(t, err)
	entry, ok := l.Store(id)
	if !ok {
		t.Fatal("entry missing")
	}
	speech, _ := cordis.Get(root, Key)
	if speech == nil {
		t.Fatalf("speechToText missing: %v", entry.Fiber().Error())
	}
	result := &live{root: root, loader: l, entry: entry, id: id, speech: speech, settings: &settingsStub{}}
	result.settings.apply = result.update
	_, err = root.Provide(settingsKey, SettingsUpdater(result.settings))
	must(t, err)
	return result
}

// update merges patch over the retained raw config (DSH `liveConfig.update`).
func (l *live) update(patch map[string]any) error {
	next := map[string]any{}
	raw, _ := l.entry.Config().(map[string]any)
	for key, value := range raw {
		next[key] = value
	}
	for key, value := range patch {
		next[key] = value
	}
	if _, err := l.entry.ResolveConfig(next); err != nil {
		return err
	}
	return l.loader.Update(l.id, loader.EntryOptions{"config": next})
}

func (l *live) writes() []map[string]any {
	l.settings.mu.Lock()
	defer l.settings.mu.Unlock()
	return append([]map[string]any(nil), l.settings.writes...)
}

// follower runs Follow on a goroutine and exposes its snapshots.
type follower struct {
	items chan SpeechSnapshot
	done  chan error
	stop  context.CancelFunc
}

func follow(speech *SpeechToText, parent context.Context) *follower {
	ctx, stop := context.WithCancel(parent)
	f := &follower{items: make(chan SpeechSnapshot), done: make(chan error, 1), stop: stop}
	go func() {
		f.done <- speech.Follow(ctx, func(snapshot SpeechSnapshot) error {
			select {
			case f.items <- snapshot:
				return nil
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		})
		close(f.items)
	}()
	return f
}

// next is `(await stream.next())`: ok false once the stream ended.
func (f *follower) next(t *testing.T) (SpeechSnapshot, bool) {
	t.Helper()
	select {
	case snapshot, ok := <-f.items:
		return snapshot, ok
	case <-time.After(5 * time.Second):
		t.Fatal("no snapshot")
		return SpeechSnapshot{}, false
	}
}

func eventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

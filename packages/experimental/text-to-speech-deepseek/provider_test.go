// Port of DSH packages/experimental/text-to-speech-deepseek/tests/provider.spec.ts:
// registration, credential order and availability through `ctx.deepseekAuth`,
// failure classes, and disposal — against an httptest double of the API.

package texttospeechdeepseek

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
)

const providerID texttospeech.SynthesisProviderID = "deepseek-tts"

const apiKey credentials.CredentialRef = "DEEPSEEK_API_KEY"

func pcm(values ...byte) []byte { return values }

// accountDouble is an account service stand-in whose sign-in the test
// switches.
type accountDouble struct {
	mu       sync.Mutex
	current  bool
	revoked  context.Context
	revoke   context.CancelFunc
	rejected []string
}

func newAccount(signedIn bool) *accountDouble {
	a := &accountDouble{current: signedIn}
	a.revoked, a.revoke = context.WithCancel(context.Background())
	return a
}

func (a *accountDouble) ResolveRequestCredential(url string) (*deepseekaccount.AccountRequestCredential, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.current {
		return nil, nil
	}
	return &deepseekaccount.AccountRequestCredential{
		Headers: map[string]string{"x-dsh-auth-token": "account-token"}, Revoked: a.revoked,
		Reject: func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.rejected = append(a.rejected, url)
			a.current = false
		},
	}, nil
}

func (a *accountDouble) signIn() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.current = true
}

func (a *accountDouble) signOut() {
	a.mu.Lock()
	a.current = false
	revoke := a.revoke
	a.revoked, a.revoke = context.WithCancel(context.Background())
	a.mu.Unlock()
	revoke()
}

func (a *accountDouble) rejections() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.rejected...)
}

// store is the credentials stand-in: stored API keys and an optional store
// failure on every read.
type store struct {
	credentials.CredentialProvider
	mu      sync.Mutex
	values  map[string]string
	failure error
}

func (s *store) Resolve(ref credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return nil, s.failure
	}
	if value, ok := s.values[string(ref)]; ok {
		return &credentials.ResolvedCredential{Value: value}, nil
	}
	return nil, nil
}

func (s *store) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return credentials.CredentialInfo{}, s.failure
	}
	return credentials.CredentialInfo{Configured: len(s.values[string(ref)]) > 0}, nil
}

func (s *store) set(ref credentials.CredentialRef, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[string(ref)] = value
}

func (s *store) unset(ref credentials.CredentialRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, string(ref))
}

type setup struct {
	baseURL           string
	account           *accountDouble
	stored            map[string]string
	accountConnection func() (deepseekauth.DeepSeekAuthConnection, error)
	storeFailure      error
	config            map[string]any
}

type host struct {
	root   cordis.Context
	tts    *texttospeech.TextToSpeech
	stored *store
	fiber  *cordis.Fiber
}

var accountKey = cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName)

func mountHost(t *testing.T, s setup) *host {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	start := func(plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
		fiber, err := root.Plugin(plugin, config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", plugin.Name(), err)
		}
		return fiber
	}
	start(&texttospeech.Plugin{}, map[string]any{"defaultProvider": string(providerID)})
	stored := &store{values: map[string]string{}, failure: s.storeFailure}
	for key, value := range s.stored {
		stored.values[key] = value
	}
	if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(stored)); err != nil {
		t.Fatal(err)
	}
	if s.account != nil {
		if _, err := root.Provide(accountKey, deepseekauth.AccountCredentials(s.account)); err != nil {
			t.Fatal(err)
		}
	}
	start(deepseekauth.Plugin{}, nil)
	auth, _ := cordis.Get(root, deepseekauth.Key)
	connection := s.accountConnection
	if connection == nil {
		connection = func() (deepseekauth.DeepSeekAuthConnection, error) {
			return deepseekauth.DeepSeekAuthConnection{BaseURL: s.baseURL}, nil
		}
	}
	if _, err := auth.Connect(root, deepseekauth.KindAccount, "deepseek-account", connection); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Connect(root, deepseekauth.KindAPIKey, "deepseek-official", func() (deepseekauth.DeepSeekAuthConnection, error) {
		return deepseekauth.DeepSeekAuthConnection{BaseURL: s.baseURL, Reference: apiKey}, nil
	}); err != nil {
		t.Fatal(err)
	}
	config := s.config
	if config == nil {
		config = map[string]any{}
	}
	fiber := start(Plugin{}, config)
	tts, _ := cordis.Get(root, texttospeech.Key)
	return &host{root: root, tts: tts, stored: stored, fiber: fiber}
}

func (h *host) state() *texttospeech.SynthesisAvailability {
	for _, row := range h.tts.Snapshot().Providers {
		if row.ID == providerID {
			return &row.Availability
		}
	}
	return nil
}

func (h *host) waitFor(t *testing.T, want texttospeech.SynthesisAvailability) {
	t.Helper()
	eventually(t, func() bool { state := h.state(); return state != nil && *state == want })
}

func (h *host) speak(t *testing.T, text string, signal context.Context, voice ...string) texttospeech.AudioStream {
	t.Helper()
	request := texttospeech.SynthesisRequest{Text: text}
	if len(voice) > 0 {
		request.Voice = &voice[0]
	}
	spec, err := h.tts.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	if signal == nil {
		signal = context.Background()
	}
	stream, err := h.tts.Synthesize(spec, signal)
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

// spoken collects a whole synthesis, or returns its failure.
func (h *host) spoken(t *testing.T, text string, voice ...string) ([]byte, error) {
	t.Helper()
	stream := h.speak(t, text, nil, voice...)
	var out []byte
	for {
		chunk, done, err := stream.Next()
		if err != nil {
			return out, err
		}
		if done {
			return out, nil
		}
		out = append(out, chunk...)
	}
}

func rejection(t *testing.T, err error) *texttospeech.SpeechSynthesisError {
	t.Helper()
	var failure *texttospeech.SpeechSynthesisError
	if !errors.As(err, &failure) {
		t.Fatalf("expected a classified synthesis failure, got %v", err)
	}
	return failure
}

func eventually(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

// quietErrors captures the `console.error` lines.
func quietErrors(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	previous := logError
	logError = func(tag, message string) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, tag+" "+message)
	}
	t.Cleanup(func() { logError = previous })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

func contains(lines []string, line string) bool {
	for _, candidate := range lines {
		if candidate == line {
			return true
		}
	}
	return false
}

func TestSendsTheTextAndNamedVoiceWithTheAccountSignInFirstAndStreamsTheAudioBack(t *testing.T) {
	d := serviceDouble(t, audio(pcm(1, 2), pcm(3, 4)))
	h := mountHost(t, setup{baseURL: d.baseURL, account: newAccount(true), stored: map[string]string{string(apiKey): "sk-key"}})
	h.waitFor(t, texttospeech.Ready())
	row := h.tts.Snapshot().Providers[0]
	if row.Name != "DeepSeek" || row.Location != "cloud" || row.Audio != (texttospeech.SynthesisAudioFormat{Encoding: "pcm-s16le", SampleRate: 24_000}) ||
		row.MaxCharacters != 5000 || !reflect.DeepEqual(row.Voices, []string{"stella", "tide"}) || row.Voice != "stella" {
		t.Fatalf("%+v", row)
	}
	got, err := h.spoken(t, "朗读这一段", "tide")
	if err != nil || !reflect.DeepEqual(got, pcm(1, 2, 3, 4)) {
		t.Fatal(got, err)
	}
	sent := d.all()[0]
	if sent.path != "/v1/tools/tts" || sent.headers.Get("x-dsh-auth-token") != "account-token" || sent.headers.Get("authorization") != "" {
		t.Fatalf("%s %v", sent.path, sent.headers)
	}
	if want := map[string]any{"text": "朗读这一段", "voice_id": "tide", "format": "pcm", "filter_markdown": false}; !reflect.DeepEqual(sent.body, want) {
		t.Fatal(sent.body)
	}
}

func TestFallsBackToTheAPIKeyWithoutASignedInAccountAndSpeaksInItsFirstVoice(t *testing.T) {
	d := serviceDouble(t, audio(pcm(9, 9)))
	h := mountHost(t, setup{baseURL: d.baseURL, account: newAccount(false), stored: map[string]string{string(apiKey): "sk-key"}})
	h.waitFor(t, texttospeech.Ready())
	if got, err := h.spoken(t, "你好"); err != nil || !reflect.DeepEqual(got, pcm(9, 9)) {
		t.Fatal(got, err)
	}
	sent := d.all()[0]
	if sent.headers.Get("authorization") != "Bearer sk-key" || sent.headers.Get("x-dsh-auth-token") != "" || sent.body["voice_id"] != "stella" {
		t.Fatalf("%v %v", sent.headers, sent.body)
	}
}

func TestWaitsForACredentialWithoutContactingTheServiceAndFollowsChanges(t *testing.T) {
	d := serviceDouble(t, audio(pcm(1, 1)))
	user := newAccount(false)
	h := mountHost(t, setup{baseURL: d.baseURL})
	h.waitFor(t, texttospeech.Unavailable(texttospeech.ReasonSignInRequired))
	_, err := h.spoken(t, "你好")
	if rejection(t, err).Code != "sign-in-required" {
		t.Fatal(err)
	}
	h.stored.set(apiKey, "sk-key")
	h.root.Emit(credentials.EventReferenceUpdated, apiKey)
	h.waitFor(t, texttospeech.Ready())
	h.stored.unset(apiKey)
	if _, err := h.root.Provide(cordis.NewServiceKey[struct{}]("unrelated"), struct{}{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.root.Provide(accountKey, deepseekauth.AccountCredentials(user)); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, texttospeech.Unavailable(texttospeech.ReasonSignInRequired))
	user.signIn()
	key, _ := credentials.NewCredentialKey("deepseek-account-platform", "default")
	h.root.Emit(credentials.EventRecordUpdated, key)
	h.waitFor(t, texttospeech.Ready())
	if len(d.all()) != 0 {
		t.Fatal("the service was contacted")
	}
}

func TestStopsAtAnAccountDeploymentWhoseSettingsDoNotResolve(t *testing.T) {
	d := serviceDouble(t, audio(pcm(1, 1)))
	var mu sync.Mutex
	failure := errors.New("bad account settings")
	h := mountHost(t, setup{baseURL: d.baseURL, account: newAccount(true), stored: map[string]string{string(apiKey): "sk-key"},
		accountConnection: func() (deepseekauth.DeepSeekAuthConnection, error) {
			mu.Lock()
			defer mu.Unlock()
			return deepseekauth.DeepSeekAuthConnection{}, failure
		}})
	h.waitFor(t, texttospeech.Failed("The DeepSeek account connection does not resolve: bad account settings"))
	_, err := h.spoken(t, "你好")
	if unresolved := rejection(t, err); unresolved.Code != "service-error" ||
		unresolved.Message != "The DeepSeek account connection does not resolve: bad account settings" {
		t.Fatalf("%+v", unresolved)
	}
	mu.Lock()
	failure = errors.New("settings offline")
	mu.Unlock()
	h.root.Emit(credentials.EventReferenceUpdated, apiKey)
	h.waitFor(t, texttospeech.Failed("The DeepSeek account connection does not resolve: settings offline"))
	if len(d.all()) != 0 {
		t.Fatal("the service was contacted")
	}
}

func TestReportsAnUnusableAPIKeyAndACredentialStoreFailure(t *testing.T) {
	d := serviceDouble(t, audio(pcm(1, 1)))
	blank := mountHost(t, setup{baseURL: d.baseURL, stored: map[string]string{string(apiKey): "   "}})
	blank.waitFor(t, texttospeech.Ready())
	_, err := blank.spoken(t, "你好")
	if unusable := rejection(t, err); unusable.Code != "api-key-invalid" || !strings.Contains(unusable.Message, "DEEPSEEK_API_KEY is blank") {
		t.Fatalf("%+v", unusable)
	}
	locked := mountHost(t, setup{baseURL: d.baseURL, storeFailure: errors.New("keychain locked")})
	locked.waitFor(t, texttospeech.Failed("keychain locked"))
	_, err = locked.spoken(t, "你好")
	if failure := rejection(t, err); failure.Code != "service-unavailable" || failure.Message != "Cloud synthesis request failed: keychain locked" {
		t.Fatalf("%+v", failure)
	}
	if len(d.all()) != 0 {
		t.Fatal("the service was contacted")
	}
}

func TestInvalidatesARejectedAccountSignInAndReportsARejectedAPIKey(t *testing.T) {
	lines := quietErrors(t)
	d := serviceDouble(t, failed(401, "Authentication Fails (invalid dsh token)"))
	user := newAccount(true)
	signedIn := mountHost(t, setup{baseURL: d.baseURL, account: user})
	signedIn.waitFor(t, texttospeech.Ready())
	_, err := signedIn.spoken(t, "你好")
	if expired := rejection(t, err); expired.Code != "sign-in-required" || expired.Message != "The DeepSeek account sign-in was rejected (HTTP 401)" {
		t.Fatalf("%+v", expired)
	}
	if !reflect.DeepEqual(user.rejections(), []string{d.endpoint}) {
		t.Fatal(user.rejections())
	}
	if !contains(lines(), "[text-to-speech-deepseek] /v1/tools/tts rejected the account credential: HTTP 401") {
		t.Fatal(lines())
	}
	keyed := mountHost(t, setup{baseURL: d.baseURL, stored: map[string]string{string(apiKey): "sk-wrong"}})
	keyed.waitFor(t, texttospeech.Ready())
	_, err = keyed.spoken(t, "你好")
	if wrong := rejection(t, err); wrong.Code != "api-key-invalid" || wrong.Message != "The DeepSeek API key was rejected (HTTP 401)" {
		t.Fatalf("%+v", wrong)
	}
	if !contains(lines(), "[text-to-speech-deepseek] /v1/tools/tts rejected the api-key credential: HTTP 401") {
		t.Fatal(lines())
	}
}

func TestClassifiesAServiceFailureAnEmptyReplyAndAnUnreachableServiceWithoutRetrying(t *testing.T) {
	lines := quietErrors(t)
	busy := serviceDouble(t, failed(503, "busy"))
	keyed := mountHost(t, setup{baseURL: busy.baseURL, stored: map[string]string{string(apiKey): "sk-key"}})
	keyed.waitFor(t, texttospeech.Ready())
	_, err := keyed.spoken(t, "你好")
	if failure := rejection(t, err); failure.Code != "rate-limited" || failure.Message != "Cloud synthesis failed: HTTP 503: busy" {
		t.Fatalf("%+v", failure)
	}
	if len(busy.all()) != 1 {
		t.Fatal("retried")
	}
	if !contains(lines(), "[text-to-speech-deepseek] /v1/tools/tts failed (rate-limited): HTTP 503: busy") {
		t.Fatal(lines())
	}
	empty := serviceDouble(t, audio())
	mute := mountHost(t, setup{baseURL: empty.baseURL, stored: map[string]string{string(apiKey): "sk-key"}})
	_, err = mute.spoken(t, "你好")
	if failure := rejection(t, err); failure.Code != "service-error" || failure.Message != "Cloud synthesis returned no audio" {
		t.Fatalf("%+v", failure)
	}
	refusing := serviceDouble(t, destroy)
	offline := mountHost(t, setup{baseURL: refusing.baseURL, stored: map[string]string{string(apiKey): "sk-key"}})
	_, err = offline.spoken(t, "你好")
	unreachable := rejection(t, err)
	if unreachable.Code != "service-unavailable" || !regexp.MustCompile(`^Cloud synthesis request failed: fetch failed \(.+\)$`).MatchString(unreachable.Message) {
		t.Fatalf("%+v", unreachable)
	}
}

func TestKeepsTheAudioAlreadyDeliveredWhenTheReplyBreaksMidwayAndReportsTheBreak(t *testing.T) {
	lines := quietErrors(t)
	d := serviceDouble(t, cut(pcm(5, 6)))
	h := mountHost(t, setup{baseURL: d.baseURL, stored: map[string]string{string(apiKey): "sk-key"}})
	stream := h.speak(t, "你好", nil)
	if chunk, _, err := stream.Next(); err != nil || !reflect.DeepEqual(chunk, pcm(5, 6)) {
		t.Fatal(chunk, err)
	}
	_, _, err := stream.Next()
	if failure := rejection(t, err); failure.Code != "service-error" || failure.Message != "Cloud synthesis audio ended early after 2 bytes" {
		t.Fatalf("%+v", failure)
	}
	pattern := regexp.MustCompile(`^\[text-to-speech-deepseek\] /v1/tools/tts audio ended early after 2 bytes: `)
	found := false
	for _, line := range lines() {
		found = found || pattern.MatchString(line)
	}
	if !found {
		t.Fatal(lines())
	}
}

func TestGivesUpAfterTheIdleIntervalBeforeTheFirstBytesAndBetweenChunks(t *testing.T) {
	mute := serviceDouble(t, silent)
	waiting := mountHost(t, setup{baseURL: mute.baseURL, stored: map[string]string{string(apiKey): "sk-key"}, config: map[string]any{"idleTimeoutMs": 40}})
	_, err := waiting.spoken(t, "你好")
	if failure := rejection(t, err); failure.Code != "timeout" || failure.Message != "No audio arrived within 40 ms" {
		t.Fatalf("%+v", failure)
	}
	eventually(t, func() bool { requests := mute.all(); return len(requests) == 1 && requests[0].isClosed() })
	slow := serviceDouble(t, stalled(pcm(7, 8)))
	stuck := mountHost(t, setup{baseURL: slow.baseURL, stored: map[string]string{string(apiKey): "sk-key"}, config: map[string]any{"idleTimeoutMs": 40}})
	stream := stuck.speak(t, "你好", nil)
	if chunk, _, err := stream.Next(); err != nil || !reflect.DeepEqual(chunk, pcm(7, 8)) {
		t.Fatal(chunk, err)
	}
	_, _, err = stream.Next()
	if failure := rejection(t, err); failure.Code != "timeout" {
		t.Fatalf("%+v", failure)
	}
}

func TestEndsTheRequestWhenTheCallerCancelsTheConsumerStopsEarlyOrTheAccountSignsOut(t *testing.T) {
	hanging := serviceDouble(t, stalled(pcm(1, 2)))
	user := newAccount(true)
	h := mountHost(t, setup{baseURL: hanging.baseURL, account: user})
	h.waitFor(t, texttospeech.Ready())
	caller, cancel := context.WithCancelCause(context.Background())
	cancelled := h.speak(t, "a", caller)
	if _, _, err := cancelled.Next(); err != nil {
		t.Fatal(err)
	}
	pending := make(chan error, 1)
	go func() {
		_, _, err := cancelled.Next()
		pending <- err
	}()
	time.Sleep(10 * time.Millisecond)
	cancel(errors.New("listener left"))
	if err := <-pending; err == nil || err.Error() != "listener left" {
		t.Fatal(err)
	}
	eventually(t, func() bool { requests := hanging.all(); return len(requests) == 1 && requests[0].isClosed() })
	early := h.speak(t, "b", nil)
	if chunk, _, err := early.Next(); err != nil || !reflect.DeepEqual(chunk, pcm(1, 2)) {
		t.Fatal(chunk, err)
	}
	_ = early.Close()
	eventually(t, func() bool { requests := hanging.all(); return len(requests) == 2 && requests[1].isClosed() })
	signedOut := h.speak(t, "c", nil)
	if _, _, err := signedOut.Next(); err != nil {
		t.Fatal(err)
	}
	interrupted := make(chan error, 1)
	go func() {
		_, _, err := signedOut.Next()
		interrupted <- err
	}()
	time.Sleep(10 * time.Millisecond)
	user.signOut()
	if failure := rejection(t, <-interrupted); failure.Code != "sign-in-required" || failure.Message != "The DeepSeek account signed out during synthesis" {
		t.Fatalf("%+v", failure)
	}
	user.signIn()
	mute := serviceDouble(t, silent)
	before := mountHost(t, setup{baseURL: mute.baseURL, account: user})
	unanswered := make(chan error, 1)
	go func() {
		_, err := before.spoken(t, "你好")
		unanswered <- err
	}()
	eventually(t, func() bool { return len(mute.all()) == 1 })
	user.signOut()
	if failure := rejection(t, <-unanswered); failure.Code != "sign-in-required" {
		t.Fatalf("%+v", failure)
	}
}

func TestWithdrawsTheRegistrationAndStopsPublishingWhenThePluginUnloads(t *testing.T) {
	d := serviceDouble(t, audio(pcm(1, 1)))
	h := mountHost(t, setup{baseURL: d.baseURL, account: newAccount(true)})
	h.waitFor(t, texttospeech.Ready())
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if len(h.tts.Snapshot().Providers) != 0 {
		t.Fatal("the provider survived unload")
	}
	h.root.Emit(credentials.EventReferenceUpdated, apiKey)
	if _, err := h.tts.Resolve(texttospeech.SynthesisRequest{Text: "x"}); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatal(err)
	}
}

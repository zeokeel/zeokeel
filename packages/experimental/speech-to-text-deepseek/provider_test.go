// Port of DSH packages/experimental/speech-to-text-deepseek/tests/provider.spec.ts:
// registration, credential order and readiness through `ctx.deepseekAuth`,
// failure classes, and disposal.

package speechtotextdeepseek

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

const providerID = "deepseek-asr"

const apiKeyRef credentials.CredentialRef = "DEEPSEEK_API_KEY"

var accountKey = cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName)

// accountStandIn is the account service stand-in whose sign-in the test
// switches.
type accountStandIn struct {
	mu       sync.Mutex
	current  bool
	revoked  context.Context
	revoke   context.CancelFunc
	rejected []string
}

func account(signedIn bool) *accountStandIn {
	a := &accountStandIn{current: signedIn}
	a.revoked, a.revoke = context.WithCancel(context.Background())
	return a
}

func (a *accountStandIn) ResolveRequestCredential(target string) (*deepseekaccount.AccountRequestCredential, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.current {
		return nil, nil
	}
	return &deepseekaccount.AccountRequestCredential{Headers: map[string]string{"x-dsh-auth-token": "account-token"}, Revoked: a.revoked,
		Reject: func() { a.mu.Lock(); defer a.mu.Unlock(); a.rejected = append(a.rejected, target); a.current = false }}, nil
}

func (a *accountStandIn) signIn() { a.mu.Lock(); defer a.mu.Unlock(); a.current = true }

func (a *accountStandIn) signOut() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.current = false
	a.revoke()
	a.revoked, a.revoke = context.WithCancel(context.Background())
}

func (a *accountStandIn) rejections() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.rejected...)
}

// storedCredentials is the `credentials` stand-in; a failure fails every read.
type storedCredentials struct {
	credentials.CredentialProvider
	mu      sync.Mutex
	values  map[string]string
	failure error
}

func (s *storedCredentials) Resolve(ref credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return nil, s.failure
	}
	value, ok := s.values[string(ref)]
	if !ok {
		return nil, nil
	}
	return &credentials.ResolvedCredential{Value: value}, nil
}

func (s *storedCredentials) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return credentials.CredentialInfo{}, s.failure
	}
	return credentials.CredentialInfo{Configured: len(s.values[string(ref)]) > 0}, nil
}

func (s *storedCredentials) set(ref credentials.CredentialRef, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[string(ref)] = value
}

func (s *storedCredentials) unset(ref credentials.CredentialRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, string(ref))
}

type setup struct {
	// baseURL is the deployment both kinds are connected to.
	baseURL string
	account *accountStandIn
	stored  map[string]string
	// accountConnection is the settings of the connected account route; an
	// error marks the kind unresolved.
	accountConnection func() (deepseekauth.DeepSeekAuthConnection, error)
	storeFailure      error
}

type hosted struct {
	root   cordis.Context
	speech *speechtotext.SpeechToText
	stored *storedCredentials
	fiber  *cordis.Fiber
}

func (h *hosted) state() *state {
	for _, row := range h.speech.Snapshot().Providers {
		if row.ID == providerID {
			preparation := row.Preparation
			return &preparation
		}
	}
	return nil
}

func (h *hosted) waitState(t *testing.T, want state) {
	t.Helper()
	eventually(t, func() bool { got := h.state(); return got != nil && reflect.DeepEqual(*got, want) })
}

func (h *hosted) dictate(audio []byte) (speechtotext.Transcript, error) {
	spec, err := h.speech.Resolve(speechtotext.SpeechRequest{Audio: audio})
	if err != nil {
		return speechtotext.Transcript{}, err
	}
	return h.speech.Transcribe(spec, context.Background())
}

func activate(t *testing.T, root cordis.Context, plugin cordis.Plugin, config any) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

func host(t *testing.T, s setup) *hosted {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	activate(t, root, &speechtotext.Plugin{}, map[string]any{"defaultProvider": "auto", "autoOrder": []any{providerID}, "language": "auto"})
	stored := &storedCredentials{values: map[string]string{}, failure: s.storeFailure}
	for ref, value := range s.stored {
		stored.values[ref] = value
	}
	if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(stored)); err != nil {
		t.Fatal(err)
	}
	if s.account != nil {
		if _, err := root.Provide(accountKey, deepseekauth.AccountCredentials(s.account)); err != nil {
			t.Fatal(err)
		}
	}
	activate(t, root, deepseekauth.Plugin{}, nil)
	auth, _ := cordis.Get(root, deepseekauth.Key)
	accountConnection := s.accountConnection
	if accountConnection == nil {
		accountConnection = func() (deepseekauth.DeepSeekAuthConnection, error) {
			return deepseekauth.DeepSeekAuthConnection{BaseURL: s.baseURL}, nil
		}
	}
	if _, err := auth.Connect(root, deepseekauth.KindAccount, "deepseek-account", accountConnection); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Connect(root, deepseekauth.KindAPIKey, "deepseek-official", func() (deepseekauth.DeepSeekAuthConnection, error) {
		return deepseekauth.DeepSeekAuthConnection{BaseURL: s.baseURL, Reference: apiKeyRef}, nil
	}); err != nil {
		t.Fatal(err)
	}
	fiber := activate(t, root, Plugin{}, map[string]any{})
	speech, _ := cordis.Get(root, speechtotext.Key)
	return &hosted{root: root, speech: speech, stored: stored, fiber: fiber}
}

// rejection returns the classified recognition failure.
func rejection(t *testing.T, err error) *speechtotext.SpeechTranscriptionError {
	t.Helper()
	var failure *speechtotext.SpeechTranscriptionError
	if !errors.As(err, &failure) {
		t.Fatalf("expected a classified recognition failure, got %v", err)
	}
	return failure
}

// consoleErrors captures `console.error` for the test.
func consoleErrors(t *testing.T) func() [][]string {
	var mu sync.Mutex
	var calls [][]string
	original := consoleError
	t.Cleanup(func() { consoleError = original })
	consoleError = func(args ...string) { mu.Lock(); defer mu.Unlock(); calls = append(calls, args) }
	return func() [][]string { mu.Lock(); defer mu.Unlock(); return append([][]string(nil), calls...) }
}

func calledWith(calls [][]string, args ...string) bool {
	return slices.ContainsFunc(calls, func(call []string) bool { return slices.Equal(call, args) })
}

func TestSendsTheWAVToASRWithTheAccountSignInFirstAndReportsTheServiceDuration(t *testing.T) {
	d := serviceDouble(t, recognized("你好", 2000))
	h := host(t, setup{baseURL: d.baseURL, account: account(true), stored: map[string]string{string(apiKeyRef): "sk-key"}})
	h.waitState(t, ready)
	row := h.speech.Snapshot().Providers[0]
	if row.Name != "DeepSeek" || row.Location != speechtotext.LocationCloud || !slices.Equal(row.Languages, []string{"auto"}) {
		t.Fatalf("row %+v", row)
	}
	zh := "zh"
	if _, err := h.speech.Resolve(speechtotext.SpeechRequest{Audio: wave(64), Language: &zh}); err == nil || err.Error() != "No registered speech provider supports language: zh" {
		t.Fatalf("resolve zh: %v", err)
	}
	recording := wave(64)
	transcript, err := h.dictate(recording)
	if err != nil || transcript.Text != "你好" || transcript.AudioSeconds != 2 {
		t.Fatalf("got %+v, %v", transcript, err)
	}
	sent := d.recorded()[0]
	if sent.path != "/v1/tools/asr" || sent.headers.Get("x-dsh-auth-token") != "account-token" || sent.headers.Get("authorization") != "" {
		t.Fatalf("sent %+v", sent)
	}
	if sent.filename != "recording.wav" || sent.fileType != "audio/wav" || !bytes.Equal(sent.file, recording) {
		t.Fatalf("file %q %q", sent.filename, sent.fileType)
	}
}

func TestFallsBackToTheAPIKeyWithoutASignedInAccount(t *testing.T) {
	d := serviceDouble(t, recognized("key"))
	h := host(t, setup{baseURL: d.baseURL, account: account(false), stored: map[string]string{string(apiKeyRef): "sk-key"}})
	h.waitState(t, ready)
	transcript, err := h.dictate(wave(3200))
	if err != nil || transcript.Text != "key" || transcript.AudioSeconds != 0.1 {
		t.Fatalf("got %+v, %v", transcript, err)
	}
	sent := d.recorded()[0]
	if sent.headers.Get("authorization") != "Bearer sk-key" || sent.headers.Get("x-dsh-auth-token") != "" {
		t.Fatalf("headers %v", sent.headers)
	}
}

func TestWaitsForACredentialAndFollowsCredentialAndAccountServiceChanges(t *testing.T) {
	d := serviceDouble(t, recognized("ok"))
	user := account(false)
	h := host(t, setup{baseURL: d.baseURL})
	h.waitState(t, signInFirst)
	_, err := h.dictate(wave(64))
	if rejection(t, err).Code != "sign-in-required" {
		t.Fatalf("got %v", err)
	}
	h.stored.set(apiKeyRef, "sk-key")
	h.root.Emit(credentials.EventReferenceUpdated, apiKeyRef)
	h.waitState(t, ready)
	h.stored.unset(apiKeyRef)
	if _, err := h.root.Provide(cordis.NewServiceKey[struct{}]("unrelated"), struct{}{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.root.Provide(accountKey, deepseekauth.AccountCredentials(user)); err != nil {
		t.Fatal(err)
	}
	h.waitState(t, signInFirst)
	user.signIn()
	key, err := credentials.NewCredentialKey("deepseek-account-platform", "default")
	if err != nil {
		t.Fatal(err)
	}
	h.root.Emit(credentials.EventRecordUpdated, key)
	h.waitState(t, ready)
	if len(d.recorded()) != 0 {
		t.Fatal("contacted the service")
	}
}

func TestStopsAtAnAccountDeploymentWhoseSettingsDoNotResolve(t *testing.T) {
	d := serviceDouble(t, recognized("ok"))
	var mu sync.Mutex
	failure := errors.New("bad account settings")
	h := host(t, setup{baseURL: d.baseURL, account: account(true), stored: map[string]string{string(apiKeyRef): "sk-key"},
		accountConnection: func() (deepseekauth.DeepSeekAuthConnection, error) {
			mu.Lock()
			defer mu.Unlock()
			return deepseekauth.DeepSeekAuthConnection{}, failure
		}})
	h.waitState(t, failedState("The DeepSeek account connection does not resolve: bad account settings"))
	_, err := h.dictate(wave(64))
	unresolved := rejection(t, err)
	if unresolved.Code != "service-error" || unresolved.Message != "The DeepSeek account connection does not resolve: bad account settings" {
		t.Fatalf("got %+v", unresolved)
	}
	mu.Lock()
	failure = errors.New("settings offline")
	mu.Unlock()
	if err := h.speech.Prepare(providerID, speechtotext.SpeechPreparationOptions{}); err != nil {
		t.Fatal(err)
	}
	h.waitState(t, failedState("The DeepSeek account connection does not resolve: settings offline"))
	if len(d.recorded()) != 0 {
		t.Fatal("contacted the service")
	}
}

func TestReportsAnUnusableAPIKeyAndPropagatesCredentialStoreFailures(t *testing.T) {
	d := serviceDouble(t, recognized("ok"))
	blank := host(t, setup{baseURL: d.baseURL, stored: map[string]string{string(apiKeyRef): "   "}})
	blank.waitState(t, ready)
	_, err := blank.dictate(wave(64))
	unusable := rejection(t, err)
	if unusable.Code != "api-key-invalid" || !strings.Contains(unusable.Message, "DEEPSEEK_API_KEY is blank") {
		t.Fatalf("got %+v", unusable)
	}
	locked := host(t, setup{baseURL: d.baseURL, storeFailure: errors.New("keychain locked")})
	locked.waitState(t, failedState("keychain locked"))
	if _, err := locked.dictate(wave(64)); err == nil || err.Error() != "keychain locked" {
		t.Fatalf("got %v", err)
	}
	if len(d.recorded()) != 0 {
		t.Fatal("contacted the service")
	}
}

func TestInvalidatesARejectedAccountSignInAndReportsARejectedAPIKey(t *testing.T) {
	errorsLogged := consoleErrors(t)
	d := serviceDouble(t, failed(401, "Authentication Fails (invalid dsh token)"))
	user := account(true)
	signedIn := host(t, setup{baseURL: d.baseURL, account: user})
	signedIn.waitState(t, ready)
	_, err := signedIn.dictate(wave(64))
	expired := rejection(t, err)
	if expired.Code != "sign-in-required" || expired.Message != "The DeepSeek account sign-in was rejected (HTTP 401)" {
		t.Fatalf("got %+v", expired)
	}
	if got := user.rejections(); !slices.Equal(got, []string{d.endpoint}) {
		t.Fatalf("rejected %v", got)
	}
	if !calledWith(errorsLogged(), "[speech-to-text-deepseek]", "/v1/tools/asr rejected the account credential: HTTP 401") {
		t.Fatalf("logged %v", errorsLogged())
	}
	keyed := host(t, setup{baseURL: d.baseURL, stored: map[string]string{string(apiKeyRef): "sk-wrong"}})
	keyed.waitState(t, ready)
	_, err = keyed.dictate(wave(64))
	wrongKey := rejection(t, err)
	if wrongKey.Code != "api-key-invalid" || wrongKey.Message != "The DeepSeek API key was rejected (HTTP 401)" {
		t.Fatalf("got %+v", wrongKey)
	}
	if !calledWith(errorsLogged(), "[speech-to-text-deepseek]", "/v1/tools/asr rejected the api-key credential: HTTP 401") {
		t.Fatalf("logged %v", errorsLogged())
	}
}

func TestEndsARecognitionWhenTheAccountSignsOutAndClassifiesServiceFailures(t *testing.T) {
	errorsLogged := consoleErrors(t)
	hanging := serviceDouble(t, silent)
	user := account(true)
	signedIn := host(t, setup{baseURL: hanging.baseURL, account: user})
	signedIn.waitState(t, ready)
	pending := make(chan error, 1)
	go func() { _, err := signedIn.dictate(wave(64)); pending <- err }()
	eventually(t, func() bool { return len(hanging.recorded()) == 1 })
	user.signOut()
	signedOut := rejection(t, <-pending)
	if signedOut.Code != "sign-in-required" || signedOut.Message != "The DeepSeek account signed out during recognition" {
		t.Fatalf("got %+v", signedOut)
	}
	busy := serviceDouble(t, failed(503, "busy"))
	keyed := host(t, setup{baseURL: busy.baseURL, stored: map[string]string{string(apiKeyRef): "sk-key"}})
	keyed.waitState(t, ready)
	_, err := keyed.dictate(wave(64))
	limited := rejection(t, err)
	if limited.Code != "rate-limited" || limited.Message != "Cloud recognition failed: HTTP 503: busy" {
		t.Fatalf("got %+v", limited)
	}
	if len(busy.recorded()) != 1 {
		t.Fatalf("requests %d", len(busy.recorded()))
	}
	if !calledWith(errorsLogged(), "[speech-to-text-deepseek]", "/v1/tools/asr failed (rate-limited): HTTP 503: busy") {
		t.Fatalf("logged %v", errorsLogged())
	}
}

func TestRejectsMalformedAndOversizedRecordingsBeforeReadingACredential(t *testing.T) {
	d := serviceDouble(t, recognized("ok"))
	h := host(t, setup{baseURL: d.baseURL, account: account(true)})
	h.waitState(t, ready)
	_, err := h.dictate(make([]byte, 8))
	invalidAudio(t, err, "")
	activate(t, h.root, Plugin{}, map[string]any{"providerId": "deepseek-small", "maxRequestBytes": 100})
	spec, err := h.speech.Resolve(speechtotext.SpeechRequest{Audio: wave(64), ProviderID: "deepseek-small"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.speech.Transcribe(spec, context.Background())
	invalidAudio(t, err, "Recording is 108 bytes; the service accepts 100")
	if len(d.recorded()) != 0 {
		t.Fatal("contacted the service")
	}
}

func TestWithdrawsTheRegistrationAndStopsPublishingWhenThePluginUnloads(t *testing.T) {
	d := serviceDouble(t, recognized("ok"))
	h := host(t, setup{baseURL: d.baseURL, account: account(true)})
	ids := []string{}
	for _, row := range h.speech.ListProviders() {
		ids = append(ids, row.ID)
	}
	if !slices.Equal(ids, []string{providerID}) {
		t.Fatalf("providers %v", ids)
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := h.speech.ListProviders(); len(got) != 0 {
		t.Fatalf("providers %v", got)
	}
	if _, err := h.dictate(wave(64)); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("got %v", err)
	}
}

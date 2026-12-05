// Port of DSH packages/credentials/authorization/tests/authorization.spec.ts.

package authorization

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

var (
	keyMain  = credentials.MustCredentialKey("llm-pi-ai", "openai-codex")
	keyOther = credentials.MustCredentialKey("llm-pi-ai", "anthropic")
)

type fixture struct {
	root    cordis.Context
	service *AuthorizationService
	store   *memoryCredentials
}

func harness(t *testing.T) *fixture {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	store := &memoryCredentials{ctx: root, records: map[credentials.CredentialKey]credentials.CredentialRecord{}}
	if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(store)); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("%v %v", err, fiber.Error())
	}
	service, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("service not live")
	}
	return &fixture{root, service, store}
}

type surfaceRecorder struct {
	mu      sync.Mutex
	answer  string
	err     error
	notices []AuthorizationNotice
	prompts []AuthorizationPrompt
	broken  bool
}

func (s *surfaceRecorder) Notify(notice AuthorizationNotice) {
	if s.broken {
		panic(errors.New("page connection closed"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notices = append(s.notices, notice)
}

func (s *surfaceRecorder) Prompt(prompt AuthorizationPrompt) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prompts = append(s.prompts, prompt)
	if s.err != nil {
		return "", s.err
	}
	return s.answer, nil
}

func surface() *surfaceRecorder { return &surfaceRecorder{answer: "typed"} }

var grant = credentials.CredentialRecord{Kind: "grant", Payload: map[string]any{"token": "granted"}}

func committingFlow(f *fixture, key credentials.CredentialKey, run func(AuthorizationSession) error) AuthorizationFlow {
	return AuthorizationFlow{
		Key:     key,
		Label:   "ChatGPT (Codex)",
		Methods: []AuthorizationMethod{{"oauth", "Sign in with ChatGPT"}, {"api-key", "Paste a key"}},
		Run: func(session AuthorizationSession) error {
			if run != nil {
				if err := run(session); err != nil {
					return err
				}
			}
			_, err := f.store.ModifyRecord(key, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
				record := grant
				return &record, nil
			})
			return err
		},
	}
}

func register(t *testing.T, f *fixture, flow AuthorizationFlow) func() {
	t.Helper()
	dispose, err := f.service.RegisterFlow(f.root, flow)
	if err != nil {
		t.Fatal(err)
	}
	return dispose
}

type settledLog struct {
	mu   sync.Mutex
	seen [][2]string
}

func watchSettled(t *testing.T, f *fixture) *settledLog {
	log := &settledLog{}
	if _, err := f.root.On(EventSettled, func(args []cordis.Value) cordis.EventResult {
		log.mu.Lock()
		defer log.mu.Unlock()
		log.seen = append(log.seen, [2]string{string(args[0].(credentials.CredentialKey)), args[1].(string)})
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	return log
}

func (l *settledLog) all() [][2]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][2]string{}, l.seen...)
}

func begin(f *fixture, request AuthorizationRequest) chan [2]any {
	out := make(chan [2]any, 1)
	go func() {
		outcome, err := f.service.Begin(request)
		out <- [2]any{outcome, err}
	}()
	return out
}

func await(t *testing.T, pending chan [2]any) (AuthorizationOutcome, error) {
	t.Helper()
	select {
	case result := <-pending:
		err, _ := result[1].(error)
		return result[0].(AuthorizationOutcome), err
	case <-time.After(5 * time.Second):
		t.Fatal("begin did not settle")
	}
	return AuthorizationOutcome{}, nil
}

func expectStatus(t *testing.T, outcome AuthorizationOutcome, err error, status string) {
	t.Helper()
	if err != nil || outcome.Status != status {
		t.Fatalf("got %+v %v, want %s", outcome, err, status)
	}
}

func expectError(t *testing.T, err error, fragment, code string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), fragment) {
		t.Fatalf("got %v, want %q", err, fragment)
	}
	if code != "" {
		if got, _ := dsherror.CodeOf(err); got != code {
			t.Fatalf("code %q, want %q", got, code)
		}
	}
}

func TestRegistryListsAndDropsOnDispose(t *testing.T) {
	f := harness(t)
	dispose := register(t, f, committingFlow(f, keyMain, nil))
	want := []AuthorizationEntry{{Key: keyMain, Label: "ChatGPT (Codex)", Methods: []AuthorizationMethod{{"oauth", "Sign in with ChatGPT"}, {"api-key", "Paste a key"}}}}
	if !reflect.DeepEqual(f.service.List(), want) {
		t.Fatalf("%+v", f.service.List())
	}
	if entry, ok := f.service.Describe(keyMain); !ok || entry.Label != "ChatGPT (Codex)" {
		t.Fatal("describe")
	}
	if _, ok := f.service.Describe(keyOther); ok {
		t.Fatal("other")
	}
	dispose()
	if len(f.service.List()) != 0 {
		t.Fatal("not dropped")
	}
}

func TestRegistryRefusesDuplicateFlow(t *testing.T) {
	f := harness(t)
	register(t, f, committingFlow(f, keyMain, nil))
	_, err := f.service.RegisterFlow(f.root, committingFlow(f, keyMain, nil))
	expectError(t, err, `an authorization flow for "llm-pi-ai/openai-codex" is already registered`, "DUPLICATE_FLOW")
}

func TestWithdrawsRunningAttemptWhenFlowLeaves(t *testing.T) {
	f := harness(t)
	started := make(chan struct{})
	dispose := register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		close(started)
		<-session.Signal().Done()
		return errors.New("withdrawn")
	}))
	pending := begin(f, AuthorizationRequest{Key: keyMain, Interaction: surface()})
	<-started
	dispose()
	outcome, err := await(t, pending)
	expectStatus(t, outcome, err, StatusCancelled)
}

func TestBeginAuthorizesAndSettles(t *testing.T) {
	f := harness(t)
	register(t, f, committingFlow(f, keyMain, nil))
	settled := watchSettled(t, f)
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectStatus(t, outcome, err, StatusAuthorized)
	if record, _ := f.store.ReadRecord(keyMain); record == nil || !reflect.DeepEqual(*record, grant) {
		t.Fatalf("%+v", record)
	}
	if !reflect.DeepEqual(settled.all(), [][2]string{{string(keyMain), StatusAuthorized}}) {
		t.Fatalf("%v", settled.all())
	}
}

func TestBeginPicksFirstOrNamedMethod(t *testing.T) {
	f := harness(t)
	seen := []string{}
	register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		seen = append(seen, session.Method())
		return nil
	}))
	_, _ = f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	_, _ = f.service.Begin(AuthorizationRequest{Key: keyMain, Method: "api-key", Interaction: surface()})
	if !reflect.DeepEqual(seen, []string{"oauth", "api-key"}) {
		t.Fatalf("%v", seen)
	}
}

func TestBeginCarriesNoticesAndPrompts(t *testing.T) {
	f := harness(t)
	answers := []string{}
	register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		session.Notify(AuthorizationNotice{Message: "Continue in your browser", URL: "https://auth.example/start"})
		answer, err := session.Prompt(AuthorizationPrompt{Kind: PromptText, Message: "Paste the code"})
		answers = append(answers, answer)
		return err
	}))
	ui := &surfaceRecorder{answer: "code-123"}
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: ui})
	expectStatus(t, outcome, err, StatusAuthorized)
	if !reflect.DeepEqual(ui.notices, []AuthorizationNotice{{Message: "Continue in your browser", URL: "https://auth.example/start"}}) ||
		!reflect.DeepEqual(ui.prompts, []AuthorizationPrompt{{Kind: PromptText, Message: "Paste the code"}}) ||
		!reflect.DeepEqual(answers, []string{"code-123"}) {
		t.Fatalf("%+v %+v %v", ui.notices, ui.prompts, answers)
	}
}

func TestBeginRefusesUnknownKeyAndMethod(t *testing.T) {
	f := harness(t)
	_, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectError(t, err, `no authorization flow is registered for "llm-pi-ai/openai-codex"`, "NO_FLOW")
	register(t, f, committingFlow(f, keyMain, nil))
	_, err = f.service.Begin(AuthorizationRequest{Key: keyMain, Method: "device", Interaction: surface()})
	expectError(t, err, `authorization flow for "llm-pi-ai/openai-codex" offers no method "device"`, "UNKNOWN_METHOD")
	// Still reported to a caller that already withdrew.
	withdrawn, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = f.service.Begin(AuthorizationRequest{Key: keyMain, Method: "device", Interaction: surface(), Signal: withdrawn})
	expectError(t, err, `offers no method "device"`, "UNKNOWN_METHOD")
	var authErr *AuthorizationError
	if !errors.As(err, &authErr) || authErr.ErrorName() != "AuthorizationError" {
		t.Fatalf("%T", err)
	}
}

func TestBeginRefusesSecondAttemptAndAdmitsAfterSettle(t *testing.T) {
	f := harness(t)
	held, started := make(chan struct{}), make(chan struct{})
	first := true
	register(t, f, committingFlow(f, keyMain, func(AuthorizationSession) error {
		if !first {
			return nil
		}
		first = false
		close(started)
		<-held
		return nil
	}))
	pending := begin(f, AuthorizationRequest{Key: keyMain, Interaction: surface()})
	<-started
	if entry, _ := f.service.Describe(keyMain); !entry.InFlight {
		t.Fatal("not in flight")
	}
	_, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectError(t, err, "already running", "ALREADY_IN_FLIGHT")
	close(held)
	outcome, err := await(t, pending)
	expectStatus(t, outcome, err, StatusAuthorized)
	if entry, _ := f.service.Describe(keyMain); entry.InFlight {
		t.Fatal("still in flight")
	}
	outcome, err = f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectStatus(t, outcome, err, StatusAuthorized)
}

func TestNeverStartsAFlowWithdrawnBeforeBegin(t *testing.T) {
	f := harness(t)
	settled := watchSettled(t, f)
	ran := false
	register(t, f, committingFlow(f, keyMain, func(AuthorizationSession) error { ran = true; select {} }))
	withdrawn, cancel := context.WithCancel(context.Background())
	cancel()
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface(), Signal: withdrawn})
	expectStatus(t, outcome, err, StatusCancelled)
	if entry, _ := f.service.Describe(keyMain); ran || len(settled.all()) != 0 || entry.InFlight {
		t.Fatal("flow started")
	}
}

func TestCallerWithdrawalMidFlightIsCancelled(t *testing.T) {
	f := harness(t)
	signal, abort := context.WithCancelCause(context.Background())
	reason := errors.New("caller withdrew")
	received := make(chan error, 1)
	register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		abort(reason)
		<-session.Signal().Done()
		received <- context.Cause(session.Signal())
		return reason
	}))
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface(), Signal: signal})
	expectStatus(t, outcome, err, StatusCancelled)
	if got := <-received; got != reason {
		t.Fatalf("%v", got)
	}
}

func TestCancelWithdrawsRunningAttemptAndIgnoresIdleKey(t *testing.T) {
	f := harness(t)
	started := make(chan struct{})
	register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		close(started)
		<-session.Signal().Done()
		return errors.New("cancelled")
	}))
	f.service.Cancel(keyOther)
	pending := begin(f, AuthorizationRequest{Key: keyMain, Interaction: surface()})
	<-started
	f.service.Cancel(keyMain)
	outcome, err := await(t, pending)
	expectStatus(t, outcome, err, StatusCancelled)
}

func TestSettlesWithdrawnAttemptWhenFlowNeverReacts(t *testing.T) {
	f := harness(t)
	orphan, started := make(chan struct{}), make(chan struct{})
	register(t, f, committingFlow(f, keyMain, func(AuthorizationSession) error {
		close(started)
		<-orphan
		return errors.New("gave up long after the human left")
	}))
	pending := begin(f, AuthorizationRequest{Key: keyMain, Interaction: surface()})
	<-started
	f.service.Cancel(keyMain)
	outcome, err := await(t, pending)
	expectStatus(t, outcome, err, StatusCancelled)
	if entry, _ := f.service.Describe(keyMain); entry.InFlight {
		t.Fatal("key still held")
	}
	close(orphan)
}

func TestFlowFailurePropagatesAndSettlesFailed(t *testing.T) {
	f := harness(t)
	register(t, f, committingFlow(f, keyMain, func(AuthorizationSession) error { return errors.New("the token endpoint said no") }))
	settled := watchSettled(t, f)
	_, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectError(t, err, "the token endpoint said no", "")
	if !reflect.DeepEqual(settled.all(), [][2]string{{string(keyMain), SettlementFailed}}) {
		t.Fatalf("%v", settled.all())
	}
	if entry, _ := f.service.Describe(keyMain); entry.InFlight {
		t.Fatal("in flight")
	}
}

func TestRefusesFlowThatDoesNotCommit(t *testing.T) {
	f := harness(t)
	register(t, f, AuthorizationFlow{Key: keyMain, Label: "Forgetful", Methods: []AuthorizationMethod{{"oauth", "Sign in"}},
		Run: func(AuthorizationSession) error { return nil }})
	_, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectError(t, err, `authorization flow for "llm-pi-ai/openai-codex" resolved without committing a credential record in this attempt`, "NOT_COMMITTED")
}

func seedStale(t *testing.T, f *fixture) {
	t.Helper()
	if _, err := f.store.ModifyRecord(keyMain, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: "grant", Payload: map[string]any{"token": "stale"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRefusesReauthLeavingOnlyEarlierRecord(t *testing.T) {
	f := harness(t)
	seedStale(t, f)
	register(t, f, AuthorizationFlow{Key: keyMain, Label: "Forgetful", Methods: []AuthorizationMethod{{"oauth", "Sign in"}},
		Run: func(AuthorizationSession) error {
			_, err := f.store.ModifyRecord(keyOther, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
				return &credentials.CredentialRecord{Kind: "grant", Payload: map[string]any{"token": "other"}}, nil
			})
			return err
		}})
	_, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectError(t, err, "without committing a credential record in this attempt", "NOT_COMMITTED")
	if record, _ := f.store.ReadRecord(keyMain); record == nil || record.Payload.(map[string]any)["token"] != "stale" {
		t.Fatalf("%+v", record)
	}
}

func TestRefusesFlowThatDeletedItsRecord(t *testing.T) {
	f := harness(t)
	seedStale(t, f)
	register(t, f, AuthorizationFlow{Key: keyMain, Label: "Destructive", Methods: []AuthorizationMethod{{"oauth", "Sign in"}},
		Run: func(AuthorizationSession) error { return f.store.DeleteRecord(keyMain) }})
	_, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectError(t, err, `authorization flow for "llm-pi-ai/openai-codex" deleted its credential record instead of committing one`, "NOT_COMMITTED")
}

func TestDeclinedPromptIsCancelled(t *testing.T) {
	f := harness(t)
	register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		_, err := session.Prompt(AuthorizationPrompt{Kind: PromptText, Message: "Paste the code"})
		return err
	}))
	settled := watchSettled(t, f)
	declining := &surfaceRecorder{err: NewAuthorizationDeclinedError("")}
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: declining})
	expectStatus(t, outcome, err, StatusCancelled)
	if !reflect.DeepEqual(settled.all(), [][2]string{{string(keyMain), StatusCancelled}}) {
		t.Fatalf("%v", settled.all())
	}
	declined := NewAuthorizationDeclinedError("")
	if declined.Error() != DefaultDeclinedMessage || declined.ErrorCode() != "DECLINED" || declined.ErrorName() != "AuthorizationDeclinedError" {
		t.Fatalf("%+v", declined)
	}
}

func TestDeclineReadThroughRewrappingFlow(t *testing.T) {
	f := harness(t)
	register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		if _, err := session.Prompt(AuthorizationPrompt{Kind: PromptText, Message: "Paste the code"}); err != nil {
			return errors.New("sign-in aborted")
		}
		return nil
	}))
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: &surfaceRecorder{err: NewAuthorizationDeclinedError("")}})
	expectStatus(t, outcome, err, StatusCancelled)
}

func TestNonDeclinePromptFailureIsFlowFailure(t *testing.T) {
	f := harness(t)
	register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		_, err := session.Prompt(AuthorizationPrompt{Kind: PromptText, Message: "Paste the code"})
		return err
	}))
	settled := watchSettled(t, f)
	_, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: &surfaceRecorder{err: errors.New("the transport dropped")}})
	expectError(t, err, "the transport dropped", "")
	if !reflect.DeepEqual(settled.all(), [][2]string{{string(keyMain), SettlementFailed}}) {
		t.Fatalf("%v", settled.all())
	}
}

func TestNoticeContainment(t *testing.T) {
	f := harness(t)
	register(t, f, committingFlow(f, keyMain, func(session AuthorizationSession) error {
		session.Notify(AuthorizationNotice{Message: "Continue in your browser"})
		return nil
	}))
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: &surfaceRecorder{broken: true}})
	expectStatus(t, outcome, err, StatusAuthorized)
}

func TestSettledFanOutContainsThrowingListener(t *testing.T) {
	f := harness(t)
	register(t, f, committingFlow(f, keyMain, nil))
	if _, err := f.root.On(EventSettled, func([]cordis.Value) cordis.EventResult { panic(errors.New("watcher boom")) }); err != nil {
		t.Fatal(err)
	}
	second := watchSettled(t, f)
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectStatus(t, outcome, err, StatusAuthorized)
	if !reflect.DeepEqual(second.all(), [][2]string{{string(keyMain), StatusAuthorized}}) {
		t.Fatalf("%v", second.all())
	}
}

func TestRejectsCommitAfterLocalCancellation(t *testing.T) {
	f := harness(t)
	ready, finish := make(chan AuthorizationSession, 1), make(chan struct{})
	defer close(finish)
	register(t, f, AuthorizationFlow{Key: keyMain, Label: "Account", Methods: []AuthorizationMethod{{"browser", "Browser"}},
		Run: func(session AuthorizationSession) error { ready <- session; <-finish; return nil }})
	pending := begin(f, AuthorizationRequest{Key: keyMain, Interaction: surface()})
	session := <-ready
	f.service.Cancel(keyMain)
	outcome, err := await(t, pending)
	expectStatus(t, outcome, err, StatusCancelled)
	if err := session.Commit(credentials.CredentialRecord{Kind: "grant", Payload: map[string]any{"token": "late"}}); err == nil {
		t.Fatal("late commit admitted")
	}
	if record, _ := f.store.ReadRecord(keyMain); record != nil {
		t.Fatalf("%+v", record)
	}
}

func TestFinishesAdmittedCommitDuringCancellation(t *testing.T) {
	for _, source := range []string{"local", "caller"} {
		t.Run(source, func(t *testing.T) {
			f := harness(t)
			admitted, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			f.store.beforeModify = func() {
				once.Do(func() { close(admitted) })
				<-release
			}
			register(t, f, AuthorizationFlow{Key: keyMain, Label: "Account", Methods: []AuthorizationMethod{{"browser", "Browser"}},
				Run: func(session AuthorizationSession) error {
					return session.Commit(credentials.CredentialRecord{Kind: "grant", Payload: map[string]any{"token": "saved"}})
				}})
			signal, abort := context.WithCancel(context.Background())
			defer abort()
			pending := begin(f, AuthorizationRequest{Key: keyMain, Interaction: surface(), Signal: signal})
			<-admitted
			if source == "local" {
				f.service.Cancel(keyMain)
			} else {
				abort()
			}
			time.Sleep(10 * time.Millisecond)
			close(release)
			outcome, err := await(t, pending)
			expectStatus(t, outcome, err, StatusAuthorized)
			if record, _ := f.store.ReadRecord(keyMain); record == nil || record.Payload.(map[string]any)["token"] != "saved" {
				t.Fatalf("%+v", record)
			}
		})
	}
}

func TestRejectsSettledSessionCommitBeforeAndDuringNextAttempt(t *testing.T) {
	f := harness(t)
	first, second := make(chan AuthorizationSession, 1), make(chan AuthorizationSession, 1)
	release := make(chan struct{})
	attempts := 0
	register(t, f, AuthorizationFlow{Key: keyMain, Label: "Account", Methods: []AuthorizationMethod{{"browser", "Browser"}},
		Run: func(session AuthorizationSession) error {
			attempts++
			n := attempts
			if n == 1 {
				first <- session
			} else {
				second <- session
				<-release
			}
			return session.Commit(credentials.CredentialRecord{Kind: "grant", Payload: map[string]any{"token": map[int]string{1: "grant-1", 2: "grant-2"}[n]}})
		}})
	outcome, err := f.service.Begin(AuthorizationRequest{Key: keyMain, Interaction: surface()})
	expectStatus(t, outcome, err, StatusAuthorized)
	settled := <-first
	late := credentials.CredentialRecord{Kind: "grant", Payload: map[string]any{"token": "late"}}
	if err := settled.Commit(late); err == nil {
		t.Fatal("settled commit admitted")
	} else if code, _ := dsherror.CodeOf(err); code != "CANCELLED" {
		t.Fatalf("%v", err)
	}
	pending := begin(f, AuthorizationRequest{Key: keyMain, Interaction: surface()})
	<-second
	if code, _ := dsherror.CodeOf(settled.Commit(late)); code != "CANCELLED" {
		t.Fatal("commit during next attempt admitted")
	}
	if record, _ := f.store.ReadRecord(keyMain); record.Payload.(map[string]any)["token"] != "grant-1" {
		t.Fatalf("%+v", record)
	}
	close(release)
	if _, err := await(t, pending); err != nil {
		t.Fatal(err)
	}
	if record, _ := f.store.ReadRecord(keyMain); record.Payload.(map[string]any)["token"] != "grant-2" {
		t.Fatalf("%+v", record)
	}
}

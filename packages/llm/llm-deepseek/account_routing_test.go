// Port of DSH packages/llm/llm-deepseek/tests/account-routing.spec.ts: the
// account route's request-time selection, sign-out cancellation, and catalog
// gating, composed from the real agent loop, registry, and tool lifecycle.

package llmdeepseek_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseekaccount "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-account"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

const (
	accountProvider  = "deepseek-account"
	officialProvider = "deepseek-official"
	accountModel     = "deepseek-v4-flash"
)

// accountStub is packages/account/deepseek-account/tests/account-stub.ts:
// the `deepseekAccount` service's request-credential member.
type accountStub struct {
	mu       sync.Mutex
	token    func(target string) (string, error)
	rejected []string
	calls    int
}

func (s *accountStub) ResolveRequestCredential(target string) (*deepseekaccount.AccountRequestCredential, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	token, err := s.token(target)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, nil
	}
	return &deepseekaccount.AccountRequestCredential{
		Headers: map[string]string{deepseekaccount.AccountTokenHeader: token},
		Revoked: context.Background(),
		Reject: func() {
			s.mu.Lock()
			s.rejected = append(s.rejected, token)
			s.mu.Unlock()
		},
	}, nil
}

// RegisterRunningTaskReport makes the stub also a running-task reporter.
func (s *accountStub) RegisterRunningTaskReport(func() bool) func() { return func() {} }

func (s *accountStub) resolveCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

var accountKey = cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName)

// countHTTP replaces both DeepSeek route transports with a counter for the
// duration of the test.
func countHTTP(t *testing.T) *int {
	t.Helper()
	requests := 0
	previousKey, previousAccount := llmdeepseekapikey.HTTPClient, llmdeepseekaccount.HTTPClient
	counter := doerFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return nil, errors.New("no route may reach the network here")
	})
	llmdeepseekapikey.HTTPClient, llmdeepseekaccount.HTTPClient = counter, counter
	t.Cleanup(func() {
		llmdeepseekapikey.HTTPClient, llmdeepseekaccount.HTTPClient = previousKey, previousAccount
	})
	return &requests
}

// bootRoutes mounts the `llm` service with both DeepSeek routes: the spec's
// `new Context()` harness for the request-level cases.
func bootRoutes(t *testing.T, account *accountStub) cordis.Context {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountRow(t, root, llm.Plugin{}, nil)
	if account != nil {
		if _, err := root.Provide(accountKey, deepseekauth.AccountCredentials(account)); err != nil {
			t.Fatal(err)
		}
	}
	mountRow(t, root, deepseekauth.Plugin{}, nil)
	mountRow(t, root, llmdeepseekapikey.Plugin{}, map[string]any{})
	mountRow(t, root, llmdeepseekaccount.Plugin{}, map[string]any{})
	return root
}

// turnHost mounts the loop's dependencies, both DeepSeek routes, and the
// account stand-in, then the production AgentLoop (DSH `harness()`).
func turnHost(t *testing.T, account *accountStub) (cordis.Context, *agentlooptestkit.Harness) {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "")
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	if account != nil {
		if _, err := root.Provide(accountKey, deepseekauth.AccountCredentials(account)); err != nil {
			t.Fatal(err)
		}
	}
	mountRow(t, root, deepseekauth.Plugin{}, nil)
	mountRow(t, root, llmdeepseekapikey.Plugin{}, map[string]any{})
	mountRow(t, root, llmdeepseekaccount.Plugin{}, map[string]any{})
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, harness
}

// assemble drives one model call to its finish reason (DSH tests/assemble.ts).
func assemble(t *testing.T, runtime *llm.LlmRuntime, options *llm.GenerateOptions) *llm.FinishReason {
	t.Helper()
	if options.Provider == "" {
		options.Provider = officialProvider
	}
	var finish *llm.FinishReason
	for chunk, err := range runtime.Stream(options) {
		if err != nil {
			var carrier llm.LlmFailureCarrier
			if errors.As(err, &carrier) {
				failure := carrier.LlmFailure()
				return &llm.FinishReason{Kind: llm.FinishError, Failure: &failure}
			}
			t.Fatalf("stream failed: %v", err)
		}
		if chunk.Reason != nil {
			finish = chunk.Reason
		}
	}
	if finish == nil {
		t.Fatal("the call produced no finish reason")
	}
	return finish
}

// scriptedStream is `new ScriptedAdapter(run)`.
type scriptedStream func(*llm.GenerateOptions) llm.ChunkStream

func (f scriptedStream) Stream(options *llm.GenerateOptions) llm.ChunkStream { return f(options) }

// streamOverride installs the spec's `ctx.on('llm/stream')` interception: every
// model call is answered by next(), in call order, and counted.
func streamOverride(t *testing.T, root cordis.Context, next func(call int, options *llm.GenerateOptions) llm.ChunkStream) *int {
	t.Helper()
	calls := 0
	var mu sync.Mutex
	disposer, err := root.OnWaterfall(llm.EventStream, func(args []cordis.Value, _ *cordis.WaterfallNext) cordis.Value {
		options, _ := args[0].(*llm.GenerateOptions)
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		var stream llm.ChunkStream
		if next != nil {
			stream = next(call, options)
		}
		if stream == nil {
			stream = llm.FailedStream(errors.New("scripted adapter: no stream for call"))
		}
		return stream
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { disposer.Dispose() })
	return &calls
}

func toolCallChunks(callID, name, arguments string) []llm.StreamChunk {
	return []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock(llm.ToolCallID(callID), name, arguments)),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}
}

func stopChunks() []llm.StreamChunk {
	return []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "done"), llm.BlockEndChunk(0, llm.TextBlock("done")),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}
}

func createAgent(t *testing.T, harness *agentlooptestkit.Harness, id, provider, model string) coreagent.Agent {
	t.Helper()
	agent, err := harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: provider, Model: model}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func followup(t *testing.T, agent coreagent.Agent, text string) {
	t.Helper()
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
}

func whenIdle(t *testing.T, agent coreagent.Agent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
}

// lastTurnEnd decodes the newest `turn/end` reason of one agent's session.
func lastTurnEnd(t *testing.T, agent coreagent.Agent) session.TurnEndReason {
	t.Helper()
	events := agent.Session().SnapshotEvents(0, -1)
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type != session.EventTurnEnd {
			continue
		}
		data, err := session.DecodeData[session.TurnEndData](events[index])
		if err != nil {
			t.Fatal(err)
		}
		return data.Reason
	}
	t.Fatalf("no turn/end event; last = %q", events[len(events)-1].Type)
	return session.TurnEndReason{}
}

func requestProvider(agent coreagent.Agent) string {
	if context := agent.Session().RequestContext(); context != nil {
		return context.Provider
	}
	return ""
}

func TestNeverFallsBackToAnAPIKeyWhileSignedOut(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "fixture-api-key")
	requests := countHTTP(t)
	root := bootRoutes(t, nil)
	runtime, _ := cordis.Get(root, llm.Key)
	finish := assemble(t, runtime, &llm.GenerateOptions{Provider: accountProvider, Model: accountModel})
	if finish.Kind != llm.FinishError || finish.Failure == nil || finish.Failure.Code != "ACCOUNT_SIGN_IN_REQUIRED" {
		t.Fatalf("%+v", finish)
	}
	if *requests != 0 {
		t.Fatalf("a signed-out account route issued %d HTTP request(s)", *requests)
	}
}

func TestNeverBorrowsAnAccountTokenForAMissingAPIKey(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	requests := countHTTP(t)
	account := &accountStub{token: func(string) (string, error) { return "fixture-account-token", nil }}
	root := bootRoutes(t, account)
	runtime, _ := cordis.Get(root, llm.Key)
	finish := assemble(t, runtime, &llm.GenerateOptions{Provider: officialProvider, Model: accountModel})
	if finish.Kind != llm.FinishError || finish.Failure == nil || finish.Failure.Code != "MISSING_CREDENTIAL" {
		t.Fatalf("%+v", finish)
	}
	if account.resolveCalls() != 0 {
		t.Fatalf("the API-key route asked the account for a token %d time(s)", account.resolveCalls())
	}
	if *requests != 0 {
		t.Fatalf("a route without a credential issued %d HTTP request(s)", *requests)
	}
}

func TestSurfacesCredentialStorageFailuresDuringCatalogDiscovery(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	account := &accountStub{token: func(string) (string, error) { return "", errors.New("storage unavailable") }}
	root := bootRoutes(t, account)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.ListModels(accountProvider); err == nil || !strings.Contains(err.Error(), "storage unavailable") {
		t.Fatalf("%v", err)
	}
}

// roundTripFunc adapts a function to a transport (DSH's global `fetch` stub).
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

// stubDefaultTransport answers every default-client request for the test.
func stubDefaultTransport(t *testing.T, handler roundTripFunc) {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = handler
	t.Cleanup(func() { http.DefaultTransport = previous })
}

// originOf is WHATWG URL.origin for http(s) URLs (default ports dropped).
func originOf(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func TestListsEachDeepSeekRouteOnlyWhenItsOwnCredentialIsPresent(t *testing.T) {
	t.Setenv("DEEPSEEK_BASE_URL", "https://api.deepseek.com")
	t.Setenv("DEEPSEEK_API_KEY", "")
	var mu sync.Mutex
	listed := map[string][]string{}
	stubDefaultTransport(t, func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		listed[request.URL.Path] = append(listed[request.URL.Path], request.Header.Get("x-api-key"))
		mu.Unlock()
		// The endpoint's model listing is unavailable, so the route serves its bundled catalog.
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("{}")),
			Header: http.Header{"Content-Type": {"application/json"}}, Request: request}, nil
	})
	token := ""
	account := &accountStub{token: func(target string) (string, error) {
		if originOf(target) == "https://api.deepseek.com" {
			return token, nil
		}
		return "", nil
	}}
	root := bootRoutes(t, account)
	runtime, _ := cordis.Get(root, llm.Key)
	models := func(provider string) int {
		t.Helper()
		list, err := runtime.ListModels(provider)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	if models(accountProvider) != 0 || models(officialProvider) != 0 {
		t.Fatal("a route without its credential listed models")
	}
	token = "fixture-account-token"
	if models(accountProvider) == 0 {
		t.Fatal("the signed-in account route listed no models")
	}
	if models(officialProvider) != 0 {
		t.Fatal("the account token reached the API-key route")
	}
	t.Setenv("DEEPSEEK_API_KEY", "fixture-key")
	if models(officialProvider) == 0 {
		t.Fatal("the API-key route listed no models with a key")
	}
	token = ""
	if models(accountProvider) != 0 || models(officialProvider) == 0 {
		t.Fatal("the cleared account token changed the API-key route")
	}
	// The API-key route followed the listing with its own key; the account
	// route's listing never carried one.
	mu.Lock()
	defer mu.Unlock()
	keys := listed["/models"]
	sawKey, sawKeyless := false, false
	for _, key := range keys {
		if key == "fixture-key" {
			sawKey = true
		}
		if key == "" {
			sawKeyless = true
		}
	}
	if !sawKey || !sawKeyless {
		t.Fatalf("listing x-api-key headers = %q", keys)
	}
}

func TestRecordsASignedOutRequestFailureAndPublishesSignInGuidance(t *testing.T) {
	root, harness := turnHost(t, nil)
	guidance := 0
	var mu sync.Mutex
	if _, err := root.On(deepseekaccount.EventModelSignInRequired, func([]cordis.Value) cordis.EventResult {
		mu.Lock()
		guidance++
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	agent := createAgent(t, harness, "signed-out-send", accountProvider, accountModel)
	followup(t, agent, "go")
	whenIdle(t, agent)
	if reason := lastTurnEnd(t, agent); reason.Kind != session.TurnEndError || reason.Error == nil ||
		reason.Error.Code != "ACCOUNT_SIGN_IN_REQUIRED" {
		t.Fatalf("%+v", reason)
	}
	mu.Lock()
	defer mu.Unlock()
	if guidance != 1 {
		t.Fatalf("sign-in guidance published %d time(s)", guidance)
	}
}

func TestDoesNotInferAProviderWhileTheFirstRequestIsBeingPrepared(t *testing.T) {
	root, harness := turnHost(t, nil)
	preparing := make(chan struct{})
	proceed := make(chan struct{})
	if _, err := coreagent.OnRequest(root, func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		close(preparing)
		<-proceed
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	agent := createAgent(t, harness, "first-preparation", accountProvider, accountModel)
	followup(t, agent, "go")
	select {
	case <-preparing:
	case <-time.After(10 * time.Second):
		t.Fatal("the request was never prepared")
	}
	if provider := requestProvider(agent); provider != "" {
		t.Fatalf("request context inferred %q before the request existed", provider)
	}
	root.Emit(deepseekaccount.EventSignedOut)
	close(proceed)
	whenIdle(t, agent)
	if reason := lastTurnEnd(t, agent); reason.Kind != session.TurnEndError || reason.Error == nil ||
		reason.Error.Code != "ACCOUNT_SIGN_IN_REQUIRED" {
		t.Fatalf("%+v", reason)
	}
}

func TestCancelsOnlyTheActiveAccountRouteDuringTools(t *testing.T) {
	for _, provider := range []string{accountProvider, officialProvider} {
		t.Run(provider, func(t *testing.T) {
			root, harness := turnHost(t, nil)
			streamOverride(t, root, func(int, *llm.GenerateOptions) llm.ChunkStream {
				chunks := toolCallChunks("fixture-call", "wait", "{}")
				return func(yield func(llm.StreamChunk, error) bool) {
					for _, chunk := range chunks {
						if !yield(chunk, nil) {
							return
						}
					}
				}
			})
			agent := createAgent(t, harness, "tools-"+provider, provider, accountModel)
			entered, release := make(chan struct{}), make(chan struct{})
			def, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
				Name: "wait", Description: "", Parameters: tools.ParameterSchemaSpec{},
				Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
					var once sync.Once
					once.Do(func() { close(entered) })
					<-release
					return []llm.ContentBlock{llm.TextBlock("done")}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			toolsService, _ := cordis.Get(root, tools.Key)
			if _, err := toolsService.Register(root, def); err != nil {
				t.Fatal(err)
			}
			followup(t, agent, "go")
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				t.Fatal("the tool never entered")
			}
			if got := requestProvider(agent); got != provider {
				t.Fatalf("request context = %q", got)
			}
			nextTurn := agent.Inbox().NextTurn()
			if _, err := agent.Inbox().Splice(coreagent.NextTurn, len(nextTurn), 0, []llm.Message{
				llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("queued")}, llm.MessageSource{Kind: llm.SourceUser})}); err != nil {
				t.Fatal(err)
			}
			root.Emit(deepseekaccount.EventSignedOut)
			// Changing settings cannot reclassify the already running tool call.
			if got := requestProvider(agent); got != provider {
				t.Fatalf("sign-out reclassified the request context as %q", got)
			}
			if got := len(agent.Inbox().NextTurn()); got != 1 {
				t.Fatalf("next-turn inbox = %d", got)
			}
			if provider == officialProvider {
				if err := agent.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true}); err != nil {
					t.Fatal(err)
				}
			}
			close(release)
			whenIdle(t, agent)
			if agent.Status() != coreagent.StatusIdle {
				t.Fatalf("status = %s", agent.Status())
			}
			if got := len(agent.Inbox().NextTurn()); got != 1 {
				t.Fatalf("next-turn inbox after the turn = %d", got)
			}
			reason := lastTurnEnd(t, agent)
			want := session.AgentCancelCause{Kind: "user"}
			if provider == accountProvider {
				want = session.AgentCancelCause{Kind: "hook", Reason: string(deepseekaccount.EventSignedOut)}
			}
			if reason.Kind != session.TurnEndAborted || reason.Reason == nil || *reason.Reason != want {
				t.Fatalf("%+v", reason)
			}
		})
	}
}

func TestCancelsAnAccountChildWithoutStoppingItsAPIKeyParent(t *testing.T) {
	root, harness := turnHost(t, nil)
	parentStarted, childStarted := make(chan context.Context, 1), make(chan context.Context, 1)
	streamOverride(t, root, func(_ int, options *llm.GenerateOptions) llm.ChunkStream {
		signal := options.Signal
		if options.Provider == accountProvider {
			childStarted <- signal
		} else {
			parentStarted <- signal
		}
		return func(yield func(llm.StreamChunk, error) bool) {
			if !yield(llm.BlockStartChunk(0, llm.BlockText), nil) {
				return
			}
			if signal != nil {
				<-signal.Done()
			}
			yield(llm.StreamChunk{}, context.Canceled)
		}
	})
	parent := createAgent(t, harness, "parent", officialProvider, accountModel)
	registry, _ := cordis.Get(root, coreagent.Key)
	child, err := registry.Create(root, coreagent.CreateAgentOptions{
		SessionID: "child", AgentOptions: &coreagent.AgentOptions{Provider: accountProvider, Model: accountModel}})
	if err != nil {
		t.Fatal(err)
	}
	followup(t, parent, "go")
	followup(t, child.Agent, "go")
	var parentSignal, childSignal context.Context
	select {
	case parentSignal = <-parentStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("the parent request never started")
	}
	select {
	case childSignal = <-childStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("the child request never started")
	}
	root.Emit(deepseekaccount.EventSignedOut)
	whenIdle(t, child.Agent)
	if childSignal == nil || childSignal.Err() == nil {
		t.Fatal("the account child's request signal was not aborted")
	}
	if parentSignal == nil || parentSignal.Err() != nil {
		t.Fatal("the API-key parent's request signal was aborted")
	}
	if err := parent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	whenIdle(t, parent)
}

func TestKeepsTheActiveProviderUntilALaterStepBindsANewSelection(t *testing.T) {
	for _, transition := range []string{"tool", "retry"} {
		t.Run(transition, func(t *testing.T) {
			root, harness := turnHost(t, nil)
			preparing, proceed := make(chan struct{}), make(chan struct{})
			streaming := make(chan context.Context, 1)
			requests := 0
			var requestsMu sync.Mutex
			if _, err := coreagent.OnRequest(root, func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
				config, err := next()
				requestsMu.Lock()
				requests++
				first := requests == 1
				requestsMu.Unlock()
				if first {
					return config, err
				}
				close(preparing)
				<-proceed
				return config, err
			}); err != nil {
				t.Fatal(err)
			}
			selectProvider := func(agent coreagent.Agent) {
				if err := agent.Model().Select(coreagent.ModelSelection{Provider: officialProvider, Model: accountModel}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := coreagent.OnRequestError(root, func(_ context.Context, payload coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
				if _, err := next(); err != nil {
					return nil, err
				}
				selectProvider(payload.Agent)
				return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
			}); err != nil {
				t.Fatal(err)
			}
			var live coreagent.Agent
			streamOverride(t, root, func(call int, options *llm.GenerateOptions) llm.ChunkStream {
				requestsMu.Lock()
				total := requests
				requestsMu.Unlock()
				if total <= 1 {
					if transition == "retry" {
						return func(yield func(llm.StreamChunk, error) bool) {
							yield(llm.FinishChunk(llm.FinishReason{Kind: llm.FinishError, Failure: &llm.LlmFailure{
								Code: "TRANSPORT", Message: "retry fixture"}}, nil), nil)
						}
					}
					return func(yield func(llm.StreamChunk, error) bool) {
						for _, chunk := range toolCallChunks("switch-call", "continue", "{}") {
							if !yield(chunk, nil) {
								return
							}
						}
					}
				}
				streaming <- options.Signal
				return func(yield func(llm.StreamChunk, error) bool) {
					if options.Signal != nil {
						<-options.Signal.Done()
					}
					yield(llm.StreamChunk{}, context.Canceled)
				}
			})
			def, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
				Name: "continue", Description: "", Parameters: tools.ParameterSchemaSpec{},
				Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
					requestsMu.Lock()
					target := live
					requestsMu.Unlock()
					selectProvider(target)
					return []llm.ContentBlock{llm.TextBlock("done")}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			toolsService, _ := cordis.Get(root, tools.Key)
			if _, err := toolsService.Register(root, def); err != nil {
				t.Fatal(err)
			}
			live = createAgent(t, harness, "switch-provider", accountProvider, accountModel)
			if provider := requestProvider(live); provider != "" {
				t.Fatalf("request context = %q before the first turn", provider)
			}
			// A failing expectation must not leave the blocked request or the turn behind.
			var proceedOnce sync.Once
			release := func() { proceedOnce.Do(func() { close(proceed) }) }
			t.Cleanup(func() {
				release()
				if live != nil {
					_ = live.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
				}
			})
			defer release()
			followup(t, live, "go")
			select {
			case <-preparing:
			case <-time.After(10 * time.Second):
				t.Fatal("the second request was never prepared")
			}
			if provider := requestProvider(live); provider != accountProvider {
				t.Fatalf("request context = %q at the second preparation", provider)
			}
			release()
			var signal context.Context
			select {
			case signal = <-streaming:
			case <-time.After(10 * time.Second):
				t.Fatal("the second stream never started")
			}
			want := accountProvider
			if transition == "tool" {
				want = officialProvider
			}
			if provider := requestProvider(live); provider != want {
				t.Fatalf("request context = %q, want %q", provider, want)
			}
			root.Emit(deepseekaccount.EventSignedOut)
			aborted := signal != nil && signal.Err() != nil
			if aborted != (transition == "retry") {
				t.Fatalf("aborted = %v", aborted)
			}
			// The spec's finally block: cancel and wait, then the agent is idle.
			if err := live.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
				t.Fatal(err)
			}
			whenIdle(t, live)
			if live.Status() != coreagent.StatusIdle {
				t.Fatalf("status = %s", live.Status())
			}
		})
	}
}

func TestIgnoresIdleAccountHistoryButUsesTheLastBoundRouteDuringPreparation(t *testing.T) {
	root, harness := turnHost(t, nil)
	streamOverride(t, root, func(int, *llm.GenerateOptions) llm.ChunkStream {
		chunks := stopChunks()
		return func(yield func(llm.StreamChunk, error) bool) {
			for _, chunk := range chunks {
				if !yield(chunk, nil) {
					return
				}
			}
		}
	})
	agent := createAgent(t, harness, "previous-account-turn", accountProvider, accountModel)
	followup(t, agent, "go")
	whenIdle(t, agent)
	turnsBefore := 0
	for _, event := range agent.Session().SnapshotEvents(0, -1) {
		if event.Type == session.EventTurnEnd {
			turnsBefore++
		}
	}
	root.Emit(deepseekaccount.EventSignedOut)
	if agent.Status() != coreagent.StatusIdle {
		t.Fatalf("an idle agent reacted to the sign-out: %s", agent.Status())
	}
	if err := agent.Model().Select(coreagent.ModelSelection{Provider: officialProvider, Model: accountModel}); err != nil {
		t.Fatal(err)
	}
	preparing, proceed := make(chan struct{}), make(chan struct{})
	if _, err := coreagent.OnRequest(root, func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		config, err := next()
		close(preparing)
		<-proceed
		return config, err
	}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		select {
		case <-proceed:
		default:
			close(proceed)
		}
		whenIdle(t, agent)
	}()
	followup(t, agent, "again")
	select {
	case <-preparing:
	case <-time.After(10 * time.Second):
		t.Fatal("the new turn was never prepared")
	}
	root.Emit(deepseekaccount.EventSignedOut)
	close(proceed)
	whenIdle(t, agent)
	reason := lastTurnEnd(t, agent)
	want := session.AgentCancelCause{Kind: "hook", Reason: string(deepseekaccount.EventSignedOut)}
	if reason.Kind != session.TurnEndAborted || reason.Reason == nil || *reason.Reason != want {
		t.Fatalf("%+v", reason)
	}
	turnsAfter := 0
	for _, event := range agent.Session().SnapshotEvents(0, -1) {
		if event.Type == session.EventTurnEnd {
			turnsAfter++
		}
	}
	if turnsAfter != turnsBefore+1 {
		t.Fatalf("turn/end events = %d, want %d", turnsAfter, turnsBefore+1)
	}
}

func TestPropagatesAccountSignOutToTheHTTPRequestSignal(t *testing.T) {
	// The Messages transport is captured when the route activates.
	started := make(chan context.Context, 1)
	previous := llmdeepseekaccount.HTTPClient
	llmdeepseekaccount.HTTPClient = doerFunc(func(request *http.Request) (*http.Response, error) {
		if got := request.Header.Get(deepseekaccount.AccountTokenHeader); got != "fixture-account-token" {
			t.Errorf("token header = %q", got)
		}
		started <- request.Context()
		<-request.Context().Done()
		return nil, request.Context().Err()
	})
	t.Cleanup(func() { llmdeepseekaccount.HTTPClient = previous })
	root, harness := turnHost(t, &accountStub{token: func(string) (string, error) { return "fixture-account-token", nil }})
	// The listing request goes through the process default transport; answer it
	// locally so the case never leaves the machine.
	stubDefaultTransport(t, func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("{}")),
			Header: http.Header{"Content-Type": {"application/json"}}, Request: request}, nil
	})
	agent := createAgent(t, harness, "http-abort", accountProvider, accountModel)
	followup(t, agent, "go")
	var signal context.Context
	select {
	case signal = <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the Messages request never started")
	}
	root.Emit(deepseekaccount.EventSignedOut)
	whenIdle(t, agent)
	if signal.Err() == nil {
		t.Fatal("the HTTP request signal was not aborted")
	}
	reason := lastTurnEnd(t, agent)
	want := session.AgentCancelCause{Kind: "hook", Reason: string(deepseekaccount.EventSignedOut)}
	if reason.Kind != session.TurnEndAborted || reason.Reason == nil || *reason.Reason != want {
		t.Fatalf("%+v", reason)
	}
}

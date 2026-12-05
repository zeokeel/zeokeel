// Port of DSH packages/llm/llm-deepseek-account/tests/provider.spec.ts,
// account-quota.spec.ts and account-signout.spec.ts (selected cases) through
// an httptest DeepSeek deployment (`/models` + Messages); never the real API.

package llmdeepseekaccount

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

var flash = map[string]any{
	"id": "deepseek-flash", "name": "DeepSeek-V4.1-Flash", "context_window": 1_048_576, "max_output_tokens": 393_216,
	"input_modalities": []any{"text", "image"}, "output_modalities": []any{"text"},
	"effort":           map[string]any{"supported_levels": []any{"low", "high", "max"}, "default_level": "high"},
	"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "in-history"}},
}

var pro = map[string]any{
	"id": "deepseek-v4-pro", "name": "DeepSeek-V4-Pro", "context_window": 1_048_576, "max_output_tokens": 393_216,
	"input_modalities": []any{"text"}, "output_modalities": []any{"text"},
	"api_capabilities": map[string]any{"anthropic_messages": map[string]any{}},
}

func with(row map[string]any, fields map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range row {
		out[k] = v
	}
	for k, v := range fields {
		out[k] = v
	}
	return out
}

// accountStub is packages/account/deepseek-account/tests/account-stub.ts.
type accountStub struct {
	mu        sync.Mutex
	token     func(target string) string
	rejected  []string
	signedOut context.Context
	onReject  func()
}

func (s *accountStub) ResolveRequestCredential(target string) (*deepseekaccount.AccountRequestCredential, error) {
	token := s.token(target)
	if token == "" {
		return nil, nil
	}
	revoked := s.signedOut
	if revoked == nil {
		revoked = context.Background()
	}
	return &deepseekaccount.AccountRequestCredential{
		Headers: map[string]string{deepseekaccount.AccountTokenHeader: token}, Revoked: revoked,
		Reject: func() {
			s.mu.Lock()
			s.rejected = append(s.rejected, token)
			s.mu.Unlock()
			if s.onReject != nil {
				s.onReject()
			}
		},
	}, nil
}

func (s *accountStub) RegisterRunningTaskReport(func() bool) func() { return func() {} }

// deployment is a loopback DeepSeek deployment: GET /models answers
// listing, everything else answers messages.
type deployment struct {
	*httptest.Server
	mu       sync.Mutex
	listings []*http.Request
}

func newDeployment(t *testing.T, listing func(w http.ResponseWriter, r *http.Request), messages func(w http.ResponseWriter, r *http.Request)) *deployment {
	t.Helper()
	d := &deployment{}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/models" {
			d.mu.Lock()
			d.listings = append(d.listings, r)
			d.mu.Unlock()
			listing(w, r)
			return
		}
		if messages == nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		messages(w, r)
	}))
	t.Cleanup(d.Close)
	return d
}

func (d *deployment) baseURL() string { return d.URL + "/anthropic" }

func (d *deployment) listingTokens() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []string{}
	for _, r := range d.listings {
		out = append(out, r.Header.Get(deepseekaccount.AccountTokenHeader))
	}
	return out
}

func listingJSON(rows ...map[string]any) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": rows})
	}
}

func notFound(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }

var accountKey = cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName)

func host(t *testing.T, account *accountStub, config map[string]any) (cordis.Context, *llm.LlmRuntime, *cordis.Fiber) {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "")
	previous := warnLine
	warnLine = func(string) {}
	t.Cleanup(func() { warnLine = previous })
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(accountKey, deepseekauth.AccountCredentials(account)); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(deepseekauth.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(root, llm.Key)
	return root, runtime, fiber
}

func ids(models []llm.LlmModelInfo) []string {
	out := []string{}
	for _, model := range models {
		out = append(out, model.ID)
	}
	return out
}

func TestDiscoversListedModelsPerAccountToken(t *testing.T) {
	server := newDeployment(t, listingJSON(flash, pro), nil)
	var mu sync.Mutex
	token := "fixture-account-token"
	account := &accountStub{token: func(target string) string {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(target, server.URL) {
			return ""
		}
		return token
	}}
	_, runtime, fiber := host(t, account, map[string]any{"baseURL": server.baseURL()})
	models, err := runtime.ListModels(Provider)
	if err != nil || !reflect.DeepEqual(ids(models), []string{"deepseek-flash", "deepseek-v4-pro"}) || models[0].Name != "DeepSeek-V4.1-Flash" {
		t.Fatal(models, err)
	}
	directory := runtime.ListConfigurableProviders()
	if len(directory) != 1 || directory[0].Provider != Provider || directory[0].SettingsNs != Name || directory[0].DisplayName != "DeepSeek Account" {
		t.Fatalf("%+v", directory)
	}
	mu.Lock()
	token = ""
	mu.Unlock()
	if models, err := runtime.ListModels(Provider); err != nil || len(models) != 0 {
		t.Fatal(models, err)
	}
	mu.Lock()
	token = "second-account-token"
	mu.Unlock()
	if models, err := runtime.ListModels(Provider); err != nil || len(models) != 2 {
		t.Fatal(models, err)
	}
	if got := server.listingTokens(); !reflect.DeepEqual(got, []string{"fixture-account-token", "second-account-token"}) {
		t.Fatal(got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if len(runtime.ListProviders()) != 0 || len(runtime.ListConfigurableProviders()) != 0 {
		t.Fatal("route outlived its plugin")
	}
}

func TestResolvesListedCapabilitiesAndOverrides(t *testing.T) {
	server := newDeployment(t, listingJSON(flash, pro), nil)
	account := &accountStub{token: func(string) string { return "fixture-account-token" }}
	_, runtime, _ := host(t, account, map[string]any{"baseURL": server.baseURL(),
		"modelOverrides": map[string]any{"deepseek-flash": map[string]any{"contextWindow": 524_288.0}, "deepseek-v5": map[string]any{"contextWindow": 9.0}}})
	if _, err := runtime.ListModels(Provider); err != nil {
		t.Fatal(err)
	}
	info, err := runtime.ResolveModelInfo(context.Background(), Provider, "deepseek-flash")
	if err != nil || info.Name != "DeepSeek-V4.1-Flash" || info.Context == nil || info.Context.ContextWindow != 524_288 {
		t.Fatalf("%+v %v", info, err)
	}
	if directory := runtime.ListConfigurableProviders(); !strings.Contains(directory[0].Error, `"deepseek-v5"`) {
		t.Fatalf("%+v", directory)
	}
	if agent := server.listings[0].Header.Get("user-agent"); !strings.HasPrefix(agent, "deepseek-harness/") {
		t.Fatal(agent)
	}
}

func TestHidesAndRefusesModelsThisBuildCannotServe(t *testing.T) {
	requires := func(version string) map[string]any {
		return map[string]any{"client_requirements": map[string]any{"deepseek-harness": map[string]any{"min_version": version}}}
	}
	server := newDeployment(t, listingJSON(flash, with(pro, map[string]any{"id": "deepseek-v5"}),
		with(with(pro, map[string]any{"id": "deepseek-v5-next"}), requires("99.0.0-alpha.1"))), nil)
	account := &accountStub{token: func(string) string { return "fixture-account-token" }}
	_, runtime, _ := host(t, account, map[string]any{"baseURL": server.baseURL()})
	models, err := runtime.ListModels(Provider)
	if err != nil || !reflect.DeepEqual(ids(models), []string{"deepseek-flash"}) {
		t.Fatal(ids(models), err)
	}
	var carrier llm.LlmFailureCarrier
	if _, err := runtime.PrepareCall(context.Background(), llm.LlmCallConfig{Provider: Provider, Model: "deepseek-v5"}, nil); !errors.As(err, &carrier) || carrier.LlmFailure().Code != "MODEL_UNSUPPORTED" {
		t.Fatal(err)
	}
	if _, err := runtime.PrepareCall(context.Background(), llm.LlmCallConfig{Provider: Provider, Model: "deepseek-v5-next"}, nil); !errors.As(err, &carrier) || carrier.LlmFailure().Code != "CLIENT_UPGRADE_REQUIRED" {
		t.Fatal(err)
	}
}

func TestRejectsRetiredModelsSettingAtLoad(t *testing.T) {
	account := &accountStub{token: func(string) string { return "" }}
	root, runtime, fiber := host(t, account, map[string]any{"models": []any{}})
	_ = root
	if fiber.State() == cordis.Active || fiber.Error() == nil || !strings.Contains(fiber.Error().Error(), "models is no longer configurable") {
		t.Fatalf("%v %v", fiber.State(), fiber.Error())
	}
	if len(runtime.ListProviders()) != 0 {
		t.Fatal(runtime.ListProviders())
	}
}

func TestConnectsRouteDeploymentForOtherConsumers(t *testing.T) {
	var asked []string
	var mu sync.Mutex
	account := &accountStub{token: func(target string) string {
		mu.Lock()
		asked = append(asked, target)
		mu.Unlock()
		return "fixture-account-token"
	}}
	root, _, fiber := host(t, account, map[string]any{"baseURL": "https://account.deepseek.test/anthropic"})
	auth, _ := cordis.Get(root, deepseekauth.Key)
	search := deepseekauth.DeepSeekAuthRequest{Consumer: "web-test", Accepts: []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount},
		Billing: deepseekauth.KindAccount, Destination: deepseekauth.DeepSeekAuthDestination{Path: "/v1/tools/search"}}
	if auth.RouteKind(Provider) != deepseekauth.KindAccount {
		t.Fatal(auth.RouteKind(Provider))
	}
	got, err := auth.Authorize(context.Background(), search)
	if err != nil || got == nil || got.Endpoint != "https://account.deepseek.test/v1/tools/search" || got.Headers[deepseekaccount.AccountTokenHeader] != "fixture-account-token" {
		t.Fatalf("%+v %v", got, err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if auth.RouteKind(Provider) != "" {
		t.Fatal(auth.RouteKind(Provider))
	}
	got, err = auth.Authorize(context.Background(), search)
	if err != nil || got == nil || got.Endpoint != "https://api.deepseek.com/v1/tools/search" {
		t.Fatalf("%+v %v", got, err)
	}
}

// finishOf drives one streamed request through the runtime and returns its
// terminal failure.
func finishOf(t *testing.T, runtime *llm.LlmRuntime) *llm.LlmFailure {
	t.Helper()
	var last llm.StreamChunk
	for chunk, err := range runtime.Stream(&llm.GenerateOptions{Provider: Provider, Model: "deepseek-flash",
		Messages: []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hi")}, llm.MessageSource{Kind: llm.SourceUser})}}) {
		if err != nil {
			t.Fatal(err)
		}
		last = chunk
	}
	if last.Type != llm.ChunkFinish || last.Reason == nil || last.Reason.Failure == nil {
		t.Fatalf("%+v", last)
	}
	return last.Reason.Failure
}

func status(code int, body string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func TestAccountQuotaAndTokenRejection(t *testing.T) {
	server := newDeployment(t, notFound, status(http.StatusPaymentRequired, `{"error":{"code":"insufficient_balance","message":"Insufficient balance"}}`))
	account := &accountStub{token: func(string) string { return "account-token" }}
	_, runtime, _ := host(t, account, map[string]any{"baseURL": server.baseURL()})
	if failure := finishOf(t, runtime); failure.Code != "ACCOUNT_QUOTA" {
		t.Fatalf("%+v", failure)
	}

	server = newDeployment(t, notFound, status(http.StatusUnauthorized, "Unauthorized"))
	account = &accountStub{token: func(string) string { return "account-token" }}
	_, runtime, _ = host(t, account, map[string]any{"baseURL": server.baseURL()})
	if failure := finishOf(t, runtime); failure.Code != "ACCOUNT_TOKEN_INVALID" {
		t.Fatalf("%+v", failure)
	}
	if !reflect.DeepEqual(account.rejected, []string{"account-token"}) {
		t.Fatal(account.rejected)
	}
}

var signedOutCancel = []agenttest.CancelCall{{Cause: session.AgentCancelCause{Kind: "hook", Reason: "deepseek-account/signed-out"}, Options: &agent.CancelOptions{KeepInbox: true}}}

func TestProviderFailureAfterSignOutReportsTheSignOutAndEndsTasks(t *testing.T) {
	signedOut, signOut := context.WithCancel(context.Background())
	t.Cleanup(signOut)
	server := newDeployment(t, notFound, func(w http.ResponseWriter, r *http.Request) {
		signOut()
		status(http.StatusUnauthorized, "Unauthorized")(w, r)
	})
	account := &accountStub{token: func(string) string { return "account-token" }, signedOut: signedOut}
	root, runtime, _ := host(t, account, map[string]any{"baseURL": server.baseURL()})
	running := task(t, root, "account", agent.StatusRunning, Provider)
	apiKey := task(t, root, "api-key", agent.StatusRunning, "deepseek-official")
	if _, err := root.Provide(agentsKey, AgentLister(&agentList{agents: []agent.Agent{running, apiKey}})); err != nil {
		t.Fatal(err)
	}
	failure := finishOf(t, runtime)
	if failure.Code != "ACCOUNT_SIGN_IN_REQUIRED" || failure.Message != "The DeepSeek account signed out before this request finished. Sign in to DeepSeek to use the account provider." {
		t.Fatalf("%+v", failure)
	}
	if len(account.rejected) != 0 {
		t.Fatal(account.rejected)
	}
	if got := running.Cancels(); !reflect.DeepEqual(got, signedOutCancel) {
		t.Fatalf("%+v", got)
	}
	if len(apiKey.Cancels()) != 0 {
		t.Fatal(apiKey.Cancels())
	}
}

func TestLeavesTasksAloneAfterProviderErrorWhileSignedIn(t *testing.T) {
	server := newDeployment(t, notFound, status(http.StatusInternalServerError, "failed"))
	account := &accountStub{token: func(string) string { return "account-token" }}
	root, runtime, _ := host(t, account, map[string]any{"baseURL": server.baseURL()})
	running := task(t, root, "account", agent.StatusRunning, Provider)
	if _, err := root.Provide(agentsKey, AgentLister(&agentList{agents: []agent.Agent{running}})); err != nil {
		t.Fatal(err)
	}
	if failure := finishOf(t, runtime); failure.Code != "SERVER" {
		t.Fatalf("%+v", failure)
	}
	if len(running.Cancels()) != 0 {
		t.Fatal(running.Cancels())
	}
}

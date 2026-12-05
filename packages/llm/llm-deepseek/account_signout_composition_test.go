// Port of DSH packages/llm/llm-deepseek/tests/account-signout-composition.spec.ts:
// the real Loader composition of the account service, the account route, and the
// Agent loop against a loopback DeepSeek stand-in. A sign-out ends the request
// that carries its token whether or not the route is still mounted, so the
// route row is switched off through the profile patch in the middle of the
// streamed turn and the turn still ends with the signed-out cause.

package llmdeepseek_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	hmr "github.com/zeokeel/zeokeel/packages/boot/hmr"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseekaccount "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-account"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// signoutModel is the account model the stand-in lists.
const signoutModel = "deepseek-flash"

// openResponse is one open Messages response of the stand-in.
type openResponse struct {
	mu     sync.Mutex
	deltas int
	closed chan struct{}
	once   sync.Once
}

// addDelta counts one written text delta.
func (o *openResponse) addDelta() {
	o.mu.Lock()
	o.deltas++
	o.mu.Unlock()
}

// deltaCount reads the written text delta count.
func (o *openResponse) deltaCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.deltas
}

// markClosed settles the response exactly once.
func (o *openResponse) markClosed() { o.once.Do(func() { close(o.closed) }) }

// signoutUpstream is the loopback DeepSeek stand-in: the account listing, the
// logout call, and Messages responses that stream until closed.
type signoutUpstream struct {
	server *httptest.Server
	mu     sync.Mutex
	opens  []*openResponse
}

// startSignoutUpstream starts the stand-in.
func startSignoutUpstream(t *testing.T) *signoutUpstream {
	t.Helper()
	upstream := &signoutUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/models":
			w.Header().Set("content-type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"`+signoutModel+`","name":"DeepSeek-V4.1-Flash",`+
				`"context_window":1048576,"max_output_tokens":100000,"input_modalities":["text"],`+
				`"output_modalities":["text"],"api_capabilities":{"anthropic_messages":{}}}]}`)
		case request.URL.Path == "/auth-api/v0/users/logout":
			w.Header().Set("content-type", "application/json")
			_, _ = io.WriteString(w, `{"code":0,"data":{"biz_code":0,"biz_data":null}}`)
		case request.URL.Path == "/anthropic/v1/messages":
			upstream.streamMessages(w, request)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "{}")
		}
	}))
	t.Cleanup(func() {
		upstream.server.CloseClientConnections()
		upstream.server.Close()
	})
	return upstream
}

// streamMessages opens one Messages response and writes a text delta every
// 10 ms until the client closes it.
func (u *signoutUpstream) streamMessages(w http.ResponseWriter, request *http.Request) {
	open := &openResponse{closed: make(chan struct{})}
	u.mu.Lock()
	u.opens = append(u.opens, open)
	u.mu.Unlock()
	w.Header().Set("content-type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	write := func(frame string) {
		if _, err := io.WriteString(w, frame); err != nil {
			return
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	write("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"" +
		signoutModel + "\",\"usage\":{\"input_tokens\":3,\"output_tokens\":0}}}\n\n")
	write("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-request.Context().Done():
			open.markClosed()
			return
		case <-ticker.C:
			write("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"x\"}}\n\n")
			open.addDelta()
		}
	}
}

// origin is the stand-in's origin.
func (u *signoutUpstream) origin() string { return u.server.URL }

// first is the first Messages response of the stand-in.
func (u *signoutUpstream) first() *openResponse {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.opens) == 0 {
		return nil
	}
	return u.opens[0]
}

// streaming waits until the first response streamed count more deltas.
func (u *signoutUpstream) streaming(t *testing.T, count int) *openResponse {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		open := u.first()
		if open != nil && open.deltaCount() >= count {
			return open
		}
		if time.Now().After(deadline) {
			if open == nil {
				t.Fatalf("no Messages response started")
			}
			t.Fatalf("deltas = %d (want %d)", open.deltaCount(), count)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// bootAccountSignout boots the profile through the Loader with a signed-in
// account whose inference origin is the stand-in.
func bootAccountSignout(t *testing.T, origin string) (*composition, func() error) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(homepaths.DshHomeEnv, home)
	t.Setenv("DEEPSEEK_BASE_URL", "")
	t.Setenv("DEEPSEEK_API_KEY", "")
	rows := []any{
		compositionRow("llm", llm.PackageName, nil),
		compositionRow("session", session.PackageName, nil),
		compositionRow("session-projection", sessionprojection.PackageName, nil),
		compositionRow("system-prompt", systemprompt.PackageName, nil),
		compositionRow("tools", tools.PackageName, nil),
		compositionRow("tool-registry-native", toolregistrynative.PackageName, nil),
		compositionRow("agents", coreagent.PackageName, nil),
		compositionRow("agent-loop", agentloop.PackageName, map[string]any{"agents": []any{}}),
		compositionRow("credentials", credentialslocal.PackageName, map[string]any{
			"path": filepath.Join(home, ".credentials.yaml"), "watch": false,
		}),
		compositionRow("authorization", authorization.PackageName, nil),
		compositionRow("deepseek-account", deepseekaccount.PackageName, map[string]any{
			"platformOrigin": origin, "inferenceOrigin": origin,
			"allowLoopbackHttp": true, "logoutRetryDelayMs": float64(1),
		}),
		compositionRow("deepseek-auth", deepseekauth.PackageName, nil),
		compositionRow("llm-deepseek-account", llmdeepseekaccount.PackageName, map[string]any{
			"baseURL": origin + "/anthropic",
		}),
	}
	profile := bootRows(t, home, rows, true, true)
	// The signed-in state is the platform grant, exactly as a completed sign-in
	// leaves it.
	provider, _ := cordis.Get(profile.root, credentials.Key)
	if provider == nil {
		t.Fatal("the composed profile has no credentials service")
	}
	if _, err := provider.ModifyRecord(deepseekaccount.GrantKey(), func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: "grant", Payload: map[string]any{
			"version": float64(1), "issuer": origin, "token": "test-platform-grant",
		}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	// disableRoute switches the account route off through the profile patch,
	// as the plugin switch does.
	disableRoute := func() error {
		if err := os.WriteFile(profile.patch, []byte("- id: llm-deepseek-account\n  disabled: true\n"), 0o644); err != nil {
			return err
		}
		return reconcileProfile(profile)
	}
	return profile, disableRoute
}

// reconcileProfile runs one HMR profile reconciliation.
func reconcileProfile(profile *composition) error {
	service, _ := cordis.Get(profile.root, hmr.Key)
	if service == nil {
		return fmt.Errorf("the composed profile has no hmr service")
	}
	_, err := hmr.RunExclusiveValue(service, func() (hmr.ProfileReconciliation, error) {
		return service.ReconcileProfile(nil)
	})
	return err
}

// TestAccountSignoutEndsAStreamingTurnWhileTheRouteMovesOff is DSH's
// "ends a streaming account turn at sign-out with the signed-out cause while
// its route is <route>": the turn keeps streaming while the route row is
// disabled and reconciled, and the sign-out — not the route removal — ends it.
func TestAccountSignoutEndsAStreamingTurnWhileTheRouteMovesOff(t *testing.T) {
	for _, disable := range []bool{false, true} {
		t.Run("route="+map[bool]string{false: "mounted", true: "disabled"}[disable], func(t *testing.T) {
			upstream := startSignoutUpstream(t)
			profile, disableRoute := bootAccountSignout(t, upstream.origin())
			loop, _ := cordis.Get(profile.root, agentloop.Key)
			if loop == nil {
				t.Fatal("the composed profile has no agent loop")
			}
			agent, err := loop.Create(session.SessionID("signout-"+strconv.FormatBool(disable)),
				&coreagent.AgentOptions{Provider: llmdeepseekaccount.Provider, Model: signoutModel}, nil)
			if err != nil {
				t.Fatal(err)
			}
			followup(t, agent, "hello")
			upstream.streaming(t, 2)
			if disable {
				// Disabling returns while the turn runs, and neither stops the
				// turn nor closes its response.
				if err := disableRoute(); err != nil {
					t.Fatal(err)
				}
				if listed(profile.runtime, llmdeepseekaccount.Provider) {
					t.Fatal("the disabled route row is still listed")
				}
				upstream.streaming(t, 4)
				if agent.Status() != coreagent.StatusRunning {
					t.Fatalf("status after the route left = %s", agent.Status())
				}
			}
			response := upstream.streaming(t, 0)
			account, _ := cordis.Get(profile.root, deepseekaccount.Key)
			if account == nil {
				t.Fatal("the composed profile has no account service")
			}
			if _, err := account.SignOut(deepseekaccount.AccountClientMetadata{
				Version: "1.2.3", Locale: "en", TimezoneOffsetSeconds: 28_800,
			}); err != nil {
				t.Fatal(err)
			}
			whenIdle(t, agent)
			select {
			case <-response.closed:
			case <-time.After(10 * time.Second):
				t.Fatal("the Messages response was never closed")
			}
			reason := lastTurnEnd(t, agent)
			want := session.AgentCancelCause{Kind: "hook", Reason: deepseekaccount.EventSignedOut}
			if reason.Kind != session.TurnEndAborted || reason.Reason == nil || *reason.Reason != want {
				t.Fatalf("%+v", reason)
			}
		})
	}
}

// TestAccountSignoutEndsAModelRequestOutsideATurn pins the second half of the
// spec: an account model request that is not part of an Agent turn ends as a
// sign-in failure.
func TestAccountSignoutEndsAModelRequestOutsideATurn(t *testing.T) {
	upstream := startSignoutUpstream(t)
	profile, _ := bootAccountSignout(t, upstream.origin())
	chunks := make(chan llm.StreamChunk, 256)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for chunk, err := range profile.runtime.Stream(&llm.GenerateOptions{
			Provider: llmdeepseekaccount.Provider, Model: signoutModel,
			Messages: []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")},
				llm.MessageSource{Kind: llm.SourceUser})},
		}) {
			if err != nil {
				return
			}
			chunks <- chunk
		}
	}()
	response := upstream.streaming(t, 2)
	account, _ := cordis.Get(profile.root, deepseekaccount.Key)
	if account == nil {
		t.Fatal("the composed profile has no account service")
	}
	if _, err := account.SignOut(deepseekaccount.AccountClientMetadata{
		Version: "1.2.3", Locale: "en", TimezoneOffsetSeconds: 28_800,
	}); err != nil {
		t.Fatal(err)
	}
	waitDone(t, &wg)
	close(chunks)
	select {
	case <-response.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the Messages response was never closed")
	}
	var finish *llm.FinishReason
	for chunk := range chunks {
		if chunk.Reason != nil {
			finish = chunk.Reason
		}
	}
	if finish == nil || finish.Kind != llm.FinishError || finish.Failure == nil ||
		finish.Failure.Code != "ACCOUNT_SIGN_IN_REQUIRED" {
		t.Fatalf("finish = %+v", finish)
	}
	if want := "The DeepSeek account signed out before this request finished. Sign in to DeepSeek to use the account provider."; finish.Failure.Message != want {
		t.Fatalf("failure message = %q", finish.Failure.Message)
	}
}

// listed reports whether the route is in the composed catalog.
func listed(runtime *llm.LlmRuntime, provider string) bool {
	for _, row := range runtime.ListProviders() {
		if row.ID == provider {
			return true
		}
	}
	return false
}

// waitDone waits for one goroutine with a bounded timeout.
func waitDone(t *testing.T, group *sync.WaitGroup) {
	t.Helper()
	done := make(chan struct{})
	go func() { group.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the request never settled")
	}
}

// Port of the integration cases of DSH
// packages/web/tool-web/tests/integration.spec.ts and tests/spill.spec.ts that
// run over loopback HTTP: the real fetch backend (`dsh-web-fetch-http`) through
// the real seam and registry, the tool-call timeout policy's cooperative
// deadline, and the spill stack retaining a large formatted result. No request
// leaves 127.0.0.1.

package toolweb

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	timeoutpolicy "github.com/zeokeel/zeokeel/packages/guard/timeout-policy"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	spilllocal "github.com/zeokeel/zeokeel/packages/spill/spill-local"
	spillpolicy "github.com/zeokeel/zeokeel/packages/spill/spill-policy"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	web "github.com/zeokeel/zeokeel/packages/web/web"
	webdeepseekapi "github.com/zeokeel/zeokeel/packages/web/web-deepseek-api"
	webfetchhttp "github.com/zeokeel/zeokeel/packages/web/web-fetch-http"
)

// integrationHost mounts the real services this row runs over.
type integrationHost struct {
	t       *testing.T
	root    cordis.Context
	service *tools.ToolsService
	agents  *agent.AgentRegistry
	rows    []*cordis.Fiber
}

// mountIntegrationHost mounts the host services plus the fetch backend.
func mountIntegrationHost(t *testing.T, fetchConfig map[string]any, extra ...func(cordis.Context)) *integrationHost {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	host := &integrationHost{t: t, root: root}
	for _, plugin := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{sessionprojection.Plugin{}, nil},
		{session.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"personaPrefix": ""}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{&agent.Plugin{}, nil},
		{&web.Plugin{}, map[string]any{"fetchProvider": webfetchhttp.LocalFetchProviderID}},
		{&webfetchhttp.Plugin{}, fetchConfig},
	} {
		host.rows = append(host.rows, mustPlugin(t, root, plugin.plugin, plugin.config))
	}
	for _, extra := range extra {
		extra(root)
	}
	service, _ := cordis.Get(root, tools.Key)
	agents, _ := cordis.Get(root, agent.Key)
	host.service, host.agents = service, agents
	return host
}

// agentOnRoute registers an announced Agent on one route.
func (h *integrationHost) agentOnRoute(id, route string) *agenttest.Stub {
	h.t.Helper()
	sessions, _ := cordis.Get(h.root, session.Key)
	created, err := sessions.Create(h.root, session.SessionID(id), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	holder := mustPlugin(h.t, h.root, &noopPlugin{}, nil)
	holderContext, _ := holder.Context()
	stub := agenttest.WithSession(holderContext, created)
	stub.SetModel(stubModel{selection: &agent.ModelSelection{Provider: route, Model: "test"}})
	if _, err := created.Append(session.EventRequestContext, session.RequestContext{Provider: route, Model: "test"}, nil); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.agents.Register(h.root, stub); err != nil {
		h.t.Fatal(err)
	}
	dispatchAgentCreated(h.t, h.root, stub, agent.SourceStartup)
	return stub
}

// call executes one tool for an Agent through the real registry.
func (h *integrationHost) call(subject agent.Agent, name string, args any) tools.ToolExecutionResult {
	h.t.Helper()
	encoded := mustMarshal(h.t, args)
	result, err := h.service.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: "call-1", Name: name, Arguments: string(encoded)}},
		Signal: context.Background(),
		Agent:  subject,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return result.Results[0].Result
}

// loopback starts one loopback HTTP server with a programmable handler.
func loopback(t *testing.T, handler func(http.ResponseWriter, *http.Request)) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	return server.URL
}

// TestFetchesHTMLThroughTheRealBackend is DSH "fetches an html page and renders
// it to markdown".
func TestFetchesHTMLThroughTheRealBackend(t *testing.T) {
	base := loopback(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<h1>Hello</h1><p>World</p>"))
	})
	host := mountIntegrationHost(t, map[string]any{})
	host.rows = append(host.rows, mustPlugin(t, host.root, &Plugin{}, nil))
	subject := host.agentOnRoute("integration", "test")
	result := host.call(subject, "web_fetch", map[string]any{"url": base})
	if result.IsError {
		t.Fatalf("call failed: %s", contentText(result))
	}
	text := contentText(result)
	if !strings.Contains(text, "Fetched "+base) || !strings.Contains(text, "# Hello") || !strings.Contains(text, "World") {
		t.Fatalf("content = %q", text)
	}
}

// TestReports404AsAResult is DSH "reports a 404 as a result, not an error".
func TestReports404AsAResult(t *testing.T) {
	base := loopback(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("missing"))
	})
	host := mountIntegrationHost(t, map[string]any{})
	host.rows = append(host.rows, mustPlugin(t, host.root, &Plugin{}, nil))
	subject := host.agentOnRoute("integration", "test")
	result := host.call(subject, "web_fetch", map[string]any{"url": base})
	if result.IsError || !strings.Contains(contentText(result), "HTTP 404") {
		t.Fatalf("result = %+v / %q", result.Error, contentText(result))
	}
}

// TestSurfacesInvalidURLAndBlockedRedirect is DSH "surfaces WEB_INVALID_URL as a
// structured tool error" and "surfaces a blocked cross-origin redirect".
func TestSurfacesInvalidURLAndBlockedRedirect(t *testing.T) {
	base := loopback(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://example.com/")
		w.WriteHeader(http.StatusFound)
	})
	host := mountIntegrationHost(t, map[string]any{})
	host.rows = append(host.rows, mustPlugin(t, host.root, &Plugin{}, nil))
	subject := host.agentOnRoute("integration", "test")
	invalid := host.call(subject, "web_fetch", map[string]any{"url": "ftp://example.com"})
	if !invalid.IsError || invalid.Error.Info.Code != "WEB_INVALID_URL" {
		t.Fatalf("invalid url result = %+v", invalid)
	}
	redirect := host.call(subject, "web_fetch", map[string]any{"url": base})
	if !redirect.IsError || redirect.Error.Info.Code != "WEB_REDIRECT_BLOCKED" {
		t.Fatalf("redirect result = %+v", redirect)
	}
}

// TestToolCallDeadlineWinsOverASlowFetch is DSH "returns a structured
// TOOL_TIMEOUT (not the provider WEB_FETCH_TIMEOUT) when the tool-call budget
// wins".
func TestToolCallDeadlineWinsOverASlowFetch(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	base := loopback(t, func(_ http.ResponseWriter, _ *http.Request) {
		<-release
	})
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	host := mountIntegrationHost(t, map[string]any{"timeoutMs": 30_000}, func(root cordis.Context) {
		mustPlugin(t, root, &timeoutpolicy.Plugin{}, nil)
	})
	host.rows = append(host.rows, mustPlugin(t, host.root, &Plugin{}, map[string]any{"fetchTimeoutMs": 50.0}))
	subject := host.agentOnRoute("integration", "test")
	result := host.call(subject, "web_fetch", map[string]any{"url": base})
	if !result.IsError || result.Error.Info.Code != "TOOL_TIMEOUT" {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(contentText(result), "timed out after 50ms") {
		t.Fatalf("content = %q", contentText(result))
	}
}

// TestSpillsALargeFormattedResult is DSH's spill showcase: a large formatted
// fetch result is retained by the policy with no tool-specific spill code, and
// the model-facing text changes only by the deliberate spill notice.
func TestSpillsALargeFormattedResult(t *testing.T) {
	body := strings.Repeat("X", 4000)
	base := loopback(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(body))
	})
	spillRoot := filepath.Join(t.TempDir(), "spill")
	if err := os.MkdirAll(spillRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	host := mountIntegrationHost(t, map[string]any{"maxBodyChars": 500_000.0}, func(root cordis.Context) {
		mustPlugin(t, root, &spilllocal.Plugin{}, map[string]any{"root": spillRoot})
		mustPlugin(t, root, &spillpolicy.Plugin{}, map[string]any{"maxInlineTokens": 250.0})
	})
	host.rows = append(host.rows, mustPlugin(t, host.root, &Plugin{}, nil))
	subject := host.agentOnRoute("web-sess", "test")
	result := host.call(subject, "web_fetch", map[string]any{"url": base})
	if result.IsError {
		t.Fatalf("call failed: %s", contentText(result))
	}
	text := contentText(result)
	if len(text) >= len(body) {
		t.Fatalf("the model-facing text was not bounded: %d bytes", len(text))
	}
	if !strings.Contains(text, "Fetched "+base) {
		t.Fatalf("the head of the formatted result is missing: %q", text)
	}
	if !strings.Contains(text, "Full formatted result stored at:") || !strings.Contains(text, "Use read with offset/limit, or grep this path") {
		t.Fatalf("no spill notice: %q", text)
	}
	marker := "stored at: "
	start := strings.Index(text, marker)
	if start == -1 {
		t.Fatal("no spill locator")
	}
	rest := text[start+len(marker):]
	end := strings.Index(rest, ". Use read")
	if end == -1 {
		t.Fatal("no spill locator terminator")
	}
	saved, err := os.ReadFile(strings.TrimSpace(rest[:end]))
	if err != nil {
		t.Fatalf("spill file: %v", err)
	}
	if !strings.Contains(string(saved), "(HTTP 200)") || !strings.Contains(string(saved), body) {
		t.Fatalf("the spill file does not hold the full formatted result (%d bytes)", len(saved))
	}
	if len(saved) <= len(text) {
		t.Fatalf("the spill file (%d) is not larger than the preview (%d)", len(saved), len(text))
	}
}

// store is an in-memory credential provider for the search-chain test.
type store struct {
	credentials.CredentialProvider
	values map[string]string
}

// Resolve implements credentials.CredentialProvider.
func (s *store) Resolve(ref credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	if value, ok := s.values[string(ref)]; ok {
		return &credentials.ResolvedCredential{Value: value}, nil
	}
	return nil, nil
}

// Describe implements credentials.CredentialProvider.
func (s *store) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	return credentials.CredentialInfo{Configured: s.values[string(ref)] != ""}, nil
}

// TestSearchesThroughTheRealSearchAPIProvider is DSH "runs web_search
// end-to-end and formats the provider result": the real DeepSeek Search API
// provider with only its network boundary pointed at loopback.
func TestSearchesThroughTheRealSearchAPIProvider(t *testing.T) {
	type captured struct {
		endpoint, authorization string
		body                    map[string]any
	}
	seen := make(chan captured, 1)
	base := loopback(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		select {
		case seen <- captured{endpoint: r.URL.Path, authorization: r.Header.Get("authorization"), body: decoded}:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"url":"https://result.test","title":"Result","snippet":"a snippet","date":null}]}`))
	})
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceProcess, Values: map[string]string{"DEEPSEEK_API_KEY": "search-key"}},
	})
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(&store{values: map[string]string{"DEEPSEEK_API_KEY": "search-key"}})); err != nil {
		t.Fatal(err)
	}
	host := &integrationHost{t: t, root: root}
	for _, plugin := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{sessionprojection.Plugin{}, nil},
		{session.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"personaPrefix": ""}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{&agent.Plugin{}, nil},
		{&web.Plugin{}, map[string]any{"searchProvider": webdeepseekapi.DeepSeekSearchAPIProviderID}},
		{deepseekauth.Plugin{}, nil},
		{&webdeepseekapi.Plugin{}, map[string]any{"searchBaseURL": base, "sendOriginalQuestion": false}},
		{&Plugin{}, nil},
	} {
		host.rows = append(host.rows, mustPlugin(t, root, plugin.plugin, plugin.config))
	}
	service, _ := cordis.Get(root, tools.Key)
	agents, _ := cordis.Get(root, agent.Key)
	host.service, host.agents = service, agents
	subject := host.agentOnRoute("tool-web-integration", "test")
	result := host.call(subject, "web_search", map[string]any{"queries": []string{"deepseek-official"}})
	if result.IsError {
		t.Fatalf("call failed: %s", contentText(result))
	}
	if !strings.Contains(contentText(result), "[Result](https://result.test)") {
		t.Fatalf("content = %q", contentText(result))
	}
	select {
	case request := <-seen:
		if request.endpoint != "/search" {
			t.Fatalf("endpoint = %q", request.endpoint)
		}
		if request.authorization != "Bearer search-key" {
			t.Fatalf("authorization = %q", request.authorization)
		}
		if request.body["query"] != "deepseek-official" {
			t.Fatalf("body = %v", request.body)
		}
	default:
		t.Fatal("the search endpoint was not called")
	}
}

// End-to-end test (Go-only): the `llm` Remote methods through the real
// gateway composition (webserver + credentials-local + client-connection +
// authentication-token + api-gateway), driven over HTTP with the launch
// token cookie.

package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
	authenticationtoken "github.com/zeokeel/zeokeel/packages/host/authentication-token"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

func TestE2ERemotesThroughGateway(t *testing.T) {
	home := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{credentialslocal.Plugin{}, map[string]any{"path": filepath.Join(home, ".credentials.yaml"), "watch": false}},
		{connection.Plugin{}, nil},
		{authenticationtoken.Plugin{}, nil},
		{gateway.Plugin{}, nil},
		{Plugin{}, nil},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	runtime, found := cordis.Get[*LlmRuntime](root, Key)
	if !found {
		t.Fatal("llm service is not live")
	}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, &fakeAdapter{}); err != nil {
		t.Fatal(err)
	}
	declared := true
	if _, err := runtime.RegisterConfigurableProviders(root, []LlmConfigurableProvider{{
		Provider: "mock", DisplayName: "Mock", SettingsNs: "llm-mock", SettingsPath: []string{"providers", "mock"}, Declared: &declared,
	}}); err != nil {
		t.Fatal(err)
	}
	window := int64(8192)
	if _, err := runtime.RegisterModelDiscovery(root, "llm-mock", func(_ context.Context, request LlmModelDiscoveryRequest) ([]LlmDiscoveredModel, error) {
		if request.APIKey != "sk-test" {
			return nil, errors.New("401 unauthorized")
		}
		return []LlmDiscoveredModel{{ID: "m1", ContextWindow: &window, InputModalities: []ModelModality{}}}, nil
	}); err != nil {
		t.Fatal(err)
	}

	info, err := webserver.Launch(root)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(info.LoginURL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	setCookie := response.Header.Get("Set-Cookie")
	if response.StatusCode != 303 || !strings.HasPrefix(setCookie, "dsh-auth-") {
		t.Fatalf("login: %d %v", response.StatusCode, response.Header)
	}
	cookie := strings.SplitN(setCookie, ";", 2)[0]
	call := func(method, args string) string {
		t.Helper()
		body := `{"type":"client-request","rpcId":"rpc-e2e","method":"` + method + `","payload":{"args":` + args + `}}`
		request, _ := http.NewRequest(http.MethodPost, strings.TrimSuffix(info.BaseURL, "/")+"/api/"+method, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Cookie", cookie)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		if response.StatusCode != 200 {
			t.Fatalf("%s: %d %s", method, response.StatusCode, data)
		}
		return string(data)
	}
	ok := func(value string) string {
		return `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true,"value":` + value + `}}`
	}

	if got := call("llm/listProviders", `{}`); got != ok(`[{"id":"mock","name":"mock"}]`) {
		t.Fatalf("listProviders: %s", got)
	}
	if got := call("llm/listConfigurableProviders", `{}`); got != ok(`[{"provider":"mock","displayName":"Mock","settingsNs":"llm-mock","settingsPath":["providers","mock"],"declared":true}]`) {
		t.Fatalf("listConfigurableProviders: %s", got)
	}
	if got := call("llm/discoverModels", `{"settingsNs":"llm-mock","request":{"baseURL":"https://api.example","apiKey":"sk-test"}}`); got != ok(`[{"id":"m1","contextWindow":8192,"inputModalities":[]}]`) {
		t.Fatalf("discoverModels: %s", got)
	}
	rejected := call("llm/discoverModels", `{"settingsNs":"llm-mock","request":{"baseURL":"https://api.example","apiKey":"bad"}}`)
	if rejected != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"llm/model-discovery-rejected","message":"401 unauthorized","details":{"baseURL":"https://api.example","settingsNs":"llm-mock"}}}}` {
		t.Fatalf("rejected: %s", rejected)
	}
}

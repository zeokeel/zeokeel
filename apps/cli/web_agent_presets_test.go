// Go-only end-to-end test: the web profile's `agentPresets/list` on an empty
// home matches the DSH reference trace.

package cli

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/registry"
)

func TestWebProfileAgentPresetListMatchesTrace(t *testing.T) {
	for _, row := range []string{"@deepseek-ai/dsh-agent-preset-registry", "@deepseek-ai/dsh-agent-preset"} {
		if _, ok := registry.Lookup(row); !ok {
			t.Skipf("%s is not linked into this build", row)
		}
	}
	home := t.TempDir()
	var stderr strings.Builder
	session, err := StartWeb(WebOptions{
		Args: []string{"--port", "0", "--no-open"}, Home: home, Stderr: &stderr,
		LookupEnv: func(name string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = session.Dispose() })
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	if resp, _ := get(t, client, session.Info.LoginURL); resp.StatusCode != 200 {
		t.Fatalf("login %d", resp.StatusCode)
	}
	const endpoint = "agentPresets/list"
	request := `{"type":"client-request","rpcId":"rpc-e2e","method":"` + endpoint + `","payload":{"args":{}}}`
	resp, err := client.Post(strings.TrimSuffix(session.Info.BaseURL, "/")+"/api/"+endpoint, "application/json", strings.NewReader(request))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	want := `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true,"value":` + traceValue(t, "/api/"+endpoint) + `}}`
	if resp.StatusCode != 200 || string(body) != want {
		t.Fatalf("%d %s\nwant %s\n%s", resp.StatusCode, body, want, stderr.String())
	}
}

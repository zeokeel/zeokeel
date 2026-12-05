// Go-only end-to-end test: the web profile's `permissionPresets/catalog` on
// an empty home matches the DSH reference trace.

package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/registry"
)

func TestWebProfilePermissionCatalogMatchesTrace(t *testing.T) {
	// The row needs a confining `shell` (bash-sandbox); both are linked in
	// plugins.go together.
	for _, row := range []string{"@deepseek-ai/dsh-permission-presets", "@deepseek-ai/dsh-bash-sandbox"} {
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
	const endpoint = "permissionPresets/catalog"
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

// traceValue is the value of the first response to path in the DSH
// reference trace (an empty home), verbatim (the line is compact).
func traceValue(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile("../../testdata/dsh/boot-empty-home.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, `"path":"`+path+`"`) {
			continue
		}
		var record struct {
			ResBody struct {
				Result struct {
					Value json.RawMessage `json:"value"`
				} `json:"result"`
			} `json:"resBody"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		return string(record.ResBody.Result.Value)
	}
	t.Fatalf("no %s in the trace", path)
	return ""
}

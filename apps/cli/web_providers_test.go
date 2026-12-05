// Go-only end-to-end test: the web profile's `web/listProviders` on an empty
// home matches the DSH reference trace.

package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"testing"
)

func TestWebProfileListProvidersMatchesTrace(t *testing.T) {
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
	request := `{"type":"client-request","rpcId":"rpc-e2e","method":"web/listProviders","payload":{"args":{}}}`
	resp, err := client.Post(strings.TrimSuffix(session.Info.BaseURL, "/")+"/api/web/listProviders", "application/json", strings.NewReader(request))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	want := `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true,"value":` + traceListProviders(t) + `}}`
	if resp.StatusCode != 200 || string(body) != want {
		t.Fatalf("%d %s\nwant %s", resp.StatusCode, body, want)
	}
}

// traceListProviders is the value of the first web/listProviders response in
// the DSH reference trace (an empty home), verbatim (the line is compact).
func traceListProviders(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../testdata/dsh/boot-empty-home.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, `"/api/web/listProviders"`) {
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
	t.Fatal("no web/listProviders in the trace")
	return ""
}

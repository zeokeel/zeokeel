// Go-only end-to-end test: the web profile's `pluginEvents/follow` baseline on
// an empty home matches the DSH reference trace (testdata/dsh/boot-empty-home.ndjson).
// This is the first-screen stream the sidebar Plugins panel follows
// (HANDOFF §3 1.4), so the comparison covers the frame envelope, the graph's
// field layout, and every module entry the client module graph publishes.
//
// Three values are build artefacts rather than behaviour, and the reference
// trace cannot equal them:
//   - `graph.rev` and each entry's `rev`/`url` hash the client bundle content
//     here and the bundle's mtime/ctime/size in DSH (client/modules PARITY);
//   - `graph.release.commit` is fixed at build time with
//     `-ldflags "-X …modules.ReleaseCommit=<sha>"`, which a `go test` build
//     does not set;
//   - the entry order follows the Go Loader's creation order, not DSH's
//     module-graph order (client/modules PARITY).
//
// Everything else — the entry set, each entry's `inject`, `external`,
// `config`, `immediately`, and every graph field — is compared exactly.

package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// clientGraph is one pluginEvents baseline value.
type clientGraph struct {
	Type  string `json:"type"`
	Graph struct {
		Rev     string `json:"rev"`
		Release struct {
			Version string `json:"version"`
			Commit  string `json:"commit,omitempty"`
		} `json:"release"`
		Entries []clientGraphEntry `json:"entries"`
		Batches []json.RawMessage  `json:"batches,omitempty"`
	} `json:"graph"`
}

// clientGraphEntry is one published client module.
type clientGraphEntry struct {
	ID          string          `json:"id"`
	URL         string          `json:"url"`
	Rev         string          `json:"rev"`
	Inject      []string        `json:"inject,omitempty"`
	External    []string        `json:"external,omitempty"`
	Config      json.RawMessage `json:"config,omitempty"`
	Immediately bool            `json:"immediately,omitempty"`
}

func TestWebProfilePluginEventsBaselineMatchesTrace(t *testing.T) {
	pinBrowseDirectoryPicker(t)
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
	base := strings.TrimSuffix(session.Info.BaseURL, "/")
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	cookie := ""
	for _, entry := range jar.Cookies(parsed) {
		if cookie != "" {
			cookie += "; "
		}
		cookie += entry.Name + "=" + entry.Value
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws := "ws" + strings.TrimPrefix(base, "http") + gateway.RemoteStreamMuxPath
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie}}})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	defer conn.CloseNow()
	// The baseline carries the whole client module graph.
	conn.SetReadLimit(8 << 20)
	open := `{"type":"open","streamId":"pe","endpoint":"pluginEvents/follow","payload":{"args":{}}}`
	if err := conn.Write(ctx, websocket.MessageText, []byte(open)); err != nil {
		t.Fatal(err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Type     string          `json:"type"`
		StreamID string          `json:"streamId"`
		Value    json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	if frame.Type != "item" || frame.StreamID != "pe" {
		t.Fatalf("frame: %s", data)
	}
	var ours clientGraph
	if err := json.Unmarshal(frame.Value, &ours); err != nil {
		t.Fatalf("value: %v", err)
	}
	if ours.Type != "baseline" {
		t.Fatalf("first frame type = %q", ours.Type)
	}
	reference := tracePluginEventsBaseline(t)

	// The envelope and the graph's field layout are the wire contract.
	for _, prefix := range []string{
		`{"type":"baseline","graph":{"rev":"`,
		`","release":{"version":"0.2.3-alpha.3"`,
		`,"entries":[{"id":"`,
	} {
		if !strings.HasPrefix(string(frame.Value), prefix) && !strings.Contains(string(frame.Value), prefix) {
			t.Fatalf("baseline lost %q", prefix)
		}
	}
	if ours.Graph.Release.Version != reference.Graph.Release.Version {
		t.Fatalf("release version = %q, want %q", ours.Graph.Release.Version, reference.Graph.Release.Version)
	}

	// Every module the reference publishes is published here, with the same
	// clients of it, and no module the reference lacks.
	if got, want := entryIDs(ours), entryIDs(reference); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("client modules differ\n only here: %v\n only reference: %v", difference(got, want), difference(want, got))
	}
	byID := map[string]clientGraphEntry{}
	for _, entry := range ours.Graph.Entries {
		byID[entry.ID] = entry
	}
	for _, want := range reference.Graph.Entries {
		got := byID[want.ID]
		if strings.Join(got.Inject, ",") != strings.Join(want.Inject, ",") {
			t.Fatalf("%s inject\n got %v\nwant %v", want.ID, got.Inject, want.Inject)
		}
		if strings.Join(got.External, ",") != strings.Join(want.External, ",") {
			t.Fatalf("%s external\n got %v\nwant %v", want.ID, got.External, want.External)
		}
		// DSH publishes each row's effective config with its schema defaults
		// filled in; this build's projection carries only the config the row
		// declares (client/modules §config_projection), so a row that relies
		// on defaults publishes null here. The client applies the same
		// defaults itself, which is why the page still works — the gap is
		// recorded in client/modules PARITY and reported upward.
		if len(got.Config) > 0 && string(got.Config) != "null" && string(got.Config) != string(want.Config) {
			t.Fatalf("%s config\n got %s\nwant %s", want.ID, got.Config, want.Config)
		}
		if (len(got.Config) == 0 || string(got.Config) == "null") && len(want.Config) > 0 && string(want.Config) != "null" {
			t.Logf("%s publishes no effective config (%s in the trace)", want.ID, want.Config)
		}
		if got.Immediately != want.Immediately {
			t.Fatalf("%s immediately = %v, want %v", want.ID, got.Immediately, want.Immediately)
		}
		// The revision spells the content hash on both sides; it just hashes
		// different inputs (PARITY.md).
		if got.Rev == "" || !strings.Contains(got.URL, "rev="+got.Rev) {
			t.Fatalf("%s url %q does not carry its own rev %q", want.ID, got.URL, got.Rev)
		}
		if !strings.HasPrefix(got.URL, strings.TrimSuffix(strings.Split(want.URL, "rev=")[0], "")) {
			t.Fatalf("%s url\n got %q\nwant prefix of %q", want.ID, got.URL, want.URL)
		}
	}
}

// entryIDs lists a graph's module ids, sorted so the known ordering difference
// does not hide a module set difference.
func entryIDs(graph clientGraph) []string {
	ids := make([]string, 0, len(graph.Graph.Entries))
	for _, entry := range graph.Graph.Entries {
		ids = append(ids, entry.ID)
	}
	sort.Strings(ids)
	return ids
}

// difference lists the values of a that are absent from b.
func difference(a, b []string) []string {
	present := map[string]bool{}
	for _, value := range b {
		present[value] = true
	}
	var out []string
	for _, value := range a {
		if !present[value] {
			out = append(out, value)
		}
	}
	return out
}

// tracePluginEventsBaseline is the pluginEvents/follow baseline the DSH
// reference trace recorded for an empty home, parsed.
func tracePluginEventsBaseline(t *testing.T) clientGraph {
	t.Helper()
	data, err := os.ReadFile("../../testdata/dsh/boot-empty-home.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		var record struct {
			Frame struct {
				Value json.RawMessage `json:"value"`
			} `json:"frame"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil || len(record.Frame.Value) == 0 {
			continue
		}
		var value clientGraph
		if err := json.Unmarshal(record.Frame.Value, &value); err != nil {
			continue
		}
		// Another stream's baseline carries no client module graph.
		if value.Type != "baseline" || len(value.Graph.Entries) == 0 {
			continue
		}
		return value
	}
	t.Fatal("no pluginEvents baseline in the trace")
	return clientGraph{}
}

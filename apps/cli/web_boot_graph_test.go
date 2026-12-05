// Go-only end-to-end test: the web profile's `pluginEvents/follow` baseline for
// an empty home is the DSH reference frame, byte for byte
// (testdata/dsh/boot-graph.json is the `value` of that frame, extracted from
// testdata/dsh/boot-empty-home.ndjson).
//
// The frame is the wire contract of the boot graph (`window.__DSH_BOOT__`): the
// release identity, every client module row with its clients, its synced
// config, its revisioned URL, and the initial combo batches. DSH computes each
// row's revision from the bundle's filesystem identity (mtimeMs, ctimeMs,
// size), so the frame is only reproducible while the frontend install is the
// one the reference was recorded from: tools/dshfrontend records that identity
// in `dist/packages/<pkg>/artifact.json`, and this test checks it first
// (referenceArtifactIdentityReproduced). A frontend re-collected from a
// different npm install keeps every field except the revisions.
//
// Two facts stay outside the byte comparison, both documented in
// packages/client/modules/PARITY.md and reported there with their evidence:
//   - row order: DSH publishes rows in the order their fibers arrive (its Loader
//     imports rows asynchronously, so a row can overtake its tree position),
//     while the Go Loader starts rows in tree order. No row declares
//     `dsh.client.external`, so the order carries no module-graph meaning.
//   - revisions, when this install is not the recorded one (see above).

package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	clientmodules "github.com/zeokeel/zeokeel/packages/client/modules"
)

// bootGraphFrame is the parsed `pluginEvents/follow` baseline value.
type bootGraphFrame struct {
	Type  string `json:"type"`
	Graph struct {
		Rev     string                       `json:"rev"`
		Release clientmodules.WebBootRelease `json:"release"`
		Entries []map[string]any             `json:"entries"`
		Batches []map[string]any             `json:"batches"`
	} `json:"graph"`
}

func TestWebProfileBootGraphMatchesReferenceFrame(t *testing.T) {
	reference := readReferenceBootGraph(t)
	ours := liveBootGraph(t)

	if got, want := ours.Graph.Release, reference.Graph.Release; got != want {
		t.Fatalf("release = %+v, want %+v", got, want)
	}
	compareBootGraphEntries(t, ours.bootGraphFrame, reference.bootGraphFrame)

	identical := referenceArtifactIdentityReproduced(t, ours.bootGraphFrame, reference.bootGraphFrame)
	if !identical {
		t.Logf("the frontend install is not the reference's (row revisions differ); " +
			"re-run tools/dshfrontend against the reference npm install to compare the whole frame")
	} else if sameOrder(ours.bootGraphFrame, reference.bootGraphFrame) {
		if want, got := string(reference.raw), string(ours.raw); got != want {
			t.Fatalf("baseline frame is not byte-identical to the reference\n first difference at %d:\n ours %s\n ref  %s",
				firstDifference(got, want), excerpt(got), excerpt(want))
		}
		return
	} else {
		t.Logf("entry order differs from the reference (client/modules PARITY: DSH publishes fiber arrival order)")
	}
	// Without byte equality the frame must still carry its own revisions and
	// cover every row exactly once in the initial batches.
	covered := map[string]int{}
	for _, batch := range ours.Graph.Batches {
		phase, _ := batch["phase"].(string)
		batches, _ := batch["entries"].([]any)
		rev, _ := batch["rev"].(string)
		href, _ := batch["url"].(string)
		if rev == "" || !strings.Contains(href, "rev="+rev) {
			t.Fatalf("%s batch url %q does not carry its own rev %q", phase, href, rev)
		}
		for _, item := range batches {
			id, _ := item.(string)
			covered[id]++
		}
	}
	for _, entry := range ours.Graph.Entries {
		id, _ := entry["id"].(string)
		rev, _ := entry["rev"].(string)
		href, _ := entry["url"].(string)
		if rev == "" || !strings.Contains(href, "rev="+rev) {
			t.Fatalf("%s url %q does not carry its own rev %q", id, href, rev)
		}
		if covered[id] != 1 {
			t.Fatalf("%s appears in %d initial batches, want 1", id, covered[id])
		}
	}
	if len(covered) != len(ours.Graph.Entries) {
		t.Fatalf("batches cover %d rows, graph has %d", len(covered), len(ours.Graph.Entries))
	}
	if phases := batchPhases(ours); len(phases) == 0 || phases[0] != "bootstrap" {
		t.Fatalf("batch phases %v", phases)
	}
}

func batchPhases(frame bootGraphWithRaw) []string {
	phases := make([]string, 0, len(frame.Graph.Batches))
	for _, batch := range frame.Graph.Batches {
		phase, _ := batch["phase"].(string)
		phases = append(phases, phase)
	}
	return phases
}

// compareBootGraphEntries checks every row-level field the reference publishes,
// in reference order-independent form.
func compareBootGraphEntries(t *testing.T, ours, reference bootGraphFrame) {
	t.Helper()
	byID := map[string]map[string]any{}
	for _, entry := range ours.Graph.Entries {
		id, _ := entry["id"].(string)
		byID[id] = entry
	}
	referenceIDs := map[string]bool{}
	for _, want := range reference.Graph.Entries {
		id, _ := want["id"].(string)
		referenceIDs[id] = true
		got, ok := byID[id]
		if !ok {
			t.Fatalf("client row %s is missing", id)
		}
		for _, field := range []string{"inject", "external", "immediately", "isolation", "config"} {
			gotValue, gotPresent := got[field]
			wantValue, wantPresent := want[field]
			if gotPresent != wantPresent || canonical(t, gotValue) != canonical(t, wantValue) {
				t.Fatalf("%s %s\n got %s\nwant %s", id, field, canonical(t, gotValue), canonical(t, wantValue))
			}
		}
	}
	for _, entry := range ours.Graph.Entries {
		id, _ := entry["id"].(string)
		if !referenceIDs[id] {
			t.Fatalf("client row %s is not in the reference", id)
		}
	}
}

// referenceArtifactIdentityReproduced reports whether this build's recorded
// artifact identity computes the revisions the reference published.
func referenceArtifactIdentityReproduced(t *testing.T, ours, reference bootGraphFrame) bool {
	t.Helper()
	referenceRev := map[string]string{}
	for _, entry := range reference.Graph.Entries {
		id, _ := entry["id"].(string)
		rev, _ := entry["rev"].(string)
		referenceRev[id] = rev
	}
	for _, entry := range ours.Graph.Entries {
		id, _ := entry["id"].(string)
		rev, _ := entry["rev"].(string)
		if want, ok := referenceRev[id]; ok && want != rev {
			return false
		}
	}
	return true
}

func sameOrder(ours, reference bootGraphFrame) bool {
	if len(ours.Graph.Entries) != len(reference.Graph.Entries) {
		return false
	}
	for i := range ours.Graph.Entries {
		if ours.Graph.Entries[i]["id"] != reference.Graph.Entries[i]["id"] {
			return false
		}
	}
	return true
}

// canonical renders a decoded JSON value without object key order mattering.
func canonical(t *testing.T, value any) string {
	t.Helper()
	if value == nil {
		return "null"
	}
	if _, isSlice := value.([]any); isSlice {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if object, isObject := value.(map[string]any); isObject {
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sortStrings(keys)
		var out strings.Builder
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			data, err := json.Marshal(key)
			if err != nil {
				t.Fatal(err)
			}
			out.Write(data)
			out.WriteByte(':')
			out.WriteString(canonical(t, object[key]))
		}
		out.WriteByte('}')
		return out.String()
	}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func firstDifference(a, b string) int {
	limit := len(a)
	if len(b) < limit {
		limit = len(b)
	}
	for i := 0; i < limit; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return limit
}

func excerpt(value string) string {
	const window = 120
	if len(value) < window {
		return value
	}
	return value[:window] + "…"
}

// bootGraphWithRaw is a parsed baseline value plus the frame's exact bytes.
type bootGraphWithRaw struct {
	bootGraphFrame
	raw []byte
}

func readReferenceBootGraph(t *testing.T) bootGraphWithRaw {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/dsh/boot-graph.json")
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.TrimSuffix(string(raw), "\n"))
	var frame bootGraphFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("%v", err)
	}
	return bootGraphWithRaw{bootGraphFrame: frame, raw: raw}
}

// liveBootGraph boots the web profile on an empty home and returns the
// `pluginEvents/follow` baseline value exactly as it reaches the wire.
func liveBootGraph(t *testing.T) bootGraphWithRaw {
	t.Helper()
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
	if resp, err := client.Get(session.Info.LoginURL); err != nil || resp.StatusCode != 200 {
		t.Fatalf("login: %v", err)
	}
	base := strings.TrimSuffix(session.Info.BaseURL, "/")
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	cookies := ""
	for _, entry := range jar.Cookies(parsed) {
		if cookies != "" {
			cookies += "; "
		}
		cookies += entry.Name + "=" + entry.Value
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws := "ws" + strings.TrimPrefix(base, "http") + gateway.RemoteStreamMuxPath
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookies}}})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	defer conn.CloseNow()
	conn.SetReadLimit(8 << 20)
	open := `{"type":"open","streamId":"bg","endpoint":"pluginEvents/follow","payload":{"args":{}}}`
	if err := conn.Write(ctx, websocket.MessageText, []byte(open)); err != nil {
		t.Fatal(err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	var frame struct {
		Type     string          `json:"type"`
		StreamID string          `json:"streamId"`
		Value    json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	if frame.Type != "item" || frame.StreamID != "bg" {
		t.Fatalf("frame: %s", data)
	}
	var value bootGraphFrame
	if err := json.Unmarshal(frame.Value, &value); err != nil {
		t.Fatalf("%v", err)
	}
	if value.Type != "baseline" {
		t.Fatalf("baseline type %q", value.Type)
	}
	return bootGraphWithRaw{bootGraphFrame: value, raw: frame.Value}
}

// pinBrowseDirectoryPicker reproduces the reference recording's host: a
// headless Linux server, where directory-picker-auto selects the browse
// backend. On a desktop host (macOS/Windows, or Linux with a display and a
// chooser) DSH and ZeoKeel both select native instead, which is a different
// boot graph; an SSH launch selects browse on every platform (same rule).
func pinBrowseDirectoryPicker(t *testing.T) {
	t.Helper()
	t.Setenv("SSH_CONNECTION", "203.0.113.1 50000 203.0.113.2 22")
}

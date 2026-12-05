// The bundle's patch is data here, so the test pins it against the published
// package patch (when the npm packages are installed), and mounts the rows
// through the Loader the way the profile composer inserts them: every row
// resolves, activates, and the readAloud Remote namespace reads a stored reply
// aloud through the DeepSeek provider (an httptest double of the API).

package readaloudbundle

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/core/session"
	_ "github.com/zeokeel/zeokeel/packages/experimental/client-ui-read-aloud"
	_ "github.com/zeokeel/zeokeel/packages/experimental/read-aloud"
	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
	_ "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech-deepseek"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// publishedPatch locates the installed npm patch for this bundle.
func publishedPatch(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-read-aloud-bundle", "cordis.patch.yml")
	if _, err := os.Stat(root); err != nil {
		t.Skipf("published DSH packages are not installed at %s", root)
	}
	return root
}

func TestRowsMatchThePublishedPatch(t *testing.T) {
	text, err := os.ReadFile(publishedPatch(t))
	if err != nil {
		t.Fatal(err)
	}
	matches := regexp.MustCompile(`(?m)-\s*id:\s*'?([A-Za-z0-9_@./-]+)'?\s*\n\s*name:\s*'([^']+)'((?:\n\s+config:(?:\n\s{8,}\S.*)+)?)`).
		FindAllStringSubmatch(string(text), -1)
	if len(matches) != len(Rows) {
		t.Fatalf("published patch has %d rows, Go table has %d", len(matches), len(Rows))
	}
	for index, match := range matches {
		row := Rows[index]
		if row.ID != match[1] || row.Name != match[2] {
			t.Fatalf("row %d = %+v, published %s/%s", index, row, match[1], match[2])
		}
		config := map[string]any{}
		for _, line := range regexp.MustCompile(`(?m)^\s{8,}(\w+):\s*(\S+)\s*$`).FindAllStringSubmatch(match[3], -1) {
			config[line[1]] = line[2]
		}
		if len(config) == 0 {
			config = nil
		}
		if !reflect.DeepEqual(row.Config, config) {
			t.Fatalf("row %s config %v, published %v", row.ID, row.Config, config)
		}
	}
}

func TestRowsHaveUniqueIDsAndNames(t *testing.T) {
	seen := map[string]bool{}
	for _, row := range Rows {
		if row.ID == "" || row.Name == "" || seen[row.ID] || seen[row.Name] {
			t.Fatalf("incomplete or duplicate row: %+v", row)
		}
		seen[row.ID], seen[row.Name] = true, true
	}
}

// signedIn is a signed-in DeepSeek account stand-in.
type signedIn struct{}

func (signedIn) ResolveRequestCredential(string) (*deepseekaccount.AccountRequestCredential, error) {
	return &deepseekaccount.AccountRequestCredential{
		Headers: map[string]string{"x-dsh-auth-token": "account-token"}, Revoked: context.Background(), Reject: func() {},
	}, nil
}

// hostServices provides what the bundle's rows inject beyond the gateway
// transport: a signed-in account routed to the TTS double, and a stored
// Session log holding one reply.
type hostServices struct {
	baseURL string
	events  []session.SessionEvent
}

func (hostServices) Name() string { return "read-aloud-bundle-host" }

func (h hostServices) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName), deepseekauth.AccountCredentials(signedIn{})); err != nil {
		return err
	}
	_, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(&storedLog{events: h.events}))
	return err
}

type connectAccount struct{ baseURL string }

func (connectAccount) Name() string     { return "read-aloud-bundle-account-route" }
func (connectAccount) Inject() []string { return []string{deepseekauth.ServiceName} }
func (c connectAccount) Activate(ctx cordis.Context, _ cordis.Value) error {
	auth, err := cordis.Require(ctx, deepseekauth.Key)
	if err != nil {
		return err
	}
	_, err = auth.Connect(ctx, deepseekauth.KindAccount, "deepseek-account", func() (deepseekauth.DeepSeekAuthConnection, error) {
		return deepseekauth.DeepSeekAuthConnection{BaseURL: c.baseURL}, nil
	})
	return err
}

type storedLog struct {
	sessionpersistence.SessionPersistence
	events []session.SessionEvent
}

func (s *storedLog) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	if id != "stored" {
		return nil, nil
	}
	count := len(s.events)
	return &sessionpersistence.SessionPersistenceSnapshot{EventCount: &count}, nil
}

func (s *storedLog) Open(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	return &logHandle{events: s.events}, nil
}

type logHandle struct {
	sessionpersistence.SessionHandle
	events []session.SessionEvent
}

func (l *logHandle) Read(_ context.Context, offset, length int) (sessionpersistence.SessionHandleReadResult, error) {
	from, to := min(offset, len(l.events)), min(offset+length, len(l.events))
	return sessionpersistence.SessionHandleReadResult{Events: l.events[from:to]}, nil
}

func (l *logHandle) Close() error { return nil }

func assistantReply(t *testing.T, seq int, id, text string) session.SessionEvent {
	t.Helper()
	value, err := sf.ParseJSON([]byte(`{"turn":0,"step":0,"stream":[],"message":{"id":"` + id + `","role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	return session.SessionEvent{Type: session.EventAssistantMessage, Seq: session.SessionSeq(seq), Data: value}
}

type ttsRequest struct {
	path   string
	header http.Header
	body   map[string]any
}

func TestTheBundleRowsMountAndReadAReplyAloud(t *testing.T) {
	var mu sync.Mutex
	requests := []ttsRequest{}
	pcm := make([]byte, 3*9600) // 0.6 s at 24 kHz: three 200 ms frames of 9600 bytes.
	for index := range pcm {
		pcm[index] = byte(index % 253)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		recorded := ttsRequest{path: r.URL.Path, header: r.Header.Clone()}
		_ = json.Unmarshal(data, &recorded.body)
		mu.Lock()
		requests = append(requests, recorded)
		mu.Unlock()
		w.Header().Set("content-type", "audio/pcm")
		w.WriteHeader(200)
		_, _ = w.Write(pcm[:1001])
		w.(http.Flusher).Flush()
		_, _ = w.Write(pcm[1001:])
	}))
	t.Cleanup(server.Close)

	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: hostServices{events: []session.SessionEvent{assistantReply(t, 0, "m1", "你好，世界。")}}},
		gatewaytest.Step{Plugin: deepseekauth.Plugin{}},
		gatewaytest.Step{Plugin: connectAccount{baseURL: server.URL}},
		gatewaytest.Step{Plugin: session.Plugin{}},
	)
	l, _, err := loader.Start(h.Root, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range Rows {
		options := loader.EntryOptions{"id": row.ID, "name": row.Name}
		if row.Config != nil {
			options["config"] = row.Config
		}
		if _, err := l.Create(options, "", -1); err != nil {
			t.Fatalf("%s: %v", row.ID, err)
		}
	}
	h.Root.WhenIdle()
	for _, row := range Rows {
		entry, ok := l.Store(row.ID)
		if !ok || !entry.Active() {
			t.Fatalf("row %s did not activate: %v", row.ID, entry.ActivationError())
		}
	}
	tts, _ := cordis.Get(h.Root, texttospeech.Key)
	deadline := time.Now().Add(5 * time.Second)
	for {
		snapshot := tts.Snapshot()
		if len(snapshot.Providers) == 1 && snapshot.Providers[0].Availability.Phase == texttospeech.PhaseReady {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("provider not ready: %+v", snapshot)
		}
		time.Sleep(time.Millisecond)
	}

	mux := h.Dial(t)
	mux.Open("f", "readAloud/follow", `{}`)
	if got, want := mux.Read(), `{"type":"item","streamId":"f","value":{"state":"ready","synthesis":{"voices":["stella","tide"],"voice":"stella","sampleRate":24000}}}`; got != want {
		t.Fatalf("follow %s, want %s", got, want)
	}
	status, body := h.Call(t, "readAloud/plan", `{"target":{"sessionId":"stored","messageId":"m1"}}`)
	if want := gatewaytest.Value(`{"seq":0,"segments":[{"start":0,"end":6}],"dispatchBelowMs":15000,"sampleRate":24000,"voice":"stella"}`); status != 200 || body != want {
		t.Fatalf("plan %d %s", status, body)
	}
	mux.Open("s", "readAloud/synthesize", `{"request":{"seq":0,"voice":"tide","sessionId":"stored","messageId":"m1","start":0,"end":6}}`)
	var audio []byte
	frames := 0
	for {
		text := mux.Read()
		var frame struct {
			Type  string `json:"type"`
			Value struct {
				PCM string `json:"pcm"`
			} `json:"value"`
		}
		if err := json.Unmarshal([]byte(text), &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type == "end" {
			break
		}
		if frame.Type != "item" {
			t.Fatalf("frame %s", text)
		}
		chunk, _ := base64.StdEncoding.DecodeString(frame.Value.PCM)
		if len(chunk) != 9600 {
			t.Fatalf("frame of %d bytes", len(chunk))
		}
		frames++
		audio = append(audio, chunk...)
	}
	if frames != 3 || string(audio) != string(pcm) {
		t.Fatalf("%d frames, %d bytes", frames, len(audio))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("%d TTS requests", len(requests))
	}
	sent := requests[0]
	if sent.path != "/v1/tools/tts" || sent.header.Get("x-dsh-auth-token") != "account-token" || !strings.HasPrefix(sent.header.Get("content-type"), "application/json") {
		t.Fatalf("%s %v", sent.path, sent.header)
	}
	if want := map[string]any{"text": "你好，世界。", "voice_id": "tide", "format": "pcm", "filter_markdown": false}; !reflect.DeepEqual(sent.body, want) {
		t.Fatal(sent.body)
	}
}

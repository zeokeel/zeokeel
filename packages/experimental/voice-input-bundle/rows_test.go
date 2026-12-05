// The bundle's patch is data here, so the test pins it against the published
// package patch (when the npm packages are installed), and mounts the rows
// through the Loader the way the profile composer inserts them: every row
// resolves, activates, and the `speech` Remote namespace transcribes a
// recording through the composition's automatic provider choice (an httptest
// double of the DeepSeek ASR API).

package voiceinputbundle

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	_ "github.com/zeokeel/zeokeel/packages/experimental/api-speech-to-text"
	_ "github.com/zeokeel/zeokeel/packages/experimental/client-ui-voice-input"
	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	_ "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text-deepseek"
	_ "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text-sensevoice"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// publishedPatch locates the installed npm patch for this bundle.
func publishedPatch(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-experimental-voice-input-bundle", "cordis.patch.yml")
	if _, err := os.Stat(root); err != nil {
		t.Skipf("published DSH packages are not installed at %s", root)
	}
	return root
}

// normalized renders a config value for comparison: `!!js` scalars become the
// expression text, as the shipped YAML spells them, and an ordered
// session-format object (the shape the include layer keeps a YAML/JSON mapping
// in, D12) renders as the plain object with the same members. This row's config
// is keyed by field name, not by a tool or preset table, so member order does
// not decide it; the members and their values still must match exactly, and the
// declaration order itself is pinned by the include/loader ordered-config tests.
func normalized(value any) any {
	switch x := value.(type) {
	case loader.JsExpr:
		return "!!js " + x.Expr
	case *loader.JsExpr:
		if x == nil {
			return nil
		}
		return "!!js " + x.Expr
	case *sf.Object:
		if x == nil {
			return nil
		}
		out := map[string]any{}
		x.Range(func(key string, item sf.Value) bool {
			out[key] = normalized(item)
			return true
		})
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = normalized(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for index, item := range x {
			out[index] = normalized(item)
		}
		return out
	}
	return value
}

func TestRowsMatchThePublishedPatch(t *testing.T) {
	patches, err := appboot.LoadOverlayPatches("zeokeel", publishedPatch(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(patches) != 1 {
		t.Fatalf("published patch has %d entries, want 1", len(patches))
	}
	insert, ok := loader.AsSlice(patches[0].AsMap()["insert"])
	if !ok {
		t.Fatalf("published patch has no insert list: %v", patches[0])
	}
	if len(insert) != len(Rows) {
		t.Fatalf("published patch has %d rows, Go table has %d", len(insert), len(Rows))
	}
	for index, item := range insert {
		published, ok := loader.AsMap(item)
		if !ok {
			t.Fatalf("published row %d is not a mapping: %v", index, item)
		}
		row := Rows[index]
		if id, _ := published["id"].(string); id != row.ID {
			t.Fatalf("row %d id %q, Go %q", index, id, row.ID)
		}
		if name, _ := published["name"].(string); name != row.Name {
			t.Fatalf("row %s name %q, Go %q", row.ID, name, row.Name)
		}
		if got, want := normalized(published["config"]), normalized(anyConfig(row.Config)); !reflect.DeepEqual(got, want) {
			t.Fatalf("row %s config %v, published %v", row.ID, want, got)
		}
	}
}

// anyConfig keeps a nil config nil rather than a nil-typed map, so the
// comparison above sees "no config" on both sides.
func anyConfig(config map[string]any) any {
	if config == nil {
		return nil
	}
	return config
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

var accountKey = cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName)

// hostServices provides what the bundle's rows inject beyond the gateway
// transport: the DeepSeek account service the cloud recognizer authorizes
// through.
type hostServices struct{}

func (hostServices) Name() string { return "voice-input-bundle-host" }

func (hostServices) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(accountKey, deepseekauth.AccountCredentials(signedIn{}))
	return err
}

type connectAccount struct{ baseURL string }

func (connectAccount) Name() string     { return "voice-input-bundle-account-route" }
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

// resultValue unwraps a unary success envelope to its `result.value`.
func resultValue(t *testing.T, body string) []byte {
	t.Helper()
	var envelope struct {
		Type   string `json:"type"`
		Result struct {
			OK    bool            `json:"ok"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	if envelope.Type != "server-response" || !envelope.Result.OK {
		t.Fatalf("not a success envelope: %s", body)
	}
	return envelope.Result.Value
}

// recording is a canonical 16 kHz mono PCM16 WAV recording of seconds.
func recording(seconds int) []byte {
	data := make([]byte, seconds*32000)
	for index := range data {
		data[index] = byte(index % 251)
	}
	out := make([]byte, 44+len(data))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:], 16)
	binary.LittleEndian.PutUint16(out[20:], 1)
	binary.LittleEndian.PutUint16(out[22:], 1)
	binary.LittleEndian.PutUint32(out[24:], 16000)
	binary.LittleEndian.PutUint32(out[28:], 32000)
	binary.LittleEndian.PutUint16(out[32:], 2)
	binary.LittleEndian.PutUint16(out[34:], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:], uint32(len(data)))
	copy(out[44:], data)
	return out
}

type asrRequest struct {
	path        string
	header      http.Header
	contentType string
	filename    string
	fileType    string
	file        []byte
}

func TestTheBundleRowsMountAndTranscribeThroughTheSpeechRemote(t *testing.T) {
	var mu sync.Mutex
	requests := []asrRequest{}
	audio := recording(2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorded := asrRequest{path: r.URL.Path, header: r.Header.Clone(), contentType: r.Header.Get("content-type")}
		if media, parameters, err := mime.ParseMediaType(recorded.contentType); err == nil && media == "multipart/form-data" {
			reader := multipart.NewReader(r.Body, parameters["boundary"])
			for {
				part, err := reader.NextPart()
				if err != nil {
					break
				}
				if part.FormName() != "file" {
					continue
				}
				recorded.filename, recorded.fileType = part.FileName(), part.Header.Get("content-type")
				recorded.file, _ = io.ReadAll(part)
			}
		}
		mu.Lock()
		requests = append(requests, recorded)
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"text":"你好","duration_ms":2000}`))
	}))
	t.Cleanup(server.Close)

	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: hostServices{}},
		gatewaytest.Step{Plugin: deepseekauth.Plugin{}},
		gatewaytest.Step{Plugin: connectAccount{baseURL: server.URL}},
		gatewaytest.Step{Plugin: subprocesslocal.Plugin{}},
	)
	// The bundle's `dataRoot: !!js dshHomePath('speech-to-text', 'sensevoice')`
	// resolves against the boot home, as app-boot provides it.
	if err := appboot.ProvideHomePaths(h.Root, h.Home); err != nil {
		t.Fatal(err)
	}
	l, _, err := loader.Start(h.Root, loader.Options{BaseDir: h.Home})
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

	// The `!!js` scalar resolves through the provided home-path service.
	sensevoice, ok := l.Store("speech-to-text-sensevoice")
	if !ok {
		t.Fatal("speech-to-text-sensevoice row missing")
	}
	config, _ := sensevoice.ActiveConfig().(map[string]any)
	if want := filepath.Join(h.Home, "speech-to-text", "sensevoice"); config["dataRoot"] != want {
		t.Fatalf("dataRoot %v, want %s", config["dataRoot"], want)
	}

	speech, ok := cordis.Get(h.Root, speechtotext.Key)
	if !ok {
		t.Fatal("speechToText not live")
	}
	// The cloud provider inspects its credentials and the local one inspects
	// its (empty) cache on activation; both settle before the catalog is read.
	deadline := time.Now().Add(10 * time.Second)
	for {
		ready, inspected := false, false
		for _, provider := range speech.Snapshot().Providers {
			switch provider.ID {
			case "deepseek-asr":
				ready = provider.Preparation.Phase == speechtotext.PhaseReady
			case "sensevoice-local":
				inspected = provider.Preparation.Phase == speechtotext.PhaseUnprepared
			}
		}
		if ready && inspected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("providers did not settle: %+v", speech.Snapshot())
		}
		time.Sleep(time.Millisecond)
	}

	// A provider may start a re-probe between the settle loop above and this
	// call, so read the catalog until every phase is the settled one.
	var body string
	catalogDeadline := time.Now().Add(10 * time.Second)
	for {
		status, readBody := h.Call(t, "speech/catalog", `{}`)
		if status != 200 {
			t.Fatalf("catalog %d %s", status, readBody)
		}
		if !strings.Contains(readBody, `"phase":"checking"`) {
			body = readBody
			break
		}
		if time.Now().After(catalogDeadline) {
			t.Fatalf("catalog kept reporting a probe in flight: %s", readBody)
		}
		time.Sleep(time.Millisecond)
	}
	var catalog struct {
		MaxAudioBytes      float64 `json:"maxAudioBytes"`
		MaxDurationSeconds float64 `json:"maxDurationSeconds"`
		Providers          []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Location    string `json:"location"`
			Preparation struct {
				Phase string `json:"phase"`
			} `json:"preparation"`
		} `json:"providers"`
		Selection struct {
			Mode       string `json:"mode"`
			ProviderID string `json:"providerId"`
			Language   string `json:"language"`
		} `json:"selection"`
	}
	if err := json.Unmarshal(resultValue(t, body), &catalog); err != nil {
		t.Fatalf("catalog %s: %v", body, err)
	}
	if catalog.MaxAudioBytes != 4*1024*1024 || catalog.MaxDurationSeconds != 120 {
		t.Fatalf("limits %v/%v", catalog.MaxAudioBytes, catalog.MaxDurationSeconds)
	}
	phases := map[string]string{}
	for _, provider := range catalog.Providers {
		phases[provider.ID] = provider.Preparation.Phase
	}
	if len(catalog.Providers) != 2 || phases["deepseek-asr"] != "ready" || phases["sensevoice-local"] != "unprepared" {
		t.Fatalf("providers %+v", catalog.Providers)
	}
	// The `preparation` union serializes only the variant's own fields.
	if !strings.Contains(body, `"preparation":{"phase":"ready"}`) {
		t.Fatalf("ready variant carries extra fields: %s", body)
	}
	if !strings.Contains(body, `"preparation":{"phase":"unprepared","steps":[`) {
		t.Fatalf("unprepared variant lost its steps: %s", body)
	}
	if catalog.Selection.Mode != "auto" || catalog.Selection.ProviderID != "deepseek-asr" || catalog.Selection.Language != "auto" {
		t.Fatalf("selection %+v", catalog.Selection)
	}

	// A `zh` hint no cloud provider lists reaches it as `auto`, and the
	// automatic choice sends the recording to the account-authorized endpoint.
	transcribeStatus, body := h.Call(t, "speech/transcribe",
		`{"request":{"audioBase64":"`+base64.StdEncoding.EncodeToString(audio)+`","language":"zh"}}`)
	if transcribeStatus != 200 {
		t.Fatalf("transcribe %d %s", transcribeStatus, body)
	}
	var transcript struct {
		Text          string  `json:"text"`
		AudioSeconds  float64 `json:"audioSeconds"`
		InferenceSecs float64 `json:"inferenceSeconds"`
	}
	if err := json.Unmarshal(resultValue(t, body), &transcript); err != nil {
		t.Fatalf("transcript %s: %v", body, err)
	}
	if transcript.Text != "你好" || transcript.AudioSeconds != 2 || transcript.InferenceSecs < 0 {
		t.Fatalf("transcript %+v", transcript)
	}

	mux := h.Dial(t)
	mux.Open("f", "speech/follow", `{}`)
	if frame := mux.Read(); !strings.Contains(frame, `"providerId":"deepseek-asr"`) || !strings.Contains(frame, `"maxAudioBytes":4194304`) {
		t.Fatalf("follow frame %s", frame)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("%d ASR requests", len(requests))
	}
	sent := requests[0]
	if sent.path != "/v1/tools/asr" || sent.header.Get("x-dsh-auth-token") != "account-token" || sent.header.Get("authorization") != "" {
		t.Fatalf("sent %+v", sent)
	}
	if sent.filename != "recording.wav" || sent.fileType != "audio/wav" || !bytes.Equal(sent.file, audio) {
		t.Fatalf("file %q %q (%d bytes)", sent.filename, sent.fileType, len(sent.file))
	}
}

// Port of DSH packages/experimental/deepseek-chat-import/tests/composition.host.spec.ts.
//
// The bundle's plugin row composes with real persistence and Workspace
// services through the Loader. The row comes from the bundle's
// `cordis.patch.yml` (testdata copy, verbatim), layered over the base config
// the way the profile composer mounts it; a config patch carries DSH's test
// limits. Connection is the real Host connection service (DSH: a route
// registry stand-in); attachments is a stand-in, as in DSH.
//
// Deviation: DSH's "registry broken" step spies `workspaceRegistry.get` to
// throw on its second call. Go's WorkspaceRegistry.Get cannot fail, so the
// step is driven through the same route with an Import that fails outside
// the archive (TestCompositionLogsAFailureOutsideTheArchive) and checks the
// Host log line and the body error.

package deepseekchatimport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// stubAttachments is DSH's `context.provide('attachments', { saveImage })`.
type stubAttachments struct {
	attachment.AttachmentStore
	save func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error)
}

func (s stubAttachments) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return s.save(input)
}

// logCapture records error-level log records.
type logCapture struct {
	mu      sync.Mutex
	records []cordis.LogRecord
}

func (c *logCapture) Export(record cordis.LogRecord) {
	c.mu.Lock()
	c.records = append(c.records, record)
	c.mu.Unlock()
}

func (c *logCapture) messages() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []string{}
	for _, record := range c.records {
		out = append(out, record.Message)
	}
	return out
}

type booted struct {
	root          cordis.Context
	loader        *loader.Loader
	conn          *connection.HostConnectionService
	workspace     workspace.Workspace
	workspacePath string
	logs          *logCapture
}

func (b *booted) fetch(t *testing.T, request *http.Request) *connection.Response {
	t.Helper()
	response, err := b.conn.CreateSharedFetchHandler(connection.APIPath).Fetch(request, b.conn.BrowserPeer())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	return response
}

func (b *booted) post(t *testing.T, body []byte) *connection.Response {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+UploadPath+"?workspaceId="+string(b.workspace.ID()), bytes.NewReader(body))
	request.Header.Set("content-type", "application/octet-stream")
	return b.fetch(t, request)
}

const compositionBase = `- name: '@deepseek-ai/dsh-session'
- name: '@deepseek-ai/dsh-session-persistence-jsonl'
  config:
    root: %SESSIONS%
- name: '@deepseek-ai/dsh-storage'
- name: '@deepseek-ai/dsh-storage-json'
  config:
    root: %STORAGE%
- name: '@deepseek-ai/dsh-storage-domain'
  config:
    backend: json
- name: '@deepseek-ai/dsh-workspace'
- name: '@deepseek-ai/dsh-session-projection'
- name: '@deepseek-ai/dsh-session-projection-cache'
  config:
    writeEveryEvents: 1
    writeIntervalMs: 1000
- name: '@deepseek-ai/dsh-typert-registry'
`

// compositionModules is DSH's `context.loader.internal.import` module map.
func compositionModules() map[string]registry.Factory {
	return map[string]registry.Factory{
		session.PackageName:                 func() cordis.Plugin { return session.Plugin{} },
		sessionpersistencejsonl.PackageName: func() cordis.Plugin { return sessionpersistencejsonl.Plugin{} },
		storage.PackageName:                 func() cordis.Plugin { return storage.Plugin{} },
		storagejson.PackageName:             func() cordis.Plugin { return storagejson.Plugin{} },
		storagedomain.PackageName:           func() cordis.Plugin { return storagedomain.Plugin{} },
		workspace.PackageName:               func() cordis.Plugin { return workspace.Plugin{} },
		sessionprojection.PackageName:       func() cordis.Plugin { return sessionprojection.Plugin{} },
		sessionprojectioncache.PackageName:  func() cordis.Plugin { return &sessionprojectioncache.Plugin{} },
		typertregistry.PackageName:          func() cordis.Plugin { return typertregistry.Plugin{} },
		PackageName:                         func() cordis.Plugin { return &Plugin{} },
	}
}

func boot(t *testing.T, save func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error)) *booted {
	t.Helper()
	if save == nil {
		save = func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
			return attachment.ImageAttachmentRef{}, errors.New("unused")
		}
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspacePath := filepath.Join(dir, "project")
	if err := os.Mkdir(workspacePath, 0o755); err != nil {
		t.Fatal(err)
	}
	quote := func(value string) string { encoded, _ := json.Marshal(value); return string(encoded) }
	configPath := filepath.Join(dir, "cordis.yml")
	config := strings.NewReplacer("%SESSIONS%", quote(filepath.Join(dir, "sessions")), "%STORAGE%", quote(filepath.Join(dir, "storage"))).Replace(compositionBase)
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle, err := include.ReadPatchFile(filepath.Join("testdata", "cordis.patch.yml"))
	if err != nil {
		t.Fatal(err)
	}
	limits, err := include.ParsePatchList("limits.patch.yml", "- id: deepseek-chat-import\n  config:\n    maxSessions: 1\n    maxUploadBytes: 4096\n")
	if err != nil {
		t.Fatal(err)
	}

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	logs := &logCapture{}
	if logger, ok := root.Get(cordis.LoggerKey); ok {
		logger.Exporter(logs)
	}
	if fiber, err := root.Plugin(connection.Plugin{}, nil); err != nil || fiber.State() != cordis.Active {
		t.Fatalf("connection: %v", err)
	}
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(stubAttachments{save: save})); err != nil {
		t.Fatal(err)
	}
	modules := compositionModules()
	l, _, err := loader.Start(root, loader.Options{BaseDir: dir, Lookup: func(name string) (registry.Factory, bool) {
		factory, ok := modules[name]
		return factory, ok
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, configPath, append(bundle, limits...)); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	for _, entry := range l.Entries() {
		if entry.Disabled() || entry.IsGroup() {
			continue
		}
		if !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate: %v", entry.Name(), entry.ID(), entry.ActivationError())
		}
	}
	importer := importerEntry(l)
	if importer == nil || !importer.Active() || importer.Name() != PackageName {
		t.Fatal("the bundle row is not mounted")
	}
	registryService, _ := cordis.Get(root, workspace.Key)
	target, err := registryService.Create(workspacePath, "")
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := cordis.Get(root, connection.Key)
	return &booted{root: root, loader: l, conn: conn, workspace: target, workspacePath: workspacePath, logs: logs}
}

// importerEntry is the bundle row; the include group scopes its id.
func importerEntry(l *loader.Loader) *loader.Entry {
	for _, entry := range l.Entries() {
		if entry.ID() == "include:deepseek-chat-import" {
			return entry
		}
	}
	return nil
}

func responseLines(t *testing.T, response *connection.Response) []obj {
	t.Helper()
	var text strings.Builder
	buffer := make([]byte, 4096)
	for {
		n, err := response.Body.Read(buffer)
		text.Write(buffer[:n])
		if err != nil {
			if err.Error() != "EOF" {
				t.Fatalf("body: %v", err)
			}
			break
		}
	}
	out := []obj{}
	for _, line := range strings.Split(text.String(), "\n") {
		if line == "" {
			continue
		}
		var value obj
		if err := json.Unmarshal([]byte(line), &value); err != nil {
			t.Fatal(err)
		}
		out = append(out, value)
	}
	return out
}

func compositionChat(id string, leafAt int64) obj {
	return obj{
		"id": id, "title": "title " + id, "inserted_at": at(0),
		"messages": []obj{
			{"id": 1, "parent_id": nil, "role": "USER", "status": "FINISHED", "inserted_at": at(leafAt - 1), "fragments": []obj{{"type": "REQUEST", "content": "question " + id}}},
			{"id": 2, "parent_id": 1, "role": "ASSISTANT", "status": "FINISHED", "inserted_at": at(leafAt), "fragments": []obj{{"type": "RESPONSE", "content": "answer " + id}}},
		},
	}
}

func prependFile(file obj, entry obj) obj {
	messages := file["messages"].([]obj)
	fragments := append([]obj{{"type": "FILE", "files": []any{entry}}}, messages[0]["fragments"].([]obj)...)
	messages[0] = with(messages[0], "fragments", fragments)
	return file
}

func TestCompositionImportsAnUploadedArchiveThroughTheRegisteredRoute(t *testing.T) {
	b := boot(t, nil)
	service, ok := cordis.Get(b.root, Key)
	if !ok {
		t.Fatal("deepseekChatImport is not provided")
	}
	if limits, err := service.Limits(nil); err != nil || limits.MaxUploadBytes != 4096 {
		t.Fatalf("limits = %+v %v", limits, err)
	}
	owner, err := b.conn.CreatePeer(b.root, connection.PeerOptions{Principal: connection.OwnerPrincipal()})
	if err != nil {
		t.Fatal(err)
	}
	guest, err := b.conn.CreatePeer(b.root, connection.PeerOptions{Principal: connection.Principal{Kind: "test-guest"}})
	if err != nil {
		t.Fatal(err)
	}
	invocation := func(peer gateway.PeerScope) *gateway.Invocation {
		return &gateway.Invocation{Request: gateway.InvocationRequest{Namespace: ServiceName, Method: "limits"}, Service: ServiceName, Peer: peer, Signal: context.Background()}
	}
	if limits, err := service.Limits(invocation(owner)); err != nil || limits.MaxUploadBytes != 4096 {
		t.Fatalf("owner limits = %+v %v", limits, err)
	}
	_, err = service.Limits(invocation(guest))
	if failure := gateway.RemoteErrorOf(err); failure == nil || failure.Code != "deepseekChatImport/owner-only" || failure.Message != "only the owner may import DeepSeek chat exports" {
		t.Fatalf("guest limits error = %v", err)
	}
	// The Remote descriptor matches lib/typert.remote-client.js: service
	// deepseekChatImport, direct, no parameters, a cancellation signal.
	typert, _ := cordis.Get(b.root, typertregistry.Key)
	descriptor := typert.Local().Get("deepseekChatImport/limits")
	if descriptor == nil || descriptor.Service != ServiceName || descriptor.Namespace != ServiceName || descriptor.Method != "limits" ||
		descriptor.Mode != "" || descriptor.Scope != nil || len(descriptor.Parameters) != 0 || descriptor.Cancellation == nil {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	// The route is registered for streaming POST bodies.
	handler := b.conn.CreateSharedFetchHandler(connection.APIPath)
	target := httptest.NewRequest(http.MethodPost, UploadPath, nil).URL
	if mode := handler.RequestBodyMode(http.MethodPost, target); mode != connection.BodyStreaming {
		t.Fatalf("request body mode = %v", mode)
	}

	// An unsupported image type exercises the Host log: it stays a placeholder.
	pictured := prependFile(compositionChat("new", 2_000), obj{
		"id": "img", "file_name": "a.bmp", "file_size": 1, "token_usage": 1, "inserted_at": at(0),
		"export_path": "chat_sessions/new_files/a.bmp", "is_image": true, "width": 1, "height": 1,
	})
	answer := responseLines(t, b.post(t, zipSync(t,
		textEntry("manifest.json", `{"export_format_version":3}`),
		textEntry("chat_session_index.json", jsonText(t, []obj{
			{"id": "new", "title": "title new", "pinned": false, "inserted_at": at(0), "updated_at": at(2_000), "message_count": 2},
			{"id": "old", "title": "title old", "pinned": false, "inserted_at": at(0), "updated_at": at(1_000), "message_count": 2},
		})),
		textEntry("chat_sessions/old.json", jsonText(t, compositionChat("old", 1_000))),
		textEntry("chat_sessions/new.json", jsonText(t, pictured)),
		textEntry("chat_sessions/broken.json", "{"),
	)))
	last := answer[len(answer)-1]
	outcome, _ := last["outcome"].(obj)
	if last["type"] != "outcome" || outcome["ok"] != true {
		t.Fatalf("unexpected answer %v", answer)
	}
	expectJSON(t, answer[:len(answer)-1], `[{"type":"progress","done":0,"total":1},{"type":"progress","done":1,"total":1}]`)
	value := outcome["value"].(obj)
	if value["workspaceId"] != string(b.workspace.ID()) || value["workspacePath"] != b.workspacePath || value["conversationCount"] != 2.0 ||
		value["omittedByLimit"] != 1.0 || len(value["skipped"].([]any)) != 0 || len(value["sessionIds"].([]any)) != 1 {
		t.Fatalf("result = %v", value)
	}
	sessionID := session.SessionID(value["sessionIds"].([]any)[0].(string))
	found := false
	for _, message := range b.logs.messages() {
		if message == "deepseek-chat-import: image chat_sessions/new_files/a.bmp is not stored: not in the export" {
			found = true
		}
	}
	if !found {
		t.Fatalf("log = %q", b.logs.messages())
	}

	persistence, _ := cordis.Get(b.root, sessionpersistence.Key)
	stored, err := persistence.List(context.Background())
	if err != nil || len(stored) != 1 || stored[0].Header.ID != sessionID || stored[0].Header.Cwd != b.workspacePath || stored[0].Header.CreatedAt != testBase+1_999 {
		t.Fatalf("stored = %+v %v", stored, err)
	}
	handle, err := persistence.Open(context.Background(), sessionID, sessionpersistence.AccessRead)
	if err != nil {
		t.Fatal(err)
	}
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	_ = handle.Close()
	if err != nil {
		t.Fatal(err)
	}
	expectJSON(t, eventTypes(read.Events), `["turn/start","step/start","system/message","user/message","assistant/message","step/end","turn/end","session/title"]`)
	if !strings.Contains(eventsText(t, read.Events), "answer new") {
		t.Fatal("the stored log lacks the answer")
	}
	registryService, _ := cordis.Get(b.root, workspace.Key)
	if current, ok := registryService.Get(b.workspace.ID()); !ok || !reflect.DeepEqual(current.SessionIDs(), []session.SessionID{sessionID}) {
		t.Fatalf("workspace sessions = %v", current.SessionIDs())
	}
	expectJSON(t, responseLines(t, b.post(t, make([]byte, 4097))),
		`[{"type":"outcome","outcome":{"ok":false,"error":{"reason":"too-large","message":"the archive exceeds 4096 bytes"}}}]`)

	if err := b.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	if b.conn.CreateSharedFetchHandler(connection.APIPath).RequestBodyMode(http.MethodPost, target) == connection.BodyStreaming {
		t.Fatal("the upload route outlived the composition")
	}
}

func TestCompositionLogsAFailureOutsideTheArchive(t *testing.T) {
	b := boot(t, nil)
	broken := errors.New("registry broken")
	original := openArchive
	openArchive = func(context.Context, []byte, int64) (ExportArchive, error) { return nil, broken }
	t.Cleanup(func() { openArchive = original })
	// A failure outside the archive and the conversations is logged and ends the answer without an outcome.
	response := b.post(t, zipSync(t,
		textEntry("manifest.json", `{"export_format_version":3}`),
		textEntry("chat_session_index.json", jsonText(t, []obj{
			{"id": "new", "title": "title new", "pinned": false, "inserted_at": at(0), "updated_at": at(2_000), "message_count": 2},
		})),
		textEntry("chat_sessions/new.json", jsonText(t, compositionChat("new", 2_000))),
	))
	var body strings.Builder
	buffer := make([]byte, 4096)
	var readErr error
	for readErr == nil {
		var n int
		n, readErr = response.Body.Read(buffer)
		body.Write(buffer[:n])
	}
	if !errors.Is(readErr, broken) || body.Len() != 0 {
		t.Fatalf("body = %q, error = %v", body.String(), readErr)
	}
	b.logs.mu.Lock()
	defer b.logs.mu.Unlock()
	for _, record := range b.logs.records {
		if record.Level == cordis.LogError && record.Message == "deepseek-chat-import: import failed" && record.Fields["value"] == broken {
			return
		}
	}
	t.Fatalf("log = %+v", b.logs.records)
}

func TestCompositionCancelsARunningImportWhenThePluginUnloads(t *testing.T) {
	saving := make(chan struct{})
	release := make(chan attachment.ImageAttachmentRef)
	var once sync.Once
	b := boot(t, func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
		once.Do(func() { close(saving) })
		return <-release, nil
	})
	conversation := prependFile(compositionChat("pictured", 1_000), obj{
		"id": "img", "file_name": "a.png", "file_size": 1, "token_usage": 1, "inserted_at": at(0),
		"export_path": "chat_sessions/pictured_files/a.png", "is_image": true, "width": 1, "height": 1,
	})
	response := b.post(t, zipSync(t,
		textEntry("manifest.json", `{"export_format_version":3}`),
		textEntry("chat_session_index.json", jsonText(t, []obj{
			{"id": "pictured", "title": "pictured", "pinned": false, "inserted_at": at(0), "updated_at": at(1_000), "message_count": 2},
		})),
		textEntry("chat_sessions/pictured.json", jsonText(t, conversation)),
		entry("chat_sessions/pictured_files/a.png", []byte{1}),
	))
	<-saving
	expectJSON(t, responseLines(t, b.post(t, []byte{0})),
		`[{"type":"outcome","outcome":{"ok":false,"error":{"reason":"busy","message":"another import is running"}}}]`)
	importer := importerEntry(b.loader)
	disposed := make(chan error, 1)
	go func() { disposed <- importer.Fiber().Dispose() }()
	select {
	case <-disposed:
		t.Fatal("the plugin unloaded while the import was still writing")
	case <-time.After(20 * time.Millisecond):
	}
	name := "a.png"
	release <- attachment.ImageAttachmentRef{AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: attachment.MediaPNG, Bytes: 1, Width: 1, Height: 1, Name: &name}
	if err := <-disposed; err != nil {
		t.Fatal(err)
	}
	expectJSON(t, responseLines(t, response), `[{"type":"progress","done":0,"total":1}]`)
	target := httptest.NewRequest(http.MethodPost, UploadPath, nil).URL
	if b.conn.CreateSharedFetchHandler(connection.APIPath).RequestBodyMode(http.MethodPost, target) == connection.BodyStreaming {
		t.Fatal("the upload route outlived the plugin")
	}
	persistence, _ := cordis.Get(b.root, sessionpersistence.Key)
	if stored, err := persistence.List(context.Background()); err != nil || len(stored) != 0 {
		t.Fatalf("stored = %+v %v", stored, err)
	}
}

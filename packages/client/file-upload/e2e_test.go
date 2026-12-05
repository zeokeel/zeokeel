// End-to-end test (Go-only): webserver + credentials-local + connection +
// authentication-token + typert + gateway + attachment-local + sessions +
// session-projection + agents (stub Agents over real Sessions) + file-upload on one
// kernel root, driven over real HTTP through the real gateway.

package fileupload

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
	authenticationtoken "github.com/zeokeel/zeokeel/packages/host/authentication-token"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

type fixture struct {
	root     cordis.Context
	sessions *session.SessionStore
	agents   *coreagent.AgentRegistry
}

// live enters and announces a store-owned Session and registers a stub
// Agent over it; the returned detach disposes the Session.
func (f *fixture) live(t *testing.T, id string) (coreagent.Agent, func()) {
	t.Helper()
	s, err := f.sessions.Prepare(session.SessionID(id), nil)
	if err != nil {
		t.Fatal(err)
	}
	detach, err := f.sessions.Enter(s)
	if err == nil {
		err = f.sessions.Announce(s)
	}
	if err != nil {
		t.Fatal(err)
	}
	stub := agenttest.WithSession(f.root, s)
	if _, err := f.agents.Register(f.root, stub); err != nil {
		t.Fatal(err)
	}
	return stub, detach
}

type composition struct {
	home   string
	base   string
	cookie string
	fixture
	s1        coreagent.Agent
	disposeS1 func()
}

func compose(t *testing.T) *composition {
	t.Helper()
	home := t.TempDir()
	c := &composition{home: home}
	c.root = cordis.Root()
	t.Cleanup(func() { _ = c.root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{credentialslocal.Plugin{}, map[string]any{"path": filepath.Join(home, ".credentials.yaml"), "watch": false}},
		{connection.Plugin{}, nil},
		{authenticationtoken.Plugin{}, nil},
		{typertregistry.Plugin{}, nil},
		{gateway.Plugin{}, nil},
		{attachmentlocal.Plugin{}, map[string]any{"dshHome": home}},
		{session.Plugin{}, nil},
		{sessionprojection.Plugin{}, nil},
		{&coreagent.Plugin{}, nil},
		{&commands.Plugin{}, nil},
		{Plugin{}, nil},
	} {
		fiber, err := c.root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	c.sessions, _ = cordis.Get(c.root, session.Key)
	c.agents, _ = cordis.Get(c.root, coreagent.Key)
	c.s1, c.disposeS1 = c.live(t, "s1")
	if _, err := c.agents.Register(c.root, agenttest.New(c.root, "sub", session.OriginSubagent)); err != nil {
		t.Fatal(err)
	}
	info, err := webserver.Launch(c.root)
	if err != nil {
		t.Fatal(err)
	}
	c.base = strings.TrimSuffix(info.BaseURL, "/")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(info.LoginURL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	c.cookie = strings.SplitN(response.Header.Get("Set-Cookie"), ";", 2)[0]
	return c
}

func (c *composition) post(t *testing.T, path, contentType string, body []byte) (int, string) {
	t.Helper()
	request, _ := http.NewRequest(http.MethodPost, c.base+path, bytes.NewReader(body))
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Cookie", c.cookie)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(data)
}

func (c *composition) call(t *testing.T, args string) string {
	t.Helper()
	status, body := c.post(t, "/api/fileUploads/upload", "application/json",
		[]byte(`{"type":"client-request","rpcId":"r1","method":"fileUploads/upload","payload":{"args":`+args+`}}`))
	if status != 200 {
		t.Fatalf("status %d %s", status, body)
	}
	return body
}

func TestE2EUploadRemoteAndRawRoute(t *testing.T) {
	c := compose(t)
	service, ok := c.root.Get(Key)
	if !ok {
		t.Fatal("fileUploads missing")
	}
	agent := c.s1

	// Remote fallback through the real gateway.
	body := c.call(t, `{"agentId":"s1","request":{"data":"aGVsbG8=","name":"C:\\tmp\\a<b>.txt"}}`)
	var envelope struct {
		Result struct {
			OK    bool            `json:"ok"`
			Value FileUploadValue `json:"value"`
			Error *struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil || !envelope.Result.OK {
		t.Fatalf("upload: %s", body)
	}
	file := envelope.Result.Value.File
	sum := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if string(file.AttachmentID) != "sha256:"+sum || file.Name != "a_b_.txt" || file.Bytes != 5 {
		t.Fatalf("file %+v", file)
	}
	if !strings.Contains(body, `"file":{"attachmentId":"sha256:`+sum+`","name":"a_b_.txt","bytes":5}`) {
		t.Fatalf("wire order: %s", body)
	}
	stored, err := os.ReadFile(filepath.Join(c.home, "attachments", "v1", "files", sum[:2], sum, "a_b_.txt"))
	if err != nil || string(stored) != "hello" {
		t.Fatalf("stored %q %v", stored, err)
	}
	if staged, ok := service.Resolve(agent, envelope.Result.Value.ReceiptID); !ok || staged.Type != StagedFile {
		t.Fatal("receipt not staged")
	}

	// Refusals keep their Remote codes over the wire.
	for args, code := range map[string]string{
		`{"agentId":"sub","request":{"data":"aGVsbG8="}}`: "subagent/attachment-invalid",
		`{"agentId":"s1","request":{"data":"!!"}}`:        "session/attachment-invalid",
	} {
		envelope.Result.Error = nil
		body := c.call(t, args)
		_ = json.Unmarshal([]byte(body), &envelope)
		if envelope.Result.Error == nil || envelope.Result.Error.Code != code {
			t.Fatalf("%s: %s", args, body)
		}
	}

	// Raw streaming route.
	status, body := c.post(t, FileUploadPath+"?sessionId=s1&name=raw.bin", "application/octet-stream", []byte("raw bytes"))
	if status != 200 || !strings.HasPrefix(body, `{"ok":true,"value":{"receiptId":"`) || !strings.HasSuffix(body, `"name":"raw.bin","bytes":9}}}`) {
		t.Fatalf("raw: %d %s", status, body)
	}
	status, body = c.post(t, "/api/session/uploadFileBinary?sessionId=nope", "application/octet-stream", []byte("x"))
	if status != 200 || body != `{"ok":false,"error":{"code":"session/not-found","message":"session \"nope\" is not attached","details":{"sessionId":"nope"}}}` {
		t.Fatalf("unknown session: %d %s", status, body)
	}
	if status, body := c.post(t, "/api/session/uploadFileBinary?sessionId=s1", "text/plain", []byte("x")); status != 415 || body != "content type must be application/octet-stream" {
		t.Fatalf("415: %d %s", status, body)
	}
	if status, body := c.post(t, "/api/session/uploadFileBinary", "application/octet-stream", []byte("x")); status != 400 || body != "sessionId is required" {
		t.Fatalf("400: %d %s", status, body)
	}

	// Image staging through the raw route.
	var image bytes.Buffer
	_ = png.Encode(&image, imageOf(4, 3))
	status, body = c.post(t, "/api/session/uploadFileBinary?sessionId=s1&mediaType=image/png&name=p.png", "application/octet-stream", image.Bytes())
	if status != 200 || !strings.Contains(body, `"image":{"attachmentId":"sha256:`) || !strings.Contains(body, `"width":4,"height":3`) {
		t.Fatalf("image: %d %s", status, body)
	}
	status, body = c.post(t, "/api/session/uploadFileBinary?sessionId=s1&mediaType=image/bmp", "application/octet-stream", image.Bytes())
	if !strings.Contains(body, `"reason":"UNSUPPORTED_IMAGE_TYPE"`) {
		t.Fatalf("bmp: %d %s", status, body)
	}
}

// failingReader yields one byte, then fails; the raw route turns a non-Remote
// failure into `gateway/internal` (DSH `file-upload-http.host.spec.ts` case
// "returns business and internal storage failures and keeps an absent name
// absent").
type failingReader struct{ read bool }

func (r *failingReader) Read(p []byte) (int, error) {
	if r.read {
		return 0, errors.New("disk offline")
	}
	r.read = true
	return copy(p, "x"), nil
}

func TestRawRouteFailureBranches(t *testing.T) {
	c := compose(t)
	service, ok := c.root.Get(Key)
	if !ok {
		t.Fatal("fileUploads missing")
	}
	route := func(body io.Reader, query string) string {
		t.Helper()
		request, _ := http.NewRequest(http.MethodPost, "http://h/api/session/uploadFileBinary"+query, body)
		request.Header.Set("content-type", "application/octet-stream")
		response := HandleFileUploadHTTP(service, request)
		data, err := io.ReadAll(response.Body)
		if err != nil || response.Status != 200 {
			t.Fatalf("status %d %v", response.Status, err)
		}
		return string(data)
	}
	// Business failure: an unknown Session keeps its Remote code and details.
	if body := route(strings.NewReader("x"), "?sessionId=nope"); body !=
		`{"ok":false,"error":{"code":"session/not-found","message":"session \"nope\" is not attached","details":{"sessionId":"nope"}}}` {
		t.Fatalf("business: %s", body)
	}
	// Storage failure: the attachment store classifies a write error as a
	// Remote code, so the route reports it as a business failure. DSH's
	// fixture-level `gateway/internal` fallback therefore is unreachable
	// through this composition (PARITY deviation).
	if body := route(&failingReader{}, "?sessionId=s1"); body !=
		`{"ok":false,"error":{"code":"session/attachment-invalid","message":"Unable to persist attachment.","details":{"reason":"ATTACHMENT_WRITE_FAILED"}}}` {
		t.Fatalf("storage: %s", body)
	}
}

func imageOf(w, h int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	return img
}

func TestReceiptBindingAndRetirement(t *testing.T) {
	c := compose(t)
	service, _ := c.root.Get(Key)
	agent := c.s1
	value, err := service.Upload(context.Background(), agent, EncodedFileUploadRequest{Data: "AA=="})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.BindPrompt(agent, []FileUploadReceiptID{"unknown"}, "p"); gateway.RemoteErrorOf(err) == nil || gateway.RemoteErrorOf(err).Details["reason"] != "FILE_NOT_STAGED" {
		t.Fatalf("unknown receipt: %v", err)
	}
	binding, err := service.BindPrompt(agent, []FileUploadReceiptID{value.ReceiptID}, "p1")
	if err != nil {
		t.Fatal(err)
	}
	binding.Dispose() // rolled back: p1 no longer owns it
	service.RetirePrompt(agent, "p1")
	if _, ok := service.Resolve(agent, value.ReceiptID); !ok {
		t.Fatal("rollback should keep the receipt")
	}
	binding, _ = service.BindPrompt(agent, []FileUploadReceiptID{value.ReceiptID}, "p2")
	binding.Commit()
	binding.Dispose()
	if _, err := agent.Session().Append(session.EventUserMessage, json.RawMessage(`{"role":"user","id":"m1","content":[{"type":"text","text":"hi"}],"source":{"kind":"user","rpcId":"p2"}}`), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	if _, ok := service.Resolve(agent, value.ReceiptID); ok {
		t.Fatal("history observation should retire the receipt")
	}
	second, _ := service.Upload(context.Background(), agent, EncodedFileUploadRequest{Data: "AQ=="})
	c.disposeS1()
	if _, ok := service.Resolve(agent, second.ReceiptID); ok {
		t.Fatal("disposal should drop receipts")
	}
	// A disposed Agent cannot stage.
	ghost := agenttest.New(c.root, "s1", "")
	if _, err := service.Upload(context.Background(), ghost, EncodedFileUploadRequest{Data: "AA=="}); gateway.RemoteErrorOf(err) == nil || gateway.RemoteErrorOf(err).Code != "session/not-found" {
		t.Fatalf("ghost: %v", err)
	}
	// Cold sessions use the registered resolver.
	dispose, _ := service.RegisterAgentResolver(func(context.Context, string) (coreagent.Agent, error) { return agent, nil })
	if _, err := service.RegisterAgentResolver(func(context.Context, string) (coreagent.Agent, error) { return nil, nil }); err == nil {
		t.Fatal("second resolver")
	}
	if _, err := service.UploadStream(StreamUpload{SessionID: "cold", Data: strings.NewReader("z")}); err != nil {
		t.Fatal(err)
	}
	dispose()
	if response := HandleFileUploadHTTP(service, httptestRequest(http.MethodGet)); response.Status != 405 || response.Header.Get("allow") != "POST" {
		t.Fatalf("405: %+v", response)
	}
}

func httptestRequest(method string) *http.Request {
	request, _ := http.NewRequest(method, "http://h/api/session/uploadFileBinary", nil)
	return request
}

// DSH registers the command file receipt resolver as a ctx.effect: commands
// reject a second resolver while file-upload owns the slot.
func TestCommandFileReceiptResolverRegistered(t *testing.T) {
	c := compose(t)
	runtime, ok := cordis.Get(c.root, commands.Key)
	if !ok {
		t.Fatal("commands service missing")
	}
	if _, err := runtime.RegisterFileReceiptResolver(func(coreagent.Agent, string) (attachment.FileAttachmentRef, bool) {
		return attachment.FileAttachmentRef{}, false
	}); err == nil {
		t.Fatal("a second resolver was accepted while file-upload owns the slot")
	}
}

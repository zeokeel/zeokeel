// End-to-end test (Go-only): every `workspaceFiles` Remote method and the
// `workspaceFileScope` lookup through the real Gateway (internal/gatewaytest),
// with the real `sessions` store and test providers standing in for the
// unported `fs` and `sandboxPolicy` services and a header-only
// `sessionPersistence`.

package workspacefiles

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// testPersistence stats header-only stored Sessions.
type testPersistence struct {
	sessionpersistence.SessionPersistence
	cwds map[string]string
}

func (p testPersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	cwd, ok := p.cwds[string(id)]
	if !ok {
		return nil, nil
	}
	return &sessionpersistence.SessionPersistenceSnapshot{Header: session.SessionHeader{Version: session.SessionFormatVersion, ID: id, Cwd: cwd}}, nil
}

type seamsPlugin struct {
	fs          FileSystem
	persistence testPersistence
	live        map[string]string
}

func (seamsPlugin) Name() string { return "workspace-files-test-seams" }
func (p seamsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(fsKey, p.fs); err != nil {
		return err
	}
	if _, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(p.persistence)); err != nil {
		return err
	}
	store, err := ctx.Require(session.Key)
	if err != nil {
		return err
	}
	for id, cwd := range p.live {
		if _, err := store.Create(ctx, session.SessionID(id), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}}); err != nil {
			return err
		}
	}
	return nil
}

func composeE2E(t *testing.T) (*gatewaytest.Host, *harness) {
	t.Helper()
	h := openWorkspace(t)
	host := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &sandboxpolicy.Plugin{}, Config: map[string]any{"workspaceRoot": h.workspace}},
		gatewaytest.Step{Plugin: seamsPlugin{
			fs:          h.fs,
			live:        map[string]string{"s1": h.workspace},
			persistence: testPersistence{cwds: map[string]string{"stored": h.outside, "headless": ""}},
		}},
		gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{}},
	)
	return host, h
}

func TestE2EUnaryMethods(t *testing.T) {
	host, h := composeE2E(t)
	h.write("notes.txt", "hello\nworld\n")
	h.write("src/a.ts", "")
	stat, _ := h.fs.Stat(bg(), FsTarget{TargetKey: dshfs.FsTargetKey(filepath.Join(h.workspace, "notes.txt"))})
	abs := filepath.Join(h.workspace, "notes.txt")
	statJSON := `"absolutePath":"` + abs + `","version":"` + string(stat.Version) + `","bytes":12`

	if _, body := host.Call(t, "workspaceFiles/read", `{"workspaceFileScopeId":"s1","path":"notes.txt","range":{"limit":1}}`); body != gatewaytest.Value(`{`+statJSON+`,"offset":1,"text":"hello","lines":1,"eof":false}`) {
		t.Fatal(body)
	}
	if _, body := host.Call(t, "workspaceFiles/stat", `{"workspaceFileScopeId":"s1","path":"notes.txt"}`); body != gatewaytest.Value(`{`+statJSON+`}`) {
		t.Fatal(body)
	}
	if _, body := host.Call(t, "workspaceFiles/list", `{"workspaceFileScopeId":"s1","path":"."}`); body != gatewaytest.Value(`{"path":"","entries":[{"name":"notes.txt","type":"file","size":12},{"name":"src","type":"directory"}],"truncated":false}`) {
		t.Fatal(body)
	}
	// A stored Session resolves through its header directory.
	h.write(filepath.Join(h.outside, "o.txt"), "o")
	if _, body := host.Call(t, "workspaceFiles/list", `{"workspaceFileScopeId":"stored","path":"."}`); !strings.Contains(body, `"entries":[{"name":"o.txt","type":"file","size":1}]`) {
		t.Fatal(body)
	}
	// A header without a directory falls back to the sandbox policy root.
	if _, body := host.Call(t, "workspaceFiles/list", `{"workspaceFileScopeId":"headless","path":"src"}`); body != gatewaytest.Value(`{"path":"src","entries":[{"name":"a.ts","type":"file","size":0}],"truncated":false}`) {
		t.Fatal(body)
	}
	if _, body := host.Call(t, "workspaceFiles/read", `{"workspaceFileScopeId":"s1","path":"missing","range":{}}`); body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"workspace-file/not-found","message":"no entry at \"missing\"","details":{"path":"missing"}}}}` {
		t.Fatal(body)
	}
	if _, body := host.Call(t, "workspaceFiles/stat", `{"workspaceFileScopeId":"nobody","path":"notes.txt"}`); body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"gateway/lookup-not-found","message":"typert gateway: workspaceFiles/stat: lookup provider \"workspaceFileScope\" did not resolve the requested identity","details":{"endpoint":"workspaceFiles/stat","field":"workspaceFileScopeId"}}}}` {
		t.Fatal(body)
	}
	if _, body := host.Call(t, "workspaceFiles/search", `{"workspaceFileScopeId":"s1","request":{"query":" ","excludedPaths":[],"includeHidden":false,"respectGitignore":false}}`); body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"gateway/bad-request","message":"query must not be blank","details":{}}}}` {
		t.Fatal(body)
	}
	// No subprocess provider is composed: only search fails.
	if _, body := host.Call(t, "workspaceFiles/search", `{"workspaceFileScopeId":"s1","request":{"query":"a","excludedPaths":[],"includeHidden":false,"respectGitignore":false}}`); !strings.Contains(body, `"code":"workspace-file/search-failed","message":"Workspace file search requires a subprocess provider"`) {
		t.Fatal(body)
	}
}

func TestE2EReadBytesTravelsAsMultipart(t *testing.T) {
	host, h := composeE2E(t)
	h.write("blob.bin", "\x00\xff\x01")
	_, body := host.Call(t, "workspaceFiles/readBytes", `{"workspaceFileScopeId":"s1","path":"blob.bin","options":{}}`)
	boundary := strings.TrimPrefix(strings.TrimRight(strings.SplitN(body, "\n", 2)[0], "\r"), "--")
	reader := multipart.NewReader(strings.NewReader(body), boundary)
	parts := map[string]string{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err, body)
		}
		data, _ := io.ReadAll(part)
		parts[part.FormName()] = string(data)
	}
	if parts["bytes-0"] != "\x00\xff\x01" {
		t.Fatalf("%q", parts)
	}
	var metadata struct {
		Result struct {
			Value map[string]any `json:"value"`
		} `json:"result"`
		Attachments []map[string]any `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(parts["metadata"]), &metadata); err != nil {
		t.Fatal(err)
	}
	value := metadata.Result.Value
	if value["data"] != nil || value["offset"] != float64(0) || value["eof"] != true || value["bytes"] != float64(3) || len(metadata.Attachments) != 1 {
		t.Fatal(parts["metadata"])
	}
	// The full-file cap failure keeps its Remote shape.
	h.write("big.bin", strings.Repeat("x", 64))
	if _, body := host.Call(t, "workspaceFiles/readBytes", `{"workspaceFileScopeId":"s1","path":"big.bin","options":{"range":{"length":3000000}}}`); !strings.Contains(body, `"code":"workspace-file/too-large"`) {
		t.Fatal(body)
	}
}

func TestE2EChangesStream(t *testing.T) {
	host, h := composeE2E(t)
	path := h.write("a.txt", "one")
	mux := host.Dial(t)
	mux.Open("w", "workspaceFiles/changes", `{"workspaceFileScopeId":"s1","path":"a.txt"}`)
	if got := mux.Read(); got != `{"type":"item","streamId":"w","value":{"kind":"ready"}}` {
		t.Fatal(got)
	}
	if err := os.WriteFile(path, []byte("two!"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := mux.Read()
	stat, _ := h.fs.Stat(bg(), FsTarget{TargetKey: dshfs.FsTargetKey(path)})
	if got != `{"type":"item","streamId":"w","value":{"kind":"change","change":{"absolutePath":"`+path+`","version":"`+string(stat.Version)+`"}}}` {
		t.Fatal(got)
	}
	mux.Open("o", "workspaceFiles/changes", `{"workspaceFileScopeId":"s1","path":"`+h.outside+`"}`)
	scanner := bufio.NewScanner(strings.NewReader(mux.Read()))
	scanner.Scan()
	if line := scanner.Text(); !strings.Contains(line, `"streamId":"o"`) || !strings.Contains(line, `"workspace-file/outside-workspace"`) {
		t.Fatal(line)
	}
}

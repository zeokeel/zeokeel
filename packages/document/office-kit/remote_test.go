// Port of DSH packages/document/office-kit/tests/remote.spec.ts (selected
// cases) plus a Go-only end-to-end test over the real Gateway.

package officekit

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

var (
	testScope  = &workspacefiles.WorkspaceFileScope{SessionID: "document-test", WorkspaceRoot: "/workspace"}
	sourceSize = int64(4)
	testStat   = workspacefiles.WorkspaceFileStat{AbsolutePath: "/workspace/report.DOCX", Version: "source-v1", Bytes: &sourceSize}
)

type fakeFiles struct {
	readErr error
	stats   int
}

func (f *fakeFiles) ReadBytes(context.Context, *workspacefiles.WorkspaceFileScope, string, workspacefiles.WorkspaceByteReadOptions) (workspacefiles.WorkspaceFileBytes, error) {
	if f.readErr != nil {
		return workspacefiles.WorkspaceFileBytes{}, f.readErr
	}
	return workspacefiles.WorkspaceFileBytes{WorkspaceFileStat: testStat, Data: gateway.Bytes("P")}, nil
}

func (f *fakeFiles) Stat(context.Context, *workspacefiles.WorkspaceFileScope, string) (workspacefiles.WorkspaceFileStat, error) {
	f.stats++
	return testStat, nil
}

type fakeFs struct {
	workspacefiles.FileSystem
	reads int
}

func (*fakeFs) Resolve(context.Context, string, dshfs.ResolveOptions) (workspacefiles.FsTarget, error) {
	return workspacefiles.FsTarget{TargetKey: "office-source", DisplayPath: testStat.AbsolutePath}, nil
}
func (*fakeFs) Stat(context.Context, workspacefiles.FsTarget) (*workspacefiles.FsInfo, error) {
	return &workspacefiles.FsInfo{Type: "file", Version: dshfs.FsVersion(testStat.Version), Size: &sourceSize}, nil
}
func (*fakeFs) ProcessPath(workspacefiles.FsTarget) string { return testStat.AbsolutePath }
func (f *fakeFs) ReadBytes(context.Context, workspacefiles.FsTarget, int64) ([]byte, error) {
	f.reads++
	return []byte("PK\x03\x04"), nil
}

type filesPlugin struct {
	files *fakeFiles
	fs    *fakeFs
}

func (filesPlugin) Name() string { return "fake-workspace-files" }
func (p filesPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(workspaceFilesKey, WorkspaceFiles(p.files)); err != nil {
		return err
	}
	if _, err := ctx.Provide(fsKey, workspacefiles.FileSystem(p.fs)); err != nil {
		return err
	}
	_, err := gateway.RegisterLookup(ctx, gateway.LookupProvider{Key: workspacefiles.ScopeLookup.Key, Resolve: func(_ context.Context, identity any) (any, error) {
		var id string
		switch v := identity.(type) {
		case string:
			id = v
		case json.RawMessage:
			_ = json.Unmarshal(v, &id)
		}
		if id != testScope.SessionID {
			return nil, nil
		}
		return testScope, nil
	}})
	return err
}

func remoteCode(err error) (string, any) {
	failure := gateway.RemoteErrorOf(err)
	if failure == nil {
		return "", nil
	}
	return failure.Code, failure.Details["reason"]
}

func TestRendersAuthorizedBytesUnderSourceIdentity(t *testing.T) {
	kit := &fakeKit{}
	f := mountProvider(t, kit.lookup(), nil, nil)
	files, fs := &fakeFiles{}, &fakeFs{}
	if _, err := f.root.Plugin(filesPlugin{files, fs}, nil); err != nil {
		t.Fatal(err)
	}
	for _, extension := range []string{"doc", "docx", "xls", "xlsx", "ppt", "pptx"} {
		result, err := f.kit.Render(context.Background(), testScope, "report."+strings.ToUpper(extension), PriorityForeground)
		if err != nil {
			t.Fatal(err)
		}
		if result.AbsolutePath != testStat.AbsolutePath || result.Version != testStat.Version || !result.EOF || *result.Bytes != int64(len(result.Data)) ||
			result.MissingFonts[0] != "Missing Serif" || result.Generation != f.kit.Generation {
			t.Fatal(result)
		}
	}
	if fs.reads != 6 {
		t.Fatalf("reads %d", fs.reads)
	}
}

func TestRenderFailuresAreRemoteErrors(t *testing.T) {
	f := mountProvider(t, nil, nil, nil)
	_, err := f.kit.Render(context.Background(), testScope, "notes.txt", PriorityForeground)
	if code, reason := remoteCode(err); code != "document-render/failed" || reason != "unsupported-format" {
		t.Fatal(err)
	}
	_, err = f.kit.Render(context.Background(), testScope, "a.docx", PriorityForeground)
	if code, reason := remoteCode(err); code != "document-render/failed" || reason != "unavailable" {
		t.Fatal(err)
	}
	files := &fakeFiles{readErr: errors.New("denied")}
	if _, err := f.root.Plugin(filesPlugin{files, &fakeFs{}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.kit.Render(context.Background(), testScope, "a.docx", PriorityForeground); err == nil || err.Error() != "denied" {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = f.kit.Render(cancelled, testScope, "a.docx", PriorityForeground)
	if code, _ := remoteCode(err); code != "gateway/cancelled" {
		t.Fatal(err)
	}
	if generation, err := f.kit.GetGeneration(context.Background()); err != nil || generation != f.kit.Generation {
		t.Fatal(generation, err)
	}
}

func TestE2EOfficeKitRemote(t *testing.T) {
	kit := &fakeKit{}
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: filesPlugin{&fakeFiles{}, &fakeFs{}}},
		gatewaytest.Step{Plugin: &Plugin{Kit: kit.lookup()}, Config: map[string]any{"outputDirectory": t.TempDir()}},
	)
	service, _ := cordis.Get(h.Root, Key)
	status, body := h.Call(t, "officeKit/generation", `{}`)
	if want := gatewaytest.Value(`"` + string(service.Generation) + `"`); status != 200 || body != want {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "officeKit/render", `{"workspaceFileScopeId":"document-test","path":"notes.txt","priority":"foreground"}`)
	if status != 200 || !strings.Contains(body, `"code":"document-render/failed"`) || !strings.Contains(body, `"reason":"unsupported-format"`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "officeKit/render", `{"workspaceFileScopeId":"document-test","path":"a.docx","priority":"sometime"}`)
	if !strings.Contains(body, `"gateway/input-invalid"`) {
		t.Fatalf("%d %s", status, body)
	}
	status, body = h.Call(t, "officeKit/render", `{"workspaceFileScopeId":"document-test","path":"report.docx","priority":"foreground"}`)
	if status != 200 || !strings.Contains(body, `"generation":"`+string(service.Generation)+`"`) || !strings.Contains(body, `"missingFonts":["Missing Serif"]`) || !strings.Contains(body, "%PDF-1.7") {
		t.Fatalf("%d %s", status, body)
	}
}

// Go-only workspace cases: a render works in another execution world, while a
// conversion is refused there because its temporary file would live on the
// remote host.
//
// DSH's equivalent (tests/tool-document.spec.ts "refuses conversions when the
// execution world cannot read Host files") spies on
// `fs.processPathFromHostPath`. The Go provider keeps that check, so this case
// runs the real Office provider and the real Kit CLI over a delegating backend
// that models a workspace whose execution world is a remote host: reads and
// metadata still answer (this Host reads the workspace files), the process path
// is the remote one, and no host path maps into it.

package tooldocument

import (
	"os"
	"testing"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// remoteWorkspaceFileSystem is a filesystem backend for a workspace on a remote
// host: every operation but path translation is the local one.
type remoteWorkspaceFileSystem struct{ dshfs.FileSystem }

// ProcessPath implements dshfs.FileSystem: the canonical path a subprocess in
// the remote execution world opens.
func (f remoteWorkspaceFileSystem) ProcessPath(target dshfs.FsTarget) string {
	return "/remote" + f.FileSystem.ProcessPath(target)
}

// ProcessPathFromHostPath implements dshfs.FileSystem: nothing on this Host maps
// into the remote execution world.
func (remoteWorkspaceFileSystem) ProcessPathFromHostPath(string) (string, bool) { return "", false }

// TestRefusesAConversionWhenTheWorkspaceIsOnARemoteHost covers the conversion
// refusal: the tool reports `OFFICE_UNSUPPORTED_REMOTE_WORKSPACE` before the
// engine runs, while a render of the same file still works and reports the
// remote process path.
func TestRefusesAConversionWhenTheWorkspaceIsOnARemoteHost(t *testing.T) {
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: fakeKitCLI(t),
		WrapFS: func(inner dshfs.FileSystem) dshfs.FileSystem { return remoteWorkspaceFileSystem{FileSystem: inner} }})
	input := host.write(t, "report.docx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub)
	if err == nil {
		t.Fatal("a conversion succeeded with a workspace on a remote host")
	}
	if code := codeOfTool(err); code != CodeUnsupportedRemoteWorkspc {
		t.Fatalf("code = %q (%v)", code, err)
	}
	want := `cannot convert "` + input + `": converted files are not available when the workspace is on a remote host`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
	// The engine never ran: the scripted Kit records its argv only when started.
	if _, err := os.Stat(os.Getenv("FAKE_KIT_ARGV")); err == nil {
		t.Fatalf("the engine ran for a refused conversion: %v", readArgv(t))
	}

	// The same workspace renders: images need no host file.
	returned, content, err := host.execute(t, ToolRender, map[string]any{"input": "report.docx"}, stub)
	if err != nil {
		t.Fatal(err)
	}
	rendered, ok := returned.(OfficeRenderValue)
	if !ok || rendered.Path != "/remote"+input || len(rendered.Images) != 2 {
		t.Fatalf("%+v", returned)
	}
	if len(content) < 2 || content[0].Type != "text" {
		t.Fatalf("content = %+v", content)
	}
}

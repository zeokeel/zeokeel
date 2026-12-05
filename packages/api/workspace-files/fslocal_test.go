// Go-only: the service runs over the real `ctx.fs` owner (dsh-fs-local).

package workspacefiles

import (
	"testing"

	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
)

func TestOverRealLocalFileSystem(t *testing.T) {
	h := openWorkspace(t)
	h.write("notes.txt", "hello\nworld\n")
	h.write("src/a.ts", "")
	local, err := fslocal.NewLocalFileSystem(h.ctx, fslocal.Config{Cwd: h.workspace, DiffBasisMaxBytes: fslocal.DefaultDiffBasisMaxBytes})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(h.ctx, local, defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	text, err := service.Read(bg(), h.scope, "notes.txt", WorkspaceFileRange{})
	if err != nil || text.Text != "hello\nworld" {
		t.Fatal(text, err)
	}
	stat, err := service.Stat(bg(), h.scope, "notes.txt")
	if err != nil || stat.Version == "" || *stat.Bytes != 12 {
		t.Fatal(stat, err)
	}
	listing, err := service.List(bg(), h.scope, ".")
	if err != nil || len(listing.Entries) != 2 || listing.Entries[0].Name != "notes.txt" || listing.Entries[1].Name != "src" {
		t.Fatal(listing, err)
	}
	if _, err := service.Read(bg(), h.scope, "../outside/x", WorkspaceFileRange{}); err == nil {
		t.Fatal("outside read allowed")
	}
}

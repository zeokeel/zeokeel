// Port of DSH apps/desktop-host/tests/file-drag.spec.ts.
//
// The reference fixture mounts a real local filesystem and a Session; here the
// filesystem is the real fs-local backend over a temporary directory and the
// workspace-file lookup is a double, so the digest, the round-trip identity
// check, and the cancellation path are exercised against real reads.

package desktophost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	workspacepath "github.com/zeokeel/zeokeel/packages/util/workspace-path"
)

// scopeDouble is the workspace-file lookup: a Session exists when it is in the
// map and the fake knows no other sessions.
type scopeDouble struct {
	mu    sync.Mutex
	roots map[string]string
}

// ScopeOf implements ScopeLookup.
func (s *scopeDouble) ScopeOf(_ context.Context, sessionID string) (*workspacefiles.WorkspaceFileScope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, ok := s.roots[sessionID]
	if !ok {
		return nil, nil
	}
	return &workspacefiles.WorkspaceFileScope{SessionID: sessionID, WorkspaceRoot: root}, nil
}

// dragFixture is one temporary workspace with a real local backend.
type dragFixture struct {
	root    string
	session string
	file    string
	bytes   []byte
	scopes  *scopeDouble
	fileSys *fslocal.LocalFileSystem
	address string
}

// newDragFixture creates the workspace, the file, and the backends.
func newDragFixture(t *testing.T) *dragFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	fileSys, err := fslocal.NewLocalFileSystem(ctx, fslocal.Config{Cwd: root, DiffBasisMaxBytes: fslocal.DefaultDiffBasisMaxBytes})
	if err != nil {
		t.Fatal(err)
	}
	bytes := []byte("%PDF-1.4\n原始内容\n%%EOF")
	path := filepath.Join(root, "报告.pdf")
	if err := os.WriteFile(path, bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	fixture := &dragFixture{
		root: root, session: "file-drag-test", file: path, bytes: bytes, fileSys: fileSys,
		scopes:  &scopeDouble{roots: map[string]string{"file-drag-test": root}},
		address: workspacepath.SessionFileAddress("file-drag-test", "报告.pdf"),
	}
	return fixture
}

func TestLocalDragResourceReturnsTheVerifiedIdentity(t *testing.T) {
	fixture := newDragFixture(t)
	resource, err := ResolveLocalDragResource(fixture.fileSys, fixture.scopes, fixture.address, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resource == nil {
		t.Fatal("resource = nil; want the verified file")
	}
	digest := sha256.Sum256(fixture.bytes)
	if resource.SHA256 != hex.EncodeToString(digest[:]) || resource.Size != int64(len(fixture.bytes)) {
		t.Fatalf("resource = %+v; want the content identity", resource)
	}
	if resource.Path != fixture.file {
		t.Fatalf("resource path = %q; want %q", resource.Path, fixture.file)
	}
}

func TestLocalDragResourceRejectsUnscopedReferencesAndMissingSessions(t *testing.T) {
	fixture := newDragFixture(t)
	if _, err := ResolveLocalDragResource(fixture.fileSys, fixture.scopes, fixture.file, nil); err == nil ||
		err.Error() != "File drag requires a Session resource" {
		t.Fatalf("absolute path error = %v; want the unscoped failure", err)
	}
	if _, err := ResolveLocalDragResource(fixture.fileSys, fixture.scopes,
		workspacepath.SessionFileAddress("missing", fixture.file), nil); err == nil ||
		err.Error() != "File drag Session unavailable" {
		t.Fatalf("missing Session error = %v; want the Session failure", err)
	}
	resource, err := ResolveLocalDragResource(fixture.fileSys, fixture.scopes,
		workspacepath.SessionFileAddress(fixture.session, fixture.root), nil)
	if err != nil || resource != nil {
		t.Fatalf("directory = %+v, %v; want nil, nil", resource, err)
	}
	if _, err := ResolveLocalDragResource(nil, fixture.scopes, fixture.address, nil); err == nil ||
		err.Error() != "File access unavailable" {
		t.Fatalf("missing services error = %v; want the unavailable failure", err)
	}
}

// hiddenMappingFS hides the Host mapping of every path, as a backend without a
// Host execution world would.
type hiddenMappingFS struct{ fs.FileSystem }

// ProcessPathFromHostPath implements fs.FileSystem.
func (hiddenMappingFS) ProcessPathFromHostPath(string) (string, bool) { return "", false }

func TestLocalDragResourceDeclinesWithoutHostMapping(t *testing.T) {
	fixture := newDragFixture(t)
	resource, err := ResolveLocalDragResource(hiddenMappingFS{fixture.fileSys}, fixture.scopes, fixture.address, nil)
	if err != nil || resource != nil {
		t.Fatalf("resource = %+v, %v; want nil, nil", resource, err)
	}
}

// deniedFS fails every ranged read, as a sandbox-denied backend does.
type deniedFS struct{ fs.FileSystem }

// ReadByteRange implements fs.FileSystem.
func (deniedFS) ReadByteRange(context.Context, fs.FsTarget, fs.ByteRange) ([]byte, error) {
	return nil, errors.New("read denied")
}

func TestLocalDragResourceHonorsReadDenial(t *testing.T) {
	fixture := newDragFixture(t)
	if _, err := ResolveLocalDragResource(deniedFS{fixture.fileSys}, fixture.scopes, fixture.address, nil); err == nil ||
		err.Error() != "read denied" {
		t.Fatalf("error = %v; want the read denial", err)
	}
}

// blockingFS blocks the first ranged read until the test releases it.
type blockingFS struct {
	fs.FileSystem
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

// ReadByteRange implements fs.FileSystem.
func (b *blockingFS) ReadByteRange(ctx context.Context, target fs.FsTarget, window fs.ByteRange) ([]byte, error) {
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.FileSystem.ReadByteRange(ctx, target, window)
}

func TestLocalDragResourceStopsAChunkedReadWhenCancelled(t *testing.T) {
	fixture := newDragFixture(t)
	blocking := &blockingFS{FileSystem: fixture.fileSys, entered: make(chan struct{}), release: make(chan struct{})}
	cancellation, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := ResolveLocalDragResource(blocking, fixture.scopes, fixture.address, cancellation)
		done <- err
	}()
	select {
	case <-blocking.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the authorization read never started")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancellation was ignored")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not stop the read")
	}
	close(blocking.release)
}

func TestLocalDragResourceAuthorizesEmptyFiles(t *testing.T) {
	fixture := newDragFixture(t)
	if err := os.WriteFile(fixture.file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	resource, err := ResolveLocalDragResource(fixture.fileSys, fixture.scopes, fixture.address, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resource == nil || resource.Size != 0 || resource.SHA256 != hex.EncodeToString(sha256.New().Sum(nil)) {
		t.Fatalf("resource = %+v; want the empty-file identity", resource)
	}
}

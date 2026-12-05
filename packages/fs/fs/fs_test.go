// Ports DSH packages/fs/fs/tests/{errno,service}.spec.ts.

package fs

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"syscall"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type injected struct{ code string }

func (e injected) Error() string     { return e.code + ": injected" }
func (e injected) ErrnoCode() string { return e.code }

func TestFsErrorFromErrno(t *testing.T) {
	for _, c := range []struct{ code, fsCode, detail string }{
		{"ENOENT", "FS_NOT_FOUND", "not found"},
		{"ENOTDIR", "FS_NOT_FOUND", "not found"},
		{"EACCES", "FS_PERMISSION_DENIED", "permission denied"},
		{"EPERM", "FS_PERMISSION_DENIED", "permission denied"},
		{"EISDIR", "FS_NOT_REGULAR_FILE", "not a regular file"},
		{"ELOOP", "FS_IO_ERROR", "ELOOP: injected"},
	} {
		cause := injected{c.code}
		err := FsErrorFromErrno("read", "~/a", cause)
		var fsErr *FsError
		if !errors.As(err, &fsErr) || fsErr.Name != "FsError" || fsErr.Code != c.fsCode || err.Error() != `cannot read "~/a": `+c.detail || fsErr.Cause != cause {
			t.Fatal(c, err)
		}
	}
	// A real syscall errno classifies the same way.
	if code, _ := dsherror.CodeOf(FsErrorFromErrno("stat", "x", &errorsPath{syscall.ENOENT})); code != "FS_NOT_FOUND" {
		t.Fatal(code)
	}
	typed := NewFsError("already typed", "FS_TOO_LARGE", nil)
	defect := errors.New("defect")
	for _, value := range []error{typed, defect, nil} {
		if got := FsErrorFromErrno("read", "a", value); got != value {
			t.Fatal(got)
		}
	}
}

type errorsPath struct{ err error }

func (e *errorsPath) Error() string { return "stat x: " + e.err.Error() }
func (e *errorsPath) Unwrap() error { return e.err }

// fakeFileSystem is a minimal in-memory fake implementing the primitives.
type fakeFileSystem struct {
	BaseFileSystem
	files map[FsTargetKey]string
}

func v(s string) *FsVersion { x := FsVersion(s); return &x }
func n(i int) *int64        { x := int64(i); return &x }

func (f *fakeFileSystem) Resolve(_ context.Context, path string, _ ResolveOptions) (FsTarget, error) {
	return FsTarget{TargetKey: FsTargetKey(path), DisplayPath: path}, nil
}
func (f *fakeFileSystem) ProcessPath(t FsTarget) string { return string(t.TargetKey) }
func (f *fakeFileSystem) FileURL(t FsTarget) string {
	return "file:///" + url.PathEscape(string(t.TargetKey))
}
func (f *fakeFileSystem) Contains(p, c FsTarget) bool {
	return c.TargetKey == p.TargetKey || strings.HasPrefix(string(c.TargetKey), string(p.TargetKey)+"/")
}
func (f *fakeFileSystem) Stat(_ context.Context, t FsTarget) (*FsInfo, error) {
	content, ok := f.files[t.TargetKey]
	if !ok {
		return nil, nil
	}
	return &FsInfo{Version: "v1", Type: "file", Size: n(len(content))}, nil
}
func (f *fakeFileSystem) Lstat(_ context.Context, path string, _ ResolveOptions) (*FsPathInfo, error) {
	content, ok := f.files[FsTargetKey(path)]
	if !ok {
		return nil, nil
	}
	return &FsPathInfo{Version: "v1", Type: "file", Size: n(len(content))}, nil
}
func (f *fakeFileSystem) ReadText(_ context.Context, t FsTarget) (string, error) {
	content, ok := f.files[t.TargetKey]
	if !ok {
		return "", NewFsError("not found: "+t.DisplayPath, "FS_NOT_FOUND", nil)
	}
	return content, nil
}
func (f *fakeFileSystem) StreamText(ctx context.Context, t FsTarget) (TextStream, error) {
	content, err := f.ReadText(ctx, t)
	if err != nil {
		return nil, err
	}
	return func(yield func(string, error) bool) { yield(content, nil) }, nil
}
func (f *fakeFileSystem) ReadBytes(ctx context.Context, t FsTarget, maxBytes int64) ([]byte, error) {
	content, err := f.ReadText(ctx, t)
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > maxBytes {
		return nil, NewFsError("too large: "+t.DisplayPath, "FS_TOO_LARGE", nil)
	}
	return []byte(content), nil
}
func (f *fakeFileSystem) ReadByteRange(ctx context.Context, t FsTarget, w ByteRange) ([]byte, error) {
	content, err := f.ReadText(ctx, t)
	if err != nil {
		return nil, err
	}
	start := min(w.Offset, int64(len(content)))
	end := min(w.Offset+w.Length, int64(len(content)))
	return []byte(content[start:end]), nil
}
func (f *fakeFileSystem) ListDir(_ context.Context, t FsTarget) ([]FsDirEntry, error) {
	if t.TargetKey != "skills" {
		return nil, NewFsError("not a directory: "+t.DisplayPath, "FS_NOT_DIRECTORY", nil)
	}
	return []FsDirEntry{{Name: "alpha.md", Type: "file", Target: FsTarget{TargetKey: "skills/alpha.md", DisplayPath: "skills/alpha.md"}, Size: n(2), Version: v("v1")}}, nil
}
func (f *fakeFileSystem) WriteText(_ context.Context, t FsTarget, content string, _ *FsWriteIntent, _ *sandbox.SandboxExecutionPolicy) (FsWriteOutcome, error) {
	before, ok := f.files[t.TargetKey]
	f.files[t.TargetKey] = content
	if ok {
		return FsWriteOutcome{Operation: "update", Version: "v2", Before: &before, After: content}, nil
	}
	return FsWriteOutcome{Operation: "create", Version: "v2", After: content}, nil
}
func (f *fakeFileSystem) EditText(_ context.Context, t FsTarget, edit FsEditRequest, _ *FsVersion, _ *sandbox.SandboxExecutionPolicy) (FsEditOutcome, error) {
	content := f.files[t.TargetKey]
	after := strings.ReplaceAll(content, edit.OldString, edit.NewString)
	f.files[t.TargetKey] = after
	return FsEditOutcome{Version: "v3", Before: content, After: after}, nil
}
func (f *fakeFileSystem) PatchText(context.Context, FsTarget, []fspatch.PatchHunk, *FsVersion, *sandbox.SandboxExecutionPolicy) (FsEditOutcome, error) {
	return FsEditOutcome{}, NewFsError("patch unsupported by test provider", "FS_IO_ERROR", nil)
}
func (f *fakeFileSystem) DeleteFile(context.Context, FsTarget, *FsVersion, *sandbox.SandboxExecutionPolicy) (FsDeleteOutcome, error) {
	return FsDeleteOutcome{}, NewFsError("delete unsupported by test provider", "FS_IO_ERROR", nil)
}
func (f *fakeFileSystem) MoveFile(context.Context, FsTarget, FsTarget, MoveOptions, *sandbox.SandboxExecutionPolicy) (FsMoveOutcome, error) {
	return FsMoveOutcome{}, NewFsError("move unsupported by test provider", "FS_IO_ERROR", nil)
}

type fakePlugin struct{ fs *fakeFileSystem }

func (fakePlugin) Name() string { return "FakeFileSystem" }
func (p fakePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, FileSystem(p.fs))
	return err
}

func mount(t *testing.T) (cordis.Context, *fakeFileSystem, *cordis.Fiber) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fake := &fakeFileSystem{files: map[FsTargetKey]string{}}
	fiber, err := root.Plugin(fakePlugin{fake}, nil)
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return root, fake, fiber
}

func codeOf(err error) string { c, _ := dsherror.CodeOf(err); return c }

func TestFileSystemSeam(t *testing.T) {
	root, fake, fiber := mount(t)
	fs, ok := root.Get(Key)
	if !ok {
		t.Fatal("ctx.fs missing")
	}
	bg := context.Background()
	if fs.SandboxMode() != "" {
		t.Fatal("sandboxMode")
	}
	if _, ok := fs.ProcessPathFromHostPath("/host/file"); ok {
		t.Fatal("host mapping")
	}
	fake.files["a.txt"] = "hi"
	target, _ := fs.Resolve(bg, "a.txt", ResolveOptions{})
	if info, _ := fs.Stat(bg, target); info.Type != "file" {
		t.Fatal(info)
	}
	if text, _ := fs.ReadText(bg, target); text != "hi" {
		t.Fatal(text)
	}
	// Streaming yields what ReadText returns.
	fake.files["a.txt"] = "one\ntwo"
	stream, _ := fs.StreamText(bg, target)
	streamed := ""
	for chunk, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		streamed += chunk
	}
	if text, _ := fs.ReadText(bg, target); streamed != text {
		t.Fatal(streamed)
	}
	fake.files["a.bin"] = "hello"
	bin, _ := fs.Resolve(bg, "a.bin", ResolveOptions{})
	for _, c := range []struct {
		w    ByteRange
		want string
	}{{ByteRange{1, 3}, "ell"}, {ByteRange{3, 10}, "lo"}, {ByteRange{9, 2}, ""}} {
		if got, _ := fs.ReadByteRange(bg, bin, c.w); string(got) != c.want {
			t.Fatal(c)
		}
	}
	fake.files["a.bin"] = "hi"
	if got, _ := fs.ReadBytes(bg, bin, 2); string(got) != "hi" {
		t.Fatal(got)
	}
	if _, err := fs.ReadBytes(bg, bin, 1); codeOf(err) != "FS_TOO_LARGE" {
		t.Fatal(err)
	}
	if _, err := fs.Watch(bg, target, func(error) {}); codeOf(err) != "FS_IO_ERROR" {
		t.Fatal(err)
	}
	if _, err := fs.WriteBytes(bg, bin, []byte{1, 2}, nil, nil); err == nil || err.Error() != "This filesystem provider cannot write bytes." {
		t.Fatal(err)
	}
	skills, _ := fs.Resolve(bg, "skills", ResolveOptions{})
	entries, _ := fs.ListDir(bg, skills)
	if !reflect.DeepEqual(entries, []FsDirEntry{{Name: "alpha.md", Type: "file", Target: FsTarget{TargetKey: "skills/alpha.md", DisplayPath: "skills/alpha.md"}, Size: n(2), Version: v("v1")}}) {
		t.Fatal(entries)
	}
	missing, _ := fs.Resolve(bg, "missing.txt", ResolveOptions{})
	if info, _ := fs.Stat(bg, missing); info != nil {
		t.Fatal(info)
	}
	if info, _ := fs.Lstat(bg, "a.bin", ResolveOptions{}); !reflect.DeepEqual(info, &FsPathInfo{Version: "v1", Type: "file", Size: n(2)}) {
		t.Fatal(info)
	}
	if info, _ := fs.Lstat(bg, "missing.txt", ResolveOptions{}); info != nil {
		t.Fatal(info)
	}
	if _, err := fs.PatchText(bg, target, nil, nil, nil); codeOf(err) != "FS_IO_ERROR" {
		t.Fatal(err)
	}
	if _, err := fs.DeleteFile(bg, target, nil, nil); codeOf(err) != "FS_IO_ERROR" {
		t.Fatal(err)
	}
	if _, err := fs.MoveFile(bg, target, target, MoveOptions{}, nil); codeOf(err) != "FS_IO_ERROR" {
		t.Fatal(err)
	}
	// A second implementation is a duplicate service.
	second, err := root.Plugin(fakePlugin{&fakeFileSystem{}}, nil)
	if err == nil {
		err = second.Error()
	}
	if err == nil {
		t.Fatal("duplicate fs registered")
	}
	// Disposing the providing fiber removes the service.
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(Key); ok {
		t.Fatal("ctx.fs still present")
	}
}

func TestFsError(t *testing.T) {
	err := NewFsError("nope", "FS_NOT_FOUND", nil)
	if err.Code != "FS_NOT_FOUND" || err.Name != "FsError" {
		t.Fatal(err)
	}
	cause := errors.New("EACCES")
	chained := NewFsError("cannot read", "FS_ABORTED", cause)
	if !errors.Is(chained, cause) || chained.Code != "FS_ABORTED" {
		t.Fatal(chained)
	}
	if len(FS_ERROR_CODES) != 16 || FS_ERROR_CODES[13] != "FS_PATCH_MISMATCH" || FS_ERROR_CODES[14] != "FS_SAME_TARGET" {
		t.Fatal(FS_ERROR_CODES)
	}
}

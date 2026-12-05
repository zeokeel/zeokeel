// Port of DSH packages/fs/fs-local/tests/{filesystem,fsio,patch-mutations,watch}.spec.ts.

package fslocal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/fswatch"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func realpath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := realpathNative(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func tempDir(t *testing.T) string {
	t.Helper()
	return realpath(t, t.TempDir())
}

func mount(t *testing.T, config map[string]any) (*LocalFileSystem, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	var value cordis.Value
	if config != nil {
		value = config
	}
	fiber, err := root.Plugin(Plugin{}, value)
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		return nil, err
	}
	provided, ok := cordis.Get(root, dshfs.Key)
	if !ok {
		t.Fatal("ctx.fs not provided")
	}
	return provided.(*LocalFileSystem), nil
}

func setup(t *testing.T, diffBasisMaxBytes float64) (*LocalFileSystem, string) {
	t.Helper()
	dir := tempDir(t)
	if diffBasisMaxBytes == 0 {
		diffBasisMaxBytes = DefaultDiffBasisMaxBytes
	}
	fs, err := mount(t, map[string]any{"cwd": dir, "diffBasisMaxBytes": diffBasisMaxBytes})
	if err != nil {
		t.Fatal(err)
	}
	return fs, dir
}

func codeOf(err error) string {
	code, _ := dsherror.CodeOf(err)
	return code
}

func expectCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s, got success", code)
	}
	if got := codeOf(err); got != code {
		t.Fatalf("expected %s, got %s (%v)", code, got, err)
	}
	var typed *dshfs.FsError
	if !errors.As(err, &typed) {
		t.Fatalf("expected FsError, got %T", err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func resolve(t *testing.T, fs *LocalFileSystem, path string) dshfs.FsTarget {
	t.Helper()
	target, err := fs.Resolve(context.Background(), path, dshfs.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func versionOf(t *testing.T, fs *LocalFileSystem, target dshfs.FsTarget) dshfs.FsVersion {
	t.Helper()
	info, err := fs.Stat(context.Background(), target)
	if err != nil || info == nil {
		t.Fatalf("expected file: %v", err)
	}
	return info.Version
}

func abortedContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func collect(stream dshfs.TextStream) (string, error) {
	var out strings.Builder
	for chunk, err := range stream {
		if err != nil {
			return out.String(), err
		}
		out.WriteString(chunk)
	}
	return out.String(), nil
}

// --- registration ---

func TestRegistersWithDefaultCwd(t *testing.T) {
	fs, err := mount(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	if fs.Config.Cwd != cwd || fs.Config.DiffBasisMaxBytes != 10*1024*1024 {
		t.Fatal(fs.Config)
	}
}

func TestProcessPathFromHostPath(t *testing.T) {
	fs, dir := setup(t, 0)
	path := filepath.Join(dir, "image.png")
	if got, ok := fs.ProcessPathFromHostPath(path); !ok || got != path {
		t.Fatal(got, ok)
	}
	if _, ok := fs.ProcessPathFromHostPath("image.png"); ok {
		t.Fatal("relative path mapped")
	}
}

func TestRejectsInvalidDiffBasisLimits(t *testing.T) {
	if fs, err := mount(t, map[string]any{"diffBasisMaxBytes": float64(MaxDiffBasisBytes)}); err != nil || fs.Config.DiffBasisMaxBytes != MaxDiffBasisBytes {
		t.Fatal(err)
	}
	for _, limit := range []float64{0, -1, 1.5, MaxDiffBasisBytes + 1, 1 << 53} {
		_, err := mount(t, map[string]any{"diffBasisMaxBytes": limit})
		want := fmt.Sprintf("fs-local: diffBasisMaxBytes must be a positive safe integer no greater than %d", MaxDiffBasisBytes)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v: %v", limit, err)
		}
	}
}

// --- resolve ---

func TestResolveRelativeAgainstOptsCwd(t *testing.T) {
	fs, _ := setup(t, 0)
	other := tempDir(t)
	write(t, filepath.Join(other, "x.txt"), "in other")
	via, err := fs.Resolve(context.Background(), "x.txt", dshfs.ResolveOptions{Cwd: other})
	if err != nil {
		t.Fatal(err)
	}
	if text, err := fs.ReadText(context.Background(), via); err != nil || text != "in other" {
		t.Fatal(text, err)
	}
	_, err = fs.ReadText(context.Background(), resolve(t, fs, "x.txt"))
	expectCode(t, err, "FS_NOT_FOUND")
	write(t, filepath.Join(other, "abs.txt"), "absolute")
	abs, err := fs.Resolve(context.Background(), filepath.Join(other, "abs.txt"), dshfs.ResolveOptions{Cwd: "/nonexistent-base"})
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := fs.ReadText(context.Background(), abs); text != "absolute" {
		t.Fatal(text)
	}
	_, err = fs.Resolve(abortedContext(), "a.txt", dshfs.ResolveOptions{})
	expectCode(t, err, "FS_ABORTED")
}

func TestProjectsProcessPathsURLsAndContainment(t *testing.T) {
	fs, dir := setup(t, 0)
	write(t, filepath.Join(dir, "nested", "file.txt"), "text")
	root := resolve(t, fs, ".")
	child := resolve(t, fs, "nested/file.txt")
	outside := resolve(t, fs, "..")
	if fs.ProcessPath(child) != filepath.Join(dir, "nested", "file.txt") {
		t.Fatal(fs.ProcessPath(child))
	}
	if runtime.GOOS != "windows" && fs.FileURL(child) != "file://"+filepath.Join(dir, "nested", "file.txt") {
		t.Fatal(fs.FileURL(child))
	}
	if !fs.Contains(root, root) || !fs.Contains(root, child) || fs.Contains(root, outside) {
		t.Fatal("containment")
	}
}

func TestPathToFileURLEncoding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX spelling")
	}
	if got := PathToFileURL("/tmp/a b/#?%/é\\x/"); got != "file:///tmp/a%20b/%23%3F%25/%C3%A9%5Cx/" {
		t.Fatal(got)
	}
}

func TestResolveLocalTarget(t *testing.T) {
	dir := tempDir(t)
	write(t, filepath.Join(dir, "a.txt"), "hi")
	target, err := ResolveLocalTarget(dir, "a.txt")
	if err != nil || target.DisplayPath != filepath.Join(dir, "a.txt") || string(target.TargetKey) != filepath.Join(dir, "a.txt") {
		t.Fatal(target, err)
	}
	if target, _ := ResolveLocalTarget(dir, "missing.txt"); string(target.TargetKey) != filepath.Join(dir, "missing.txt") {
		t.Fatal(target)
	}
	if target, _ := ResolveLocalTarget(dir, "no-such-dir/child.txt"); string(target.TargetKey) != filepath.Join(dir, "no-such-dir", "child.txt") {
		t.Fatal(target)
	}
	_, err = ResolveLocalTarget(dir, "   ")
	expectCode(t, err, "FS_NOT_FOUND")
	write(t, filepath.Join(dir, "afile"), "i am a file")
	_, err = ResolveLocalTarget(dir, "afile/child.txt")
	expectCode(t, err, "FS_NOT_FOUND")
}

func TestResolveSymlinkIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges")
	}
	dir := tempDir(t)
	write(t, filepath.Join(dir, "real.txt"), "hi")
	_ = os.Symlink(filepath.Join(dir, "real.txt"), filepath.Join(dir, "link.txt"))
	viaReal, _ := ResolveLocalTarget(dir, "real.txt")
	viaLink, _ := ResolveLocalTarget(dir, "link.txt")
	if viaLink.TargetKey != viaReal.TargetKey || viaLink.DisplayPath != filepath.Join(dir, "link.txt") {
		t.Fatal(viaLink, viaReal)
	}
	realRoot := filepath.Join(dir, "real-root")
	_ = os.Mkdir(realRoot, 0o755)
	linkRoot := filepath.Join(dir, "link-root")
	_ = os.Symlink(realRoot, linkRoot)
	before, _ := ResolveLocalTarget(linkRoot, "sub/file.txt")
	write(t, filepath.Join(realRoot, "sub", "file.txt"), "hi")
	after, _ := ResolveLocalTarget(linkRoot, "sub/file.txt")
	if before.TargetKey != after.TargetKey {
		t.Fatal(before, after)
	}
}

func TestResolveParentTraversal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX physical traversal")
	}
	dir := tempDir(t)
	_ = os.Mkdir(filepath.Join(dir, "nested"), 0o755)
	wd, _ := os.Getwd()
	cwd, _ := filepath.Rel(wd, dir)
	target, err := ResolveLocalTarget(cwd, "nested/../created.txt")
	if err != nil || !filepath.IsAbs(target.DisplayPath) || string(target.TargetKey) != filepath.Join(dir, "created.txt") {
		t.Fatal(target, err)
	}
	if again, _ := ResolveLocalTarget(cwd, target.DisplayPath); again.TargetKey != target.TargetKey {
		t.Fatal(again)
	}
	_, err = ResolveLocalTarget(dir, "missing/deeper/../created.txt")
	expectCode(t, err, "FS_NOT_FOUND")

	physical := filepath.Join(dir, "physical")
	_ = os.MkdirAll(filepath.Join(physical, "nested"), 0o755)
	_ = os.Mkdir(filepath.Join(dir, "lexical"), 0o755)
	_ = os.Symlink(filepath.Join(physical, "nested"), filepath.Join(dir, "lexical", "link"))
	before, err := ResolveLocalTarget(filepath.Join(dir, "lexical", "link")+"/..", "created.txt")
	if err != nil || string(before.TargetKey) != filepath.Join(physical, "created.txt") {
		t.Fatal(before, err)
	}
	write(t, filepath.Join(physical, "created.txt"), "physical")
	if after, _ := ResolveLocalTarget(dir, "lexical/link/../created.txt"); after.TargetKey != before.TargetKey {
		t.Fatal(after)
	}
	_, err = ResolveLocalTarget(dir, "missing/../created.txt")
	expectCode(t, err, "FS_NOT_FOUND")
}

func TestHomePrefix(t *testing.T) {
	home := tempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	write(t, filepath.Join(home, "notes.txt"), "home")
	fs, dir := setup(t, 0)
	target := resolve(t, fs, "~/notes.txt")
	if target.DisplayPath != filepath.Join(home, "notes.txt") {
		t.Fatal(target)
	}
	if info, err := fs.Lstat(context.Background(), "~/notes.txt", dshfs.ResolveOptions{}); err != nil || info == nil || info.Type != "file" {
		t.Fatal(info, err)
	}
	if target := resolve(t, fs, "~user/x"); target.DisplayPath != filepath.Join(dir, "~user", "x") {
		t.Fatal(target)
	}
	if target := resolve(t, fs, "a/~/x"); target.DisplayPath != filepath.Join(dir, "a", "~", "x") {
		t.Fatal(target)
	}
	write(t, filepath.Join(dir, "parent", "~"), "tilde")
	entries, err := fs.ListDir(context.Background(), resolve(t, fs, "parent"))
	if err != nil || len(entries) != 1 || entries[0].Target.DisplayPath != filepath.Join(dir, "parent", "~") {
		t.Fatal(entries, err)
	}
}

// --- stat / lstat / probe ---

func TestStat(t *testing.T) {
	fs, dir := setup(t, 0)
	write(t, filepath.Join(dir, "a.txt"), "hello")
	info, err := fs.Stat(context.Background(), resolve(t, fs, "a.txt"))
	if err != nil || info.Type != "file" || *info.Size != 5 || info.Version == "" {
		t.Fatal(info, err)
	}
	if info, _ := fs.Stat(context.Background(), resolve(t, fs, ".")); info.Type != "directory" {
		t.Fatal(info)
	}
	if info, err := fs.Stat(context.Background(), resolve(t, fs, "missing.txt")); info != nil || err != nil {
		t.Fatal(info, err)
	}
	_, err = fs.Stat(abortedContext(), resolve(t, fs, "a.txt"))
	expectCode(t, err, "FS_ABORTED")
}

func TestVersionChangesAfterSameSizeRewriteWithRestoredMtime(t *testing.T) {
	fs, dir := setup(t, 0)
	path := filepath.Join(dir, "same-size.txt")
	write(t, path, "first")
	target := resolve(t, fs, path)
	before, _ := os.Stat(path)
	beforeVersion := versionOf(t, fs, target)
	if _, err := fs.WriteText(context.Background(), target, "other", nil, nil); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, before.ModTime(), before.ModTime())
	if versionOf(t, fs, target) == beforeVersion {
		t.Fatal("version unchanged")
	}
}

func TestLstatAndProbeNoFollow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges")
	}
	fs, dir := setup(t, 0)
	write(t, filepath.Join(dir, "target.txt"), "x")
	_ = os.Symlink(filepath.Join(dir, "target.txt"), filepath.Join(dir, "link"))
	info, err := fs.Lstat(context.Background(), "link", dshfs.ResolveOptions{})
	if err != nil || info.Type != "symlink" {
		t.Fatal(info, err)
	}
	if info, _ := fs.Lstat(context.Background(), "link", dshfs.ResolveOptions{Cwd: filepath.Join(dir, "nope")}); info != nil {
		t.Fatal(info)
	}
	_, err = fs.Lstat(abortedContext(), "link", dshfs.ResolveOptions{})
	expectCode(t, err, "FS_ABORTED")
	_, err = fs.Lstat(context.Background(), "  ", dshfs.ResolveOptions{})
	expectCode(t, err, "FS_NOT_FOUND")
	if info, err := Probe(filepath.Join(dir, "target.txt", "child")); info != nil || err != nil {
		t.Fatal(info, err)
	}
	if info, err := ProbeNoFollow(filepath.Join(dir, "target.txt", "child")); info != nil || err != nil {
		t.Fatal(info, err)
	}
}

func TestSymlinkLoopClassification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges")
	}
	dir := tempDir(t)
	loop := filepath.Join(dir, "loop")
	_ = os.Symlink(loop, loop)
	_, err := Probe(loop)
	expectCode(t, err, "FS_IO_ERROR")
	_, err = ResolveLocalTarget(dir, "loop")
	expectCode(t, err, "FS_IO_ERROR")
	_, err = ReadWholeText(context.Background(), LocalTarget{DisplayPath: loop, TargetKey: dshfs.FsTargetKey(loop)})
	expectCode(t, err, "FS_IO_ERROR")
}

func TestReadBytesFileReplacedByDirectory(t *testing.T) {
	dir := tempDir(t)
	file := filepath.Join(dir, "swap.bin")
	write(t, file, "bytes")
	_, err := ReadWholeBytes(context.Background(), LocalTarget{DisplayPath: file, TargetKey: dshfs.FsTargetKey(file)}, 1024, &FsIoInternals{
		InspectReadBytesAfterStat: func(LocalTarget) error {
			_ = os.Remove(file)
			return os.Mkdir(file, 0o755)
		},
	})
	if runtime.GOOS == "windows" {
		if err == nil {
			t.Fatal("expected failure")
		}
		return
	}
	expectCode(t, err, "FS_NOT_REGULAR_FILE")
}

func TestUnreadableFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs POSIX permissions as non-root")
	}
	dir := tempDir(t)
	file := filepath.Join(dir, "locked.txt")
	write(t, file, "secret")
	_ = os.Chmod(file, 0)
	defer os.Chmod(file, 0o600)
	target := LocalTarget{DisplayPath: file, TargetKey: dshfs.FsTargetKey(file)}
	_, err := ReadWholeText(context.Background(), target)
	expectCode(t, err, "FS_PERMISSION_DENIED")
	if err.Error() != fmt.Sprintf("cannot read %q: permission denied", file) {
		t.Fatal(err)
	}
	_, err = collect(StreamWholeText(context.Background(), target))
	expectCode(t, err, "FS_PERMISSION_DENIED")
	_, err = ReadByteWindow(context.Background(), target, dshfs.ByteRange{Offset: 0, Length: 4})
	expectCode(t, err, "FS_PERMISSION_DENIED")
	_, err = ReadForEdit(context.Background(), file, file)
	expectCode(t, err, "FS_PERMISSION_DENIED")
}

// --- reads ---

func TestReadTextAndStream(t *testing.T) {
	fs, dir := setup(t, 0)
	write(t, filepath.Join(dir, "a.txt"), "line1\nline2\n")
	target := resolve(t, fs, "a.txt")
	if text, err := fs.ReadText(context.Background(), target); err != nil || text != "line1\nline2\n" {
		t.Fatal(text, err)
	}
	stream, _ := fs.StreamText(context.Background(), target)
	if text, err := collect(stream); err != nil || text != "line1\nline2\n" {
		t.Fatal(text, err)
	}
	_ = os.Mkdir(filepath.Join(dir, "d"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "bin"), []byte("a\x00b"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "bad"), []byte{0xff, 0xfe, 'x'}, 0o644)
	for name, code := range map[string]string{"missing": "FS_NOT_FOUND", "d": "FS_NOT_REGULAR_FILE", "bin": "FS_NOT_TEXT", "bad": "FS_NOT_TEXT"} {
		_, err := fs.ReadText(context.Background(), resolve(t, fs, name))
		expectCode(t, err, code)
		stream, _ := fs.StreamText(context.Background(), resolve(t, fs, name))
		_, err = collect(stream)
		expectCode(t, err, code)
	}
	_, err := fs.ReadText(abortedContext(), target)
	expectCode(t, err, "FS_ABORTED")
	_, err = collect(StreamWholeText(abortedContext(), target))
	expectCode(t, err, "FS_ABORTED")
}

func TestStreamLargeMultiChunkFileAcrossRuneBoundaries(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "big.txt")
	content := "\uFEFF" + strings.Repeat("héllo wörld 你好 😀\n", 20000)
	write(t, path, content)
	got, err := collect(StreamWholeText(context.Background(), LocalTarget{DisplayPath: path, TargetKey: dshfs.FsTargetKey(path)}))
	if err != nil || got != content[3:] {
		t.Fatal(len(got), len(content), err)
	}
	whole, _ := ReadWholeText(context.Background(), LocalTarget{DisplayPath: path, TargetKey: dshfs.FsTargetKey(path)})
	if whole != got {
		t.Fatal("whole and streamed text differ")
	}
}

func TestReadBytes(t *testing.T) {
	fs, dir := setup(t, 0)
	_ = os.WriteFile(filepath.Join(dir, "raw"), []byte{0, 0xff, 'a'}, 0o644)
	target := resolve(t, fs, "raw")
	if data, err := fs.ReadBytes(context.Background(), target, 3); err != nil || string(data) != "\x00\xffa" {
		t.Fatal(data, err)
	}
	_, err := fs.ReadBytes(context.Background(), target, 2)
	expectCode(t, err, "FS_TOO_LARGE")
	fs.Internals.InspectReadBytesAfterStat = func(LocalTarget) error {
		return os.WriteFile(filepath.Join(dir, "raw"), []byte("0123456789"), 0o644)
	}
	_, err = fs.ReadBytes(context.Background(), target, 3)
	expectCode(t, err, "FS_TOO_LARGE")
	if !strings.Contains(err.Error(), "content exceeds the 3-byte limit") {
		t.Fatal(err)
	}
	fs.Internals.InspectReadBytesAfterStat = nil
	_, err = fs.ReadBytes(context.Background(), resolve(t, fs, "missing"), 3)
	expectCode(t, err, "FS_NOT_FOUND")
	_, err = fs.ReadBytes(abortedContext(), target, 30)
	expectCode(t, err, "FS_ABORTED")
}

func TestReadByteRange(t *testing.T) {
	fs, dir := setup(t, 0)
	_ = os.WriteFile(filepath.Join(dir, "f"), []byte("0123456789"), 0o644)
	target := resolve(t, fs, "f")
	for _, c := range []struct {
		offset, length int64
		want           string
	}{{3, 4, "3456"}, {8, 5, "89"}, {10, 2, ""}, {20, 2, ""}, {0, 0, ""}} {
		data, err := fs.ReadByteRange(context.Background(), target, dshfs.ByteRange{Offset: c.offset, Length: c.length})
		if err != nil || string(data) != c.want {
			t.Fatal(c, string(data), err)
		}
	}
	_, err := fs.ReadByteRange(context.Background(), resolve(t, fs, "."), dshfs.ByteRange{Length: 1})
	expectCode(t, err, "FS_NOT_REGULAR_FILE")
	_, err = fs.ReadByteRange(abortedContext(), target, dshfs.ByteRange{Length: 1})
	expectCode(t, err, "FS_ABORTED")
}

// --- listDir ---

func TestListDir(t *testing.T) {
	fs, dir := setup(t, 0)
	_ = os.MkdirAll(filepath.Join(dir, "skills", "dir-skill"), 0o755)
	write(t, filepath.Join(dir, "skills", "zeta.md"), "zeta")
	write(t, filepath.Join(dir, "skills", "alpha.md"), "alpha")
	write(t, filepath.Join(dir, "skills", "Beta.md"), "b")
	links := runtime.GOOS != "windows"
	if links {
		_ = os.Symlink(filepath.Join(dir, "skills", "missing-target"), filepath.Join(dir, "skills", "broken-link"))
	}
	entries, err := fs.ListDir(context.Background(), resolve(t, fs, "skills"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name+":"+entry.Type)
	}
	want := "alpha.md:file Beta.md:file broken-link:other dir-skill:directory zeta.md:file"
	if !links {
		want = "alpha.md:file Beta.md:file dir-skill:directory zeta.md:file"
	}
	if strings.Join(got, " ") != want {
		t.Fatal(got)
	}
	for _, entry := range entries {
		if entry.Target.DisplayPath != filepath.Join(dir, "skills", entry.Name) {
			t.Fatal(entry)
		}
		switch entry.Name {
		case "alpha.md":
			if *entry.Size != 5 || entry.Version == nil {
				t.Fatal(entry)
			}
		case "broken-link":
			if entry.Version != nil {
				t.Fatal(entry)
			}
		case "dir-skill":
			if entry.Size != nil {
				t.Fatal(entry)
			}
		}
	}
	_, err = fs.ListDir(context.Background(), resolve(t, fs, "nope"))
	expectCode(t, err, "FS_NOT_FOUND")
	_, err = fs.ListDir(context.Background(), resolve(t, fs, "skills/alpha.md"))
	expectCode(t, err, "FS_NOT_DIRECTORY")
	_, err = fs.ListDir(abortedContext(), resolve(t, fs, "skills"))
	expectCode(t, err, "FS_ABORTED")
}

// --- writeText ---

func TestWriteTextGuards(t *testing.T) {
	fs, dir := setup(t, 0)
	ctx := context.Background()
	created, err := fs.WriteText(ctx, resolve(t, fs, "new.txt"), "hello", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil)
	if err != nil || created.Operation != "create" || created.Before != nil || created.After != "hello" || read(t, filepath.Join(dir, "new.txt")) != "hello" {
		t.Fatal(created, err)
	}
	_, err = fs.WriteText(ctx, resolve(t, fs, "new.txt"), "x", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil)
	expectCode(t, err, "FS_NOT_OBSERVED")

	target := resolve(t, fs, "new.txt")
	version := versionOf(t, fs, target)
	updated, err := fs.WriteText(ctx, target, "world", &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: version}, nil)
	if err != nil || updated.Operation != "update" || *updated.Before != "hello" || updated.Version != versionOf(t, fs, target) {
		t.Fatal(updated, err)
	}
	_, err = fs.WriteText(ctx, target, "again", &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: version}, nil)
	expectCode(t, err, "FS_STALE_VERSION")
	_ = os.Remove(filepath.Join(dir, "new.txt"))
	_, err = fs.WriteText(ctx, target, "again", &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: version}, nil)
	expectCode(t, err, "FS_STALE_VERSION")
	if _, statErr := os.Stat(filepath.Join(dir, "new.txt")); statErr == nil {
		t.Fatal("recreated")
	}
	_ = os.Mkdir(filepath.Join(dir, "d"), 0o755)
	_, err = fs.WriteText(ctx, resolve(t, fs, "d"), "x", nil, nil)
	expectCode(t, err, "FS_NOT_REGULAR_FILE")

	// Unconditional create and overwrite.
	if out, err := fs.WriteText(ctx, resolve(t, fs, "u.txt"), "1", nil, nil); err != nil || out.Operation != "create" {
		t.Fatal(out, err)
	}
	if out, err := fs.WriteText(ctx, resolve(t, fs, "u.txt"), "2", nil, nil); err != nil || out.Operation != "update" || *out.Before != "1" {
		t.Fatal(out, err)
	}
	// Aborted: nothing created.
	_, err = fs.WriteText(abortedContext(), resolve(t, fs, "aborted.txt"), "x", nil, nil)
	expectCode(t, err, "FS_ABORTED")
	if _, statErr := os.Stat(filepath.Join(dir, "aborted.txt")); statErr == nil {
		t.Fatal("created")
	}
	if fs.lockCount() != 0 {
		t.Fatal("locks retained")
	}
}

func TestWriteTextDiffBasis(t *testing.T) {
	fs, dir := setup(t, 16)
	ctx := context.Background()
	write(t, filepath.Join(dir, "crlf.txt"), "a\r\nb\r\n")
	out, _ := fs.WriteText(ctx, resolve(t, fs, "crlf.txt"), "a\r\nc\r\n", nil, nil)
	if *out.Before != "a\nb\n" || out.After != "a\nc\n" {
		t.Fatal(out)
	}
	_ = os.WriteFile(filepath.Join(dir, "bin.txt"), []byte("a\x00"), 0o644)
	if out, err := fs.WriteText(ctx, resolve(t, fs, "bin.txt"), "x", nil, nil); err != nil || out.Before != nil {
		t.Fatal(out, err)
	}
	_ = os.WriteFile(filepath.Join(dir, "bad.txt"), []byte{0xff}, 0o644)
	if out, _ := fs.WriteText(ctx, resolve(t, fs, "bad.txt"), "x", nil, nil); out.Before != nil {
		t.Fatal(out)
	}
	write(t, filepath.Join(dir, "big.txt"), strings.Repeat("x", 16))
	if out, _ := fs.WriteText(ctx, resolve(t, fs, "big.txt"), "x", nil, nil); out.Before != nil {
		t.Fatal(out)
	}
	write(t, filepath.Join(dir, "small.txt"), "x")
	if out, _ := fs.WriteText(ctx, resolve(t, fs, "small.txt"), strings.Repeat("y", 16), nil, nil); out.Before != nil {
		t.Fatal(out)
	}
	// UTF-8 byte length, not character count: 6 runes × 3 bytes = 18 bytes.
	if out, _ := fs.WriteText(ctx, resolve(t, fs, "small.txt"), strings.Repeat("你", 6), nil, nil); out.Before != nil {
		t.Fatal(out)
	}
	write(t, filepath.Join(dir, "both.txt"), "old")
	if out, _ := fs.WriteText(ctx, resolve(t, fs, "both.txt"), "new", nil, nil); out.Before == nil || *out.Before != "old" {
		t.Fatal(out)
	}
}

func TestCreateIfAbsentPreservesCompetitor(t *testing.T) {
	fs, dir := setup(t, 0)
	path := filepath.Join(dir, "race.txt")
	fs.Internals.InspectTemp = func(string, string) error { return os.WriteFile(path, []byte("competitor"), 0o644) }
	_, err := fs.WriteText(context.Background(), resolve(t, fs, "race.txt"), "mine", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil)
	expectCode(t, err, "FS_NOT_OBSERVED")
	if !strings.Contains(err.Error(), fmt.Sprintf("%q", path)) || read(t, path) != "competitor" {
		t.Fatal(err)
	}
	fs.Internals.InspectTemp = func(string, string) error { return os.Mkdir(filepath.Join(dir, "dir-race"), 0o755) }
	_, err = fs.WriteText(context.Background(), resolve(t, fs, "dir-race"), "mine", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil)
	expectCode(t, err, "FS_NOT_REGULAR_FILE")
	fs.Internals.InspectTemp = nil
	if runtime.GOOS != "windows" {
		_ = os.Symlink(filepath.Join(dir, "nowhere"), filepath.Join(dir, "dangling"))
		_, err = fs.WriteText(context.Background(), resolve(t, fs, "dangling"), "x", &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil)
		if err == nil {
			t.Fatal("dangling link replaced")
		}
		if target, _ := os.Readlink(filepath.Join(dir, "dangling")); target != filepath.Join(dir, "nowhere") {
			t.Fatal(target)
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmpdir") {
			t.Fatal("staging residue", entry.Name())
		}
	}
}

func TestConcurrentGuardedWritesOneWins(t *testing.T) {
	fs, dir := setup(t, 0)
	write(t, filepath.Join(dir, "c.txt"), "base")
	target := resolve(t, fs, "c.txt")
	version := versionOf(t, fs, target)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = fs.WriteText(context.Background(), target, fmt.Sprintf("writer %d!", i), &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: version}, nil)
		}()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatal(errs)
	}
	for _, err := range errs {
		if err != nil {
			expectCode(t, err, "FS_STALE_VERSION")
		}
	}
	// Write vs edit at the same version.
	version = versionOf(t, fs, target)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errs[0] = fs.WriteText(context.Background(), target, "rewritten", &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: version}, nil)
	}()
	go func() {
		defer wg.Done()
		_, errs[1] = fs.EditText(context.Background(), target, dshfs.FsEditRequest{OldString: "writer", NewString: "editor"}, &version, nil)
	}()
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatal(errs)
	}
}

func TestWriteBytes(t *testing.T) {
	fs, dir := setup(t, 0)
	ctx := context.Background()
	out, err := fs.WriteBytes(ctx, resolve(t, fs, "deep/x.bin"), []byte("a\r\n\x00"), nil, nil)
	if err != nil || out.Operation != "create" || read(t, filepath.Join(dir, "deep", "x.bin")) != "a\r\n\x00" {
		t.Fatal(out, err)
	}
	target := resolve(t, fs, "deep/x.bin")
	out, err = fs.WriteBytes(ctx, target, []byte("z"), &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: versionOf(t, fs, target)}, nil)
	if err != nil || out.Operation != "update" || out.Version != versionOf(t, fs, target) {
		t.Fatal(out, err)
	}
	_, err = fs.WriteBytes(ctx, target, []byte("z"), &dshfs.FsWriteIntent{Kind: "createIfAbsent"}, nil)
	expectCode(t, err, "FS_NOT_OBSERVED")
	_, err = fs.WriteBytes(ctx, resolve(t, fs, "deep"), []byte("z"), nil, nil)
	expectCode(t, err, "FS_NOT_REGULAR_FILE")
	_, err = fs.WriteBytes(abortedContext(), target, []byte("z"), nil, nil)
	expectCode(t, err, "FS_ABORTED")
}

// --- editText ---

func TestEditText(t *testing.T) {
	fs, dir := setup(t, 0)
	ctx := context.Background()
	path := filepath.Join(dir, "e.txt")
	write(t, path, "one\r\ntwo\r\ntwo\r\n")
	target := resolve(t, fs, "e.txt")
	version := versionOf(t, fs, target)
	_, err := fs.EditText(ctx, target, dshfs.FsEditRequest{OldString: "two", NewString: "2"}, &version, nil)
	expectCode(t, err, "FS_AMBIGUOUS_EDIT")
	_, err = fs.EditText(ctx, target, dshfs.FsEditRequest{OldString: "zzz", NewString: "2"}, &version, nil)
	expectCode(t, err, "FS_EDIT_NOT_FOUND")
	out, err := fs.EditText(ctx, target, dshfs.FsEditRequest{OldString: "one\r\n", NewString: "1\n"}, &version, nil)
	if err != nil || out.Before != "one\ntwo\ntwo\n" || out.After != "1\ntwo\ntwo\n" || read(t, path) != "1\r\ntwo\r\ntwo\r\n" {
		t.Fatal(out, err)
	}
	// Stale guard before literal matching.
	_, err = fs.EditText(ctx, target, dshfs.FsEditRequest{OldString: "nope", NewString: "x"}, &version, nil)
	expectCode(t, err, "FS_STALE_VERSION")
	// Follow-up with the refreshed version proceeds; replaceAll.
	if _, err := fs.EditText(ctx, target, dshfs.FsEditRequest{OldString: "two", NewString: "2", ReplaceAll: true}, &out.Version, nil); err != nil || read(t, path) != "1\r\n2\r\n2\r\n" {
		t.Fatal(err)
	}
	// Unconditional edit.
	if _, err := fs.EditText(ctx, target, dshfs.FsEditRequest{OldString: "1", NewString: "one"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	_, err = fs.EditText(ctx, resolve(t, fs, "missing"), dshfs.FsEditRequest{OldString: "a", NewString: "b"}, nil, nil)
	expectCode(t, err, "FS_STALE_VERSION")
	_, err = fs.EditText(ctx, resolve(t, fs, "."), dshfs.FsEditRequest{OldString: "a", NewString: "b"}, nil, nil)
	expectCode(t, err, "FS_NOT_REGULAR_FILE")
	_ = os.WriteFile(filepath.Join(dir, "bad"), []byte{'a', 0xff}, 0o644)
	_, err = fs.EditText(ctx, resolve(t, fs, "bad"), dshfs.FsEditRequest{OldString: "a", NewString: "b"}, nil, nil)
	expectCode(t, err, "FS_NOT_TEXT")
	before := read(t, path)
	_, err = fs.EditText(abortedContext(), target, dshfs.FsEditRequest{OldString: "one", NewString: "x"}, nil, nil)
	expectCode(t, err, "FS_ABORTED")
	if read(t, path) != before {
		t.Fatal("rewritten")
	}
}

func TestApplyLiteralEditAndLineEndings(t *testing.T) {
	if out, _ := ApplyLiteralEdit("a b a", "b", "c", false, "f"); out.Content != "a c a" || out.Replacements != 1 {
		t.Fatal(out)
	}
	_, err := ApplyLiteralEdit("abc", "", "x", false, "f")
	expectCode(t, err, "FS_EDIT_NOT_FOUND")
	_, err = ApplyLiteralEdit("a a", "a", "b", false, "f")
	if err == nil || err.Error() != `old_string matched 2 times in "f"; provide a more specific old_string or set replace_all to true` {
		t.Fatal(err)
	}
	if out, _ := ApplyLiteralEdit("x\ny\n", "x\r\ny", "z\r\n", false, "f"); out.Content != "z\n\n" {
		t.Fatal(out)
	}
	if RestoreLineEndings("a\nb\r\n", "CRLF") != "a\r\nb\r\n" || detectLineEndings("a\r\nb\r\nc\n") != "CRLF" || detectLineEndings("a\nb\r\n") != "LF" {
		t.Fatal("line endings")
	}
}

// --- write atomics ---

func TestWriteFileAtomicStagingSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := tempDir(t)
	path := filepath.Join(dir, "out.txt")
	var observed bool
	err := WriteFileAtomic(context.Background(), path, []byte("data"), nil, &FsIoInternals{
		InspectTemp: func(stagingDir, tempPath string) error {
			stagingInfo, _ := os.Stat(stagingDir)
			tempInfo, _ := os.Stat(tempPath)
			observed = stagingInfo.Mode().Perm() == 0o700 && tempInfo.Mode().Perm() == 0o600 && read(t, tempPath) == "data"
			return nil
		},
	}, WriteOptions{})
	if err != nil || !observed || read(t, path) != "data" {
		t.Fatal(err, observed)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatal(entries)
	}
	// A pre-existing staging path is never clobbered.
	_ = os.Mkdir(filepath.Join(dir, "fixed.tmpdir"), 0o700)
	err = WriteFileAtomic(context.Background(), path, []byte("x"), nil, &FsIoInternals{TempDirName: func(string) string { return "fixed.tmpdir" }}, WriteOptions{})
	expectCode(t, err, "FS_IO_ERROR")
	// A failed rename cleans the staging dir.
	err = WriteFileAtomic(context.Background(), filepath.Join(dir, "nested"), []byte("x"), nil, &FsIoInternals{
		InspectTemp: func(string, string) error { return os.MkdirAll(filepath.Join(dir, "nested", "child"), 0o755) },
	}, WriteOptions{})
	if err == nil {
		t.Fatal("rename onto a non-empty directory succeeded")
	}
	entries, _ = os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmpdir") && entry.Name() != "fixed.tmpdir" {
			t.Fatal("staging residue", entry.Name())
		}
	}
	// A regular file blocking the parent path is FS_IO_ERROR.
	write(t, filepath.Join(dir, "blocker"), "x")
	err = WriteFileAtomic(context.Background(), filepath.Join(dir, "blocker", "child.txt"), []byte("x"), nil, nil, WriteOptions{})
	expectCode(t, err, "FS_IO_ERROR")
}

func TestWriteFileAtomicWindowsBoundaries(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "target.txt")
	write(t, path, "old")
	var calls []string
	internals := &FsIoInternals{
		Platform: "win32",
		CopyFileDacl: func(source, destination string) error {
			calls = append(calls, "dacl:"+filepath.Base(source))
			return nil
		},
		ReplaceFile: func(replaced, replacement string) error {
			calls = append(calls, "replace")
			return os.Rename(replacement, replaced)
		},
	}
	mode := uint32(0o644)
	if err := WriteFileAtomic(context.Background(), path, []byte("new"), &mode, internals, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "dacl:target.txt,replace" || read(t, path) != "new" {
		t.Fatal(calls)
	}
	calls = nil
	if err := WriteFileAtomic(context.Background(), filepath.Join(dir, "fresh.txt"), []byte("x"), nil, internals, WriteOptions{}); err != nil || len(calls) != 0 {
		t.Fatal(err, calls)
	}
	// A vanished target is recreated with the protected temp.
	internals.ReplaceFile = func(string, string) error {
		return &os.PathError{Op: "ReplaceFileW", Path: path, Err: os.ErrNotExist}
	}
	if err := WriteFileAtomic(context.Background(), path, []byte("again"), &mode, internals, WriteOptions{}); err != nil || read(t, path) != "again" {
		t.Fatal(err)
	}
	internals.ReplaceFile = func(string, string) error { return &os.PathError{Op: "ReplaceFileW", Path: path, Err: syscall.EIO} }
	err := WriteFileAtomic(context.Background(), path, []byte("fail"), &mode, internals, WriteOptions{})
	expectCode(t, err, "FS_IO_ERROR")
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmpdir") {
			t.Fatal("staging residue")
		}
	}
	// Move publication with a source mode does not mark the destination existing.
	no := false
	calls = nil
	internals.ReplaceFile = func(string, string) error { calls = append(calls, "replace"); return nil }
	if err := WriteFileAtomic(context.Background(), filepath.Join(dir, "moved.txt"), []byte("m"), &mode, internals, WriteOptions{ExistingDestination: &no}); err != nil || len(calls) != 0 {
		t.Fatal(err, calls)
	}
}

func TestGuardedCreateFailures(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "x")
	linkErr := &os.LinkError{Op: "link", Old: "a", New: path, Err: syscall.EIO}
	err := WriteFileAtomic(context.Background(), path, []byte("x"), nil, &FsIoInternals{LinkFile: func(string, string) error { return linkErr }}, WriteOptions{CreateIfAbsent: true})
	expectCode(t, err, "FS_IO_ERROR")
	err = WriteFileAtomic(context.Background(), path, []byte("x"), nil, &FsIoInternals{
		LinkFile: func(string, string) error { return linkErr },
		InspectPublicationTarget: func(string) (os.FileInfo, error) {
			return nil, &os.PathError{Op: "lstat", Path: path, Err: syscall.EACCES}
		},
	}, WriteOptions{CreateIfAbsent: true})
	expectCode(t, err, "FS_IO_ERROR")
	exist := &os.LinkError{Op: "link", Old: "a", New: path, Err: os.ErrExist}
	err = WriteFileAtomic(context.Background(), path, []byte("x"), nil, &FsIoInternals{LinkFile: func(string, string) error { return exist }}, WriteOptions{CreateIfAbsent: true})
	expectCode(t, err, "FS_NOT_OBSERVED")
	// Post-commit staging cleanup failure does not fail the write.
	err = WriteFileAtomic(context.Background(), path, []byte("x"), nil, &FsIoInternals{RemoveStagingDir: func(string) error { return errors.New("busy") }}, WriteOptions{CreateIfAbsent: true})
	if err != nil || read(t, path) != "x" {
		t.Fatal(err)
	}
}

func TestReadTextForDiff(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "d.txt")
	write(t, path, "a\r\nb")
	if basis, err := ReadTextForDiff(context.Background(), path, 5); err != nil || basis == nil || *basis != "a\nb" {
		t.Fatal(basis, err)
	}
	if basis, _ := ReadTextForDiff(context.Background(), path, 4); basis != nil {
		t.Fatal(*basis)
	}
	if basis, err := ReadTextForDiff(context.Background(), filepath.Join(dir, "gone"), 100); basis != nil || err != nil {
		t.Fatal(basis, err)
	}
	if basis, err := ReadTextForDiff(context.Background(), dir, 100); basis != nil || err != nil {
		t.Fatal(basis, err)
	}
	_, err := ReadTextForDiff(abortedContext(), path, 100)
	expectCode(t, err, "FS_ABORTED")
}

// --- patch / delete / move ---

func hunks(t *testing.T, old, replacement, anchor string) []fspatch.PatchHunk {
	t.Helper()
	header := "@@"
	if anchor != "" {
		header = "@@ " + anchor
	}
	operations, err := fspatch.ParsePatch("*** Begin Patch\n*** Update File: a\n" + header + "\n-" + old + "\n+" + replacement + "\n*** End Patch")
	if err != nil {
		t.Fatal(err)
	}
	var out []fspatch.PatchHunk
	for _, hunk := range operations[0].Hunks {
		out = append(out, *hunk)
	}
	return out
}

func TestPatchText(t *testing.T) {
	for _, ending := range []string{"\n", "\r\n"} {
		fs, dir := setup(t, 1024)
		write(t, filepath.Join(dir, "a"), "old"+ending+"tail"+ending)
		target := resolve(t, fs, "a")
		version := versionOf(t, fs, target)
		out, err := fs.PatchText(context.Background(), target, hunks(t, "old", "new", ""), &version, nil)
		if err != nil || out.Before != "old\ntail\n" || out.After != "new\ntail\n" || out.Version != versionOf(t, fs, target) || read(t, filepath.Join(dir, "a")) != "new"+ending+"tail"+ending {
			t.Fatal(out, err)
		}
	}
	fs, dir := setup(t, 1024)
	write(t, filepath.Join(dir, "a"), "original\n")
	for _, anchor := range []string{"", "missing"} {
		_, err := fs.PatchText(context.Background(), resolve(t, fs, "a"), hunks(t, "old", "new", anchor), nil, nil)
		expectCode(t, err, "FS_PATCH_MISMATCH")
		stage := "oldLines"
		if anchor != "" {
			stage = "context"
		}
		if !strings.Contains(err.Error(), "hunk at patch line 3 ("+stage+")") {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dir, "b"), "old\n")
	ctx, cancel := context.WithCancel(context.Background())
	fs.Internals.InspectTemp = func(string, string) error { cancel(); return nil }
	_, err := fs.PatchText(ctx, resolve(t, fs, "b"), hunks(t, "old", "new", ""), nil, nil)
	expectCode(t, err, "FS_ABORTED")
	if read(t, filepath.Join(dir, "b")) != "old\n" {
		t.Fatal("published")
	}
}

func TestSourceGuards(t *testing.T) {
	for _, operation := range []string{"patch", "delete", "move"} {
		fs, dir := setup(t, 1024)
		write(t, filepath.Join(dir, "destination"), "untouched")
		destination := resolve(t, fs, "destination")
		run := func(target dshfs.FsTarget, expected *dshfs.FsVersion) error {
			var err error
			switch operation {
			case "patch":
				_, err = fs.PatchText(context.Background(), target, hunks(t, "old", "new", ""), expected, nil)
			case "delete":
				_, err = fs.DeleteFile(context.Background(), target, expected, nil)
			default:
				_, err = fs.MoveFile(context.Background(), target, destination, dshfs.MoveOptions{ExpectedSource: expected}, nil)
			}
			return err
		}
		old := dshfs.FsVersion("old")
		expectCode(t, run(resolve(t, fs, "missing"), nil), "FS_STALE_VERSION")
		expectCode(t, run(resolve(t, fs, "missing"), &old), "FS_STALE_VERSION")
		_ = os.Mkdir(filepath.Join(dir, "directory"), 0o755)
		expectCode(t, run(resolve(t, fs, "directory"), nil), "FS_NOT_REGULAR_FILE")
		write(t, filepath.Join(dir, "a"), "old\n")
		stale := dshfs.FsVersion("stale")
		expectCode(t, run(resolve(t, fs, "a"), &stale), "FS_STALE_VERSION")
		if read(t, filepath.Join(dir, "a")) != "old\n" || read(t, filepath.Join(dir, "destination")) != "untouched" {
			t.Fatal(operation)
		}
	}
}

func TestDeleteFile(t *testing.T) {
	cases := []struct {
		content string
		limit   float64
		before  *string
	}{{"old\r\n", 1024, ptr("old\n")}, {"abcd", 4, nil}, {"abcde", 4, nil}, {"\x00binary", 1024, nil}}
	for _, c := range cases {
		fs, dir := setup(t, c.limit)
		write(t, filepath.Join(dir, "a"), c.content)
		target := resolve(t, fs, "a")
		version := versionOf(t, fs, target)
		out, err := fs.DeleteFile(context.Background(), target, &version, nil)
		if err != nil || (out.Before == nil) != (c.before == nil) || (c.before != nil && *out.Before != *c.before) {
			t.Fatal(c, out, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "a")); !os.IsNotExist(err) {
			t.Fatal("not removed")
		}
	}
	for code, want := range map[syscall.Errno]string{syscall.EACCES: "FS_PERMISSION_DENIED", syscall.EPERM: "FS_PERMISSION_DENIED", syscall.EIO: "FS_IO_ERROR"} {
		fs, dir := setup(t, 1024)
		write(t, filepath.Join(dir, "a"), "old")
		fs.Internals.RemoveFile = func(path string) error { return &os.PathError{Op: "unlink", Path: path, Err: code} }
		_, err := fs.DeleteFile(context.Background(), resolve(t, fs, "a"), nil, nil)
		if runtime.GOOS != "windows" {
			expectCode(t, err, want)
		}
		if read(t, filepath.Join(dir, "a")) != "old" {
			t.Fatal("removed")
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestMoveFile(t *testing.T) {
	for _, exists := range []bool{false, true} {
		fs, dir := setup(t, 1024)
		write(t, filepath.Join(dir, "a"), "old\r\ntail\r\n")
		destination := resolve(t, fs, "nested/b")
		_ = os.Mkdir(filepath.Join(dir, "nested"), 0o755)
		if exists {
			write(t, filepath.Join(dir, "nested", "b"), "destination\n")
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(filepath.Join(dir, "a"), 0o640)
		}
		source := resolve(t, fs, "a")
		sourceVersion := versionOf(t, fs, source)
		expected := &dshfs.FsWriteIntent{Kind: "createIfAbsent"}
		if exists {
			expected = &dshfs.FsWriteIntent{Kind: "replaceIfVersion", Version: versionOf(t, fs, destination)}
		}
		out, err := fs.MoveFile(context.Background(), source, destination, dshfs.MoveOptions{ExpectedSource: &sourceVersion, ExpectedDestination: expected}, nil)
		if err != nil || !out.SourceDeleted || *out.SourceBefore != "old\ntail\n" || out.Destination.After != "old\ntail\n" || out.Destination.Version != versionOf(t, fs, destination) {
			t.Fatal(out, err)
		}
		if exists && (out.Destination.Operation != "update" || *out.Destination.Before != "destination\n") || !exists && (out.Destination.Operation != "create" || out.Destination.Before != nil) {
			t.Fatal(out.Destination)
		}
		if read(t, filepath.Join(dir, "nested", "b")) != "old\r\ntail\r\n" {
			t.Fatal("content")
		}
		if info, _ := os.Stat(filepath.Join(dir, "nested", "b")); runtime.GOOS != "windows" && info.Mode().Perm() != 0o640 {
			t.Fatal(info.Mode())
		}
	}
	fs, dir := setup(t, 16)
	text := strings.Repeat("x", 32) + "\n"
	write(t, filepath.Join(dir, "large"), text)
	out, err := fs.MoveFile(context.Background(), resolve(t, fs, "large"), resolve(t, fs, "moved"), dshfs.MoveOptions{}, nil)
	if err != nil || out.SourceBefore != nil || out.Destination.Before != nil || read(t, filepath.Join(dir, "moved")) != text {
		t.Fatal(out, err)
	}
	// Patched move with missing parents.
	write(t, filepath.Join(dir, "p"), "old\n")
	out, err = fs.MoveFile(context.Background(), resolve(t, fs, "p"), resolve(t, fs, "x/y/z"), dshfs.MoveOptions{Hunks: hunks(t, "old", "new", "")}, nil)
	if err != nil || read(t, filepath.Join(dir, "x", "y", "z")) != "new\n" {
		t.Fatal(out, err)
	}
	// Same identity.
	_, err = fs.MoveFile(context.Background(), resolve(t, fs, "moved"), resolve(t, fs, "moved"), dshfs.MoveOptions{}, nil)
	expectCode(t, err, "FS_SAME_TARGET")
	// Source removal failure after publication.
	write(t, filepath.Join(dir, "keep"), "k")
	fs.Internals.RemoveFile = func(path string) error { return &os.PathError{Op: "unlink", Path: path, Err: syscall.EIO} }
	out, err = fs.MoveFile(context.Background(), resolve(t, fs, "keep"), resolve(t, fs, "copy"), dshfs.MoveOptions{}, nil)
	if err != nil || out.SourceDeleted || out.SourceFailure == nil || out.SourceFailure.Code != "FS_IO_ERROR" || read(t, filepath.Join(dir, "copy")) != "k" {
		t.Fatal(out, err)
	}
}

func TestOppositeMovesDoNotDeadlock(t *testing.T) {
	fs, dir := setup(t, 1024)
	write(t, filepath.Join(dir, "a"), "a")
	write(t, filepath.Join(dir, "b"), "b")
	a, b := resolve(t, fs, "a"), resolve(t, fs, "b")
	var wg sync.WaitGroup
	for _, pair := range [][2]dshfs.FsTarget{{a, b}, {b, a}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = fs.MoveFile(context.Background(), pair[0], pair[1], dshfs.MoveOptions{}, nil)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock")
	}
	if fs.lockCount() != 0 {
		t.Fatal("locks retained")
	}
}

// --- watch ---

type fakeWatch struct {
	root     string
	options  fswatch.Options
	onEvent  func(fswatch.Event, string)
	onError  func(error)
	closed   bool
	startErr error
}

func installFakeWatch(t *testing.T, fake *fakeWatch) {
	previous := watchFunc
	t.Cleanup(func() { watchFunc = previous })
	watchFunc = func(root string, options fswatch.Options, onEvent func(fswatch.Event, string), onError func(error)) (func() error, error) {
		fake.root, fake.options, fake.onEvent, fake.onError = root, options, onEvent, onError
		if fake.startErr != nil {
			fake.closed = true
			return nil, fake.startErr
		}
		return func() error { fake.closed = true; return nil }, nil
	}
}

func TestWatchFileFiltersParentEntries(t *testing.T) {
	fs, dir := setup(t, 0)
	write(t, filepath.Join(dir, "file.txt"), "x")
	fake := &fakeWatch{}
	installFakeWatch(t, fake)
	var calls []error
	closeWatch, err := fs.Watch(context.Background(), resolve(t, fs, "file.txt"), func(err error) { calls = append(calls, err) })
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "file.txt")
	if fake.root != dir || fake.options.Depth != 0 {
		t.Fatal(fake)
	}
	if fake.options.Ignored(dir) || fake.options.Ignored(path) || !fake.options.Ignored(filepath.Join(dir, "unrelated.txt")) {
		t.Fatal("filter")
	}
	fake.onEvent(fswatch.AddDir, dir)
	fake.onEvent(fswatch.Change, filepath.Join(dir, "unrelated.txt"))
	if len(calls) != 0 {
		t.Fatal(calls)
	}
	fake.onEvent(fswatch.Change, path)
	if len(calls) != 1 || calls[0] != nil {
		t.Fatal(calls)
	}
	failure := errors.New("watch failed")
	fake.onError(failure)
	if len(calls) != 2 || calls[1] != failure {
		t.Fatal(calls)
	}
	_ = closeWatch()
	if !fake.closed {
		t.Fatal("not closed")
	}
}

func TestWatchDirectoryAndCancellation(t *testing.T) {
	fs, dir := setup(t, 0)
	fake := &fakeWatch{}
	installFakeWatch(t, fake)
	var calls int
	closeWatch, err := fs.Watch(context.Background(), resolve(t, fs, "."), func(error) { calls++ })
	if err != nil || fake.root != dir || fake.options.Ignored(filepath.Join(dir, "child.txt")) {
		t.Fatal(err)
	}
	fake.onEvent(fswatch.Change, filepath.Join(dir, "child.txt"))
	if calls != 1 {
		t.Fatal(calls)
	}
	_ = closeWatch()
	fake.root = ""
	if _, err := fs.Watch(abortedContext(), resolve(t, fs, "."), func(error) {}); err == nil || fake.root != "" {
		t.Fatal("cancelled watch acquired a watcher")
	}
	fake.startErr = errors.New("watch failed")
	var reported error
	if _, err := fs.Watch(context.Background(), resolve(t, fs, "."), func(err error) { reported = err }); err != fake.startErr || reported != fake.startErr {
		t.Fatal(err, reported)
	}
}

func TestWatchRealFile(t *testing.T) {
	fs, dir := setup(t, 0)
	path := filepath.Join(dir, "live.txt")
	write(t, path, "one")
	changed := make(chan struct{}, 8)
	closeWatch, err := fs.Watch(context.Background(), resolve(t, fs, "live.txt"), func(err error) {
		if err == nil {
			changed <- struct{}{}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeWatch()
	write(t, filepath.Join(dir, "sibling.txt"), "noise")
	write(t, path, "two!")
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no change observed")
	}
}

func TestDisposalWithdrawsService(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cordis.Get(root, dshfs.Key); !ok {
		t.Fatal("missing")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := cordis.Get(root, dshfs.Key); ok {
		t.Fatal("still provided")
	}
}

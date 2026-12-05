// Go-only test fixture: a local-disk FileSystem standing in for DSH
// `@deepseek-ai/dsh-fs-local` (LocalFileSystem) — realpath target keys,
// unresolved display paths, dev:ino:size:mtime:ctime versions, sorted
// listings, streaming UTF-8 decoding, and a polling watcher.

package workspacefiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type localFS struct {
	// FileSystem supplies the members these tests never call (nil).
	dshfs.FileSystem
	cwd string
	// chunk is the streamText chunk size.
	chunk int
	// noSize hides sizes (a backend without size reports).
	noSize bool
	// watchErr fails Watch when set.
	watchErr error
	mu       sync.Mutex
	watches  int
}

func fsError(message, code string) error { return dsherror.Named("FsError", message, code, nil) }

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, _ := os.UserHomeDir()
		return home + path[1:]
	}
	return path
}

func (l *localFS) display(cwd, path string) string {
	if cwd == "" {
		cwd = l.cwd
	}
	raw := path
	if !filepath.IsAbs(path) {
		raw = cwd + "/" + path
	}
	for _, segment := range strings.Split(raw, "/") {
		if segment == ".." {
			return raw
		}
	}
	return filepath.Clean(raw)
}

func (l *localFS) Resolve(ctx context.Context, path string, opts dshfs.ResolveOptions) (FsTarget, error) {
	cwd := opts.Cwd
	if ctx.Err() != nil {
		return FsTarget{}, fsError("resolve aborted", "FS_ABORTED")
	}
	if strings.TrimSpace(path) == "" {
		return FsTarget{}, fsError("file_path must be a non-empty string", "FS_NOT_FOUND")
	}
	display := l.display(cwd, expandHome(path))
	if real, err := filepath.EvalSymlinks(display); err == nil {
		abs, _ := filepath.Abs(real)
		return FsTarget{TargetKey: dshfs.FsTargetKey(abs), DisplayPath: display}, nil
	}
	missing := []string{filepath.Base(display)}
	ancestor := filepath.Dir(display)
	for {
		if real, err := filepath.EvalSymlinks(ancestor); err == nil {
			return FsTarget{TargetKey: dshfs.FsTargetKey(filepath.Join(append([]string{real}, missing...)...)), DisplayPath: display}, nil
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return FsTarget{TargetKey: dshfs.FsTargetKey(display), DisplayPath: display}, nil
		}
		missing = append([]string{filepath.Base(ancestor)}, missing...)
		ancestor = parent
	}
}

func (l *localFS) ProcessPath(target FsTarget) string { return string(target.TargetKey) }

func (l *localFS) FileURL(target FsTarget) string {
	return (&url.URL{Scheme: "file", Path: string(target.TargetKey)}).String()
}

func (l *localFS) Contains(parent, child FsTarget) bool {
	rel, err := filepath.Rel(string(parent.TargetKey), string(child.TargetKey))
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel)))
}

func typeOf(info fs.FileInfo) string {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return "symlink"
	case info.Mode().IsRegular():
		return "file"
	case info.IsDir():
		return "directory"
	}
	return "other"
}

func (l *localFS) size(info fs.FileInfo) *int64 {
	if l.noSize {
		return nil
	}
	size := info.Size()
	return &size
}

func absent(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) }

func (l *localFS) Stat(ctx context.Context, target FsTarget) (*FsInfo, error) {
	if ctx.Err() != nil {
		return nil, fsError("stat aborted", "FS_ABORTED")
	}
	info, err := os.Stat(string(target.TargetKey))
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return &FsInfo{Version: dshfs.FsVersion(versionOf(info)), Type: typeOf(info), Size: l.size(info)}, nil
}

func (l *localFS) Lstat(ctx context.Context, path string, opts dshfs.ResolveOptions) (*FsPathInfo, error) {
	cwd := opts.Cwd
	if ctx.Err() != nil {
		return nil, fsError("lstat aborted", "FS_ABORTED")
	}
	if strings.TrimSpace(path) == "" {
		return nil, fsError("file_path must be a non-empty string", "FS_NOT_FOUND")
	}
	info, err := os.Lstat(l.display(cwd, expandHome(path)))
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return &FsPathInfo{Version: dshfs.FsVersion(versionOf(info)), Type: typeOf(info), Size: l.size(info)}, nil
}

func (l *localFS) StreamText(ctx context.Context, target FsTarget) (iter.Seq2[string, error], error) {
	return func(yield func(string, error) bool) {
		file, err := os.Open(string(target.TargetKey))
		if err != nil {
			yield("", err)
			return
		}
		defer file.Close()
		size := l.chunk
		if size == 0 {
			size = 4096
		}
		buffer := make([]byte, size)
		var pending []byte
		for {
			n, err := file.Read(buffer)
			pending = append(pending, buffer[:n]...)
			// Keep an incomplete trailing rune for the next chunk.
			cut := len(pending)
			for i := 1; i <= 3 && i <= len(pending); i++ {
				if utf8.RuneStart(pending[len(pending)-i]) {
					if !utf8.FullRune(pending[len(pending)-i:]) && err == nil {
						cut = len(pending) - i
					}
					break
				}
			}
			text := pending[:cut]
			if !utf8.Valid(text) {
				yield("", fsError(fmt.Sprintf("cannot read %q: not UTF-8 text", target.DisplayPath), "FS_NOT_TEXT"))
				return
			}
			if len(text) > 0 && !yield(string(text), nil) {
				return
			}
			pending = append([]byte(nil), pending[cut:]...)
			if err == io.EOF {
				if len(pending) > 0 {
					yield("", fsError(fmt.Sprintf("cannot read %q: not UTF-8 text", target.DisplayPath), "FS_NOT_TEXT"))
				}
				return
			}
			if err != nil {
				yield("", err)
				return
			}
		}
	}, nil
}

func (l *localFS) ReadBytes(_ context.Context, target FsTarget, maxBytes int64) ([]byte, error) {
	data, err := os.ReadFile(string(target.TargetKey))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fsError(fmt.Sprintf("cannot read %q: larger than %d bytes", target.DisplayPath, maxBytes), "FS_TOO_LARGE")
	}
	return data, nil
}

func (l *localFS) ReadByteRange(_ context.Context, target FsTarget, window dshfs.ByteRange) ([]byte, error) {
	offset, length := window.Offset, window.Length
	file, err := os.Open(string(target.TargetKey))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	buffer := make([]byte, length)
	n, err := file.ReadAt(buffer, offset)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return buffer[:n], nil
}

func (l *localFS) ListDir(ctx context.Context, target FsTarget) ([]FsDirEntry, error) {
	entries, err := os.ReadDir(string(target.TargetKey))
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	out := make([]FsDirEntry, 0, len(entries))
	for _, entry := range entries {
		child, err := l.Resolve(ctx, entry.Name(), dshfs.ResolveOptions{Cwd: string(target.TargetKey)})
		if err != nil {
			return nil, err
		}
		child.DisplayPath = l.display(target.DisplayPath, entry.Name())
		item := FsDirEntry{Name: entry.Name(), Type: "other", Target: child}
		if info, err := os.Stat(string(child.TargetKey)); err == nil {
			version := dshfs.FsVersion(versionOf(info))
			item.Type, item.Version = typeOf(info), &version
			if item.Type == "file" {
				item.Size = l.size(info)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func (l *localFS) Watch(ctx context.Context, target FsTarget, changed func(error)) (func() error, error) {
	if l.watchErr != nil {
		return nil, l.watchErr
	}
	l.mu.Lock()
	l.watches++
	l.mu.Unlock()
	snapshot := func() string {
		info, err := os.Stat(string(target.TargetKey))
		if err != nil {
			return "absent"
		}
		version := versionOf(info)
		if info.IsDir() {
			entries, _ := os.ReadDir(string(target.TargetKey))
			for _, entry := range entries {
				version += "|" + entry.Name()
			}
		}
		return version
	}
	last := snapshot()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if next := snapshot(); next != last {
					last = next
					changed(nil)
				}
			}
		}
	}()
	var once sync.Once
	return func() error {
		once.Do(func() {
			close(stop)
			<-done
			l.mu.Lock()
			l.watches--
			l.mu.Unlock()
		})
		return nil
	}, nil
}

func (l *localFS) openWatches() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.watches
}

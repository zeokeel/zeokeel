// Port of DSH packages/api/workspace-files/tests/changes.spec.ts (selected
// cases).

package workspacefiles

import (
	"context"
	"errors"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type followRun struct {
	frames chan WorkspaceFileWatchFrame
	done   chan error
	cancel context.CancelFunc
}

func follow(service *WorkspaceFiles, scope *WorkspaceFileScope, path string) *followRun {
	signal, cancel := context.WithCancel(bg())
	run := &followRun{frames: make(chan WorkspaceFileWatchFrame, 16), done: make(chan error, 1), cancel: cancel}
	go func() {
		run.done <- service.Changes(signal, scope, path, func(frame WorkspaceFileWatchFrame) error {
			select {
			case run.frames <- frame:
				return nil
			case <-signal.Done():
				return signal.Err()
			}
		})
	}()
	return run
}

func (r *followRun) next(t *testing.T) WorkspaceFileWatchFrame {
	t.Helper()
	select {
	case frame := <-r.frames:
		return frame
	case err := <-r.done:
		t.Fatalf("generation ended: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no frame")
	}
	return WorkspaceFileWatchFrame{}
}

func (r *followRun) end(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("generation did not end")
	}
	return nil
}

func TestChangesTargetFrames(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	path := h.write("a.txt", "one")
	run := follow(service, h.scope, "a.txt")
	if frame := run.next(t); frame.Kind != "ready" {
		t.Fatal(frame)
	}
	// An instrumented observation of another target is filtered, even when
	// its display path matches.
	h.ctx.Emit(EventFsObserved, FsTarget{TargetKey: dshfs.FsTargetKey(path + ".other"), DisplayPath: path}, nil)
	h.ctx.Emit(EventFsObserved, FsTarget{TargetKey: dshfs.FsTargetKey(path), DisplayPath: path}, map[string]any{"kind": "present"})
	frame := run.next(t)
	stat, _ := service.Stat(bg(), h.scope, "a.txt")
	if frame.Kind != "change" || frame.Change.AbsolutePath != path || frame.Change.Version != stat.Version || frame.Change.Absent {
		t.Fatal(frame)
	}
	// The polling watcher reports a deletion as absence.
	_ = os.Remove(path)
	for {
		frame = run.next(t)
		if frame.Change != nil && frame.Change.Absent {
			break
		}
	}
	run.cancel()
	if err := run.end(t); err != nil {
		t.Fatal(err)
	}
	if n := h.fs.openWatches(); n != 0 {
		t.Fatalf("%d watches left open", n)
	}
}

func TestChangesBackendsAndAccess(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	h.write("a.txt", "one")
	h.fs.watchErr = errors.New("watching is not supported")
	err := follow(service, h.scope, "a.txt").end(t)
	if code, details := failureOf(t, err); code != CodeWatchUnsupported || err.Error() != "watching is not supported" || details["path"] != "a.txt" {
		t.Fatal(err, details)
	}
	h.fs.watchErr = nil
	err = follow(service, h.scope, h.outside).end(t)
	if code, _ := failureOf(t, err); code != CodeOutsideWorkspace || err.Error() != "Directory is outside the workspace" {
		t.Fatal(err)
	}
	if n := h.fs.openWatches(); n != 0 {
		t.Fatalf("%d watches opened", n)
	}
	err = follow(service, h.scope, "~").end(t)
	if code, _ := failureOf(t, err); code != CodeOutsideWorkspace {
		t.Fatal(err)
	}
	// A directory whose path descends from the workspace through a link.
	h.symlink(h.outside, filepath.Join(h.workspace, "escape"))
	run := follow(service, h.scope, "escape")
	if frame := run.next(t); frame.Kind != "ready" {
		t.Fatal(frame)
	}
	h.write(filepath.Join(h.outside, "new.txt"), "x")
	if frame := run.next(t); frame.Kind != "change" || frame.Change.AbsolutePath != h.outside {
		t.Fatal(frame)
	}
	run.cancel()
	_ = run.end(t)
	// An outside file under the same read authority; its creation is observed.
	missing := filepath.Join(h.outside, "later.txt")
	run = follow(service, h.scope, missing)
	if frame := run.next(t); frame.Kind != "ready" {
		t.Fatal(frame)
	}
	h.write(missing, "now")
	if frame := run.next(t); frame.Change == nil || frame.Change.Absent || frame.Change.AbsolutePath != missing {
		t.Fatal(frame)
	}
	run.cancel()
	_ = run.end(t)
}

// failingWatchFS reports a watcher callback failure right after acquiring it.
type failingWatchFS struct {
	*localFS
	closed chan struct{}
}

func (f *failingWatchFS) Watch(ctx context.Context, target FsTarget, changed func(error)) (func() error, error) {
	unwatch, err := f.localFS.Watch(ctx, target, changed)
	if err != nil {
		return nil, err
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		changed(errors.New("watcher crashed"))
	}()
	return func() error {
		defer close(f.closed)
		return unwatch()
	}, nil
}

func TestChangesWatcherFailure(t *testing.T) {
	h := openWorkspace(t)
	fs := &failingWatchFS{localFS: h.fs, closed: make(chan struct{})}
	service, err := New(h.ctx, fs, defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	h.write("a.txt", "one")
	run := follow(service, h.scope, "a.txt")
	if frame := run.next(t); frame.Kind != "ready" {
		t.Fatal(frame)
	}
	if err := run.end(t); err == nil || err.Error() != "watcher crashed" {
		t.Fatal(err)
	}
	select {
	case <-fs.closed:
	default:
		t.Fatal("watcher not closed before the failure was reported")
	}
}

func TestChangesCancellationAndDisposal(t *testing.T) {
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	h.write("a.txt", "one")
	cancelled, cancel := context.WithCancel(bg())
	cancel()
	if err := service.Changes(cancelled, h.scope, "a.txt", func(WorkspaceFileWatchFrame) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if n := h.fs.openWatches(); n != 0 {
		t.Fatal(n)
	}
	// Queued invalidations are dropped when cancelled after ready.
	run := follow(service, h.scope, "a.txt")
	run.next(t)
	run.cancel()
	if err := run.end(t); err != nil {
		t.Fatal(err)
	}
	// Fiber disposal closes every open generation and its watcher.
	first, second := follow(service, h.scope, "a.txt"), follow(service, h.scope, ".")
	first.next(t)
	second.next(t)
	if n := h.fs.openWatches(); n != 2 {
		t.Fatal(n)
	}
	if err := h.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	_ = first.end(t)
	_ = second.end(t)
	if n := h.fs.openWatches(); n != 0 {
		t.Fatalf("%d watches left open", n)
	}
}

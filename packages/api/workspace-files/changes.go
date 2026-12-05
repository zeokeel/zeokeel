// Port of DSH packages/api/workspace-files/src/changes.ts.
//
// Target-scoped filesystem watches and `fs/observed` invalidations for
// `changes`. Each generation sends `ready` after watcher initialization, then
// reads current target metadata for matching queued and live invalidations.

package workspacefiles

import (
	"context"
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/util/deque"
)

// observed is one target invalidation, optionally carrying its instrumented
// observation.
type observed struct {
	target      FsTarget
	observation any
}

// WorkspaceChangeFeed owns target watches, instrumented observations, and
// every open `changes` generation.
type WorkspaceChangeFeed struct {
	ctx cordis.Context
	fs  FileSystem

	mu        sync.Mutex
	followers map[*changeFollower]struct{}
}

// NewWorkspaceChangeFeed listens to `fs/observed` in ctx and closes every
// generation when ctx's fiber disposes.
func NewWorkspaceChangeFeed(ctx cordis.Context, fs FileSystem) (*WorkspaceChangeFeed, error) {
	f := &WorkspaceChangeFeed{ctx: ctx, fs: fs, followers: map[*changeFollower]struct{}{}}
	if _, err := ctx.On(EventFsObserved, func(args []cordis.Value) cordis.EventResult {
		if len(args) == 0 {
			return cordis.Continue()
		}
		target, ok := args[0].(FsTarget)
		if !ok {
			return cordis.Continue()
		}
		var observation any
		if len(args) > 1 {
			observation = args[1]
		}
		for _, follower := range f.snapshot() {
			follower.push(observed{target, observation})
		}
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("workspace-files.changes", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			followers := f.snapshot()
			var wg sync.WaitGroup
			for _, follower := range followers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_ = follower.close()
				}()
			}
			wg.Wait()
			f.mu.Lock()
			clear(f.followers)
			f.mu.Unlock()
		})}
	}); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *WorkspaceChangeFeed) snapshot() []*changeFollower {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*changeFollower, 0, len(f.followers))
	for follower := range f.followers {
		out = append(out, follower)
	}
	return out
}

// Follow opens one target watch. A directory target resolves inside
// workspaceRoot, or the backend's unresolved spelling of its path descends
// from that root by child names. It yields `ready` after watching starts, then
// current metadata for target invalidations, until signal ends or yield fails.
func (f *WorkspaceChangeFeed) Follow(signal context.Context, workspaceRoot, path string, yield func(WorkspaceFileWatchFrame) error) (err error) {
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	// Instrumented observations remain queued while the target resolves.
	combined, abort := context.WithCancelCause(signal)
	follower := newChangeFollower(abort)
	stop := context.AfterFunc(combined, func() {
		if closeErr := follower.close(); closeErr != nil {
			f.ctx.Logger().Error(closeErr.Error(), nil)
		}
	})
	follower.release = func() {
		stop()
		f.mu.Lock()
		delete(f.followers, follower)
		f.mu.Unlock()
	}
	f.mu.Lock()
	f.followers[follower] = struct{}{}
	f.mu.Unlock()
	aborted := func() bool { return combined.Err() != nil }
	var unwatch func() error
	defer func() {
		follower.initialize(unwatch)
		if closeErr := follower.close(); closeErr != nil && err == nil {
			err = closeErr
		}
		abort(nil)
	}()
	// Setup shares cancellation, so a late resolution cannot acquire a watcher.
	root, resolveErr := f.fs.Resolve(combined, workspaceRoot, dshfs.ResolveOptions{})
	if resolveErr != nil {
		if aborted() {
			return nil
		}
		return resolveErr
	}
	if aborted() || follower.isClosed() {
		return nil
	}
	target, resolveErr := f.fs.Resolve(combined, path, dshfs.ResolveOptions{Cwd: workspaceRoot})
	if resolveErr != nil {
		if aborted() {
			return nil
		}
		return resolveErr
	}
	if aborted() {
		return nil
	}
	stat := func() (*FsInfo, error) {
		info, statErr := f.fs.Stat(combined, target)
		if statErr != nil {
			if aborted() {
				return nil, nil
			}
			return nil, statErr
		}
		if info != nil && info.Type == "directory" && !f.fs.Contains(root, target) {
			if _, ok := WorkspaceDescent(root.DisplayPath, target.DisplayPath); !ok {
				return nil, gateway.NewRemoteError(CodeOutsideWorkspace, "Directory is outside the workspace", map[string]any{"path": path})
			}
		}
		return info, nil
	}
	if _, statErr := stat(); statErr != nil {
		return statErr
	}
	if aborted() {
		return nil
	}
	acquired, watchErr := f.fs.Watch(combined, target, func(changeErr error) {
		if changeErr != nil {
			follower.fail(changeErr)
		} else if !follower.isClosed() {
			follower.push(observed{target: target})
		}
	})
	if watchErr == nil {
		unwatch = acquired
		watchErr = follower.failure()
	}
	if watchErr != nil {
		if aborted() && follower.failure() == nil {
			return nil
		}
		failure := follower.failure()
		if failure == nil {
			failure = watchErr
		}
		return gateway.NewRemoteError(CodeWatchUnsupported, failure.Error(), map[string]any{"path": path})
	}
	follower.initialize(unwatch)
	if aborted() {
		return nil
	}
	if yield(WorkspaceFileWatchFrame{Kind: "ready"}) != nil {
		return nil
	}
	for {
		item, ok := follower.next()
		if !ok {
			break
		}
		if item.target.TargetKey != target.TargetKey {
			continue
		}
		info, statErr := stat()
		if statErr != nil {
			return statErr
		}
		if aborted() {
			return nil
		}
		absolutePath := f.fs.ProcessPath(target)
		change := &WorkspaceFileChange{AbsolutePath: absolutePath, Absent: true}
		if info != nil {
			change = &WorkspaceFileChange{AbsolutePath: absolutePath, Version: string(info.Version)}
		}
		if yield(WorkspaceFileWatchFrame{Kind: "change", Change: change}) != nil {
			return nil
		}
	}
	return follower.failure()
}

// changeFollower is one generation's queue: observations wait here until its
// consumer pulls them.
type changeFollower struct {
	abort   context.CancelCauseFunc
	release func()

	mu     sync.Mutex
	queue  *deque.Deque[observed]
	wake   chan struct{}
	closed bool
	err    error

	initOnce    sync.Once
	initialized chan struct{}
	unwatch     func() error

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

func newChangeFollower(abort context.CancelCauseFunc) *changeFollower {
	return &changeFollower{
		abort: abort, queue: deque.New[observed](), wake: make(chan struct{}, 1),
		initialized: make(chan struct{}), closeDone: make(chan struct{}),
	}
}

// isClosed reports whether this generation stopped accepting invalidations.
func (c *changeFollower) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *changeFollower) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *changeFollower) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *changeFollower) push(item observed) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.queue.PushBack(item)
	c.mu.Unlock()
	c.signal()
}

// initialize resolves the acquired watcher (nil when none); first call wins.
func (c *changeFollower) initialize(unwatch func() error) {
	c.initOnce.Do(func() {
		c.unwatch = unwatch
		close(c.initialized)
	})
}

// close stops the generation, then awaits the watcher's initialization and
// close; every caller observes the same close outcome.
func (c *changeFollower) close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		c.abort(errors.New("workspace-files: change generation closed"))
		c.signal()
		go func() {
			<-c.initialized
			if c.unwatch != nil {
				c.closeErr = c.unwatch()
			}
			if c.release != nil {
				c.release()
			}
			close(c.closeDone)
		}()
	})
	<-c.closeDone
	return c.closeErr
}

func (c *changeFollower) fail(err error) {
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
	c.abort(err)
}

// next drains until closed; anything still queued then is dropped with the
// generation.
func (c *changeFollower) next() (observed, bool) {
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return observed{}, false
		}
		if item, ok := c.queue.PopFront(); ok {
			c.mu.Unlock()
			return item, true
		}
		c.mu.Unlock()
		<-c.wake
	}
}

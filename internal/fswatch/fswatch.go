// Package fswatch is the Go-only stand-in for the `chokidar` npm watcher that
// DSH's fs-local and skill-filesystem use (CONVENTIONS.md: Go glue for a
// third-party JS dependency). It reports chokidar's event vocabulary — `add`,
// `addDir`, `change`, `unlink`, `unlinkDir` — for a root and its entries up to
// a depth, with chokidar's `ignored`, `followSymlinks`, `usePolling`,
// `interval` and `awaitWriteFinish` options.
//
// Events are derived by diffing metadata snapshots, so they are always
// consistent with what is on disk. On Linux (unless polling is requested) the
// watched directories are registered with inotify, which wakes the scanner as
// soon as something changes; elsewhere, and whenever a watched directory does
// not exist yet, the scanner polls at the configured interval.
package fswatch

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Event is one chokidar event name.
type Event string

// The chokidar event names.
const (
	Add       Event = "add"
	AddDir    Event = "addDir"
	Change    Event = "change"
	Unlink    Event = "unlink"
	UnlinkDir Event = "unlinkDir"
)

// DefaultInterval is chokidar's default polling interval.
const DefaultInterval = 100 * time.Millisecond

// notifiedRescanInterval bounds how long a notifier-backed watcher waits
// between safety rescans (symlink targets and other changes inotify cannot
// see on the watched directories).
const notifiedRescanInterval = time.Second

// Options mirror the chokidar options DSH passes.
type Options struct {
	// Depth is how many levels of subdirectories are traversed below the
	// root: 0 reports only the root's direct entries.
	Depth int
	// Ignored filters absolute paths out of the watch (chokidar `ignored`).
	Ignored func(path string) bool
	// FollowSymlinks reports symlinked entries by their targets.
	FollowSymlinks bool
	// UsePolling disables native change notification.
	UsePolling bool
	// Interval is the polling interval (zero means DefaultInterval).
	Interval time.Duration
	// StabilityThreshold is chokidar `awaitWriteFinish.stabilityThreshold`:
	// add/change events of a file wait until its size and times have not
	// changed for this long. Zero reports immediately.
	StabilityThreshold time.Duration
}

// signature is the metadata a change is detected from.
type signature struct {
	dir   bool
	mode  fs.FileMode
	size  int64
	mtime int64
	ctime int64
	ino   uint64
	dev   uint64
}

type pendingWrite struct {
	event Event
	sig   signature
	since time.Time
}

// Watcher is one active watch; Close stops it.
type Watcher struct {
	root    string
	options Options
	onEvent func(Event, string)
	onError func(error)

	snapshot  map[string]signature
	pending   map[string]*pendingWrite
	lastError string
	notifier  notifier
	watched   map[string]bool

	mu       sync.Mutex
	closed   bool
	stop     chan struct{}
	done     chan struct{}
	loopGoID uint64
}

// Watch starts watching root and returns once the initial scan completed
// (chokidar `ready`; initial entries are not reported, as `ignoreInitial`).
// A failure to read an existing root is returned instead of a watcher.
// Callbacks run on the watcher's goroutine and never after Close returns.
func Watch(root string, options Options, onEvent func(Event, string), onError func(error)) (*Watcher, error) {
	if options.Interval <= 0 {
		options.Interval = DefaultInterval
	}
	w := &Watcher{
		root: root, options: options, onEvent: onEvent, onError: onError,
		pending: map[string]*pendingWrite{}, watched: map[string]bool{},
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	snapshot, dirs, err := w.scan()
	if err != nil {
		return nil, err
	}
	w.snapshot = snapshot
	if !options.UsePolling {
		w.notifier = newNotifier()
		w.syncNotifier(dirs)
	}
	go w.loop()
	return w, nil
}

// Close stops the watcher; once it returns no callback runs any more. It may
// be called from inside a callback and more than once.
func (w *Watcher) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	close(w.stop)
	loop := w.loopGoID
	w.mu.Unlock()
	if goroutineID() != loop {
		<-w.done
	}
	return nil
}

func (w *Watcher) isClosed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func (w *Watcher) loop() {
	w.mu.Lock()
	w.loopGoID = goroutineID()
	w.mu.Unlock()
	defer close(w.done)
	defer func() {
		if w.notifier != nil {
			w.notifier.close()
		}
	}()
	var wake <-chan struct{}
	if w.notifier != nil {
		wake = w.notifier.wake()
	}
	for {
		interval := w.options.Interval
		if w.notifier != nil && w.notifier.healthy() && len(w.pending) == 0 && w.watched[w.root] {
			interval = max(interval, notifiedRescanInterval)
		}
		timer := time.NewTimer(interval)
		select {
		case <-w.stop:
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
		if w.isClosed() {
			return
		}
		w.tick()
	}
}

func (w *Watcher) tick() {
	snapshot, dirs, err := w.scan()
	if err != nil {
		if message := err.Error(); message != w.lastError {
			w.lastError = message
			w.dispatchError(err)
		}
		return
	}
	w.lastError = ""
	if w.notifier != nil {
		w.syncNotifier(dirs)
	}
	w.diff(snapshot)
	w.snapshot = snapshot
	w.flushPending(snapshot)
}

func (w *Watcher) dispatch(event Event, path string) {
	if w.isClosed() || w.onEvent == nil {
		return
	}
	w.onEvent(event, path)
}

func (w *Watcher) dispatchError(err error) {
	if w.isClosed() || w.onError == nil {
		return
	}
	w.onError(err)
}

// scan returns the current snapshot plus the directories whose entries are
// listed (the notifier's watch set).
func (w *Watcher) scan() (map[string]signature, []string, error) {
	snapshot := map[string]signature{}
	var dirs []string
	info, err := w.stat(w.root)
	if err != nil {
		if isAbsent(err) {
			return snapshot, nil, nil
		}
		return nil, nil, err
	}
	if w.ignored(w.root) {
		return snapshot, nil, nil
	}
	snapshot[w.root] = signatureOf(info)
	if !info.IsDir() {
		return snapshot, nil, nil
	}
	if err := w.scanDir(w.root, 0, snapshot, &dirs); err != nil {
		return nil, nil, err
	}
	return snapshot, dirs, nil
}

func (w *Watcher) scanDir(dir string, level int, snapshot map[string]signature, dirs *[]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if level == 0 && !isAbsent(err) {
			return err
		}
		return nil
	}
	*dirs = append(*dirs, dir)
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if w.ignored(path) {
			continue
		}
		info, err := w.stat(path)
		if err != nil {
			continue
		}
		snapshot[path] = signatureOf(info)
		if info.IsDir() && level < w.options.Depth {
			_ = w.scanDir(path, level+1, snapshot, dirs)
		}
	}
	return nil
}

func (w *Watcher) stat(path string) (fs.FileInfo, error) {
	if w.options.FollowSymlinks {
		info, err := os.Stat(path)
		if err == nil || !isAbsent(err) {
			return info, err
		}
		// A dangling link still exists as an entry.
		return os.Lstat(path)
	}
	return os.Lstat(path)
}

func (w *Watcher) ignored(path string) bool {
	return w.options.Ignored != nil && w.options.Ignored(path)
}

func (w *Watcher) diff(next map[string]signature) {
	var removed, added, changed []string
	for path, before := range w.snapshot {
		after, ok := next[path]
		switch {
		case !ok:
			removed = append(removed, path)
		case before.dir != after.dir:
			removed = append(removed, path)
			added = append(added, path)
		case !after.dir && before != after:
			changed = append(changed, path)
		}
	}
	for path := range next {
		if _, ok := w.snapshot[path]; !ok {
			added = append(added, path)
		}
	}
	// Deepest removals first, shallowest additions first.
	slices.SortFunc(removed, func(a, b string) int { return strings.Compare(b, a) })
	slices.Sort(added)
	slices.Sort(changed)
	for _, path := range removed {
		if pending, ok := w.pending[path]; ok {
			delete(w.pending, path)
			if pending.event == Add {
				continue
			}
		}
		if w.snapshot[path].dir {
			w.dispatch(UnlinkDir, path)
		} else {
			w.dispatch(Unlink, path)
		}
	}
	for _, path := range added {
		if next[path].dir {
			w.dispatch(AddDir, path)
			continue
		}
		w.report(Add, path, next[path])
	}
	for _, path := range changed {
		w.report(Change, path, next[path])
	}
}

func (w *Watcher) report(event Event, path string, sig signature) {
	if w.options.StabilityThreshold <= 0 {
		w.dispatch(event, path)
		return
	}
	if pending, ok := w.pending[path]; ok {
		pending.sig = sig
		pending.since = time.Now()
		return
	}
	w.pending[path] = &pendingWrite{event: event, sig: sig, since: time.Now()}
}

func (w *Watcher) flushPending(snapshot map[string]signature) {
	if len(w.pending) == 0 {
		return
	}
	now := time.Now()
	paths := make([]string, 0, len(w.pending))
	for path := range w.pending {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		pending := w.pending[path]
		current, ok := snapshot[path]
		if !ok {
			delete(w.pending, path)
			continue
		}
		if current != pending.sig {
			pending.sig = current
			pending.since = now
			continue
		}
		if now.Sub(pending.since) >= w.options.StabilityThreshold {
			delete(w.pending, path)
			w.dispatch(pending.event, path)
		}
	}
}

func (w *Watcher) syncNotifier(dirs []string) {
	if w.notifier == nil {
		// No native notifier (non-Linux hosts, or inotify unavailable): the
		// watcher polls, so there is nothing to register.
		return
	}
	want := map[string]bool{}
	for _, dir := range dirs {
		want[dir] = true
	}
	for dir := range w.watched {
		if !want[dir] {
			w.notifier.remove(dir)
			delete(w.watched, dir)
		}
	}
	for dir := range want {
		if !w.watched[dir] && w.notifier.add(dir) {
			w.watched[dir] = true
		}
	}
}

func isAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// notifier wakes the scanner when a watched directory changes.
type notifier interface {
	add(dir string) bool
	remove(dir string)
	wake() <-chan struct{}
	healthy() bool
	close()
}

func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := bytes.Fields(buf[:n])
	if len(fields) < 2 {
		return 0
	}
	id, _ := strconv.ParseUint(string(fields[1]), 10, 64)
	return id
}

// Port of DSH packages/experimental/environment-ssh-config/src/watch.ts.
//
// Watch a changing set of directories for entries being added, removed,
// renamed or modified.
//
// DSH uses `node:fs.watch` per directory and keys each watcher by the
// directory's identity (dev, ino, birthtime) so a retargeted symlink or a
// recreated directory is watched again. Go's stand-in for file watching is
// internal/fswatch (chokidar's event vocabulary over inotify or polling), which
// is rooted at a path with a depth, so each directory gets one depth-0 watcher
// keyed by the same identity tuple (PARITY.md).

package environmentsshconfig

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/zeokeel/zeokeel/internal/fswatch"
)

// watched is one directory's watcher.
type watched struct {
	watcher *fswatch.Watcher
	// stale marks a watcher that may have stopped reporting; the next update
	// replaces it.
	stale bool
}

// DirectoryWatch watches a changing set of directories non-recursively.
type DirectoryWatch struct {
	changed func()
	failed  func(directory string, err error)

	mu       sync.Mutex
	watchers map[string]*watched
	closed   bool
}

// NewDirectoryWatch builds a watch set.
func NewDirectoryWatch(changed func(), failed func(directory string, err error)) *DirectoryWatch {
	return &DirectoryWatch{changed: changed, failed: failed, watchers: map[string]*watched{}}
}

// Update watches exactly the given directories, keeping the watchers of
// unchanged directories that are not stale, and reports whether a watcher was
// added, replaced or removed.
func (d *DirectoryWatch) Update(directories map[string]struct{}) bool {
	identity := func(directory string) (string, error) {
		key, err := fileIdentity(directory)
		if err != nil {
			return "", err
		}
		return key + ":" + directory, nil
	}
	wanted := map[string]string{}
	for directory := range directories {
		key, err := identity(directory)
		if err != nil {
			d.reportFailure(directory, err)
			continue
		}
		wanted[key] = directory
	}
	updated := false
	d.mu.Lock()
	for key, entry := range d.watchers {
		if _, keep := wanted[key]; keep && !entry.stale {
			continue
		}
		delete(d.watchers, key)
		_ = entry.watcher.Close()
		updated = true
	}
	d.mu.Unlock()
	for key, directory := range wanted {
		d.mu.Lock()
		_, exists := d.watchers[key]
		closed := d.closed
		d.mu.Unlock()
		if exists || closed {
			continue
		}
		name := filepath.Base(directory)
		entry := &watched{}
		watcher, err := fswatch.Watch(directory, fswatch.Options{Depth: 0}, func(event fswatch.Event, path string) {
			if path == directory || filepath.Base(path) == name {
				d.mu.Lock()
				entry.stale = true
				d.mu.Unlock()
			}
			d.changed()
		}, func(err error) {
			d.mu.Lock()
			entry.stale = true
			d.mu.Unlock()
			d.reportFailure(directory, err)
			d.changed()
		})
		if err != nil {
			d.reportFailure(directory, err)
			continue
		}
		entry.watcher = watcher
		d.mu.Lock()
		d.watchers[key] = entry
		d.mu.Unlock()
		updated = true
	}
	return updated
}

// Close stops every watcher.
func (d *DirectoryWatch) Close() {
	d.mu.Lock()
	entries := make([]*watched, 0, len(d.watchers))
	for _, entry := range d.watchers {
		entries = append(entries, entry)
	}
	d.watchers = map[string]*watched{}
	d.closed = true
	d.mu.Unlock()
	for _, entry := range entries {
		_ = entry.watcher.Close()
	}
}

// reportFailure forwards one unusable directory to the failure callback.
func (d *DirectoryWatch) reportFailure(directory string, err error) {
	if d.failed != nil {
		d.failed(directory, err)
	}
}

// fileIdentity renders a directory's identity: device, inode and, where the
// file system records one, the birth time.
func fileIdentity(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	return identityOf(info, path), nil
}

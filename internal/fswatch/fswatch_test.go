package fswatch

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(event Event, path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, string(event)+" "+path)
}

func (r *recorder) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		for _, event := range r.events {
			if event == want {
				r.mu.Unlock()
				return
			}
		}
		r.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("missing %q in %v", want, r.events)
}

func TestDepthOneEventsBothModes(t *testing.T) {
	for _, polling := range []bool{false, true} {
		root := t.TempDir()
		_ = os.Mkdir(filepath.Join(root, "skill"), 0o755)
		var r recorder
		w, err := Watch(root, Options{Depth: 1, UsePolling: polling, Interval: 20 * time.Millisecond, FollowSymlinks: true}, r.add, nil)
		if err != nil {
			t.Fatal(err)
		}
		skill := filepath.Join(root, "skill", "SKILL.md")
		_ = os.WriteFile(skill, []byte("a"), 0o644)
		r.waitFor(t, "add "+skill)
		_ = os.WriteFile(skill, []byte("abc"), 0o644)
		r.waitFor(t, "change "+skill)
		_ = os.RemoveAll(filepath.Join(root, "skill"))
		r.waitFor(t, "unlinkDir "+filepath.Join(root, "skill"))
		r.waitFor(t, "unlink "+skill)
		_ = os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
		r.waitFor(t, "addDir "+filepath.Join(root, "a"))
		r.waitFor(t, "addDir "+filepath.Join(root, "a", "b"))
		_ = os.WriteFile(filepath.Join(root, "a", "b", "deep"), nil, 0o644)
		time.Sleep(100 * time.Millisecond)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		for _, event := range r.events {
			if event == "add "+filepath.Join(root, "a", "b", "deep") {
				t.Fatal("reported an entry below the depth")
			}
		}
	}
}

func TestStabilityThresholdAndCloseFromCallback(t *testing.T) {
	root := t.TempDir()
	var r recorder
	holder := make(chan *Watcher, 1)
	closed := make(chan struct{})
	w, err := Watch(root, Options{UsePolling: true, Interval: 10 * time.Millisecond, StabilityThreshold: 80 * time.Millisecond}, func(event Event, path string) {
		r.add(event, path)
		self := <-holder
		_ = self.Close()
		close(closed)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	holder <- w
	file := filepath.Join(root, "f.md")
	start := time.Now()
	_ = os.WriteFile(file, []byte("x"), 0o644)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	if time.Since(start) < 80*time.Millisecond {
		t.Fatal("reported before the write settled")
	}
	r.waitFor(t, "add "+file)
}

func TestIgnoredAndMissingRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "later")
	var r recorder
	w, err := Watch(root, Options{Interval: 10 * time.Millisecond, Ignored: func(path string) bool { return filepath.Base(path) == "skip" }}, r.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	_ = os.Mkdir(root, 0o755)
	r.waitFor(t, "addDir "+root)
	_ = os.WriteFile(filepath.Join(root, "skip"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(root, "keep"), nil, 0o644)
	r.waitFor(t, "add "+filepath.Join(root, "keep"))
	for _, event := range r.events {
		if event == "add "+filepath.Join(root, "skip") {
			t.Fatal("ignored path reported")
		}
	}
}

// TestSyncNotifierWithoutANativeNotifierIsANoOp pins the polling-only hosts
// (macOS, Windows, Linux without inotify): newNotifier returns nil there and
// Watch must not dereference it (it used to panic on every macOS watch).
func TestSyncNotifierWithoutANativeNotifierIsANoOp(t *testing.T) {
	w := &Watcher{watched: map[string]bool{}}
	w.syncNotifier([]string{t.TempDir()})
	if len(w.watched) != 0 {
		t.Fatalf("watched = %v; a polling watcher registers nothing", w.watched)
	}
}

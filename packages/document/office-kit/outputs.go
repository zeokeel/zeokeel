// Port of DSH packages/document/office-kit/src/outputs.ts.
//
// Private, bounded, Session-owned files for converted and recalculated Office
// outputs.

package officekit

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// OutputStoreOptions are the limits and location of the output store.
type OutputStoreOptions struct {
	// Root is the absolute directory owned by the store; created on first
	// save with owner-only permissions.
	Root string
	// RetentionMs is the milliseconds a saved file is kept before deletion.
	RetentionMs int64
	// MaxBytes is the inclusive bytes across retained files; older files are
	// deleted first to make room.
	MaxBytes int64
}

type outputEntry struct {
	path      string
	directory string
	owner     string
	bytes     int64
	timer     *time.Timer
	// removal is the deletion in progress; nil while the file is retained,
	// including after a failed deletion awaiting retry.
	removal *removal
}

type removal struct {
	done chan struct{}
	gone bool
}

var (
	// ownerDirectoryPattern matches the names ownerDirectory generates.
	ownerDirectoryPattern = regexp.MustCompile(`^session-[0-9a-f]{24}$`)
	// outputDirectoryPattern matches per-output directory names (UUID v4).
	outputDirectoryPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
)

// ownerDirectory is the directory name for one owner, independent of
// characters the owner id may contain.
func ownerDirectory(owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return "session-" + hex.EncodeToString(sum[:])[:24]
}

// randomUUID is `crypto.randomUUID()` (lowercase UUID v4).
func randomUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// writeOutput creates an output's private directory and writes its file,
// removing the directory when either step fails.
func writeOutput(directory, path string, data []byte) error {
	err := os.MkdirAll(directory, 0o700)
	if err == nil {
		var file *os.File
		file, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, err = file.Write(data)
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		_ = os.RemoveAll(directory)
		return err
	}
	return nil
}

// OutputStore keeps each saved output in its own private directory under a
// per-owner directory. Files leave when their retention expires, when newer
// files need the byte budget, when their owner is released, and when the
// store is disposed. A file counts toward the byte budget until its deletion
// succeeds; a failed deletion is reported and retried by later eviction,
// release, and disposal. Only files this store saved are deleted, apart from
// a startup sweep of expired leftovers of earlier processes. The sweep
// considers only real directories, never links or junctions, whose names this
// store generates: `session-` and 24 lowercase hexadecimal digits under the
// root, and a lowercase UUID v4 below that.
type OutputStore struct {
	options OutputStoreOptions
	warn    func(message string)

	mu       sync.Mutex
	entries  map[string]*outputEntry
	order    []*outputEntry
	bytes    int64
	disposed bool
	pending  int
	settled  *sync.Cond

	sweep  chan struct{}
	saving sync.Mutex
}

// NewOutputStore starts the expired-leftover sweep and returns the store;
// warn receives contained cleanup failures.
func NewOutputStore(options OutputStoreOptions, warn func(message string)) *OutputStore {
	s := &OutputStore{options: options, warn: warn, entries: map[string]*outputEntry{}, sweep: make(chan struct{})}
	s.settled = sync.NewCond(&s.mu)
	go func() {
		defer close(s.sweep)
		s.sweepExpired()
	}()
	return s
}

// Save saves one output for owner under name (only its final path component
// is used) and returns the absolute path of the saved file. Saves run one at
// a time so the byte budget covers every retained file. It fails
// `output-too-large` when the file alone exceeds the byte budget, and
// `unavailable` after disposal or when retained files whose deletion failed
// leave too little of the budget.
func (s *OutputStore) Save(owner, name string, data []byte) (string, error) {
	s.saving.Lock()
	defer s.saving.Unlock()
	<-s.sweep
	s.mu.Lock()
	disposed := s.disposed
	s.mu.Unlock()
	if disposed {
		return "", NewOfficeKitError(CodeUnavailable, "The document converter is unavailable.", nil)
	}
	size := int64(len(data))
	if size > s.options.MaxBytes {
		return "", NewOfficeKitError(CodeOutputTooLarge, fmt.Sprintf("The output exceeds the %d-byte output store limit.", s.options.MaxBytes), nil)
	}
	s.mu.Lock()
	snapshot := append([]*outputEntry(nil), s.order...)
	s.mu.Unlock()
	for _, entry := range snapshot {
		s.mu.Lock()
		fits := s.bytes+size <= s.options.MaxBytes
		s.mu.Unlock()
		if fits {
			break
		}
		s.remove(entry)
	}
	s.mu.Lock()
	fits := s.bytes+size <= s.options.MaxBytes
	s.mu.Unlock()
	if !fits {
		return "", NewOfficeKitError(CodeUnavailable, "Earlier outputs could not be deleted to make room for this output.", nil)
	}
	directory := filepath.Join(s.options.Root, ownerDirectory(owner), randomUUID())
	path := filepath.Join(directory, filepath.Base(name))
	if err := writeOutput(directory, path, data); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		// A concurrent release, or another process's sweep, removed the empty
		// owner directory before the write.
		if err := writeOutput(directory, path, data); err != nil {
			return "", err
		}
	}
	entry := &outputEntry{path: path, directory: directory, owner: owner, bytes: size}
	s.mu.Lock()
	entry.timer = time.AfterFunc(time.Duration(s.options.RetentionMs)*time.Millisecond, func() { s.remove(entry) })
	s.entries[path] = entry
	s.order = append(s.order, entry)
	s.bytes += size
	s.mu.Unlock()
	return path, nil
}

// Release deletes every file saved for owner and returns after deletion
// settles; failed deletions are reported and retained for retry. Disposal
// waits for a release in progress.
func (s *OutputStore) Release(owner string) {
	s.track()
	defer s.untrack()
	s.mu.Lock()
	var owned []*outputEntry
	for _, entry := range s.order {
		if entry.owner == owner {
			owned = append(owned, entry)
		}
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, entry := range owned {
		wg.Add(1)
		go func() { defer wg.Done(); s.remove(entry) }()
	}
	wg.Wait()
	removeEmpty(filepath.Join(s.options.Root, ownerDirectory(owner)))
}

// Dispose refuses further saves, waits for deletions and releases in
// progress, and deletes every file this store saved, retrying earlier failed
// deletions once more.
func (s *OutputStore) Dispose() {
	s.mu.Lock()
	s.disposed = true
	s.mu.Unlock()
	<-s.sweep
	s.saving.Lock()
	s.saving.Unlock() //nolint:staticcheck // waits for the save in progress
	s.settle()
	s.mu.Lock()
	seen := map[string]bool{}
	var owners []string
	for _, entry := range s.order {
		if !seen[entry.owner] {
			seen[entry.owner] = true
			owners = append(owners, entry.owner)
		}
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, owner := range owners {
		wg.Add(1)
		go func() { defer wg.Done(); s.Release(owner) }()
	}
	wg.Wait()
	s.settle()
}

func (s *OutputStore) track() {
	s.mu.Lock()
	s.pending++
	s.mu.Unlock()
}

func (s *OutputStore) untrack() {
	s.mu.Lock()
	s.pending--
	s.settled.Broadcast()
	s.mu.Unlock()
}

// settle waits until no deletion or release is in progress, including ones
// started while waiting.
func (s *OutputStore) settle() {
	s.mu.Lock()
	for s.pending > 0 {
		s.settled.Wait()
	}
	s.mu.Unlock()
}

// remove deletes one saved file, sharing a deletion already in progress. The
// entry and its bytes leave the store only after the deletion succeeds; a
// failure is reported and leaves the entry for a later retry. It reports
// whether the file is gone.
func (s *OutputStore) remove(entry *outputEntry) bool {
	s.mu.Lock()
	if r := entry.removal; r != nil {
		s.mu.Unlock()
		<-r.done
		return r.gone
	}
	if s.entries[entry.path] != entry {
		s.mu.Unlock()
		return true
	}
	if entry.timer != nil {
		entry.timer.Stop()
	}
	r := &removal{done: make(chan struct{})}
	entry.removal = r
	s.pending++
	s.mu.Unlock()
	err := os.RemoveAll(entry.directory)
	s.mu.Lock()
	if err == nil {
		delete(s.entries, entry.path)
		for i, other := range s.order {
			if other == entry {
				s.order = append(s.order[:i], s.order[i+1:]...)
				break
			}
		}
		s.bytes -= entry.bytes
		r.gone = true
	}
	entry.removal = nil
	s.pending--
	s.settled.Broadcast()
	s.mu.Unlock()
	if err != nil {
		s.warn(fmt.Sprintf("office-kit: could not delete output %s: %s", entry.path, jsErrorString(err)))
	}
	close(r.done)
	return r.gone
}

// removeEmpty leaves a directory that still holds another process's output,
// or no longer exists, as is.
func removeEmpty(directory string) { _ = os.Remove(directory) }

// sweepExpired deletes output directories, including those of earlier
// processes, whose files are older than the retention. Only real directories
// with store-generated names are considered.
func (s *OutputStore) sweepExpired() {
	cutoff := time.Now().Add(-time.Duration(s.options.RetentionMs) * time.Millisecond)
	for _, owner := range generatedDirectories(s.options.Root, ownerDirectoryPattern) {
		for _, directory := range generatedDirectories(owner, outputDirectoryPattern) {
			info, err := os.Lstat(directory)
			if err == nil && info.ModTime().Before(cutoff) {
				err = os.RemoveAll(directory)
			}
			if err != nil {
				s.warn(fmt.Sprintf("office-kit: could not sweep output %s: %s", directory, jsErrorString(err)))
			}
		}
		removeEmpty(owner)
	}
}

// generatedDirectories lists the real subdirectories of directory whose names
// match name; a missing or unreadable directory has none.
func generatedDirectories(directory string, name *regexp.Regexp) []string {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if entry.Type().IsDir() && name.MatchString(entry.Name()) {
			out = append(out, filepath.Join(directory, entry.Name()))
		}
	}
	return out
}

// jsErrorString renders an error like JS `String(error)` (`Error: message`).
func jsErrorString(err error) string {
	if named, ok := err.(interface{ Name() string }); ok {
		return named.Name() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}

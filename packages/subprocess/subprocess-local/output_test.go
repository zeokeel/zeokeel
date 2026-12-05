// Ports the OutputCollector / logSpillFailure cases of DSH
// packages/subprocess/subprocess-local/tests/spawn.spec.ts.

package subprocesslocal

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

func TestKeepsTheTailOfASingleOversizedChunk(t *testing.T) {
	collector := NewOutputCollector(4, "stdout", nil)
	collector.Push([]byte("abcdefgh"))
	out := collector.Finalize()
	if out.Text != "efgh" || !out.Truncated || out.SpillPath != "" {
		t.Fatalf("%+v", out)
	}
}

func TestRetainsAByteExactTailAcrossUnevenChunkBoundaries(t *testing.T) {
	collector := NewOutputCollector(5, "stdout", nil)
	for _, chunk := range []string{"ab", "cde", "f", "ghij"} {
		collector.Push([]byte(chunk))
	}
	if got := collector.Finalize().Text; got != "fghij" {
		t.Fatal(got)
	}
}

func TestReadFromReturnsIncrementsAndFlagsLossyReads(t *testing.T) {
	collector := NewOutputCollector(4, "stdout", nil)
	collector.Push([]byte("ab"))
	first := collector.ReadFromByte(0)
	if first.Text != "ab" || first.NextOffset != 2 || first.Lossy {
		t.Fatalf("%+v", first)
	}
	collector.Push([]byte("cd"))
	second := collector.ReadFromByte(first.NextOffset)
	if second.Text != "cd" || second.NextOffset != 4 || second.Lossy {
		t.Fatalf("%+v", second)
	}
	collector.Push([]byte("ef"))
	lossy := collector.ReadFromByte(1)
	if lossy.Text != "cdef" || !lossy.Lossy || lossy.NextOffset != 6 {
		t.Fatalf("%+v", lossy)
	}
}

func TestKeepsTheTailAndSpillsTheFullStreamToDisk(t *testing.T) {
	dir := t.TempDir()
	collector := NewOutputCollector(4, "stdout", &SpillOptions{MaxBytes: 1 << 20, Dir: dir, OnFailure: func(error, string) { t.Fatal("unexpected failure") }})
	collector.Push([]byte("abc"))
	collector.Push([]byte("defg"))
	out := collector.Finalize()
	if out.Text != "defg" || !out.Truncated || out.SpillPath == "" {
		t.Fatalf("%+v", out)
	}
	data, err := os.ReadFile(out.SpillPath)
	if err != nil || string(data) != "abcdefg" {
		t.Fatalf("%q %v", data, err)
	}
	info, _ := os.Stat(out.SpillPath)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
}

func TestDiscardsASpillThatExceedsItsConfiguredCap(t *testing.T) {
	dir := t.TempDir()
	collector := NewOutputCollector(2, "stdout", &SpillOptions{MaxBytes: 4, Dir: dir, OnFailure: func(error, string) {}})
	collector.Push([]byte("abc"))
	spill := collector.ReadFromByte(0).SpillPath
	if spill == "" {
		t.Fatal("no spill created")
	}
	collector.Push([]byte("de"))
	out := collector.Finalize()
	if out.SpillPath != "" {
		t.Fatal("oversize spill still advertised")
	}
	if _, err := os.Stat(spill); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("oversize spill not removed")
	}
}

func TestDoesNotCreateASpillWhenTheFirstOverflowingChunkExceedsTheCap(t *testing.T) {
	dir := t.TempDir()
	collector := NewOutputCollector(2, "stdout", &SpillOptions{MaxBytes: 4, Dir: dir, OnFailure: func(error, string) {}})
	collector.Push([]byte("abcdef"))
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 || collector.Finalize().SpillPath != "" {
		t.Fatal("spill created")
	}
}

func TestKeepsCollectingWhenTheSpillDirectoryHasBeenRemoved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	var reported []string
	collector := NewOutputCollector(2, "stderr", &SpillOptions{MaxBytes: 100, Dir: dir, OnFailure: func(err error, label string) {
		reported = append(reported, label)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("unexpected %v", err)
		}
	}})
	collector.Push([]byte("abc"))
	collector.Push([]byte("def"))
	out := collector.Finalize()
	if out.Text != "ef" || out.SpillPath != "" || len(reported) != 1 || reported[0] != "stderr" {
		t.Fatalf("%+v %v", out, reported)
	}
}

func TestContainsAReporterThatPanicsAndKeepsCollecting(t *testing.T) {
	collector := NewOutputCollector(2, "stdout", &SpillOptions{MaxBytes: 100, Dir: filepath.Join(t.TempDir(), "gone"), OnFailure: func(error, string) { panic("logger down") }})
	collector.Push([]byte("abc"))
	collector.Push([]byte("d"))
	if collector.Finalize().Text != "cd" {
		t.Fatal("collection stopped")
	}
}

func TestLogSpillFailureNamesTheRemovedDirectoryOnlyForENOENT(t *testing.T) {
	var messages []string
	report := LogSpillFailure(func(message string, _ error) { messages = append(messages, message) }, "owner")
	report(&fs.PathError{Op: "open", Path: "x", Err: fs.ErrNotExist}, "stdout")
	report(errors.New("ENOSPC"), "stderr")
	if !strings.Contains(messages[0], "The spill directory no longer exists") || strings.Contains(messages[1], "no longer exists") {
		t.Fatal(messages)
	}
	if !strings.HasPrefix(messages[1], "owner could not write the complete stderr stream to its spill file;") {
		t.Fatal(messages[1])
	}
}

// scriptedSpillStore is the seam DSH reaches through vi.spyOn on node:fs: each
// failure is one-shot, like the spec's failNextOpen/failNextWrite/failNextClose
// /failNextUnlink flags, and every open/remove/close is counted.
type scriptedSpillStore struct {
	mu         sync.Mutex
	failOpen   error
	failWrite  error
	failClose  error
	failRemove error
	opened     []string
	removed    []string
	writeCalls int
	closeCalls int
}

func (s *scriptedSpillStore) OpenExclusive(path string) (spillStream, error) {
	s.mu.Lock()
	failure := s.failOpen
	s.failOpen = nil
	if failure == nil {
		s.opened = append(s.opened, path)
	}
	s.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return &scriptedSpillStream{store: s, file: file}, nil
}

func (s *scriptedSpillStore) Remove(path string) error {
	s.mu.Lock()
	failure := s.failRemove
	s.failRemove = nil
	s.removed = append(s.removed, path)
	s.mu.Unlock()
	removeErr := os.Remove(path)
	if failure != nil {
		return failure
	}
	return removeErr
}

func (s *scriptedSpillStore) failNextWrite(err error) {
	s.mu.Lock()
	s.failWrite = err
	s.mu.Unlock()
}

func (s *scriptedSpillStore) failNextClose(err error) {
	s.mu.Lock()
	s.failClose = err
	s.mu.Unlock()
}

func (s *scriptedSpillStore) counts() (writes, closes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeCalls, s.closeCalls
}

func (s *scriptedSpillStore) removals() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.removed...)
}

type scriptedSpillStream struct {
	store *scriptedSpillStore
	file  *os.File
}

func (s *scriptedSpillStream) Write(data []byte) (int, error) {
	s.store.mu.Lock()
	s.store.writeCalls++
	failure := s.store.failWrite
	s.store.failWrite = nil
	s.store.mu.Unlock()
	if failure != nil {
		return 0, failure
	}
	return s.file.Write(data)
}

func (s *scriptedSpillStream) Close() error {
	s.store.mu.Lock()
	s.store.closeCalls++
	failure := s.store.failClose
	s.store.failClose = nil
	s.store.mu.Unlock()
	closeErr := s.file.Close()
	if failure != nil {
		return failure
	}
	return closeErr
}

func TestDoesNotTruncateOutputExactlyAtTheCap(t *testing.T) {
	dir := t.TempDir()
	collector := NewOutputCollector(4, "stdout", &SpillOptions{MaxBytes: 1 << 20, Dir: dir, OnFailure: func(error, string) { t.Fatal("spill failure") }})
	collector.Push([]byte("aaaa"))
	out := collector.Finalize()
	if out.Text != "aaaa" || out.Truncated || out.SpillPath != "" {
		t.Fatalf("%+v", out)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a cap-exact stream spilled: %v", entries)
	}
}

func TestKeepsCollectingWhenTheSpillDirectoryIsAFile(t *testing.T) {
	fileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileAsDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var failures []error
	collector := NewOutputCollector(4, "enotdir", &SpillOptions{MaxBytes: 100, Dir: fileAsDir, OnFailure: func(err error, label string) {
		failures = append(failures, err)
		if label != "enotdir" {
			t.Errorf("label %q", label)
		}
	}})
	collector.Push([]byte("aaaa"))
	collector.Push([]byte("bbbb"))
	collector.Push([]byte("cc"))
	out := collector.Finalize()
	if len(failures) != 1 {
		t.Fatalf("failures: %v", failures)
	}
	var pathErr *fs.PathError
	if !errors.As(failures[0], &pathErr) || pathErr.Op != "open" {
		t.Fatalf("%v", failures[0])
	}
	if out.Text != "bbcc" || !out.Truncated || out.SpillPath != "" {
		t.Fatalf("%+v", out)
	}
}

func TestWithdrawsASpillWhoseAppendFailsAfterTheFileExists(t *testing.T) {
	store := &scriptedSpillStore{}
	dir := t.TempDir()
	var failures []error
	collector := newOutputCollectorWithStore(4, "enospc", &SpillOptions{MaxBytes: 100, Dir: dir, OnFailure: func(err error, _ string) {
		failures = append(failures, err)
	}}, store)
	collector.Push([]byte("aaaa"))
	collector.Push([]byte("bbbb"))
	spillPath := collector.ReadFromByte(0).SpillPath
	if spillPath == "" {
		t.Fatal("no spill created")
	}
	if data, err := os.ReadFile(spillPath); err != nil || string(data) != "aaaabbbb" {
		t.Fatalf("%q %v", data, err)
	}

	store.failNextWrite(errors.New("ENOSPC"))
	collector.Push([]byte("cccc"))
	if len(failures) != 1 || !strings.Contains(failures[0].Error(), "ENOSPC") {
		t.Fatalf("%v", failures)
	}
	if _, err := os.Stat(spillPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("failed-append spill survived")
	}
	if got := store.removals(); len(got) != 1 || got[0] != spillPath {
		t.Fatalf("%v", got)
	}

	collector.Push([]byte("dd"))
	if len(failures) != 1 {
		t.Fatalf("reported twice: %v", failures)
	}
	out := collector.Finalize()
	if out.Text != "ccdd" || !out.Truncated || out.SpillPath != "" {
		t.Fatalf("%+v", out)
	}
}

func TestDoesNotUnlinkAPathItNeverCreatedWhenTheExclusiveOpenFails(t *testing.T) {
	store := &scriptedSpillStore{}
	var failures []error
	collector := newOutputCollectorWithStore(4, "eexist", &SpillOptions{MaxBytes: 100, Dir: t.TempDir(), OnFailure: func(err error, _ string) {
		failures = append(failures, err)
	}}, store)
	collector.Push([]byte("aaaa"))
	store.mu.Lock()
	store.failOpen = fs.ErrExist
	store.mu.Unlock()
	collector.Push([]byte("bbbb"))
	if len(failures) != 1 || !errors.Is(failures[0], fs.ErrExist) {
		t.Fatalf("%v", failures)
	}
	if got := store.removals(); len(got) != 0 {
		t.Fatalf("unlinked a path it never created: %v", got)
	}
	if out := collector.Finalize(); out.Text != "bbbb" || !out.Truncated || out.SpillPath != "" {
		t.Fatalf("%+v", out)
	}
}

func TestContainsCleanupFailuresWhileDisablingAnOversizeSpill(t *testing.T) {
	store := &scriptedSpillStore{}
	reported := 0
	collector := newOutputCollectorWithStore(4, "cleanup-fail", &SpillOptions{MaxBytes: 8, Dir: t.TempDir(), OnFailure: func(error, string) {
		reported++
	}}, store)
	collector.Push([]byte("aaaa"))
	collector.Push([]byte("bbbb"))
	spillPath := collector.ReadFromByte(0).SpillPath
	if spillPath == "" {
		t.Fatal("no spill created")
	}
	store.mu.Lock()
	store.failClose = errors.New("close failed")
	store.failRemove = errors.New("unlink failed")
	store.mu.Unlock()
	collector.Push([]byte("c"))

	out := collector.Finalize()
	if out.SpillPath != "" {
		t.Fatal("oversize spill still advertised")
	}
	if reported != 0 {
		t.Fatalf("an oversize discard reported a failure: %d", reported)
	}
	if _, closes := store.counts(); closes != 2 {
		// The failed close is retained for seal() to retry.
		t.Fatalf("close attempts: %d", closes)
	}
	_ = os.Remove(spillPath)
}

func TestSettlesWithTheTailAndNoSpillPathWhenFinalSpillCloseFails(t *testing.T) {
	store := &scriptedSpillStore{}
	collector := newOutputCollectorWithStore(4, "closefail", &SpillOptions{MaxBytes: 100, Dir: t.TempDir(), OnFailure: func(error, string) {}}, store)
	collector.Push([]byte("aaaa"))
	collector.Push([]byte("bbbb"))
	store.failNextClose(errors.New("delayed writeback failure"))
	out := collector.Finalize()
	if out.Text != "bbbb" || !out.Truncated || out.SpillPath != "" {
		t.Fatalf("%+v", out)
	}
}

func TestDecodeUTF8ReplacesMaximalSubparts(t *testing.T) {
	if got := decodeUTF8([]byte{'a', 0xe2, 0x82, 'b', 0xff}); got != "a�b�" {
		t.Fatalf("%q", got)
	}
}

// TestRuntimeTeardownRemovesThePerProcessSpillDirectory pins the cleanup half
// of DSH's exit hook: the default spill directory is a private per-process
// `dsh-subprocess-*` directory under TMPDIR, and disposing the runtime removes
// it while it holds no completed spill file. Without this, every suite (and
// every host process) that spawns a managed process leaves a directory behind.
func TestRuntimeTeardownRemovesThePerProcessSpillDirectory(t *testing.T) {
	// The default directory is process-wide; start and end from a clean slate.
	resetDefaultSpillDir := func() {
		defaultSpillDirMu.Lock()
		defaultSpillDir, defaultSpillErr = "", nil
		defaultSpillDirMu.Unlock()
	}
	resetDefaultSpillDir()
	t.Cleanup(resetDefaultSpillDir)
	root := cordis.Root()
	if _, err := Apply(root); err != nil {
		t.Fatal(err)
	}
	binding, err := PrepareManagedProcessBinding("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.Base(binding.SpillDir), "dsh-subprocess-") {
		t.Fatalf("spill directory = %q", binding.SpillDir)
	}
	if _, err := os.Stat(binding.SpillDir); err != nil {
		t.Fatalf("spill directory missing before teardown: %v", err)
	}
	if err := root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(binding.SpillDir); !os.IsNotExist(err) {
		t.Fatalf("spill directory kept after teardown: %v", err)
	}
}

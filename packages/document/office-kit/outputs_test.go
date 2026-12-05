// Port of DSH packages/document/office-kit/tests/outputs.spec.ts and
// tests/output.spec.ts (selected cases).

package officekit

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newStore(t *testing.T, retentionMs int64) (*OutputStore, string) {
	root := filepath.Join(t.TempDir(), "outputs")
	store := NewOutputStore(OutputStoreOptions{Root: root, RetentionMs: retentionMs, MaxBytes: 8}, func(string) {})
	t.Cleanup(store.Dispose)
	return store, root
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestSavesOwnerOnlyFilesUnderAPerOwnerDirectory(t *testing.T) {
	store, root := newStore(t, 60_000)
	path, err := store.Save("session/a", "../report.pdf", []byte{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, "report.pdf") || filepath.Dir(filepath.Dir(filepath.Dir(path))) != root {
		t.Fatal(path)
	}
	if data, _ := os.ReadFile(path); string(data) != "\x01\x02" {
		t.Fatal(data)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		dir, _ := os.Stat(filepath.Dir(path))
		if info.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
			t.Fatal(info.Mode(), dir.Mode())
		}
	}
}

func TestDeletesTheOldestFilesToStayWithinTheByteBudget(t *testing.T) {
	store, _ := newStore(t, 60_000)
	first, _ := store.Save("a", "one.pdf", make([]byte, 4))
	second, _ := store.Save("a", "two.pdf", make([]byte, 4))
	third, _ := store.Save("b", "three.pdf", make([]byte, 4))
	if exists(first) || !exists(second) || !exists(third) {
		t.Fatal("eviction")
	}
	if _, err := store.Save("a", "big.pdf", make([]byte, 9)); codeOf(err) != CodeOutputTooLarge {
		t.Fatal(err)
	}
	if path, err := store.Save("a", "exact.pdf", make([]byte, 8)); err != nil || !strings.HasSuffix(path, "exact.pdf") {
		t.Fatal(path, err)
	}
}

func TestDeletesAFileWhenItsRetentionExpires(t *testing.T) {
	store, _ := newStore(t, 20)
	path, _ := store.Save("a", "one.pdf", []byte{1})
	deadline := time.Now().Add(5 * time.Second)
	for exists(path) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if exists(path) {
		t.Fatal("not expired")
	}
}

func TestReleasesOneOwnerAndDisposesTheRest(t *testing.T) {
	store, _ := newStore(t, 60_000)
	a, _ := store.Save("a", "a.pdf", []byte{1})
	b, _ := store.Save("b", "b.pdf", []byte{1})
	store.Release("a")
	store.Release("a")
	if exists(a) || exists(filepath.Dir(filepath.Dir(a))) || !exists(b) {
		t.Fatal("release")
	}
	store.Release("missing")
	store.Dispose()
	if exists(b) {
		t.Fatal("dispose")
	}
	if _, err := store.Save("a", "late.pdf", []byte{1}); codeOf(err) != CodeUnavailable {
		t.Fatal(err)
	}
}

func TestReadOutputRefusesLinksOversizedAndNonPdf(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.pdf")
	_ = os.WriteFile(file, []byte("%PDF-1.7\nbody\n%%EOF\n"), 0o600)
	if _, err := ReadPdf(file, 100, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPdf(file, 4, nil); codeOf(err) != CodeOutputTooLarge {
		t.Fatal(err)
	}
	if _, err := ReadPng(file, 100, nil); codeOf(err) != CodeInvalidOutput {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "bad.pdf"), []byte("%PDF-1.7\nno end"), 0o600)
	if _, err := ReadPdf(filepath.Join(dir, "bad.pdf"), 100, nil); codeOf(err) != CodeInvalidOutput {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link.pdf")
		_ = os.Symlink(file, link)
		if _, err := ReadOutput(link, 100, nil); codeOf(err) != CodeInvalidOutput {
			t.Fatal(err)
		}
	}
}

// Port of DSH packages/attachment/attachment-local/tests/file-store.spec.ts.
//
// Verbatim file storage has no image codec in it, so these cases translate
// without fixtures: they drive fileLeafName, saveFileVerbatim,
// saveFileStreamVerbatim, readFileStreamVerbatim and storedFilePath directly.
// The DSH cases that Inspect a Node-only detail are noted inline.

package attachmentlocal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// specFileRoot is DSH's `makeRoot`: a fresh `<tmp>/attachments/v1`.
func specFileRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "attachments", "v1")
}

func specReadStream(t *testing.T, reader io.ReadCloser) []byte {
	t.Helper()
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	return data
}

// TestSpecFileLeafNameOrdinaryAndPaths is file-store.spec.ts "keeps ordinary
// names and strips client paths of both separator styles".
func TestSpecFileLeafNameOrdinaryAndPaths(t *testing.T) {
	if got := FileLeafName(ptr("notes.pdf")); got != "notes.pdf" {
		t.Fatalf("%q", got)
	}
	if got := FileLeafName(ptr("/home/user/data.csv")); got != "data.csv" {
		t.Fatalf("%q", got)
	}
	if got := FileLeafName(ptr(`C:\Users\me\report.docx`)); got != "report.docx" {
		t.Fatalf("%q", got)
	}
}

// TestSpecFileLeafNameSanitisation is file-store.spec.ts "removes control
// characters, rewrites Windows-invalid characters, and bounds UTF-8 length".
func TestSpecFileLeafNameSanitisation(t *testing.T) {
	if got := FileLeafName(ptr("a\x00b\x1f.txt")); got != "ab.txt" {
		t.Fatalf("%q", got)
	}
	if got := FileLeafName(ptr(`a<b>c:d"e|f?g*h.txt`)); got != "a_b_c_d_e_f_g_h.txt" {
		t.Fatalf("%q", got)
	}
	if got := FileLeafName(ptr(strings.Repeat("x", 300) + ".bin")); len(got) != 255 {
		t.Fatalf("length %d", len(got))
	}
	multibyte := FileLeafName(ptr(strings.Repeat("文", 100) + ".txt"))
	if len(multibyte) > 255 {
		t.Fatalf("%d bytes", len(multibyte))
	}
	if !utf8.ValidString(multibyte) || strings.HasSuffix(multibyte, "\ufffd") {
		t.Fatalf("%q is not a valid prefix", multibyte)
	}
	// A trailing astral rune may not be cut in half (a lone surrogate in JS).
	emoji := FileLeafName(ptr("safe-" + strings.Repeat("x", 248) + "😀"))
	if !utf8.ValidString(emoji) || strings.HasSuffix(emoji, "\xed") {
		t.Fatalf("%q ends mid-rune", emoji)
	}
}

// TestSpecFileLeafNameWindowsRules is file-store.spec.ts "removes Windows
// trailing characters and protects reserved device names".
func TestSpecFileLeafNameWindowsRules(t *testing.T) {
	if got := FileLeafName(ptr("report. ")); got != "report" {
		t.Fatalf("%q", got)
	}
	if got := FileLeafName(ptr("CON")); got != "_CON" {
		t.Fatalf("%q", got)
	}
	if got := FileLeafName(ptr("com1.txt")); got != "_com1.txt" {
		t.Fatalf("%q", got)
	}
	if got := FileLeafName(ptr("con .txt")); got != "_con .txt" {
		t.Fatalf("%q", got)
	}
	if got := FileLeafName(ptr("com10.txt")); got != "com10.txt" {
		t.Fatalf("%q", got)
	}
}

// TestSpecFileLeafNamePlaceholders is file-store.spec.ts "falls back to a
// stable name for absent, empty, and dot-only inputs".
func TestSpecFileLeafNamePlaceholders(t *testing.T) {
	for _, value := range []*string{nil, ptr(""), ptr("   "), ptr("."), ptr("..")} {
		if got := FileLeafName(value); got != "file" {
			t.Errorf("%v -> %q", value, got)
		}
	}
}

// TestSpecSaveFileVerbatimExactBytes is file-store.spec.ts "stores the exact
// bytes read-only at a digest-and-name path".
func TestSpecSaveFileVerbatimExactBytes(t *testing.T) {
	root := specFileRoot(t)
	data := []byte{0, 1, 2, 250, 251, 252}
	ref, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: data, Name: ptr("blob.bin")})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha(data)
	if string(ref.AttachmentID) != "sha256:"+sum || ref.Name != "blob.bin" || ref.Bytes != len(data) {
		t.Fatalf("%+v", ref)
	}
	path, err := StoredFilePath(root, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, filepath.Join(sum, "blob.bin")) {
		t.Fatalf("path %s", path)
	}
	on, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(on, data) {
		t.Fatalf("read %q %v", on, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o400 {
			t.Fatalf("mode %v %v", info.Mode(), err)
		}
	}
}

// TestSpecSaveFileVerbatimZeroByte is file-store.spec.ts "accepts a zero-byte
// file".
func TestSpecSaveFileVerbatimZeroByte(t *testing.T) {
	root := specFileRoot(t)
	ref, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Name: ptr("empty.txt")})
	if err != nil || ref.Bytes != 0 {
		t.Fatalf("%+v %v", ref, err)
	}
	path, _ := StoredFilePath(root, ref)
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("stat %v %v", info, err)
	}
}

// TestSpecSaveFileVerbatimSanitisedNames is file-store.spec.ts "stores
// sanitized Windows-reserved and multibyte names".
func TestSpecSaveFileVerbatimSanitisedNames(t *testing.T) {
	root := specFileRoot(t)
	reserved, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Name: ptr("NUL.txt")})
	if err != nil || reserved.Name != "_NUL.txt" {
		t.Fatalf("%+v %v", reserved, err)
	}
	multibyte, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: []byte{1}, Name: ptr(strings.Repeat("文", 100))})
	if err != nil || len(multibyte.Name) > 255 {
		t.Fatalf("%+v %v", multibyte, err)
	}
	reservedPath, _ := StoredFilePath(root, reserved)
	if info, err := os.Stat(reservedPath); err != nil || info.Size() != 0 {
		t.Fatalf("reserved %v %v", info, err)
	}
	multibytePath, _ := StoredFilePath(root, multibyte)
	if on, err := os.ReadFile(multibytePath); err != nil || !bytes.Equal(on, []byte{1}) {
		t.Fatalf("multibyte %q %v", on, err)
	}
}

// TestSpecSaveFileVerbatimDeduplicates is file-store.spec.ts "deduplicates
// identical bytes and stores distinct names beside one digest".
func TestSpecSaveFileVerbatimDeduplicates(t *testing.T) {
	root := specFileRoot(t)
	data := []byte{7, 7, 7}
	first, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: data, Name: ptr("a.txt")})
	if err != nil {
		t.Fatal(err)
	}
	again, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: data, Name: ptr("a.txt")})
	if err != nil || again != first {
		t.Fatalf("again %+v %v", again, err)
	}
	renamed, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: data, Name: ptr("b.txt")})
	if err != nil || renamed.AttachmentID != first.AttachmentID {
		t.Fatalf("renamed %+v %v", renamed, err)
	}
	firstPath, _ := StoredFilePath(root, first)
	renamedPath, _ := StoredFilePath(root, renamed)
	firstInfo, err := os.Stat(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	renamedInfo, err := os.Stat(renamedPath)
	if err != nil {
		t.Fatal(err)
	}
	// DSH compares inodes; os.SameFile is the portable equivalent.
	if !os.SameFile(firstInfo, renamedInfo) {
		t.Fatal("aliases are not hard links to one object")
	}
	digestDir := filepath.Join(root, "files", sha(data)[:2], sha(data))
	entries, err := os.ReadDir(digestDir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, ",") != "a.txt,b.txt" {
		t.Fatalf("digest dir %v", names)
	}
}

// TestSpecSaveFileVerbatimRefusesCorruption is file-store.spec.ts "refuses a
// stored object whose bytes no longer match the digest".
func TestSpecSaveFileVerbatimRefusesCorruption(t *testing.T) {
	root := specFileRoot(t)
	ref, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: []byte{1, 2, 3}, Name: ptr("c.txt")})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := StoredFilePath(root, ref)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte{9, 9, 9}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: []byte{1, 2, 3}, Name: ptr("c.txt")}); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
}

// TestSpecSaveFileVerbatimAliasFailures is file-store.spec.ts "rejects a
// conflicting display-name alias and wraps alias publication failures".
func TestSpecSaveFileVerbatimAliasFailures(t *testing.T) {
	root := specFileRoot(t)
	data := []byte{1, 2, 3}
	ref, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: data, Name: ptr("alias.bin")})
	if err != nil {
		t.Fatal(err)
	}
	alias, _ := StoredFilePath(root, ref)
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, []byte{9, 9, 9}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: data, Name: ptr("alias.bin")}); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("conflicting alias: code %q (%v)", attachment.CodeOf(err), err)
	}

	source := filepath.Join(root, "missing-object")
	target := filepath.Join(root, "files", "ff", "missing", "alias.bin")
	if err := PublishImmutableAlias(root, source, target, strings.Repeat("f", 64)); attachment.CodeOf(err) != "ATTACHMENT_WRITE_FAILED" {
		t.Fatalf("publication: code %q (%v)", attachment.CodeOf(err), err)
	}
}

// TestSpecSaveFileStreamVerbatimOrderedChunks is file-store.spec.ts "stores
// ordered chunks without materializing one aggregate byte array".
func TestSpecSaveFileStreamVerbatimOrderedChunks(t *testing.T) {
	root := specFileRoot(t)
	reader := bytes.NewReader([]byte{0, 1, 2, 250, 251, 252})
	ref, err := SaveFileStreamVerbatim(root, attachment.SaveFileStreamAttachment{Data: reader, Name: ptr("large.bin")})
	if err != nil {
		t.Fatal(err)
	}
	expected := []byte{0, 1, 2, 250, 251, 252}
	if string(ref.AttachmentID) != "sha256:"+sha(expected) || ref.Name != "large.bin" || ref.Bytes != len(expected) {
		t.Fatalf("%+v", ref)
	}
	path, _ := StoredFilePath(root, ref)
	if on, err := os.ReadFile(path); err != nil || !bytes.Equal(on, expected) {
		t.Fatalf("read %q %v", on, err)
	}
}

// specInterruptingReader yields its chunks and cancels the signal between two
// of them, like DSH's generator that aborts mid-stream.
type specInterruptingReader struct {
	chunks [][]byte
	cancel func()
	index  int
}

func (r *specInterruptingReader) Read(p []byte) (int, error) {
	if r.index >= len(r.chunks) {
		return 0, io.EOF
	}
	chunk := r.chunks[r.index]
	r.index++
	n := copy(p, chunk)
	if r.index == 1 {
		r.cancel()
	}
	return n, nil
}

// specFailingReader fails after its first chunk.
type specFailingReader struct {
	chunks [][]byte
	index  int
}

func (r *specFailingReader) Read(p []byte) (int, error) {
	if r.index >= len(r.chunks) {
		return 0, errors.New("source failed")
	}
	chunk := r.chunks[r.index]
	r.index++
	return copy(p, chunk), nil
}

// TestSpecSaveFileStreamVerbatimCancellation is file-store.spec.ts "removes its
// staging file when cancellation interrupts the source".
func TestSpecSaveFileStreamVerbatimCancellation(t *testing.T) {
	root := specFileRoot(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("upload cancelled")
	reader := &specInterruptingReader{chunks: [][]byte{{1, 2}, {3, 4}}, cancel: func() { cancel(reason) }}
	if _, err := SaveFileStreamVerbatim(root, attachment.SaveFileStreamAttachment{Data: reader, Signal: ctx, Name: ptr("cancelled.bin")}); !errors.Is(err, reason) {
		t.Fatalf("err %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(root, "tmp")); err != nil || len(entries) != 0 {
		t.Fatalf("staging %v %v", entries, err)
	}
}

// TestSpecSaveFileStreamVerbatimSourceFailure is file-store.spec.ts "wraps
// source failures and removes the staging file".
func TestSpecSaveFileStreamVerbatimSourceFailure(t *testing.T) {
	root := specFileRoot(t)
	reader := &specFailingReader{chunks: [][]byte{{1, 2}}}
	if _, err := SaveFileStreamVerbatim(root, attachment.SaveFileStreamAttachment{Data: reader, Name: ptr("failed.bin")}); attachment.CodeOf(err) != "ATTACHMENT_WRITE_FAILED" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
	if entries, err := os.ReadDir(filepath.Join(root, "tmp")); err != nil || len(entries) != 0 {
		t.Fatalf("staging %v %v", entries, err)
	}
}

// TestSpecReadFileStreamVerbatimChunks is file-store.spec.ts "returns exact
// bounded chunks and accepts an empty file".
func TestSpecReadFileStreamVerbatimChunks(t *testing.T) {
	root := specFileRoot(t)
	data := make([]byte, (1<<16)+3)
	for i := range data {
		data[i] = byte(i % 251)
	}
	ref, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: data, Name: ptr("large.bin")})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := ReadFileStreamVerbatim(context.Background(), root, ref)
	if err != nil {
		t.Fatal(err)
	}
	if got := specReadStream(t, reader); !bytes.Equal(got, data) {
		t.Fatalf("stream %d bytes", len(got))
	}
	empty, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Name: ptr("empty.bin")})
	if err != nil {
		t.Fatal(err)
	}
	reader, err = ReadFileStreamVerbatim(context.Background(), root, empty)
	if err != nil {
		t.Fatal(err)
	}
	if got := specReadStream(t, reader); len(got) != 0 {
		t.Fatalf("empty stream %d bytes", len(got))
	}
}

// TestSpecReadFileStreamVerbatimReferenceErrors is file-store.spec.ts "rejects
// invalid, missing, and unreadable references with storage codes".
func TestSpecReadFileStreamVerbatimReferenceErrors(t *testing.T) {
	root := specFileRoot(t)
	missing := attachment.FileAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("c", 64)),
		Name:         "missing.bin",
		Bytes:        1,
	}
	escape := missing
	escape.Name = "../escape"
	if _, err := ReadFileStreamVerbatim(context.Background(), root, escape); attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
		t.Fatalf("invalid: code %q (%v)", attachment.CodeOf(err), err)
	}
	if _, err := ReadFileStreamVerbatim(context.Background(), root, missing); attachment.CodeOf(err) != "ATTACHMENT_NOT_FOUND" {
		t.Fatalf("missing: code %q (%v)", attachment.CodeOf(err), err)
	}

	saved, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: []byte{1}, Name: ptr("unreadable.bin")})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := StoredFilePath(root, saved)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	reader, err := ReadFileStreamVerbatim(context.Background(), root, saved)
	if err != nil {
		t.Fatalf("open: code %q (%v)", attachment.CodeOf(err), err)
	}
	defer reader.Close()
	if _, err := io.ReadAll(reader); attachment.CodeOf(err) != "ATTACHMENT_READ_FAILED" {
		t.Fatalf("unreadable: code %q (%v)", attachment.CodeOf(err), err)
	}
}

// TestSpecReadFileStreamVerbatimIntegrity is file-store.spec.ts "detects
// changed bytes and recorded lengths".
func TestSpecReadFileStreamVerbatimIntegrity(t *testing.T) {
	root := specFileRoot(t)
	ref, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: []byte{1, 2, 3}, Name: ptr("data.bin")})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := StoredFilePath(root, ref)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte{3, 2, 1}, 0o600); err != nil {
		t.Fatal(err)
	}
	reader, _ := ReadFileStreamVerbatim(context.Background(), root, ref)
	if _, err := io.ReadAll(reader); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("changed bytes: code %q (%v)", attachment.CodeOf(err), err)
	}
	reader.Close()
	if err := os.WriteFile(path, []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	wrong := ref
	wrong.Bytes = 4
	reader, _ = ReadFileStreamVerbatim(context.Background(), root, wrong)
	if _, err := io.ReadAll(reader); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("recorded length: code %q (%v)", attachment.CodeOf(err), err)
	}
	reader.Close()
}

// TestSpecReadFileStreamVerbatimCancellation is file-store.spec.ts "preserves
// caller cancellation before and during a read".
func TestSpecReadFileStreamVerbatimCancellation(t *testing.T) {
	root := specFileRoot(t)
	data := bytes.Repeat([]byte{7}, 1<<17)
	ref, err := SaveFileVerbatim(root, attachment.SaveFileAttachment{Data: data, Name: ptr("cancel.bin")})
	if err != nil {
		t.Fatal(err)
	}
	before := errors.New("cancelled before read")
	beforeCtx, cancelBefore := context.WithCancelCause(context.Background())
	cancelBefore(before)
	if _, err := ReadFileStreamVerbatim(beforeCtx, root, ref); !errors.Is(err, before) {
		t.Fatalf("before: %v", err)
	}

	during := errors.New("cancelled during read")
	duringCtx, cancelDuring := context.WithCancelCause(context.Background())
	reader, err := ReadFileStreamVerbatim(duringCtx, root, ref)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	buffer := make([]byte, 16)
	if _, err := reader.Read(buffer); err != nil {
		t.Fatalf("first chunk: %v", err)
	}
	cancelDuring(during)
	if _, err := reader.Read(buffer); !errors.Is(err, during) {
		t.Fatalf("during: %v", err)
	}
}

// TestSpecStoredFilePathValidation is file-store.spec.ts "rejects malformed
// digests and unsanitized names before deriving a path".
func TestSpecStoredFilePathValidation(t *testing.T) {
	good := attachment.FileAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
		Name:         "ok.txt",
		Bytes:        1,
	}
	short := good
	short.AttachmentID = attachment.AttachmentID("sha256:short")
	if _, err := StoredFilePath("/root", short); attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
		t.Fatalf("digest: code %q (%v)", attachment.CodeOf(err), err)
	}
	escape := good
	escape.Name = "../escape.txt"
	if _, err := StoredFilePath("/root", escape); attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
		t.Fatalf("escape: code %q (%v)", attachment.CodeOf(err), err)
	}
	nested := good
	nested.Name = "nested/name.txt"
	if _, err := StoredFilePath("/root", nested); attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
		t.Fatalf("nested: code %q (%v)", attachment.CodeOf(err), err)
	}
	path, err := StoredFilePath("/root", good)
	if err != nil || !strings.HasSuffix(path, filepath.Join(strings.Repeat("a", 64), "ok.txt")) {
		t.Fatalf("path %q %v", path, err)
	}
}

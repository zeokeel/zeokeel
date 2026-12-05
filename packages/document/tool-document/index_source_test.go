// Go-only cache and source-version cases: a cached conversion answers a second
// call without running the engine, an authoring change between the authorizing
// stat and the deferred read is refused, and a cached result never answers a
// call whose content reads the filesystem denies.
//
// DSH's equivalents (tests/tool-document.spec.ts "refuses a source that
// changed or grew after authorization" and "refuses a cached result once
// content reads are denied while metadata stays readable") rewrite the file
// from inside a fake Office service and spy on the filesystem. The Go Office
// service is concrete, so the change happens where the real call reaches the
// real filesystem: this row's model-route check (which a real render performs
// between the authorizing stat and the deferred read) rewrites the file, and a
// delegating backend denies content reads the way revoked permissions do.

package tooldocument

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// countingKit writes one line to `log` per invocation and converts.
func countingKit(t *testing.T, log string) string {
	t.Helper()
	return scriptedKit(t, `echo run >> "`+log+`"
case "$kit_command" in
  convert) `+kitOutputFlag+`printf 'converted' > "$output"; echo '{"backend":"native","missingFonts":[]}' ;;
  *) exit 2 ;;
esac
`)
}

// engineRuns counts the lines the Kit appended.
func engineRuns(t *testing.T, log string) int {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	return strings.Count(string(data), "run\n")
}

// TestAnswersACachedConversionWithoutRunningTheEngineAgain covers the cached
// result: the second conversion of an unchanged source never reaches the Kit,
// and both calls report the converted bytes.
func TestAnswersACachedConversionWithoutRunningTheEngineAgain(t *testing.T) {
	log := filepath.Join(t.TempDir(), "calls")
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: countingKit(t, log)})
	host.write(t, "report.docx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	first, _, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub)
	if err != nil {
		t.Fatal(err)
	}
	if runs := engineRuns(t, log); runs != 1 {
		t.Fatalf("the engine ran %d times for one unchanged source", runs)
	}
	for label, returned := range map[string]any{"first": first, "second": second} {
		value, ok := returned.(OfficeFileValue)
		if !ok || value.Format != "txt" || value.Bytes != int64(len("converted")) {
			t.Fatalf("%s result = %+v", label, returned)
		}
		if data, err := os.ReadFile(value.File); err != nil || string(data) != "converted" {
			t.Fatalf("%s file = %q (%v)", label, data, err)
		}
	}
}

// TestRefusesASourceReplacedBetweenAuthorizationAndTheRead covers a source
// rewritten after the authorizing stat: the deferred read refuses it as
// `OFFICE_SOURCE_CHANGED` instead of converting the new content silently, and
// the next call renders the new content.
func TestRefusesASourceReplacedBetweenAuthorizationAndTheRead(t *testing.T) {
	host := newOfficeHost(t, fakeKitCLI(t))
	input := host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	host.adapter.onResolve = func() {
		host.adapter.onResolve = nil
		if err := os.WriteFile(input, []byte("changed pptx bytes"), 0o644); err != nil {
			t.Errorf("rewrite: %v", err)
		}
	}
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub)
	if err == nil {
		t.Fatal("a source replaced after authorization was rendered")
	}
	if code := codeOfTool(err); code != CodeSourceChanged {
		t.Fatalf("code = %q (%v)", code, err)
	}
	if want := `cannot render "` + input + `": The source changed.`; err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
	if _, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub); err != nil {
		t.Fatalf("the unchanged source must still render: %v", err)
	}
}

// deniedReadFileSystem delegates every operation to the real local backend and,
// once `deny` is set, refuses content reads the way revoked permissions do.
type deniedReadFileSystem struct {
	dshfs.FileSystem
	deny *atomic.Bool
}

// denyContentReads is one denied content read.
func (d deniedReadFileSystem) denyContentReads(operation string, target dshfs.FsTarget) error {
	return dshfs.NewFsError(`cannot `+operation+` "`+target.DisplayPath+`": permission denied`, "FS_PERMISSION_DENIED", nil)
}

// ReadBytes implements dshfs.FileSystem.
func (d deniedReadFileSystem) ReadBytes(ctx context.Context, target dshfs.FsTarget, maxBytes int64) ([]byte, error) {
	if d.deny.Load() {
		return nil, d.denyContentReads("read", target)
	}
	return d.FileSystem.ReadBytes(ctx, target, maxBytes)
}

// ReadByteRange implements dshfs.FileSystem.
func (d deniedReadFileSystem) ReadByteRange(ctx context.Context, target dshfs.FsTarget, window dshfs.ByteRange) ([]byte, error) {
	if d.deny.Load() {
		return nil, d.denyContentReads("read", target)
	}
	return d.FileSystem.ReadByteRange(ctx, target, window)
}

// TestRefusesACachedResultWhenContentReadsAreDenied covers the cache-ordering
// guarantee: a call that cannot read the source content is refused before the
// Office service may answer from its cache, even though `stat` still answers.
func TestRefusesACachedResultWhenContentReadsAreDenied(t *testing.T) {
	deny := &atomic.Bool{}
	log := filepath.Join(t.TempDir(), "calls")
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: countingKit(t, log),
		WrapFS: func(inner dshfs.FileSystem) dshfs.FileSystem {
			return deniedReadFileSystem{FileSystem: inner, deny: deny}
		}})
	host.write(t, "report.docx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	if _, _, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub); err != nil {
		t.Fatal(err)
	}
	deny.Store(true)
	_, content, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub)
	if err == nil {
		t.Fatal("a cached conversion answered a call whose content reads were denied")
	}
	var fsError *dshfs.FsError
	if !errors.As(err, &fsError) || fsError.ErrorCode() != "FS_PERMISSION_DENIED" {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("message = %q", err.Error())
	}
	for _, block := range content {
		if strings.Contains(block.Text, "Converted") {
			t.Fatalf("the denied call reported a conversion: %q", block.Text)
		}
	}
	if runs := engineRuns(t, log); runs != 1 {
		t.Fatalf("the engine ran %d times", runs)
	}
	if attachment.IsAttachmentError(err) {
		t.Fatal("a filesystem refusal is not an attachment refusal")
	}
	// Once reads answer again the cached result still serves the call, and the
	// engine still never ran twice.
	deny.Store(false)
	if _, _, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub); err != nil {
		t.Fatal(err)
	}
	if runs := engineRuns(t, log); runs != 1 {
		t.Fatalf("the engine ran %d times", runs)
	}
}

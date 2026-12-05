// Go-only engine-limit tests: the real Office provider and the real Kit CLI
// transport are configured with tight engine limits (source bytes, output
// bytes, the engine deadline, cancellation), and the three tools must classify
// what the engine reports exactly as DSH's fake-Kit cases do.
//
// DSH's spec substitutes a fake `officeKit` service and makes the fake Kit
// raise `input-too-large` / `output-too-large` / `timeout` itself. The Go
// provider is concrete, so the Kit is substituted one layer lower — a scripted
// `dsoffice` CLI — and the provider's own limit enforcement executes for real
// (office-kit PARITY: provider limits, queues, output store and error
// classification all run).

package tooldocument

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// scriptedKit writes one executable POSIX shell script standing in for the
// deployment's Kit CLI. The script receives the Kit command as `$1` and the
// remaining flags after it.
func scriptedKit(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("environment: the fake Kit CLI is a POSIX shell script")
	}
	script := "#!/bin/sh\nkit_command=\"$1\"\nshift\n" + body
	path := filepath.Join(t.TempDir(), "dsoffice")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// kitOutputFlag is the shell prelude resolving `--output` for a fake convert.
const kitOutputFlag = `output=""
while [ $# -gt 0 ]; do
  case "$1" in
    --output) output="$2"; shift 2 ;;
    *) shift ;;
  esac
done
`

// executeWithSignal runs one tool call with a caller-owned signal.
func (h *officeHost) executeWithSignal(t *testing.T, name string, args map[string]any, stub *agenttest.Stub, signal context.Context) error {
	t.Helper()
	definition, err := h.service.Get(name, nil)
	if err != nil || definition == nil {
		t.Fatalf("%s: %v", name, err)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	_, err = definition.Execute(raw, &tools.ToolExecution{Name: name, Signal: signal, Agent: stub})
	return err
}

// TestRefusesAConversionWhoseSourceExceedsTheEngineInputLimit covers DSH
// "refuses an oversized source": the Office provider's `maxInputBytes` is the
// limit that fires, and the tool reports `OFFICE_INPUT_TOO_LARGE`.
func TestRefusesAConversionWhoseSourceExceedsTheEngineInputLimit(t *testing.T) {
	kit := scriptedKit(t, `case "$kit_command" in
  convert) `+kitOutputFlag+`printf 'converted' > "$output"; echo '{"backend":"native","missingFonts":[]}' ;;
  *) exit 2 ;;
esac
`)
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: kit, KitConfig: map[string]any{
		"maxInputBytes": 8, "maxSourceBytes": 64,
	}})
	input := host.write(t, "report.docx", []byte(strings.Repeat("a", 128)))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub)
	if err == nil {
		t.Fatal("an oversized source converted")
	}
	if code := codeOfTool(err); code != CodeInputTooLarge {
		t.Fatalf("code = %q (%v)", code, err)
	}
	want := `cannot convert "` + input + `": The Office source exceeds maxInputBytes.`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

// TestRefusesAConversionWhoseOutputExceedsTheEngineOutputLimit covers DSH
// "refuses an oversized conversion output": the engine's `maxOutputBytes`
// bounds the file the converter wrote, and the tool reports
// `OFFICE_OUTPUT_TOO_LARGE`.
func TestRefusesAConversionWhoseOutputExceedsTheEngineOutputLimit(t *testing.T) {
	kit := scriptedKit(t, `case "$kit_command" in
  convert) `+kitOutputFlag+`head -c 4096 /dev/zero | tr '\0' 'x' > "$output"; echo '{"backend":"native","missingFonts":[]}' ;;
  *) exit 2 ;;
esac
`)
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: kit, KitConfig: map[string]any{
		"maxOutputBytes": 64,
	}})
	input := host.write(t, "report.docx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub)
	if err == nil {
		t.Fatal("an oversized conversion output was stored")
	}
	if code := codeOfTool(err); code != CodeOutputTooLarge {
		t.Fatalf("code = %q (%v)", code, err)
	}
	want := `cannot convert "` + input + `": The converter output exceeds its byte limit.`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

// TestReportsTheKitEngineDeadlineAsATimeout covers DSH "reports a timeout":
// the Kit reports its own deadline category, and the tool reports
// `OFFICE_TIMEOUT` with the engine's message.
func TestReportsTheKitEngineDeadlineAsATimeout(t *testing.T) {
	kit := scriptedKit(t, `case "$kit_command" in
  convert) echo '{"code":"timeout","error":"the engine deadline of 50 ms expired"}' >&2; exit 1 ;;
  *) exit 2 ;;
esac
`)
	// A short deadline keeps the case honest: the transport's own grace is
	// untouched because the engine answers first.
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: kit, KitConfig: map[string]any{"timeoutMs": 50}})
	input := host.write(t, "report.docx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub)
	if err == nil {
		t.Fatal("a timed-out conversion succeeded")
	}
	if code := codeOfTool(err); code != CodeTimeout {
		t.Fatalf("code = %q (%v)", code, err)
	}
	want := `cannot convert "` + input + `": the engine deadline of 50 ms expired`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

// TestCancelsARunningEngineConversion covers the cancellation boundary: a
// caller signal kills the engine child and the tool reports the cancellation
// itself rather than an engine failure.
func TestCancelsARunningEngineConversion(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	kit := scriptedKit(t, `case "$kit_command" in
  convert) : > "`+marker+`"; exec sleep 60 ;;
  *) exit 2 ;;
esac
`)
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: kit})
	host.write(t, "report.docx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	signal, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- host.executeWithSignal(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub, signal)
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the conversion never reached the engine")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a cancelled conversion succeeded")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want the cancellation", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the cancelled conversion did not settle")
	}
}

// TestRefusesARenderedImageAboveThePerImageAttachmentLimit covers DSH
// "refuses an image above the per-image attachment byte limit": the lower
// deployment attachment limit bounds every rendered image, and the tool
// reports `OFFICE_OUTPUT_TOO_LARGE` before storing anything.
func TestRefusesARenderedImageAboveThePerImageAttachmentLimit(t *testing.T) {
	directory := t.TempDir()
	page := writePNG(t, directory, "page.png", 40, 30)
	kit := scriptedKit(t, `case "$kit_command" in
  render) outdir=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --output-dir) outdir="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    mkdir -p "$outdir"
    cp "`+page+`" "$outdir/page-0001.png"
    printf '{"schemaVersion":1,"dpi":144,"pageCount":1,"missingFonts":[],"images":[{"index":1,"page":1,"path":"%s/page-0001.png","width":40,"height":30,"byteLength":%s}]}\n' "$outdir" "$(wc -c < "`+page+`")"
    ;;
  *) exit 2 ;;
esac
`)
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: kit,
		Store: attachmentlocal.Config{MaxImageBytes: 16}})
	input := host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub)
	if err == nil {
		t.Fatal("an oversized image was stored")
	}
	if code := codeOfTool(err); code != CodeOutputTooLarge {
		t.Fatalf("code = %q (%v)", code, err)
	}
	if want := `cannot render "` + input + `": an image exceeds the 16-byte image limit`; !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("message = %q, want the %q prefix", err.Error(), want)
	}
}

// TestRefusesAMessageBatchAboveTheAttachmentImageCountLimit covers the count
// gate the tool composes from its own `maxImages` and the deployment's
// `maxImagesPerMessage`: the lower deployment count reaches the engine as the
// page limit, and the attachment store refuses a result that exceeds it.
func TestRefusesAMessageBatchAboveTheAttachmentImageCountLimit(t *testing.T) {
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: fakeKitCLI(t),
		Store: attachmentlocal.Config{MaxImagesPerMessage: 1}})
	input := host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub)
	if err == nil {
		t.Fatal("a two-image result was stored under a one-image message limit")
	}
	// The composed count reached the engine.
	argv := readArgv(t)
	index := slices.Index(argv, "--max-pages")
	if index < 0 || index+1 >= len(argv) || argv[index+1] != "1" {
		t.Fatalf("the engine page limit = %v", argv)
	}
	// The store's own refusal arrives as the attachment error DSH rethrows.
	if !attachment.IsAttachmentError(err) || attachment.CodeOf(err) != "TOO_MANY_IMAGES" {
		t.Fatalf("code = %q (%v)", attachment.CodeOf(err), err)
	}
	if want := `cannot render "` + input + `": `; !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("message = %q, want the %q prefix", err.Error(), want)
	}
	if codeOfTool(err) != "" {
		t.Fatalf("an attachment refusal must not become an Office tool error: %q", codeOfTool(err))
	}
}

// TestPassesTheLowerOfTheToolAndDeploymentImageCounts covers the other side of
// the composition: a lower `maxImages` of this row bounds the engine even when
// the deployment allows more.
func TestPassesTheLowerOfTheToolAndDeploymentImageCounts(t *testing.T) {
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: fakeKitCLI(t), ToolConfig: map[string]any{"maxImages": 1}})
	host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	if _, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub); err != nil {
		t.Fatal(err)
	}
	argv := readArgv(t)
	index := slices.Index(argv, "--max-pages")
	if index < 0 || index+1 >= len(argv) || argv[index+1] != "1" {
		t.Fatalf("the engine page limit = %v", argv)
	}
}

// TestTheRealEngineRefusesMoreImagesThanTheCountLimit drives the published Kit
// CLI and its real engine: the composed count is the engine's own page limit,
// so a two-page document under a one-image limit is refused by the engine and
// reported as `OFFICE_OUTPUT_TOO_LARGE` with the render next step.
func TestTheRealEngineRefusesMoreImagesThanTheCountLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("environment: the real Kit CLI starts a LibreOffice engine")
	}
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: realKitCLI(t), ToolConfig: map[string]any{"maxImages": 1}})
	input := host.write(t, "two-pages.docx", pagedDocx(t, 2))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "two-pages.docx"}, stub)
	if err == nil {
		t.Fatal("a two-page render passed a one-image limit")
	}
	if code := codeOfTool(err); code != CodeOutputTooLarge {
		t.Fatalf("code = %q (%v)", code, err)
	}
	want := `cannot render "` + input + `": Selected page count exceeds maxPages`
	if !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("message = %q, want the %q prefix", err.Error(), want)
	}
	if !strings.HasSuffix(err.Error(), "Select fewer pages, a smaller range, or a lower dpi.") {
		t.Fatalf("message = %q, want the render next step", err.Error())
	}
}

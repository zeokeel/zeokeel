// Go-only tests of the deployment Kit transport (kitcli.go): the published
// Kit CLI stands in for DSH's in-process Kit import, so its JSON results and
// `ConversionError` categories must reach the provider's seam unchanged. Every
// case drives a scripted `dsoffice`; the real published CLI is exercised by
// kitcli_real_test.go.

package officekit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// TestMain starts every case from an unset Kit knob: the Loader row discovers
// the deployment's Kit CLI from it, so a developer's own Kit must not change
// what these tests observe. Each CLI case sets the knob it needs.
func TestMain(m *testing.M) {
	_ = os.Unsetenv(KitCLIEnvironment)
	os.Exit(m.Run())
}

// fakeKitCommand writes an executable POSIX shell script standing in for the
// deployment's Kit CLI and returns its path. The script inherits the test's
// environment, so a body reads the fixtures through variables the test sets.
func fakeKitCommand(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("environment: the fake Kit CLI is a POSIX shell script")
	}
	path := filepath.Join(t.TempDir(), "dsoffice")
	script := "#!/bin/sh\n" +
		// Record the complete argv so a test can assert the protocol.
		"if [ -n \"$FAKE_KIT_ARGV\" ]; then printf '%s\\n' \"$@\" > \"$FAKE_KIT_ARGV\"; fi\n" +
		body
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeKitArgs is a shell prelude that resolves the paths a fake writes.
const fakeKitArgs = `input=""; output=""; outdir=""
while [ $# -gt 1 ]; do
  case "$1" in
    --input) input="$2"; shift 2 ;;
    --output) output="$2"; shift 2 ;;
    --output-dir) outdir="$2"; shift 2 ;;
    *) shift ;;
  esac
done
`

// argvOf reads the argv a fake recorded.
func argvOf(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// converterOf builds the transport's converter directly.
func converterOf(t *testing.T, kit *KitCLI, options ConverterOptions) Converter {
	t.Helper()
	converter, err := kit.CreateConverter(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = converter.Dispose() })
	return converter
}

// TestLoadsTheDeploymentKitCLIFromTheKnob covers every accepted
// `ZEOKEEL_OFFICE_KIT` shape and the two absence classes.
func TestLoadsTheDeploymentKitCLIFromTheKnob(t *testing.T) {
	if _, err := ParseKitCLI(""); !errors.Is(err, ErrKitNotInstalled) {
		t.Fatalf("unset knob: %v", err)
	}
	script := fakeKitCommand(t, "echo '{}'\n")
	if kit, err := ParseKitCLI(script); err != nil || kit.Command != script || len(kit.Prefix) != 0 {
		t.Fatalf("%v %+v", err, kit)
	}
	// A Kit package root resolves the published entry script, run with node.
	node, nodeErr := exec.LookPath("node")
	directory := t.TempDir()
	entry := filepath.Join(directory, "lib", "cli.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	kit, err := ParseKitCLI(directory)
	if nodeErr == nil {
		if err != nil || kit.Command != node || len(kit.Prefix) != 1 || kit.Prefix[0] != entry {
			t.Fatalf("%v %+v", err, kit)
		}
	} else if err == nil {
		t.Fatalf("a node entry resolved without node: %+v", kit)
	}
	// An install prefix resolves the published bin shim first.
	prefix := t.TempDir()
	bin := filepath.Join(prefix, "node_modules", ".bin", "dsoffice")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if kit, err := ParseKitCLI(prefix); err != nil || kit.Command != bin {
		t.Fatalf("%v %+v", err, kit)
	}
	// A bare name resolves on PATH, without an engine anchor.
	t.Setenv("PATH", filepath.Dir(script)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if kit, err := ParseKitCLI("dsoffice"); err != nil || kit.Command != "dsoffice" {
		t.Fatalf("%v %+v", err, kit)
	} else if kit.engineResolver() != nil {
		t.Fatal("a bare command cannot anchor engine resolution")
	}
	// A configured but missing Kit is an unloadable Kit, not an absent one.
	if _, err := ParseKitCLI(filepath.Join(t.TempDir(), "absent")); err == nil || errors.Is(err, ErrKitNotInstalled) {
		t.Fatalf("missing path: %v", err)
	}
	empty := t.TempDir()
	if _, err := ParseKitCLI(empty); err == nil || !strings.Contains(err.Error(), "Cannot find a LibreOffice Kit command under") {
		t.Fatalf("empty directory: %v", err)
	}
	// A non-executable command file is refused on this platform.
	plain := filepath.Join(t.TempDir(), "dsoffice")
	if err := os.WriteFile(plain, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if _, err := ParseKitCLI(plain); err == nil || !strings.Contains(err.Error(), "is not executable") {
			t.Fatalf("plain file: %v", err)
		}
	}
}

// TestReportsTheDeploymentWithoutAKitExactlyAsDSHDoes: an unset knob is a DSH
// deployment without Kit — the verbatim unavailable failure, logged once per
// distinct failure, and discovery reporting nothing.
func TestReportsTheDeploymentWithoutAKitExactlyAsDSHDoes(t *testing.T) {
	f := mountProvider(t, nil, nil, nil)
	for range 2 {
		_, err := f.kit.Convert(context.Background(), docxRequest("a"))
		want := "LibreOffice Kit is not installed. " + kitInstallHint
		if codeOf(err) != CodeUnavailable || err.Error() != want {
			t.Fatalf("err = %v", err)
		}
	}
	if info, err := f.kit.DiscoverRuntime(); info != nil || err != nil {
		t.Fatalf("%+v %v", info, err)
	}
	logged := 0
	for _, record := range f.root.LoggerService().Records() {
		if record.Level == cordis.LogWarn {
			logged++
		}
	}
	if logged != 1 {
		t.Fatalf("warnings = %d, want one per distinct failure", logged)
	}
}

// TestConvertsThroughTheDeploymentKitCLI: the `convert` command's args, the
// JSON result, and the written PDF reach the provider's result.
func TestConvertsThroughTheDeploymentKitCLI(t *testing.T) {
	argv := filepath.Join(t.TempDir(), "argv")
	script := fakeKitCommand(t, fakeKitArgs+
		"printf '%%PDF-1.7\\n%%%%EOF\\n' > \"$output\"\n"+
		"echo '{\"backend\":\"native\",\"missingFonts\":[\"Missing Serif\"],\"pageCount\":2}'\n")
	t.Setenv("FAKE_KIT_ARGV", argv)
	t.Setenv(KitCLIEnvironment, script)
	f := mountProvider(t, nil, nil, map[string]any{"timeoutMs": 4321})
	result, err := f.kit.Convert(context.Background(), docxRequest("a"))
	if err != nil {
		t.Fatal(err)
	}
	if string(result.PDF) != "%PDF-1.7\n%%EOF\n" || len(result.MissingFonts) != 1 || result.MissingFonts[0] != "Missing Serif" {
		t.Fatalf("%+v", result)
	}
	if result.Generation != f.kit.Generation {
		t.Fatal("generation")
	}
	args := argvOf(t, argv)
	if args[0] != "convert" || !contains(args, "--input") || !contains(args, "--output") {
		t.Fatalf("argv = %v", args)
	}
	if !strings.HasSuffix(args[indexOf(t, args, "--input")+1], string(filepath.Separator)+"source.docx") {
		t.Fatalf("input = %v", args)
	}
	if !strings.HasSuffix(args[indexOf(t, args, "--output")+1], string(filepath.Separator)+"converted.pdf") {
		t.Fatalf("output = %v", args)
	}
	if args[indexOf(t, args, "--timeout-ms")+1] != "4321" || args[indexOf(t, args, "--max-input-bytes")+1] != "52428800" {
		t.Fatalf("limits = %v", args)
	}
	// The scratch directory is removed once the operation settles.
	if entries, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(entries) != 0 {
		t.Fatalf("scratch left behind: %v %v", entries, err)
	}
}

// TestConvertsFormatsAndRecalculatesThroughTheDeploymentKitCLI: `convert`
// carries `--sheet` and the output extension, and `recalculate` is its own
// command.
func TestConvertsFormatsAndRecalculatesThroughTheDeploymentKitCLI(t *testing.T) {
	argv := filepath.Join(t.TempDir(), "argv")
	script := fakeKitCommand(t, fakeKitArgs+
		"printf 'converted' > \"$output\"\n"+
		"echo '{\"backend\":\"native\",\"missingFonts\":[]}'\n")
	t.Setenv("FAKE_KIT_ARGV", argv)
	t.Setenv(KitCLIEnvironment, script)
	f := mountProvider(t, nil, nil, nil)
	source := docxRequest("a").Source
	converted, err := f.kit.ConvertTo(context.Background(), OfficeConversionRequest{Extension: "xlsx", Format: "csv",
		Sheet: "Sheet2", Source: source, Output: OfficeOutputTarget{Owner: "s1", Name: "book.csv"}})
	if err != nil || converted.Bytes != int64(len("converted")) || converted.MissingFonts == nil {
		t.Fatalf("%+v %v", converted, err)
	}
	args := argvOf(t, argv)
	if args[0] != "convert" || args[indexOf(t, args, "--sheet")+1] != "Sheet2" ||
		!strings.HasSuffix(args[indexOf(t, args, "--output")+1], "output.csv") {
		t.Fatalf("argv = %v", args)
	}
	recalculated, err := f.kit.Recalculate(context.Background(), OfficeRecalculationRequest{Extension: "xlsx", Format: "xlsx",
		Source: source, Output: OfficeOutputTarget{Owner: "s1", Name: "book.xlsx"}})
	if err != nil || recalculated.Bytes != int64(len("converted")) {
		t.Fatalf("%+v %v", recalculated, err)
	}
	args = argvOf(t, argv)
	if args[0] != "recalculate" || contains(args, "--sheet") || !strings.HasSuffix(args[indexOf(t, args, "--output")+1], "output.xlsx") {
		t.Fatalf("argv = %v", args)
	}
}

// TestRendersImagesThroughTheDeploymentKitCLI: `render --output-dir` results
// (paths, geometry, page/sheet/range labels) reach the provider's images.
func TestRendersImagesThroughTheDeploymentKitCLI(t *testing.T) {
	directory := t.TempDir()
	first, second := filepath.Join(directory, "one.png"), filepath.Join(directory, "two.png")
	if err := os.WriteFile(first, testPng(3, 4), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, testPng(5, 6), 0o600); err != nil {
		t.Fatal(err)
	}
	argv := filepath.Join(t.TempDir(), "argv")
	script := fakeKitCommand(t, fakeKitArgs+
		"mkdir -p \"$outdir\"\n"+
		"cp \"$FAKE_KIT_FIRST\" \"$outdir/page-0001.png\"\n"+
		"cp \"$FAKE_KIT_SECOND\" \"$outdir/page-0002.png\"\n"+
		"printf '{\"schemaVersion\":1,\"dpi\":144,\"pageCount\":3,\"missingFonts\":[\"Missing Serif\"],\"images\":["+
		"{\"index\":1,\"page\":1,\"path\":\"%s/page-0001.png\",\"width\":3,\"height\":4,\"byteLength\":%d},"+
		"{\"index\":2,\"sheet\":\"Data\",\"range\":\"A1:B2\",\"path\":\"%s/page-0002.png\",\"width\":5,\"height\":6,\"byteLength\":%d}]}\\n'"+
		" \"$outdir\" \"$(wc -c < \"$FAKE_KIT_FIRST\")\" \"$outdir\" \"$(wc -c < \"$FAKE_KIT_SECOND\")\"\n")
	t.Setenv("FAKE_KIT_ARGV", argv)
	t.Setenv("FAKE_KIT_FIRST", first)
	t.Setenv("FAKE_KIT_SECOND", second)
	t.Setenv(KitCLIEnvironment, script)
	f := mountProvider(t, nil, nil, nil)
	request := imagesRequest("docx", docxRequest("a").Source)
	request.DPI = 144
	result, err := f.kit.RenderImages(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.PageCount != 3 || result.DPI != 144 || result.Renderer != RendererLibreOffice {
		t.Fatalf("%+v", result)
	}
	if len(result.MissingFonts) != 1 || result.MissingFonts[0] != "Missing Serif" {
		t.Fatalf("missing fonts: %v", result.MissingFonts)
	}
	if len(result.Images) != 2 || result.Images[0].Page != 1 || result.Images[1].Sheet != "Data" || result.Images[1].Range != "A1:B2" {
		t.Fatalf("images: %+v", result.Images)
	}
	if result.Images[0].Width != 3 || result.Images[1].Height != 6 || len(result.Images[1].PNG) == 0 {
		t.Fatalf("images: %+v", result.Images)
	}
	args := argvOf(t, argv)
	for _, expected := range [][2]string{{"--dpi", "144"}, {"--max-pages", "10"}, {"--max-pixels", "1048576"}, {"--max-dimension", "1000"}} {
		if value := args[indexOf(t, args, expected[0])+1]; value != expected[1] {
			t.Fatalf("%s = %q in %v", expected[0], value, args)
		}
	}
	if args[0] != "render" || !contains(args, "--output-dir") || contains(args, "--pages") {
		t.Fatalf("argv = %v", args)
	}
}

// TestReportsRenderedImagesAboveTheImageByteLimit: the Kit's declared image
// bytes are checked before any file is read, as DSH does.
func TestReportsRenderedImagesAboveTheImageByteLimit(t *testing.T) {
	script := fakeKitCommand(t, fakeKitArgs+
		"mkdir -p \"$outdir\"\n"+
		"printf '{\"dpi\":96,\"pageCount\":1,\"missingFonts\":[],\"images\":[{\"index\":1,\"page\":1,\"path\":\"%s/a.png\",\"width\":1,\"height\":1,\"byteLength\":5000}]}\\n' \"$outdir\"\n")
	t.Setenv(KitCLIEnvironment, script)
	f := mountProvider(t, nil, nil, nil)
	request := imagesRequest("docx", docxRequest("a").Source)
	request.MaxBytes = 4000
	_, err := f.kit.RenderImages(context.Background(), request)
	if codeOf(err) != CodeOutputTooLarge {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "The rendered images total 5000 bytes, above the 4000-byte limit.") {
		t.Fatalf("message = %q", err)
	}
}

// TestRefusesAnEmptyImageSelection: the CLI surface cannot select no pages.
func TestRefusesAnEmptyImageSelection(t *testing.T) {
	script := fakeKitCommand(t, "echo '{}'\n")
	t.Setenv(KitCLIEnvironment, script)
	f := mountProvider(t, nil, nil, nil)
	request := imagesRequest("docx", docxRequest("a").Source)
	request.Pages = []int{}
	_, err := f.kit.RenderImages(context.Background(), request)
	if codeOf(err) != CodeInvalidRequest {
		t.Fatalf("err = %v", err)
	}
}

// TestMapsTheDeploymentKitFailureCategories: published categories cross as
// themselves with the Kit's message; unpublished ones and unreadable failures
// become DSH's generic conversion failure.
func TestMapsTheDeploymentKitFailureCategories(t *testing.T) {
	for _, c := range []struct {
		name    string
		body    string
		want    OfficeKitErrorCode
		message string
	}{
		{"published", "echo '{\"code\":\"invalid-document\",\"error\":\"Input is not a supported, bounded OOXML archive.\"}' >&2\nexit 1\n",
			CodeInvalidDocument, "Input is not a supported, bounded OOXML archive."},
		{"unpublished", "echo '{\"code\":\"kaboom\",\"error\":\"boom\"}' >&2\nexit 1\n", CodeFailed, "LibreOffice conversion failed."},
		{"not-json", "echo 'segfault' >&2\nexit 139\n", CodeFailed, "LibreOffice conversion failed."},
	} {
		t.Run(c.name, func(t *testing.T) {
			script := fakeKitCommand(t, c.body)
			t.Setenv(KitCLIEnvironment, script)
			f := mountProvider(t, nil, nil, nil)
			_, err := f.kit.Convert(context.Background(), docxRequest("a"))
			if codeOf(err) != c.want || err.Error() != c.message {
				t.Fatalf("%v %q", err, err.Error())
			}
		})
	}
	// The transport's own classification is the published category.
	var conversion *KitConversionError
	var err error = &KitConversionError{Code: "timeout", Message: "engine timed out"}
	if !errors.As(err, &conversion) || conversion.ErrorCode() != "timeout" {
		t.Fatalf("err = %v", err)
	}
}

// TestDiscoversTheKitRuntimeThroughTheDeploymentKitCLI: `capabilities --json`
// supplies the runtime metadata; a Kit reporting no engine is DSH's undefined.
func TestDiscoversTheKitRuntimeThroughTheDeploymentKitCLI(t *testing.T) {
	script := fakeKitCommand(t, "if [ \"$1\" = \"capabilities\" ]; then "+
		"echo '{\"runtime\":{\"version\":\"0.2.4\",\"backend\":\"native\"},\"conversions\":[]}'; exit 0; fi\n")
	t.Setenv(KitCLIEnvironment, script)
	f := mountProvider(t, nil, nil, nil)
	info, err := f.kit.DiscoverRuntime()
	if err != nil || info["version"] != "0.2.4" || info["backend"] != "native" || len(info) != 2 {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := json.Marshal(info); err != nil {
		t.Fatal(err)
	}

	empty := fakeKitCommand(t, "echo '{\"runtime\":null}'\n")
	t.Setenv(KitCLIEnvironment, empty)
	f2 := mountProvider(t, nil, nil, nil)
	if info, err := f2.kit.DiscoverRuntime(); info != nil || err != nil {
		t.Fatalf("%+v %v", info, err)
	}

	absent := fakeKitCommand(t, "echo '{\"code\":\"unavailable\",\"error\":\"no engine\"}' >&2\nexit 1\n")
	t.Setenv(KitCLIEnvironment, absent)
	f3 := mountProvider(t, nil, nil, nil)
	for range 2 {
		if info, err := f3.kit.DiscoverRuntime(); info != nil || err != nil {
			t.Fatalf("%+v %v", info, err)
		}
	}
	// A non-unavailable failure propagates (DSH throws it).
	broken := fakeKitCommand(t, "echo 'boom' >&2\nexit 2\n")
	t.Setenv(KitCLIEnvironment, broken)
	f4 := mountProvider(t, nil, nil, nil)
	if info, err := f4.kit.DiscoverRuntime(); info != nil || err == nil {
		t.Fatalf("%+v %v", info, err)
	}
}

// TestHonorsTheKitTimeoutAndCallerCancellation: the child is stopped at the
// Kit's deadline (category `timeout`) or at the caller's cause, and neither
// waits for the process.
func TestHonorsTheKitTimeoutAndCallerCancellation(t *testing.T) {
	script := fakeKitCommand(t, "exec sleep 30\n")
	kit := &KitCLI{Command: script, Grace: 100 * time.Millisecond}
	converter := converterOf(t, kit, ConverterOptions{TimeoutMs: 150})
	directory := t.TempDir()
	started := time.Now()
	_, err := converter.Render(context.Background(), filepath.Join(directory, "in.docx"), filepath.Join(directory, "out.pdf"))
	var conversion *KitConversionError
	if !errors.As(err, &conversion) || conversion.Code != "timeout" {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("the timeout took %s", elapsed)
	}

	signal, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	started = time.Now()
	_, err = converter.Convert(signal, filepath.Join(directory, "in.docx"), filepath.Join(directory, "out.docx"), "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("cancellation took %s", elapsed)
	}
}

// TestBoundsOversizedKitResults: a Kit printing more than the transport keeps
// is refused instead of buffered, and the failure is the generic category.
func TestBoundsOversizedKitResults(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("environment: the fake Kit CLI is a POSIX shell script")
	}
	script := fakeKitCommand(t, "dd if=/dev/zero bs=1024 count=2048 2>/dev/null | tr '\\0' 'x'\n")
	kit := &KitCLI{Command: script, MaxResultBytes: 4096}
	converter := converterOf(t, kit, ConverterOptions{})
	directory := t.TempDir()
	started := time.Now()
	_, err := converter.Render(context.Background(), filepath.Join(directory, "in.docx"), filepath.Join(directory, "out.pdf"))
	var conversion *KitConversionError
	if !errors.As(err, &conversion) || conversion.Code != "failed" {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "more than 4096 bytes") {
		t.Fatalf("message = %q", err)
	}
	if elapsed := time.Since(started); elapsed > 30*time.Second {
		t.Fatalf("the bounded read took %s", elapsed)
	}
}

// TestReportsAnUnloadableKitAsUnavailable: a knob naming a command that cannot
// run is DSH's "could not be loaded" unavailable failure, and the row keeps
// working afterwards.
func TestReportsAnUnloadableKitAsUnavailable(t *testing.T) {
	t.Setenv(KitCLIEnvironment, filepath.Join(t.TempDir(), "absent"))
	f := mountProvider(t, nil, nil, nil)
	_, err := f.kit.Convert(context.Background(), docxRequest("a"))
	if codeOf(err) != CodeUnavailable || !strings.Contains(err.Error(), "LibreOffice Kit could not be loaded. "+kitInstallHint) {
		t.Fatalf("err = %v", err)
	}
	if info, err := f.kit.DiscoverRuntime(); info != nil || err != nil {
		t.Fatalf("%+v %v", info, err)
	}
	// The interactive editor is not part of the CLI surface: a working CLI
	// still cannot open one.
	t.Setenv(KitCLIEnvironment, fakeKitCommand(t, "echo '{}'\n"))
	working := mountProvider(t, nil, nil, nil)
	if _, err := working.kit.OpenDocument(OfficeEditorRequest{Format: "docx"}); codeOf(err) != CodeUnavailable ||
		!strings.Contains(err.Error(), "LibreOffice Kit editor is not installed. "+kitInstallHint) {
		t.Fatalf("err = %v", err)
	}
}

// TestCancellationWinsOverTheTransportFailure: a cancelled operation settles as
// the caller's cause, not as the killed child's failure.
func TestCancellationWinsOverTheTransportFailure(t *testing.T) {
	script := fakeKitCommand(t, "exec sleep 30\n")
	t.Setenv(KitCLIEnvironment, script)
	f := mountProvider(t, nil, nil, nil)
	signal, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	_, err := f.kit.Convert(signal, docxRequest("a"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("cancellation took %s", elapsed)
	}
}

// contains reports whether the slice holds value.
func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// indexOf is the first position of value, or -1.
func indexOf(t *testing.T, values []string, value string) int {
	t.Helper()
	for index, candidate := range values {
		if candidate == value {
			return index
		}
	}
	t.Fatalf("%q not in %v", value, values)
	return -1
}

// Ports of DSH packages/ptc-runtime/ptc-runtime-node/tests/bindings.spec.ts,
// output-ledger.spec.ts, output-json.spec.ts, output-stream.spec.ts,
// json-wire.spec.ts (host half), launch.spec.ts, the configuration rows of
// host-failures.spec.ts and execution-mode.spec.ts, plus Go-only checks of
// the embedded bootstrap and the Node version gate.

package ptcruntimenode

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func isInvalidArgument(err error) bool {
	var runtimeError *ptcruntime.PtcRuntimeError
	return errors.As(err, &runtimeError) && runtimeError.Code == ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT && runtimeError.Name == "PtcRuntimeError"
}

func namespace(global string, errorClass *ptcruntime.PtcBindingErrorClass) ptcruntime.PtcRunRequest {
	return ptcruntime.PtcRunRequest{Bindings: []ptcruntime.PtcBindingNamespace{{Global: global, Functions: map[string]ptcruntime.PtcBindingFunction{}, ErrorClass: errorClass}}}
}

func TestBindingValidation(t *testing.T) {
	for _, global := range []string{"a-b", "", "while", "eval", "console"} {
		if _, err := ValidateBindings(namespace(global, nil), FormatFunctionBody); !isInvalidArgument(err) {
			t.Errorf("rejects unusable global %q: %v", global, err)
		}
	}
	for _, name := range []string{"$name", "lambda", "nonlocal", "__dsh_main__", "__builtins__", "__name__", "__debug__"} {
		if got, err := ValidateBindings(namespace(name, nil), FormatFunctionBody); err != nil || !reflect.DeepEqual(got.order, []string{name}) {
			t.Errorf("accepts global %q: %v", name, err)
		}
		if _, err := ValidateBindings(namespace("tools", &ptcruntime.PtcBindingErrorClass{Name: name, MemberNameProperty: "member"}), FormatFunctionBody); err != nil {
			t.Errorf("accepts error class %q: %v", name, err)
		}
	}
	for _, member := range []string{"args", "with_traceback", "add_note", "__member__", "__proto__"} {
		if _, err := ValidateBindings(namespace("tools", &ptcruntime.PtcBindingErrorClass{Name: "ToolError", MemberNameProperty: member}), FormatFunctionBody); err != nil {
			t.Errorf("accepts own error member %q: %v", member, err)
		}
	}
	for _, name := range []string{"__$binding_tools", "prefix__$binding_error"} {
		if _, err := ValidateBindings(namespace(name, nil), FormatScopedRepl); !isInvalidArgument(err) {
			t.Errorf("scoped REPL rejects global %q", name)
		}
		if _, err := ValidateBindings(namespace("tools", &ptcruntime.PtcBindingErrorClass{Name: name, MemberNameProperty: "toolName"}), FormatScopedRepl); !isInvalidArgument(err) {
			t.Errorf("scoped REPL rejects error class %q", name)
		}
	}
	for _, format := range []string{FormatFunctionBody, FormatRepl, FormatScript} {
		if _, err := ValidateBindings(namespace("__$binding_tools", &ptcruntime.PtcBindingErrorClass{Name: "__$binding_error", MemberNameProperty: "toolName"}), format); err != nil {
			t.Errorf("%s allows scoped REPL internal spellings: %v", format, err)
		}
	}
	functions := map[string]ptcruntime.PtcBindingFunction{"__proto__": echo}
	got, err := ValidateBindings(ptcruntime.PtcRunRequest{Bindings: []ptcruntime.PtcBindingNamespace{{Global: "tools", Functions: functions}}}, FormatFunctionBody)
	if namespace, _ := got.get("tools"); err != nil || namespace.Functions["__proto__"] == nil {
		t.Errorf("accepts arbitrary own member names: %v", err)
	}
	if _, err := ValidateBindings(ptcruntime.PtcRunRequest{Bindings: []ptcruntime.PtcBindingNamespace{{Global: "tools", Functions: functions}, {Global: "tools", Functions: functions}}}, FormatFunctionBody); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("rejects duplicated globals: %v", err)
	}
	for _, name := range []string{"a-b", "while", "console", "tools"} {
		if _, err := ValidateBindings(namespace("tools", &ptcruntime.PtcBindingErrorClass{Name: name, MemberNameProperty: "member"}), FormatFunctionBody); !isInvalidArgument(err) {
			t.Errorf("rejects invalid error class name %q", name)
		}
	}
	for _, member := range []string{"", "name", "message", "stack"} {
		if _, err := ValidateBindings(namespace("tools", &ptcruntime.PtcBindingErrorClass{Name: "ToolError", MemberNameProperty: member}), FormatFunctionBody); !isInvalidArgument(err) {
			t.Errorf("rejects invalid error member %q", member)
		}
	}
	two := ptcruntime.PtcRunRequest{}
	for _, global := range []string{"first", "second"} {
		two.Bindings = append(two.Bindings, ptcruntime.PtcBindingNamespace{Global: global, ErrorClass: &ptcruntime.PtcBindingErrorClass{Name: "ToolError", MemberNameProperty: "member"}})
	}
	if _, err := ValidateBindings(two, FormatFunctionBody); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("rejects two injected constructors with the same name: %v", err)
	}
}

func resultBytes(result ptcruntime.PtcRunResult) int {
	items := make([]any, len(result.Output))
	for index, block := range result.Output {
		if block.Type == "text" {
			items[index] = block.Text
		} else {
			items[index] = block
		}
	}
	size := len(marshalJS(items))
	if result.Error != nil {
		size += len(marshalJS(result.Error.Message))
	} else if result.HasValue {
		size += len(marshalJS(result.Value))
	}
	return size
}

func TestOutputLedgerRetainsPrefixAndPrioritizesCompletion(t *testing.T) {
	ledger := NewOutputLedger(20)
	var output []ptcruntime.PtcOutput
	if !ledger.Admit(ptcruntime.PtcOutput{Type: "text", Text: "first"}, &output) || !ledger.Admit(ptcruntime.PtcOutput{Type: "text", Text: "second"}, &output) {
		t.Fatal("expected fitting entries")
	}
	if ledger.Admit(ptcruntime.PtcOutput{Type: "text", Text: "third"}, &output) {
		t.Fatal("expected overflow")
	}
	if got := ledger.Success(output, nil, false); !reflect.DeepEqual(got.Output, output) || !got.OutputTruncated {
		t.Fatalf("success: %+v", got)
	}
	if got := ledger.Success(output, 1.0, true); !reflect.DeepEqual(got.Output, output) || got.Value != 1.0 || !got.OutputTruncated {
		t.Fatalf("success value: %+v", got)
	}
	if got := ledger.Success(output, "too long", true); !reflect.DeepEqual(got.Output, output[:1]) || got.Value != "too long" {
		t.Fatalf("success prefix: %+v", got)
	}
	if got := ledger.Success(output, strings.Repeat("x", 20), true); got.Error == nil || got.Error.Kind != "output-limit" {
		t.Fatalf("output-limit: %+v", got)
	}
}

func TestOutputLedgerBoundsMultibyteOutput(t *testing.T) {
	for _, maxBytes := range []float64{4, 8, 40, 80} {
		ledger := NewOutputLedger(maxBytes)
		var output []ptcruntime.PtcOutput
		ledger.Admit(ptcruntime.PtcOutput{Type: "text", Text: strings.Repeat("你好🙂", 50)}, &output)
		success := ledger.Success(output, nil, false)
		if success.Error != nil || !success.OutputTruncated || float64(resultBytes(success)) > maxBytes {
			t.Fatalf("%v: %+v", maxBytes, success)
		}
		for _, kind := range []string{"exception", "timeout", "abort", "protocol", "worker-exit"} {
			failure := ledger.Failure(output, ptcruntime.PtcRunFailure{Kind: kind, Message: strings.Repeat("失败🙂", 50)})
			if failure.Error.Kind != kind || !failure.OutputTruncated || float64(resultBytes(failure)) > maxBytes {
				t.Fatalf("%v %s: %+v", maxBytes, kind, failure)
			}
		}
	}
}

func TestOutputLedgerLeavesFittingOutputUnchanged(t *testing.T) {
	ledger := NewOutputLedger(80)
	if got := ledger.Success(nil, nil, false); len(got.Output) != 0 || got.OutputTruncated {
		t.Fatalf("%+v", got)
	}
	if got := ledger.Failure(nil, ptcruntime.PtcRunFailure{Kind: "exception", Message: "short"}); got.Error.Message != "short" || got.OutputTruncated {
		t.Fatalf("%+v", got)
	}
	var output []ptcruntime.PtcOutput
	if !ledger.Admit(ptcruntime.PtcOutput{Type: "text", Text: strings.Repeat("x", 76)}, &output) {
		t.Fatal("expected fit")
	}
	if got := resultBytes(ledger.Success(output, nil, false)); got != 80 {
		t.Fatalf("bytes %d", got)
	}
}

func TestOutputLedgerKeepsWholeImages(t *testing.T) {
	entry := ptcruntime.PtcOutput{Type: "image", Attachment: &attachment.ImageAttachmentRef{AttachmentID: "sha256:image", MediaType: "image/png", Bytes: 64, Width: 8, Height: 4}}
	size := float64(len(marshalJS([]any{entry})))
	ledger := NewOutputLedger(size)
	var output []ptcruntime.PtcOutput
	if !ledger.Admit(entry, &output) || ledger.Admit(entry, &output) || ledger.Admit(ptcruntime.PtcOutput{Type: "text", Text: "text"}, &output) {
		t.Fatal("image admission")
	}
	if got := ledger.Success(output, nil, false); len(got.Output) != 1 || !got.OutputTruncated {
		t.Fatalf("%+v", got)
	}
	if got := ledger.Success(output, 1.0, true); len(got.Output) != 0 || got.Value != 1.0 || !got.OutputTruncated {
		t.Fatalf("%+v", got)
	}
	multiple := NewOutputLedger(float64(len(marshalJS([]any{entry, entry}))))
	var sink []ptcruntime.PtcOutput
	if !multiple.Admit(entry, &sink) || !multiple.Admit(entry, &sink) {
		t.Fatal("two images fit")
	}
}

func TestTruncateJsonStringBytes(t *testing.T) {
	if TruncateJsonStringBytes("fits", 6) != "fits" || TruncateJsonStringBytes("x", 1) != "" {
		t.Fatal("whole and quote budget")
	}
	if n, ok := JsonStringBytesUpTo("fits", 6); !ok || n != 6 {
		t.Fatal("measure")
	}
	if _, ok := JsonStringBytesUpTo("fits", 5); ok {
		t.Fatal("cap")
	}
	prefix := "\"\\\b\t\n\f\r\u0000😀€a"
	text := prefix + "z"
	budget := float64(len(marshalJS(prefix)))
	if got := TruncateJsonStringBytes(text, budget); got != prefix {
		t.Fatalf("escapes: %q", got)
	}
	if _, ok := JsonStringBytesUpTo(strings.Repeat(`"`, 10_000), 32); ok {
		t.Fatal("hostile")
	}
	if got := TruncateJsonStringBytes(strings.Repeat(`"`, 10_000), 32); got != strings.Repeat(`"`, 15) {
		t.Fatalf("hostile prefix %d", len(got))
	}
}

func TestJsonValueBytesUpTo(t *testing.T) {
	value := map[string]any{"empty": map[string]any{}, "nil": nil, "yes": true, "no": false, "number": 1.5, "text": "\"\n😀", "array": []any{1.0, "x"}}
	size := float64(len(marshalJS(value)))
	if got, ok := JsonValueBytesUpTo(value, size); !ok || float64(got) != size {
		t.Fatalf("%d %v want %v", got, ok, size)
	}
	if _, ok := JsonValueBytesUpTo(value, size-1); ok {
		t.Fatal("cap")
	}
	rejected := []struct {
		value any
		max   float64
	}{{map[string]any{}, 1}, {[]any{}, 1}, {nil, 3}, {10.0, 1}, {false, 4}, {[]any{nil}, 5}, {[]any{0.0, 0.0}, 3}, {map[string]any{"a": nil, "b": nil}, 10}, {map[string]any{"long": nil}, 2}, {map[string]any{"": nil}, 4}, {map[string]any{"a": nil}, 9}, {map[string]any{"a": struct{}{}}, 100}}
	for _, entry := range rejected {
		if _, ok := JsonValueBytesUpTo(entry.value, entry.max); ok {
			t.Errorf("%#v within %v", entry.value, entry.max)
		}
	}
	if got, ok := JsonValueBytesUpTo([]any{}, 2); !ok || got != 2 {
		t.Fatal("empty array")
	}
	var deep any
	for depth := 0; depth < 5_000; depth++ {
		deep = []any{deep}
	}
	if got, ok := JsonValueBytesUpTo(deep, 10_004); !ok || got != 10_004 {
		t.Fatalf("deep %d", got)
	}
	if _, ok := JsonValueBytesUpTo(deep, 10_003); ok {
		t.Fatal("deep cap")
	}
	for _, number := range []float64{0, 1, -1.5, 1e21, 1.5e-7, 123456789012, 0.1} {
		want, _ := json.Marshal(number)
		if number == 1e21 {
			want = []byte("1e+21")
		}
		if number == 1.5e-7 {
			want = []byte("1.5e-7")
		}
		if got := formatJSNumber(number); got != string(want) {
			t.Errorf("formatJSNumber(%v) = %s want %s", number, got, want)
		}
	}
}

func TestDrainOutput(t *testing.T) {
	reader, writer := io.Pipe()
	var chunks []string
	stream := newOutputStream(reader, func(text string) { chunks = append(chunks, text) }, func(error) {})
	go func() {
		_, _ = writer.Write([]byte("last output"))
		_ = writer.Close()
	}()
	if !drainOutput(stream, 1000) || strings.Join(chunks, "") != "last output" {
		t.Fatalf("drain %v", chunks)
	}
	if !drainOutput(stream, 1000) || !drainOutput(nil, 1000) {
		t.Fatal("ended and absent streams")
	}
	retained, keep := io.Pipe()
	defer keep.Close()
	pending := newOutputStream(retained, func(string) {}, func(error) {})
	if drainOutput(pending, 100) {
		t.Fatal("bounded wait for a retained descriptor")
	}
	pending.destroy()
	if drainOutput(pending, 100) {
		t.Fatal("destroyed stream")
	}
	broken, brokenWriter := io.Pipe()
	failing := newOutputStream(broken, func(string) {}, func(error) {})
	_ = brokenWriter.CloseWithError(errors.New("pipe failed"))
	if drainOutput(failing, 1000) {
		t.Fatal("error reports incomplete output")
	}
}

func TestOutputStreamDecodesFragmentedUTF8(t *testing.T) {
	reader, writer := io.Pipe()
	var text strings.Builder
	stream := newOutputStream(reader, func(chunk string) { text.WriteString(chunk) }, func(error) {})
	go func() {
		for _, b := range []byte("你好🙂") {
			_, _ = writer.Write([]byte{b})
		}
		_, _ = writer.Write([]byte{0xe2})
		_ = writer.Close()
	}()
	drainOutput(stream, 1000)
	if text.String() != "你好🙂�" {
		t.Fatalf("%q", text.String())
	}
}

func TestJsonWireRoundTrips(t *testing.T) {
	values := []any{nil, false, true, 1.25, "text", []any{}, map[string]any{}, []any{1.0, map[string]any{"nested": []any{2.0}}}, map[string]any{"__proto__": map[string]any{"safe": true}}}
	for _, value := range values {
		snapshot, ok := SnapshotPtcJsonValue(value, nil)
		if !ok {
			t.Fatalf("snapshot %#v", value)
		}
		wire, err := EncodePtcJsonWire(snapshot, nil)
		if err != nil {
			t.Fatal(err)
		}
		decoded, ok := DecodePtcJsonWire(marshalJS(wire), nil)
		if !ok || !reflect.DeepEqual(decoded, snapshot) {
			t.Fatalf("round trip %#v → %#v", snapshot, decoded)
		}
	}
	var deep any = "leaf"
	for depth := 0; depth < 5_000; depth++ {
		deep = []any{deep}
	}
	wire, _ := EncodePtcJsonWire(deep, nil)
	if len(wire) != 5_001 {
		t.Fatalf("wire length %d", len(wire))
	}
	decoded, ok := DecodePtcJsonWire(marshalJS(wire), nil)
	for depth := 0; ok && depth < 5_000; depth++ {
		decoded = decoded.([]any)[0]
	}
	if decoded != "leaf" {
		t.Fatal("deep decode")
	}
}

func TestJsonWireRejectsMalformedValues(t *testing.T) {
	for _, raw := range []string{
		``, `null`, `{}`, `[]`, `[-0]`, `[1, 2]`, `[[]]`, `[{"kind":"unknown"}]`, `[{"kind":"array","bogus":0}]`, `[{"kind":"array"}]`,
		`[{"kind":"array","length":"1"}]`, `[{"kind":"array","length":-1}]`, `[{"kind":"array","length":9007199254740992}]`,
		`[{"kind":"array","length":1}]`, `[{"kind":"array","length":2},{"kind":"array","length":1},null]`,
		`[{"kind":"array","length":0,"extra":true}]`, `[{"kind":"object"}]`, `[{"kind":"object","keys":"x"}]`,
		`[{"kind":"object","keys":[1]}]`, `[{"kind":"object","keys":["x","x"]},1,2]`, `[{"kind":"object","keys":["x"]}]`,
		`[{"kind":"object","keys":[],"extra":true}]`,
	} {
		if value, ok := DecodePtcJsonWire(json.RawMessage(raw), nil); ok {
			t.Errorf("%s decoded to %#v", raw, value)
		}
	}
	for _, value := range []any{math.NaN(), math.Inf(1), math.Copysign(0, -1), map[int]any{1: 1}, func() {}} {
		if _, ok := SnapshotPtcJsonValue(value, nil); ok {
			t.Errorf("snapshot accepted %#v", value)
		}
	}
	cycle := map[string]any{}
	cycle["self"] = cycle
	if _, ok := SnapshotPtcJsonValue(cycle, nil); ok {
		t.Error("snapshot accepted a cycle")
	}
	if _, err := EncodePtcJsonWire([]any{struct{}{}}, nil); err == nil {
		t.Error("encode accepted a non-JSON value")
	}
}

func TestJsonWireTransportsImages(t *testing.T) {
	image := &ptcruntime.PtcImage{Path: "/images/selected.png", Attachment: attachment.ImageAttachmentRef{AttachmentID: "sha256:selected", Width: 8, Height: 4}}
	token := PtcImageWire{Kind: "image", ID: "image-1", AttachmentID: "sha256:selected", Path: "/images/selected.png", Width: 8, Height: 4}
	encoded, err := EncodePtcJsonWire(map[string]any{"selected": []any{image, 7.0}}, func(value any) *PtcImageWire {
		if value == image {
			return &token
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := marshalJS(encoded)
	if _, ok := DecodePtcJsonWire(raw, nil); ok {
		t.Fatal("images need a decoder")
	}
	decoded, ok := DecodePtcJsonWire(raw, func(wire PtcImageWire) any {
		if wire != token {
			t.Errorf("token %+v", wire)
		}
		return image
	})
	if !ok || !reflect.DeepEqual(decoded, map[string]any{"selected": []any{image, 7.0}}) {
		t.Fatalf("%#v", decoded)
	}
	for _, malformed := range []string{
		`[]`, `{"kind":"image","id":"","attachmentId":"sha256:image","path":"/image.png","width":8,"height":4}`,
		`{"kind":"image","id":"1","attachmentId":"sha256:image","path":"","width":8,"height":4}`,
		`{"kind":"image","id":"1","attachmentId":"sha256:image","path":"/image.png","width":0,"height":4}`,
		`{"kind":"image","id":"1","attachmentId":"sha256:image","path":"/image.png","width":8,"height":1.5}`,
		`{"kind":"image","id":"1","attachmentId":"sha256:image","path":"/image.png","width":8,"height":4,"extra":true}`,
		`{"kind":"image","id":"1","path":"/image.png","width":8,"height":4}`,
		`{"kind":"image","id":"1","attachmentId":"","path":"/image.png","width":8,"height":4}`,
		`{"kind":"image","id":"1","attachmentId":1,"path":"/image.png","width":8,"height":4}`,
	} {
		if _, ok := DecodePtcJsonWire(json.RawMessage("["+malformed+"]"), func(PtcImageWire) any { return nil }); ok {
			t.Errorf("accepted %s", malformed)
		}
	}
}

type noMapping struct{}

func (noMapping) ProcessPathFromHostPath(string) (string, bool) {
	panic("must not map a remote worker")
}

type identityMapping struct{}

type unmapped struct{}

func (unmapped) ProcessPathFromHostPath(string) (string, bool) { return "", false }

func (identityMapping) ProcessPathFromHostPath(path string) (string, bool) { return path, true }

func TestLaunch(t *testing.T) {
	never := func() (string, error) { t.Fatal("must not materialize"); return "", nil }
	remote := "/remote/process.js"
	got, err := BootstrapArgs(noMapping{}, LaunchConfig{Kind: LaunchNodeScript, Executable: "/remote/node", BootstrapPath: &remote}, 2048, never)
	if err != nil || !reflect.DeepEqual(got, []string{"--experimental-vm-modules", "/remote/process.js", "2048"}) {
		t.Fatalf("explicit bootstrap: %v %v", got, err)
	}
	if _, err := BootstrapArgs(unmapped{}, LaunchConfig{Kind: LaunchNodeScript, Executable: "node"}, 2048, func() (string, error) { return "/host/process.js", nil }); err == nil || !strings.Contains(err.Error(), "unavailable in the subprocess execution world") {
		t.Fatalf("unmapped: %v", err)
	}
	launch, err := ResolveLaunch(&LaunchConfig{Kind: LaunchEmbedded, Executable: "/remote/dsh-ssh-helper"}, "")
	if err != nil || launch.Kind != LaunchEmbedded {
		t.Fatal(err)
	}
	if got, _ := BootstrapArgs(noMapping{}, launch, 2048, never); !reflect.DeepEqual(got, []string{"2048"}) {
		t.Fatalf("embedded: %v", got)
	}
	if launch, _ := ResolveLaunch(nil, "/usr/bin/node"); launch.Kind != LaunchNodeScript || launch.Executable != "/usr/bin/node" || launch.BootstrapPath != nil {
		t.Fatalf("local carrier: %+v", launch)
	}
	persistent := "/remote/persistent-process.js"
	if got, _ := BootstrapArgs(noMapping{}, LaunchConfig{Kind: LaunchNodeScript, Executable: "/remote/node", BootstrapPath: &persistent}, 2048, never); !reflect.DeepEqual(got, []string{"--experimental-vm-modules", persistent, "2048"}) {
		t.Fatalf("persistent bootstrap: %v", got)
	}
	host, err := HostBootstrapPath()
	if err != nil {
		t.Fatal(err)
	}
	got, err = BootstrapArgs(identityMapping{}, LaunchConfig{Kind: LaunchNodeScript, Executable: "node"}, 2048, HostBootstrapPath)
	if err != nil || !reflect.DeepEqual(got, []string{"--experimental-vm-modules", host, "2048"}) {
		t.Fatalf("mapped bootstrap: %v %v", got, err)
	}
}

func TestEmbeddedBootstrapMatchesPublishedPackage(t *testing.T) {
	path, err := HostBootstrapPath()
	if err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(written, processScript) {
		t.Fatal("materialized bootstrap differs from the embedded bytes")
	}
	if manifest, err := os.ReadFile(filepath.Join(filepath.Dir(path), "package.json")); err != nil || !strings.Contains(string(manifest), `"type":"module"`) {
		t.Fatalf("module manifest: %s %v", manifest, err)
	}
	if !bytes.Contains(processScript, []byte("const SUBPROCESS_CONTROL_ENV = \"DSH_SUBPROCESS_CONTROL\"")) || !bytes.Contains(processScript, []byte("runNodeMain(openInheritedControlChannel(), Number(process.argv[2]), process);")) {
		t.Fatal("embedded bootstrap is not DSH's process entry")
	}
	published := filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai", "dsh-ptc-runtime-node", "lib", "process.js")
	npm, err := os.ReadFile(published)
	if err != nil {
		t.Skipf("frontend/node_modules not installed: %v", err)
	}
	if !bytes.Equal(npm, processScript) {
		t.Fatal("lib/process.js differs from the published @deepseek-ai/dsh-ptc-runtime-node artifact")
	}
	manifest, _ := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(published)), "package.json"))
	if !strings.Contains(string(manifest), `"version": "`+PackageVersion+`"`) {
		t.Fatal("published package version differs from PackageVersion")
	}
}

func TestNodeVersionRequirement(t *testing.T) {
	for version, want := range map[string]bool{
		"v24.22.3": true, "v24.22.2": false, "v24.23.0": true, "v24.16.0": false, "v25.9.0": false, "v26.13.0": false,
		"v26.13.1": true, "v26.14.0": true, "v27.0.0": true, "v22.20.0": false, "garbage": false, "v24.22.3-nightly": true,
	} {
		if got := SatisfiesNodeRequirement(version); got != want {
			t.Errorf("%s: got %v want %v", version, got, want)
		}
	}
}

func TestDeploymentConfigurationRejected(t *testing.T) {
	_, cwd := tempWorkspace(t)
	relative := "relative-bootstrap.js"
	cases := []struct {
		config map[string]any
		field  string
	}{
		{map[string]any{"timeoutMs": 0}, "timeoutMs"},
		{map[string]any{"maxPendingCalls": -1}, "maxPendingCalls"},
		{map[string]any{"timeoutMs": timeout.MaxTimerDelayMs + 1}, "timeoutMs"},
		{map[string]any{"maxTimeoutMs": timeout.MaxTimerDelayMs + 1}, "maxTimeoutMs"},
		{map[string]any{"graceMs": timeout.MaxTimerDelayMs + 1}, "graceMs"},
		{map[string]any{"stopGraceMs": timeout.MaxTimerDelayMs + 1}, "stopGraceMs"},
		{map[string]any{"maxOutputBytes": 3}, "maxOutputBytes"},
		{map[string]any{"maxOutputBytes": 4.5}, "maxOutputBytes"},
		{map[string]any{"maxMessageBytes": 1.5}, "maxMessageBytes"},
		{map[string]any{"maxPendingCalls": 1.5}, "maxPendingCalls"},
		{map[string]any{"maxOldGenerationSizeMb": 1.5}, "maxOldGenerationSizeMb"},
		{map[string]any{"launch": map[string]any{"kind": "node-script", "executable": ""}}, "launch.executable"},
		{map[string]any{"launch": map[string]any{"kind": "node-script", "executable": "node", "bootstrapPath": relative}}, "bootstrapPath"},
		{map[string]any{"executionMode": "per-call", "scriptPersistence": true}, "scriptPersistence"},
		{map[string]any{"executionMode": "persistent-in-memory", "scriptPersistence": true}, "scriptPersistence"},
		{map[string]any{"executionMode": "vm-script", "replScoped": true}, "replScoped"},
	}
	for _, entry := range cases {
		root := mountServices(t, policyConfig{workspaceRoot: cwd})
		config := map[string]any{"executionMode": ExecutionPerCall}
		for key, value := range entry.config {
			config[key] = value
		}
		_, err := mountPlugin(t, root, &Plugin{}, config)
		if err == nil || !strings.Contains(err.Error(), entry.field) {
			t.Errorf("%v: %v", entry.config, err)
		}
	}
	for _, mode := range []string{"in-memory", "durable", "fresh-process", "persistent-repl"} {
		if _, err := NodeConfig.Validate(map[string]any{"executionMode": mode}); err == nil {
			t.Errorf("accepted execution mode %s", mode)
		}
	}
}

func TestResolvePersistentExecution(t *testing.T) {
	for format, want := range map[string]PersistentExecution{
		"":                 {ExecutionPersistentInMemory, false, true},
		FormatFunctionBody: {ExecutionPersistentInMemory, false, true},
		FormatRepl:         {ExecutionPersistentInMemory, false, true},
		FormatScript:       {ExecutionVMScript, true, false},
		FormatScopedRepl:   {ExecutionPersistentInMemory, false, true},
	} {
		if got := ResolvePersistentExecution(format); got != want {
			t.Errorf("%q: %+v", format, got)
		}
	}
	if !ResolveReplScoped(Config{ExecutionMode: ExecutionPersistentInMemory}) || ResolveReplScoped(Config{ExecutionMode: ExecutionPerCall}) {
		t.Fatal("replScoped default")
	}
}

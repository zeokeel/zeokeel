// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/runtime.spec.ts,
// driving DSH's embedded runtime script with the user's Node.

package ptcruntimenode

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

var sandboxProbe struct {
	once   sync.Once
	usable bool
}

// sandboxUsable probes the sandbox independently so Node-runtime launch
// failures cannot skip enforcement tests.
func sandboxUsable(t *testing.T) bool {
	t.Helper()
	sandboxProbe.once.Do(func() {
		root := mountServices(t, policyConfig{})
		provider, ok := cordis.Get(root, sandbox.Key)
		if !ok {
			return
		}
		node, err := exec.LookPath("node")
		if err != nil {
			return
		}
		cwd, _ := os.Getwd()
		_, err = provider.Confine(context.Background(), []string{node, "--version"}, sandbox.SandboxPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: cwd})
		var unavailable *sandbox.SandboxUnavailableError
		sandboxProbe.usable = err == nil || !errors.As(err, &unavailable)
	})
	return sandboxProbe.usable
}

type runtimeMode struct {
	name     string
	config   map[string]any
	retained bool
}

var runtimeModes = []runtimeMode{
	{"per-call", map[string]any{"executionMode": ExecutionPerCall}, false},
	{"persistent-in-memory scoped", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": true}, true},
}

type runtimeHarness struct {
	*mounted
	root, cwd  string
	stateOwner *struct{ name string }
	retained   bool
}

func setupRuntime(t *testing.T, mode runtimeMode, config map[string]any, policy string) *runtimeHarness {
	t.Helper()
	requireNode(t)
	root, cwd := tempWorkspace(t)
	merged := map[string]any{}
	for key, value := range mode.config {
		merged[key] = value
	}
	for key, value := range config {
		merged[key] = value
	}
	m := mountConfiguredRuntime(t, merged, policyConfig{mode: policy, workspaceRoot: cwd})
	return &runtimeHarness{mounted: m, root: root, cwd: cwd, stateOwner: &struct{ name string }{"owner"}, retained: mode.retained}
}

// exec runs with the harness owner, as an Agent does for the scoped REPL.
func (h *runtimeHarness) exec(t *testing.T, request ptcruntime.PtcRunRequest) ptcruntime.PtcRunResult {
	t.Helper()
	if request.StateOwner == nil {
		request.StateOwner = h.stateOwner
	}
	return h.run(t, request)
}

// completion makes expression the program result: function bodies return
// it; the scoped REPL completes with it.
func (h *runtimeHarness) completion(expression string) string {
	if h.retained {
		return "(" + expression + ")"
	}
	return "return " + expression
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func fileIs(path, content string) func() bool {
	return func() bool {
		data, err := os.ReadFile(path)
		return err == nil && string(data) == content
	}
}

func forEachMode(t *testing.T, body func(t *testing.T, mode runtimeMode)) {
	for _, mode := range runtimeModes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			body(t, mode)
		})
	}
}

func TestRuntimeScrubbedProcessImport(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `const process = await import("node:process"); ` + h.completion(`{ platform: process.platform, env: { ...process.env } }`)})
		platform := runtime.GOOS
		if platform == "windows" {
			platform = "win32"
		}
		if result.Error != nil || !reflect.DeepEqual(result.Value, map[string]any{"platform": platform, "env": map[string]any{}}) {
			t.Fatalf("%+v %+v", result.Value, result.Error)
		}
	})
}

func TestRuntimeErasableTypeScript(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `const n: number = 6; inspect("ready"); ` + h.completion(`{ n: n * 7, cwd: process.cwd(), env: { ...process.env } }`) + `;`})
		if result.Error != nil || !reflect.DeepEqual(result.Value, map[string]any{"n": 42.0, "cwd": h.cwd, "env": map[string]any{}}) {
			t.Fatalf("%+v %+v", result.Value, result.Error)
		}
		if !reflect.DeepEqual(texts(result), []string{"ready\n"}) {
			t.Fatalf("output %q", texts(result))
		}
		if !reflect.DeepEqual(result.Sandbox, &ptcruntime.PtcRunSandbox{Mode: sandbox.ModeDangerFullAccess}) {
			t.Fatalf("sandbox %+v", result.Sandbox)
		}
	})
}

func TestRuntimeNativeStartupPaths(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `const {spawnSync}=await import("node:child_process"); const child=spawnSync(process.execPath,["-e","process.stdout.write(JSON.stringify(Object.keys(process.env)))"],{encoding:"utf8"}); ` + h.completion(`{env:Object.keys(process.env),status:child.status,error:child.error?.message ?? null,childKeys:JSON.parse(child.stdout || "[]")}`) + `;`})
		if result.Error != nil {
			t.Fatal(result.Error)
		}
		value := result.Value.(map[string]any)
		if !reflect.DeepEqual(value["env"], []any{}) || value["status"] != 0.0 || value["error"] != nil {
			t.Fatalf("%+v", value)
		}
		native := map[string]bool{"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "WINDIR": true, "TEMP": true, "TMP": true}
		if runtime.GOOS == "darwin" {
			native["__CF_USER_TEXT_ENCODING"] = true
		}
		for _, key := range value["childKeys"].([]any) {
			if !native[strings.ToUpper(key.(string))] {
				t.Errorf("child inherited %s", key)
			}
		}
	})
}

func TestRuntimeBindingValuesAndTypedRejection(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program: `const value = await tools.echo({ n: 42 }); let rejected; try { await tools.fail({}) } catch (e) { rejected = [e instanceof ToolCallError,e.name,e.toolName,e.message]; } ` + h.completion(`{value,rejected}`) + `;`,
			Bindings: tools(map[string]ptcruntime.PtcBindingFunction{"echo": echo, "fail": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				return nil, errors.New("denied")
			}}),
		})
		want := map[string]any{"value": map[string]any{"n": 42.0}, "rejected": []any{true, "ToolCallError", "fail", "denied"}}
		if result.Error != nil || !reflect.DeepEqual(result.Value, want) {
			t.Fatalf("%+v %+v", result.Value, result.Error)
		}
	})
}

func TestRuntimeTypeScriptBindingNames(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program: `const value = await $tools.echo({}); let caught; try { await __dsh_main__.fail({}) } catch (error) { caught = [value, error instanceof lambda, error.name, error.__proto__, error.message]; } ` + h.completion(`caught`),
			Bindings: []ptcruntime.PtcBindingNamespace{
				{Global: "$tools", Functions: map[string]ptcruntime.PtcBindingFunction{"echo": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return "ok", nil }}},
				{Global: "__dsh_main__", Functions: map[string]ptcruntime.PtcBindingFunction{"fail": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return nil, errors.New("denied") }}, ErrorClass: &ptcruntime.PtcBindingErrorClass{Name: "lambda", MemberNameProperty: "__proto__"}},
			},
		})
		if result.Error != nil || !reflect.DeepEqual(result.Value, []any{"ok", true, "lambda", "fail", "denied"}) {
			t.Fatalf("%+v %+v", result.Value, result.Error)
		}
	})
}

func TestRuntimeUnawaitedBinding(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `void tools.slow({}); ` + h.completion(`1`), Bindings: tools(map[string]ptcruntime.PtcBindingFunction{"slow": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			<-release
			return nil, nil
		}})})
		if result.Error != nil || result.Value != 1.0 || len(result.Output) != 0 {
			t.Fatalf("%+v", result)
		}
	})
}

func TestRuntimeRawNativeOutput(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `const fs = await import("node:fs"); fs.writeSync(1,"native-out你好"); fs.writeSync(2,"native-err🙂"); ` + h.completion(`42`) + `;`})
		joined := strings.Join(texts(result), "")
		if result.Error != nil || result.Value != 42.0 || !strings.Contains(joined, "native-out你好") || !strings.Contains(joined, "native-err🙂") {
			t.Fatalf("%+v %q", result, joined)
		}
	})
}

func TestRuntimeProgramFailures(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		for _, program := range []string{`throw new Error("broken")`, `enum E { A }`} {
			if result := h.exec(t, ptcruntime.PtcRunRequest{Program: program}); result.Error == nil || result.Error.Kind != "exception" {
				t.Errorf("%s: %+v", program, result.Error)
			}
		}
		if result := h.exec(t, ptcruntime.PtcRunRequest{Program: h.completion(`{ value: undefined }`)}); result.Error == nil || result.Error.Kind != "invalid-output" {
			t.Errorf("lossy output: %+v", result.Error)
		}
	})
}

func TestRuntimeCombinedOutputCap(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"maxOutputBytes": 80}, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect("x".repeat(500)); ` + h.completion(`42`) + `;`})
		if result.Error != nil || result.Value != 42.0 || !result.OutputTruncated {
			t.Fatalf("%+v", result)
		}
		if size := len(marshalJS(texts(result))) + len(marshalJS(result.Value)); size > 80 {
			t.Fatalf("%d bytes", size)
		}
	})
}

func TestRuntimeDeadlineDefaults(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		if got := h.runtime.Timeout(); *got != (ptcruntime.PtcTimeout{DefaultMs: 120_000, MaxMs: 600_000}) {
			t.Fatalf("%+v", got)
		}
		resolve := func(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
			return h.runtime.Resolve(request)
		}
		if spec, _ := resolve(ptcruntime.PtcRunRequest{}); *spec.TimeoutMs != 120_000 {
			t.Fatal("default")
		}
		if spec, _ := resolve(ptcruntime.PtcRunRequest{TimeoutMs: ms(900_000)}); *spec.TimeoutMs != 600_000 {
			t.Fatal("cap")
		}
		if spec, _ := resolve(ptcruntime.PtcRunRequest{NoTimeout: true}); spec.TimeoutMs != nil {
			t.Fatal("null deadline")
		}
		for _, value := range []float64{0, -1} {
			if _, err := resolve(ptcruntime.PtcRunRequest{TimeoutMs: ms(value)}); err == nil {
				t.Errorf("accepted %v", value)
			}
		}
		cwd, _ := os.Getwd()
		_, err := h.runtime.Run(ptcruntime.PtcRunSpec{PtcRunRequest: ptcruntime.PtcRunRequest{Cwd: cwd, TimeoutMs: ms(1000)}})
		if err == nil || !strings.Contains(err.Error(), "sandbox policy") {
			t.Fatalf("unresolved run: %v", err)
		}
	})
}

func TestRuntimeCappedDefaultDeadline(t *testing.T) {
	h := setupRuntime(t, runtimeModes[0], map[string]any{"timeoutMs": 2000, "maxTimeoutMs": 1000}, "")
	spec, _ := h.runtime.Resolve(ptcruntime.PtcRunRequest{})
	if got := h.runtime.Timeout(); got.DefaultMs != 1000 || got.MaxMs != 1000 || *spec.TimeoutMs != got.DefaultMs {
		t.Fatalf("%+v", got)
	}
}

func TestRuntimeElapsedDeadline(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"timeoutMs": 600, "graceMs": 50}, "")
		for _, program := range []string{`for (;;) {}`, `await new Promise(() => {})`} {
			if result := h.exec(t, ptcruntime.PtcRunRequest{Program: program}); result.Error == nil || result.Error.Kind != "timeout" {
				t.Errorf("%s: %+v", program, result.Error)
			}
		}
	})
}

func TestRuntimeCancelKeepsInspectedOutput(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		signal, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		done := make(chan ptcruntime.PtcRunResult, 1)
		go func() {
			done <- h.exec(t, ptcruntime.PtcRunRequest{
				Program: `const fs = await import("node:fs"); inspect("before hot loop"); await tools.enter({}); fs.writeFileSync("entered-loop", "ready"); for (;;) {}`,
				Signal:  signal, NoTimeout: true,
				Bindings: tools(map[string]ptcruntime.PtcBindingFunction{"enter": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return nil, nil }}),
			})
		}()
		waitFor(t, fileIs(filepath.Join(h.cwd, "entered-loop"), "ready"))
		cancel(errors.New("stop"))
		result := <-done
		if result.Error == nil || result.Error.Kind != "abort" || !reflect.DeepEqual(texts(result), []string{"before hot loop\n"}) {
			t.Fatalf("%+v %q", result.Error, texts(result))
		}
	})
}

func TestRuntimeDeadlineRunsDuringPendingBinding(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"timeoutMs": 1000, "graceMs": 50}, "")
		block := make(chan struct{})
		t.Cleanup(func() { close(block) })
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `void tools.wait({}); for (;;) {}`, Bindings: tools(map[string]ptcruntime.PtcBindingFunction{"wait": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			<-block
			return nil, nil
		}})})
		if result.Error == nil || result.Error.Kind != "timeout" {
			t.Fatalf("%+v", result.Error)
		}
	})
}

func TestRuntimeCancelsLiveProgram(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		for _, noTimeout := range []bool{false, true} {
			h := setupRuntime(t, mode, nil, "")
			signal, cancel := context.WithCancelCause(context.Background())
			done := make(chan ptcruntime.PtcRunResult, 1)
			go func() {
				done <- h.exec(t, ptcruntime.PtcRunRequest{NoTimeout: noTimeout, Program: `const fs = await import("node:fs"); fs.writeFileSync("entered-loop", "ready"); for (;;) {}`, Signal: signal})
			}()
			waitFor(t, fileIs(filepath.Join(h.cwd, "entered-loop"), "ready"))
			cancel(errors.New("stop"))
			want := "stop"
			if h.retained {
				want = "execution canceled; retained variables were cleared"
			}
			if result := <-done; result.Error == nil || *result.Error != (ptcruntime.PtcRunFailure{Kind: "abort", Message: want}) {
				t.Fatalf("%+v", result.Error)
			}
		}
	})
}

func TestRuntimeClosesDescendants(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		connected := make(chan net.Conn, 1)
		go func() {
			if conn, err := listener.Accept(); err == nil {
				connected <- conn
			}
		}()
		port := listener.Addr().(*net.TCPAddr).Port
		child := "require('node:net').connect(" + itoa(port) + ",'127.0.0.1')"
		var peer net.Conn
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program: `const {spawn}=await import("node:child_process"); spawn(process.execPath,["-e",` + string(marshalJS(child)) + `],{stdio:"ignore"}); await tools.connected({}); ` + h.completion(`42`) + `;`,
			Bindings: tools(map[string]ptcruntime.PtcBindingFunction{"connected": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				peer = <-connected
				return nil, nil
			}}),
		})
		if result.Error != nil || result.Value != 42.0 {
			t.Fatalf("%+v", result)
		}
		if h.retained {
			if err := h.runtime.Release(context.Background(), h.stateOwner); err != nil {
				t.Fatal(err)
			}
		}
		_ = peer.SetReadDeadline(time.Now().Add(20 * time.Second))
		buffer := make([]byte, 1)
		if _, err := peer.Read(buffer); err == nil {
			t.Fatal("descendant still connected")
		} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Fatal("descendant was not closed")
		}
		_ = peer.Close()
	})
}

func itoa(value int) string { return formatJSNumber(float64(value)) }

func TestRuntimeHeapCeiling(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		var limits []float64
		for _, size := range []int{32, 64} {
			h := setupRuntime(t, mode, map[string]any{"maxOldGenerationSizeMb": size}, "")
			result := h.exec(t, ptcruntime.PtcRunRequest{Program: h.completion(`(await import("node:v8")).getHeapStatistics().heap_size_limit`)})
			value, ok := result.Value.(float64)
			if result.Error != nil || !ok {
				t.Fatalf("%+v", result)
			}
			limits = append(limits, value)
		}
		if limits[1]-limits[0] != 32*1024*1024 {
			t.Fatalf("%v", limits)
		}
	})
}

func TestRuntimeDisposesActivePrograms(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		for _, noTimeout := range []bool{false, true} {
			h := setupRuntime(t, mode, nil, "")
			spec, _ := h.runtime.Resolve(ptcruntime.PtcRunRequest{})
			entered := make(chan struct{})
			done := make(chan ptcruntime.PtcRunResult, 1)
			go func() {
				done <- h.exec(t, ptcruntime.PtcRunRequest{NoTimeout: noTimeout, Program: `await tools.enter({}); await new Promise(() => {})`, Bindings: tools(map[string]ptcruntime.PtcBindingFunction{"enter": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
					close(entered)
					return nil, nil
				}})})
			}()
			<-entered
			_ = h.mounted.root.DisposeAll()
			if result := <-done; result.Error == nil || result.Error.Kind != "abort" {
				t.Fatalf("%+v", result.Error)
			}
			if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "disposal") {
				t.Fatalf("run: %v", err)
			}
			if _, err := h.runtime.Resolve(ptcruntime.PtcRunRequest{}); err == nil || !strings.Contains(err.Error(), "disposal") {
				t.Fatalf("resolve: %v", err)
			}
			if h.runtime.Isolation() != "process" {
				t.Fatal("isolation")
			}
		}
	})
}

func TestRuntimeRefusesHostileControlTraffic(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"maxMessageBytes": 1024}, "")
		for _, program := range []string{
			`const fs = await import("node:fs"); fs.writeSync(7,"x".repeat(2048)); await new Promise(()=>{});`,
			`const fs = await import("node:fs"); fs.writeSync(7,JSON.stringify({t:"q",i:"forged",m:"invoke",a:[1,"tools","undeclared",[]]})+"\n"); await new Promise(()=>{});`,
		} {
			if result := h.exec(t, ptcruntime.PtcRunRequest{Program: program}); result.Error == nil || result.Error.Kind != "protocol" {
				t.Errorf("%+v", result.Error)
			}
		}
	})
}

func TestRuntimeReadOnlyConfinement(t *testing.T) {
	if !sandboxUsable(t) {
		t.Skip("sandbox unavailable")
	}
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, sandbox.ModeReadOnly)
		path := filepath.Join(h.cwd, "denied.txt")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `await (await import('node:fs/promises')).writeFile(` + string(marshalJS(path)) + `, 'denied')`})
		if result.Error == nil || result.Error.Kind != "exception" || result.Sandbox.Mode != sandbox.ModeReadOnly || !result.Sandbox.Denied {
			t.Fatalf("%+v %+v", result.Error, result.Sandbox)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("write escaped the sandbox")
		}
	})
}

func TestRuntimeWorkspaceWriteConfinement(t *testing.T) {
	if !sandboxUsable(t) {
		t.Skip("sandbox unavailable")
	}
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, sandbox.ModeWorkspaceWrite)
		target := filepath.Join(h.cwd, "allowed.txt")
		if result := h.exec(t, ptcruntime.PtcRunRequest{Program: `await (await import('node:fs/promises')).writeFile(` + string(marshalJS(target)) + `, 'allowed'); ` + h.completion(`true`)}); result.Value != true {
			t.Fatalf("%+v", result)
		}
		if data, _ := os.ReadFile(target); string(data) != "allowed" {
			t.Fatal("workspace write")
		}
		outside := filepath.Join(h.root, "outside")
		_ = os.Mkdir(outside, 0o755)
		if err := os.Symlink(outside, filepath.Join(h.cwd, "escape")); err != nil {
			t.Fatal(err)
		}
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `await (await import('node:fs/promises')).writeFile(` + string(marshalJS(filepath.Join(h.cwd, "escape", "denied.txt"))) + `, 'denied')`})
		if result.Error == nil || result.Error.Kind != "exception" || result.Sandbox.Mode != sandbox.ModeWorkspaceWrite || !result.Sandbox.Denied {
			t.Fatalf("%+v %+v", result.Error, result.Sandbox)
		}
		if _, err := os.Stat(filepath.Join(outside, "denied.txt")); !os.IsNotExist(err) {
			t.Fatal("symlink escape")
		}
	})
}

func TestRuntimeEmptyEntriesAndNativeOverflow(t *testing.T) {
	forEachMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"maxOutputBytes": 100}, "")
		if lines := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect("a"); inspect(""); inspect("b")`}); !reflect.DeepEqual(texts(lines), []string{"a\n", "\n", "b\n"}) {
			t.Fatalf("%q", texts(lines))
		}
		overflow := h.exec(t, ptcruntime.PtcRunRequest{Program: `const fs=await import("node:fs"); fs.writeSync(1,"HEAD-"+"x".repeat(100000));`})
		if overflow.Error != nil || !overflow.OutputTruncated || !strings.Contains(strings.Join(texts(overflow), ""), "HEAD-") || len(marshalJS(texts(overflow))) > 100 {
			t.Fatalf("%+v", overflow)
		}
	})
}

func TestRuntimeAdvertisesPerCallGuidance(t *testing.T) {
	m := mountRuntime(t, nil, policyConfig{})
	if got := m.runtime.ExecutionInstructions(); got != "The program is the body of an async TypeScript function; only erasable syntax is accepted, with no enum or namespaces. Type annotations are advisory. Top-level await and return are supported. Use inspect(...values) to display output. Do not use console. Use the raw form of a template literal only for short text whose backslashes must stay exactly as written, such as a regular expression; write other text, in particular file contents and commands, as ordinary strings. Write file contents as an array of quoted strings, one line each, joined with newlines; never as one template literal. Each call runs in a fresh Node process. Node APIs are available through await import(...). Relative paths use the supplied working directory; process.env starts empty. Direct filesystem access follows this execution's sandbox policy." {
		t.Fatal(got)
	}
	if m.runtime.Language() != "typescript" || m.runtime.ProgramFormat() != FormatFunctionBody || m.runtime.RetainsState() {
		t.Fatal("per-call identity")
	}
}

var _ = sort.Strings

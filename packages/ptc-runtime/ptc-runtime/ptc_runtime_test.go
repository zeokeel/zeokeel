// Port of DSH packages/ptc-runtime/ptc-runtime/tests/{reserved,service}.spec.ts.

package ptcruntime

import (
	"context"
	"os"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

func TestReservedNames(t *testing.T) {
	if !reflect.DeepEqual(RESERVED_BINDING_GLOBALS_ORDER, []string{"console", "inspect", "Image"}) ||
		!reflect.DeepEqual(RESERVED_ERROR_MEMBERS_ORDER, []string{"name", "message", "stack"}) {
		t.Fatal("reserved")
	}
	for _, name := range []string{"function", "class", "await", "eval", "arguments"} {
		if !RESERVED_BINDING_WORDS[name] {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"tools", "lambda", "nonlocal", "type", "_"} {
		if RESERVED_BINDING_WORDS[name] {
			t.Fatal(name)
		}
	}
}

type stubRuntime struct {
	BasePtcRuntime
	requests []PtcRunSpec
	next     PtcRunResult
}

func (*stubRuntime) Language() string  { return "typescript" }
func (*stubRuntime) Isolation() string { return "in-process-stub" }
func (s *stubRuntime) Resolve(request PtcRunRequest) (PtcRunSpec, error) {
	if request.Cwd == "" {
		request.Cwd, _ = os.Getwd()
	}
	if request.TimeoutMs == nil && !request.NoTimeout {
		ms := 120_000.0
		request.TimeoutMs = &ms
	}
	return PtcRunSpec{request}, nil
}
func (s *stubRuntime) Run(spec PtcRunSpec) (PtcRunResult, error) {
	s.requests = append(s.requests, spec)
	if spec.Signal != nil && spec.Signal.Err() != nil {
		return PtcRunResult{Output: []PtcOutput{}, Error: &PtcRunFailure{Kind: "abort", Message: context.Cause(spec.Signal).Error()}}, nil
	}
	for _, namespace := range spec.Bindings {
		for _, fn := range namespace.Functions {
			if _, err := fn(context.Background(), map[string]any{"from": "stub"}); err != nil {
				return PtcRunResult{}, err
			}
		}
	}
	return s.next, nil
}

type stubPlugin struct{}

func (stubPlugin) Name() string { return "StubRuntime" }
func (stubPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, PtcRuntime(&stubRuntime{next: PtcRunResult{Output: []PtcOutput{}}}))
	return err
}

func TestServiceSeam(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(stubPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("missing")
	}
	if runtime.Language() != "typescript" || runtime.SandboxMode() != "" || runtime.ProgramFormat() != "function-body" ||
		runtime.RetainsState() || runtime.ExecutionInstructions() != "" || runtime.Timeout() != nil || runtime.Release(context.Background(), &struct{}{}) != nil {
		t.Fatal("defaults")
	}
	if _, err := runtime.RegisterEnvironmentInitializer(""); err == nil || err.Error() != "PTC runtime: environment initialization is unsupported" {
		t.Fatal(err)
	}
	var calls []any
	spec, _ := runtime.Resolve(PtcRunRequest{Program: "return 1", Bindings: []PtcBindingNamespace{{Global: "tools", Functions: map[string]PtcBindingFunction{
		"probe": func(_ context.Context, args any) (PtcJsonValue, error) { calls = append(calls, args); return nil, nil },
	}}}})
	result, err := runtime.Run(spec)
	if err != nil || result.Error != nil || len(calls) != 1 || *spec.TimeoutMs != 120_000 {
		t.Fatal(result, err, calls)
	}
	stub := runtime.(*stubRuntime)
	stub.next = PtcRunResult{Output: []PtcOutput{{Type: "text", Text: "boom"}}, Error: &PtcRunFailure{Kind: "exception", Message: "boom"}}
	result, _ = runtime.Run(spec)
	if result.Error.Kind != "exception" || result.Value != nil {
		t.Fatal(result)
	}
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errCancelled("cancelled"))
	spec.Signal = cancelled
	if result, _ := runtime.Run(spec); result.Error.Kind != "abort" || result.Error.Message != "cancelled" {
		t.Fatal(result)
	}
	if _, err := root.Plugin(stubPlugin{}, nil); err == nil {
		// A duplicate provider must not replace the first.
		if again, _ := cordis.Get(root, Key); again != runtime {
			t.Fatal("replaced")
		}
	}
	_ = fiber.Dispose()
	if _, ok := cordis.Get(root, Key); ok && fiber.Error() == nil {
		t.Log("second provider remains after the first disposed")
	}
	if err := NewPtcRuntimeError("x", PTC_RUNTIME_CONFLICT, nil); err.Code != "PTC_RUNTIME_CONFLICT" || err.Name != "PtcRuntimeError" {
		t.Fatal(err)
	}
}

type errCancelled string

func (e errCancelled) Error() string { return string(e) }

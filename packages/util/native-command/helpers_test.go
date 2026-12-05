// Shared test doubles for the native-command specs (vitest `vi.fn` runners).

package nativecommand

import (
	"context"
	"reflect"
	"sync"
	"testing"
)

type call struct {
	Command string
	Args    []string
	Ctx     context.Context
	Window  Window
}

// recorder is a NativeCommandRunner double that records every call.
type recorder struct {
	mu    sync.Mutex
	calls []call
	impl  func(ctx context.Context, command string, args []string) (NativeCommandResult, error)
}

func newRecorder(impl func(ctx context.Context, command string, args []string) (NativeCommandResult, error)) *recorder {
	if impl == nil {
		impl = func(context.Context, string, []string) (NativeCommandResult, error) {
			return NativeCommandResult{}, nil
		}
	}
	return &recorder{impl: impl}
}

func stdout(text string) func(context.Context, string, []string) (NativeCommandResult, error) {
	return func(context.Context, string, []string) (NativeCommandResult, error) {
		return NativeCommandResult{Stdout: text}, nil
	}
}

func (r *recorder) run(ctx context.Context, command string, args []string, window Window) (NativeCommandResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, call{command, append([]string(nil), args...), ctx, window})
	r.mu.Unlock()
	return r.impl(ctx, command, args)
}

func (r *recorder) commands() [][]string {
	out := [][]string{}
	for _, c := range r.calls {
		out = append(out, append([]string{c.Command}, c.Args...))
	}
	return out
}

func (r *recorder) last() call { return r.calls[len(r.calls)-1] }

func eq[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func expectCall(t *testing.T, got call, command string, args []string, window Window) {
	t.Helper()
	eq(t, got.Command, command)
	eq(t, got.Args, args)
	eq(t, got.Window, window)
}

func errorContains(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !contains(err.Error(), text) {
		t.Fatalf("err = %v, want containing %q", err, text)
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// withDefaultRunner swaps the production adapter for the test.
func withDefaultRunner(t *testing.T, run NativeCommandRunner) {
	t.Helper()
	previous := defaultRunner
	defaultRunner = run
	t.Cleanup(func() { defaultRunner = previous })
}

func strp(s string) *string { return &s }

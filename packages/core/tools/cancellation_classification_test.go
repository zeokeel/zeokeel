package tools

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// abortError is a cancellation-shaped failure that carries no HarnessError
// identity, the way a subprocess abort surfaces: DSH recognises it by name.
type abortError struct{ message string }

func (e *abortError) Error() string { return e.message }

// dshIsUnclassifiedCancellation mirrors DSH's predicate
// (dsh-tools/src/pipeline.ts):
//
//	if (errorInfo(error) !== undefined) return false
//	return error === signal.reason || (error instanceof Error && error.name === 'AbortError')
//
// A Go error has no `name` field, so the port names the shape explicitly:
// an error whose ErrorName is "AbortError" without a routable code, or a
// *AbortError type.
type namedAbortError struct{ message string }

func (e *namedAbortError) Error() string     { return e.message }
func (e *namedAbortError) ErrorName() string { return AbortErrorName }

// This is the behaviour under test.
func TestIsUnclassifiedCancellationRecognisesAbortError(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "the signal's own cause",
			err:  context.Cause(cancelled),
			want: true,
		},
		{
			name: "a bare context.Canceled",
			err:  context.Canceled,
			want: true,
		},
		{
			name: "an AbortError, which DSH classifies as the cancellation",
			err:  &namedAbortError{message: "wait aborted"},
			want: true,
		},
		{
			name: "an unrelated failure is not the cancellation",
			err:  errors.New("command not found"),
			want: false,
		},
		{
			name: "a routed HarnessError keeps its own identity",
			err:  fmt.Errorf("wrapped: %w", &routedError{}),
			want: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isUnclassifiedCancellation(c.err, cancelled); got != c.want {
				t.Fatalf("isUnclassifiedCancellation(%v) = %v; want %v", c.err, got, c.want)
			}
		})
	}
}

// routedError carries both a name and a code, so errorInfo finds it and the
// predicate must refuse to treat it as the opaque cancellation.
type routedError struct{}

func (e *routedError) Error() string     { return "routed failure" }
func (e *routedError) ErrorName() string { return "ToolError" }
func (e *routedError) ErrorCode() string { return "TOOL_ERROR" }

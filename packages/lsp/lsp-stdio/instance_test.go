// Port of DSH packages/lsp/lsp-stdio/tests/instance.spec.ts.

package lspstdio

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
)

func instanceSpec(t *testing.T, env map[string]string) InstanceSpec {
	return InstanceSpec{
		ConnectionSpec:    connSpec(t, env),
		WorkspaceURI:      "file:///workspace",
		ShutdownTimeoutMs: 1000,
	}
}

func makeInstance(t *testing.T, spec InstanceSpec, writer ConnectionWriter) *LspInstance {
	t.Helper()
	_, runtime := runtimeFor(t)
	instance := NewLspInstance(spec, runtime.Spawn, writer)
	t.Cleanup(func() { _ = instance.Dispose() })
	return instance
}

var testSource = HostSource{FileURL: "file:///workspace/a.ts", Text: "const a = 1"}

func runOp(instance *LspInstance, op lsp.LspOperation, signal context.Context) (lsp.LspQueryResult, error) {
	return instance.Query(signal, lsp.LspProviderQuery{
		LspQueryRequest: lsp.LspQueryRequest{Operation: op, FilePath: "a.ts", Position: lsp.LspPosition{Line: 0, Character: 6}, WorkspaceRoot: "/workspace"},
		LanguageId:      "typescript",
	}, testSource)
}

func TestInstanceServerRequests(t *testing.T) {
	cases := map[string]string{
		"configuration": `REPLY workspace/configuration {"error":null,"result":[{"k":1},{"k":1}]}`,
		"lifecycle":     `REPLY client/registerCapability {"error":null,"result":null}`,
		"applyEdit":     `REPLY workspace/applyEdit {"error":{"code":-32601,"message":"workspace/applyEdit is not permitted by this host"},"result":null}`,
		"unknown":       `REPLY window/showMessageRequest {"error":{"code":-32601,"message":"unsupported server request: window/showMessageRequest"},"result":null}`,
	}
	for kind, want := range cases {
		spec := instanceSpec(t, map[string]string{"LSP_FAKE_ON_OPEN": kind, "LSP_FAKE_DEF": "null"})
		spec.Configuration = map[string]any{"k": 1}
		instance := makeInstance(t, spec, nil)
		if _, err := runOp(instance, lsp.GoToDefinition, nil); err != nil {
			t.Fatal(kind, err)
		}
		waitFor(t, func() bool { return strings.Contains(instance.connection.StderrTail(), want) })
		// The instance keeps serving.
		if _, err := runOp(instance, lsp.GoToDefinition, nil); err != nil {
			t.Fatal(kind, err)
		}
	}
}

func TestInstanceSendsIncludeDeclaration(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "requests.log")
	instance := makeInstance(t, instanceSpec(t, map[string]string{"LSP_FAKE_REQUEST_MARKER": marker}), nil)
	result, err := runOp(instance, lsp.FindReferences, nil)
	if err != nil || result.Kind != "locations" || result.ResolvedWorkspaceUri != "file:///workspace" {
		t.Fatal(result, err)
	}
	logged, _ := os.ReadFile(marker)
	if strings.TrimSpace(string(logged)) != `{"context":{"includeDeclaration":true},"position":{"character":6,"line":0},"textDocument":{"uri":"file:///workspace/a.ts"}}` {
		t.Fatal(string(logged))
	}
}

func TestInstancePreAbortedQuery(t *testing.T) {
	instance := makeInstance(t, instanceSpec(t, nil), nil)
	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("stop")
	cancel(reason)
	if _, err := runOp(instance, lsp.GoToDefinition, ctx); err != reason {
		t.Fatal(err)
	}
}

func TestInstanceCancelsInFlightRequest(t *testing.T) {
	// The server ignores $/cancelRequest (it hangs), so the grace elapses and
	// the instance is torn down.
	instance := makeInstance(t, instanceSpec(t, map[string]string{"LSP_FAKE_HANG": "1"}), nil)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	_, err := runOp(instance, lsp.GoToDefinition, ctx)
	if nameOf(err) != "AbortError" || !strings.Contains(err.Error(), "aborted") {
		t.Fatal(err)
	}
	if !instance.Dead() {
		t.Fatal("instance should be torn down after the cancel grace")
	}
}

func TestInstanceTimeoutReasonClassifies(t *testing.T) {
	instance := makeInstance(t, instanceSpec(t, map[string]string{"LSP_FAKE_HANG": "1"}), nil)
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel(errors.New("custom reason"))
	}()
	if _, err := runOp(instance, lsp.GoToDefinition, ctx); err == nil || err.Error() != "custom reason" {
		t.Fatal(err)
	}
}

func TestInstanceObservesAbortDuringHandshake(t *testing.T) {
	_, runtime := runtimeFor(t)
	spec := InstanceSpec{ConnectionSpec: scriptSpec(t, "sleep 30", 100), WorkspaceURI: "file:///w", ShutdownTimeoutMs: 100}
	spec.KillGraceMs = 100
	instance := NewLspInstance(spec, runtime.Spawn, nil)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	if _, err := runOp(instance, lsp.GoToDefinition, ctx); nameOf(err) != "AbortError" {
		t.Fatal(err)
	}
	if !instance.Dead() {
		t.Fatal("a poisoned handshake must tear down")
	}
}

func TestInstanceStdinFailureDuringDidOpen(t *testing.T) {
	broken := errors.New("EPIPE")
	instance := makeInstance(t, instanceSpec(t, nil), func(stdin io.Writer, message any) error {
		if frame, ok := message.(notificationFrame); ok && frame.Method == "textDocument/didOpen" {
			return broken
		}
		return writeConnectionMessage(stdin, message)
	})
	_, err := runOp(instance, lsp.GoToDefinition, nil)
	if codeOf(err) != "LSP_SERVER_EXITED" || !instance.Dead() {
		t.Fatal(err)
	}
}

func TestInstanceRejectsMissingCapability(t *testing.T) {
	instance := makeInstance(t, instanceSpec(t, map[string]string{"LSP_FAKE_CAPS": `{"implementationProvider":false}`}), nil)
	_, err := runOp(instance, lsp.GoToImplementation, nil)
	if codeOf(err) != "LSP_UNSUPPORTED_OPERATION" || err.Error() != "server does not support goToImplementation" {
		t.Fatal(err)
	}
}

func TestInstanceServerErrorWithSignal(t *testing.T) {
	instance := makeInstance(t, instanceSpec(t, map[string]string{"LSP_FAKE_ERROR": "1"}), nil)
	_, err := runOp(instance, lsp.GoToDefinition, context.Background())
	if codeOf(err) != "LSP_SERVER_ERROR" || instance.Dead() {
		t.Fatal(err)
	}
}

func TestInstanceSpawnFailureReportsLaunchFailure(t *testing.T) {
	spec := instanceSpec(t, nil)
	spec.Command = filepath.Join(t.TempDir(), "missing")
	instance := makeInstance(t, spec, nil)
	_, err := runOp(instance, lsp.GoToDefinition, nil)
	if err == nil || !instance.IsTransportFailure(err) {
		t.Fatal(err)
	}
}

func TestInstanceGracefulExitBeforeEscalation(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "graceful-exit.log")
	spec := instanceSpec(t, map[string]string{"LSP_FAKE_DEF": "null", "LSP_FAKE_EXIT_DELAY_MS": "75", "LSP_FAKE_EXIT_MARKER": marker})
	spec.ShutdownTimeoutMs = 500
	instance := makeInstance(t, spec, nil)
	if _, err := runOp(instance, lsp.GoToDefinition, nil); err != nil {
		t.Fatal(err)
	}
	if err := instance.Dispose(); err != nil {
		t.Fatal(err)
	}
	if logged, _ := os.ReadFile(marker); string(logged) != "EXIT\nCLEAN\n" {
		t.Fatalf("%q", logged)
	}
	// Idempotent; dead; a later query is rejected.
	if err := instance.Dispose(); err != nil || !instance.Dead() {
		t.Fatal(err)
	}
	if _, err := runOp(instance, lsp.GoToDefinition, nil); codeOf(err) != "LSP_DISPOSED" {
		t.Fatal(err)
	}
}

func TestInstanceEscalatesWhenServerIgnoresShutdownAndTerm(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "exit.log")
	spec := instanceSpec(t, map[string]string{"LSP_FAKE_DEF": "null", "LSP_FAKE_NO_SHUTDOWN": "1", "LSP_FAKE_IGNORE_TERM": "1", "LSP_FAKE_EXIT_MARKER": marker})
	spec.ShutdownTimeoutMs = 100
	spec.KillGraceMs = 100
	instance := makeInstance(t, spec, nil)
	if _, err := runOp(instance, lsp.GoToDefinition, nil); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := instance.Dispose(); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("teardown too slow")
	}
}

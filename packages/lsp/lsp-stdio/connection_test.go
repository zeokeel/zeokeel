// Port of DSH packages/lsp/lsp-stdio/tests/connection.spec.ts.

package lspstdio

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func connSpec(t *testing.T, env map[string]string) ConnectionSpec {
	return ConnectionSpec{
		Command: fakeCommand(t), Cwd: t.TempDir(), Env: fakeEnv(env),
		MaxMessageBytes: 1_000_000, MaxStderrBytes: 1_000_000, KillGraceMs: 200,
	}
}

func noServerRequests(string, any) (any, error) { return nil, errors.New("unexpected") }

func newConn(t *testing.T, spec ConnectionSpec, onRequest func(string, any) (any, error)) *LspConnection {
	t.Helper()
	_, runtime := runtimeFor(t)
	if onRequest == nil {
		onRequest = noServerRequests
	}
	c := NewLspConnection(spec, runtime.Spawn, onRequest, nil)
	t.Cleanup(func() {
		c.Terminate()
		<-c.Closed()
	})
	return c
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConnectionInitializeRoundTrip(t *testing.T) {
	c := newConn(t, connSpec(t, nil), nil)
	result, err := c.Request("initialize", map[string]any{}).wait(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InitializeCapabilities(result); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionForwardsDshEnv(t *testing.T) {
	c := newConn(t, connSpec(t, map[string]string{"DSH_FACT": "kept", "LSP_FAKE_ECHO_ENV": "DSH_FACT"}), nil)
	if _, err := c.Request("initialize", map[string]any{}).wait(nil); err != nil {
		t.Fatal(err)
	}
	hover, err := c.Request("textDocument/hover", map[string]any{}).wait(nil)
	if err != nil || hover.(map[string]any)["contents"] != "kept" {
		t.Fatal(hover, err)
	}
}

func TestConnectionErrorReply(t *testing.T) {
	c := newConn(t, connSpec(t, map[string]string{"LSP_FAKE_ERROR": "1"}), nil)
	_, err := c.Request("textDocument/definition", map[string]any{}).wait(nil)
	if codeOf(err) != "LSP_SERVER_ERROR" || err.Error() != "language server rejected textDocument/definition with JSON-RPC error -32000: server refused the request" {
		t.Fatal(err)
	}
}

func TestConnectionAnswersServerRequests(t *testing.T) {
	for kind, want := range map[string]string{
		"configuration": `REPLY workspace/configuration {"error":null,"result":["static","static"]}`,
		"unknown":       `REPLY window/showMessageRequest {"error":{"code":-32601,"message":"unsupported server request: window/showMessageRequest"},"result":null}`,
	} {
		c := newConn(t, connSpec(t, map[string]string{"LSP_FAKE_ON_OPEN": kind}), func(method string, params any) (any, error) {
			if method == "workspace/configuration" {
				return []any{"static", "static"}, nil
			}
			return nil, errors.New("unsupported server request: " + method)
		})
		if _, err := c.Notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"text": ""}}).wait(nil); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return strings.Contains(c.StderrTail(), want) })
	}
}

func scriptSpec(t *testing.T, script string, maxStderr int) ConnectionSpec {
	return ConnectionSpec{
		Command: "/bin/sh", Args: []string{"-c", script}, Cwd: t.TempDir(), Env: map[string]string{},
		MaxMessageBytes: 16_000_000, MaxStderrBytes: maxStderr, KillGraceMs: 3000,
	}
}

func TestConnectionToleratesUnframedPrefix(t *testing.T) {
	c := newConn(t, connSpec(t, map[string]string{"LSP_FAKE_GARBAGE": "1"}), nil)
	if _, err := c.Request("initialize", map[string]any{}).wait(nil); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionFramingErrorFailsPendingAndKills(t *testing.T) {
	c := newConn(t, scriptSpec(t, `printf 'Content-Length: abc\r\n\r\n{}'; sleep 30`, 100), nil)
	_, err := c.Request("initialize", map[string]any{}).wait(nil)
	if codeOf(err) != "LSP_PROTOCOL_ERROR" || !c.FailedWith(err) {
		t.Fatal(err)
	}
	select {
	case <-c.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("process not killed")
	}
	// A request issued after close rejects immediately.
	if _, err := c.Request("x", nil).wait(nil); err == nil {
		t.Fatal("expected rejection")
	}
	c.Cancel(1) // no-op-safe after close
}

func TestConnectionExitAndStderrTail(t *testing.T) {
	// The server reads the request before exiting: the process exit is then
	// the only way the request can fail, instead of racing the write, which
	// reports the stdin failure (`stopped accepting input: ... broken pipe`)
	// whenever the child is already gone when the frame is written.
	c := newConn(t, scriptSpec(t, `head -c 1 >/dev/null; exit 0`, 100), nil)
	_, err := c.Request("initialize", map[string]any{}).wait(nil)
	if codeOf(err) != "LSP_SERVER_EXITED" || err.Error() != "language server exited" || !c.Failed() {
		t.Fatal(err)
	}
	c = newConn(t, scriptSpec(t, `head -c 1 >/dev/null; printf 'oops\n' >&2; exit 3`, 100), nil)
	_, err = c.Request("initialize", map[string]any{}).wait(nil)
	if err.Error() != "language server exited; stderr: oops" {
		t.Fatal(err)
	}
	c = newConn(t, scriptSpec(t, `printf '\360\237\230\200\360\237\230\200' >&2`, 4), nil)
	<-c.Closed()
	if c.StderrTail() != "😀" {
		t.Fatalf("%q", c.StderrTail())
	}
	c = newConn(t, scriptSpec(t, `while :; do printf '%0200d' 0 >&2; sleep 0.005; done`, 100), nil)
	waitFor(t, func() bool { return len(c.StderrTail()) >= 100 })
	time.Sleep(50 * time.Millisecond)
	if len(c.StderrTail()) != 100 {
		t.Fatal(len(c.StderrTail()))
	}
}

func TestConnectionErrorResponseShapes(t *testing.T) {
	for errorJSON, want := range map[string]string{
		`{"code":-1}`:           "language server rejected initialize with JSON-RPC error -1: no message",
		`{"message":"refused"}`: "language server rejected initialize with JSON-RPC error: refused",
	} {
		body := `{"jsonrpc":"2.0","id":1,"error":` + errorJSON + `}`
		script := "head -c 1 >/dev/null; printf 'Content-Length: %d\\r\\n\\r\\n%s' " + strconv.Itoa(len(body)) + " '" + body + "'; sleep 30"
		c := newConn(t, scriptSpec(t, script, 100), nil)
		_, err := c.Request("initialize", map[string]any{}).wait(nil)
		if codeOf(err) != "LSP_SERVER_ERROR" || err.Error() != want {
			t.Fatal(err)
		}
	}
}

func TestConnectionSpawnFailure(t *testing.T) {
	spec := connSpec(t, nil)
	spec.Command = filepath.Join(t.TempDir(), "missing-binary")
	c := newConn(t, spec, nil)
	_, err := c.Request("initialize", map[string]any{}).wait(nil)
	<-c.Closed()
	if settled := c.SettledFailure(err); settled == nil || !c.FailedWith(err) {
		t.Fatal(err)
	}
	coded := dsherror.Named("SubprocessError", "provider says no", "SUBPROCESS_SPAWN_FAILED", nil)
	c2 := NewLspConnection(spec, func(subprocess.SpawnSpec) (subprocess.Handle, error) { return nil, coded }, noServerRequests, nil)
	<-c2.Closed()
	if _, err := c2.Request("initialize", nil).wait(nil); err != coded {
		t.Fatal(err)
	}
	plain := errors.New("boom")
	c3 := NewLspConnection(spec, func(subprocess.SpawnSpec) (subprocess.Handle, error) { return nil, plain }, noServerRequests, nil)
	<-c3.Closed()
	_, err = c3.Request("initialize", nil).wait(nil)
	if codeOf(err) != "LSP_SPAWN_FAILED" || err.Error() != "language server process failed: boom" {
		t.Fatal(err)
	}
}

func TestConnectionStdinFailureWhileAlive(t *testing.T) {
	_, runtime := runtimeFor(t)
	broken := errors.New("EPIPE")
	c := NewLspConnection(connSpec(t, nil), runtime.Spawn, noServerRequests, func(io.Writer, any) error { return broken })
	t.Cleanup(func() { c.Terminate(); <-c.Closed() })
	_, err := c.Request("initialize", nil).wait(nil)
	if codeOf(err) != "LSP_SERVER_EXITED" || err.Error() != "language server stopped accepting input: EPIPE" || !c.FailedWith(err) {
		t.Fatal(err)
	}
	// One failure: the second write reports the same retained cause.
	if _, err2 := c.Notify("x", nil).wait(nil); err2 != err {
		t.Fatal(err2)
	}
}

func TestConnectionIgnoresStrayFrames(t *testing.T) {
	c := &LspConnection{pending: map[int]*pendingRequest{}}
	c.dispatch("scalar")
	c.dispatch(map[string]any{"id": 99.0, "result": 1.0})
	c.dispatch(map[string]any{"id": true})
	_ = os.Getpid()
}

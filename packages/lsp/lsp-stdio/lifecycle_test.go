// Port of DSH packages/lsp/lsp-stdio/tests/lifecycle.spec.ts and
// provider.spec.ts: the plugin mounted through the real kernel, the lsp seam,
// and subprocess-local, querying the re-executed fake server.

package lspstdio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

const locJSON = `{"uri":"file:///target.ts","range":{"start":{"line":3,"character":4},"end":{"line":3,"character":9}}}`

func TestLifecycleQueries(t *testing.T) {
	w := newWorld(t)
	dir := workspace(t, map[string]string{"a.ts": "const a = 1", "b.py": "x = 1"})
	w.mount(t, map[string]any{
		"ts": server(t, map[string]string{".ts": "typescript"}, map[string]string{
			"LSP_FAKE_DEF":   locJSON,
			"LSP_FAKE_IMPL":  `[{"targetUri":"file:///impl.ts","targetSelectionRange":{"start":{"line":1,"character":0},"end":{"line":1,"character":2}},"targetRange":{"start":{"line":0,"character":0},"end":{"line":2,"character":0}}}]`,
			"LSP_FAKE_REFS":  "[" + locJSON + "," + locJSON + "]",
			"LSP_FAKE_HOVER": `{"contents":{"kind":"markdown","value":"**a**"}}`,
		}, nil),
		"py": server(t, map[string]string{".py": "python"}, nil, nil),
	})
	result, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "a.ts", dir))
	if err != nil || result.Kind != "locations" || len(result.Locations) != 1 || result.Locations[0].URI != "file:///target.ts" ||
		result.ResolvedWorkspaceUri != "file://"+filepath.ToSlash(dir) {
		t.Fatal(result, err)
	}
	result, _ = w.lsp.Query(nil, query(lsp.GoToImplementation, "a.ts", dir))
	if result.Locations[0].URI != "file:///impl.ts" || result.Locations[0].Range.Start.Line != 1 {
		t.Fatal(result)
	}
	result, _ = w.lsp.Query(nil, query(lsp.FindReferences, "a.ts", dir))
	if len(result.Locations) != 2 {
		t.Fatal(result)
	}
	result, _ = w.lsp.Query(nil, query(lsp.Hover, "a.ts", dir))
	if result.Kind != "hover" || result.Hover.Contents != "**a**" {
		t.Fatal(result)
	}
	// The independent python server returns null results.
	result, err = w.lsp.Query(nil, query(lsp.GoToDefinition, "b.py", dir))
	if err != nil || len(result.Locations) != 0 {
		t.Fatal(result, err)
	}
	result, err = w.lsp.Query(nil, query(lsp.Hover, "b.py", dir))
	if err != nil || result.Hover != nil {
		t.Fatal(result, err)
	}
}

func TestLifecycleRejections(t *testing.T) {
	w := newWorld(t)
	dir := workspace(t, map[string]string{"a.ts": "x", "a.c": "x", "a.go": "x", "a.rs": "x"})
	outside := workspace(t, map[string]string{"o.ts": "x"})
	w.mount(t, map[string]any{
		"ts":   server(t, map[string]string{".ts": "typescript"}, map[string]string{"LSP_FAKE_CAPS": `{"implementationProvider":false}`}, nil),
		"enc":  server(t, map[string]string{".c": "c"}, map[string]string{"LSP_FAKE_ENCODING": "utf-8"}, nil),
		"none": server(t, map[string]string{".go": "go"}, map[string]string{"LSP_FAKE_SYNC": "0"}, nil),
		"oc":   server(t, map[string]string{".rs": "rust"}, map[string]string{"LSP_FAKE_SYNC": `{"openClose":true}`}, nil),
	})
	_, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "a.c", dir))
	if codeOf(err) != "LSP_UNSUPPORTED_ENCODING" {
		t.Fatal(err)
	}
	// Not retried: the poisoned instance is not pooled, a new query fails the same way.
	if _, err = w.lsp.Query(nil, query(lsp.GoToDefinition, "a.c", dir)); codeOf(err) != "LSP_UNSUPPORTED_ENCODING" {
		t.Fatal(err)
	}
	if _, err = w.lsp.Query(nil, query(lsp.GoToDefinition, "a.go", dir)); codeOf(err) != "LSP_UNSUPPORTED_OPERATION" {
		t.Fatal(err)
	}
	if _, err = w.lsp.Query(nil, query(lsp.GoToDefinition, "a.rs", dir)); err != nil {
		t.Fatal(err)
	}
	if _, err = w.lsp.Query(nil, query(lsp.GoToImplementation, "a.ts", dir)); codeOf(err) != "LSP_UNSUPPORTED_OPERATION" {
		t.Fatal(err)
	}
	if _, err = w.lsp.Query(nil, query(lsp.GoToDefinition, filepath.Join(outside, "o.ts"), dir)); codeOf(err) != "LSP_FILE_OUTSIDE_WORKSPACE" {
		t.Fatal(err)
	}
}

func TestLifecycleSerializesAndReadsSourceAtTurn(t *testing.T) {
	w := newWorld(t)
	marker := filepath.Join(t.TempDir(), "opens.log")
	dir := workspace(t, map[string]string{"a.ts": "v1"})
	w.mount(t, map[string]any{"ts": server(t, map[string]string{".ts": "typescript"}, map[string]string{"LSP_FAKE_OPEN_MARKER": marker}, nil)})
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = w.lsp.Query(nil, query(lsp.GoToDefinition, "a.ts", dir))
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.ts"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "a.ts", dir)); err != nil {
		t.Fatal(err)
	}
	logged, _ := os.ReadFile(marker)
	if string(logged) != strings.Repeat("\"v1\"\n", 5)+"\"v2\"\n" {
		t.Fatalf("%q", logged)
	}
}

func TestLifecycleAbortsAndTimeouts(t *testing.T) {
	w := newWorld(t)
	dir := workspace(t, map[string]string{"a.ts": "x"})
	w.mount(t, map[string]any{"ts": server(t, map[string]string{".ts": "typescript"}, map[string]string{"LSP_FAKE_HANG": "1"}, nil)})
	pre, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.lsp.Query(pre, query(lsp.GoToDefinition, "a.ts", dir)); nameOf(err) != "AbortError" {
		t.Fatal(err)
	}
	deadline, err := timeout.NewDeadline(nil, 200, "TOOL_TIMEOUT")
	if err != nil {
		t.Fatal(err)
	}
	defer deadline.Dispose()
	_, err = w.lsp.Query(deadline.Signal, query(lsp.GoToDefinition, "a.ts", dir))
	if reason := timeout.TimeoutOf(err, "TOOL_TIMEOUT"); reason == nil {
		t.Fatal(err)
	}
}

func TestLifecycleCrashReplacedAndIdleDeathEvicted(t *testing.T) {
	w := newWorld(t)
	dir := workspace(t, map[string]string{"a.ts": "x", "b.go": "y"})
	exitMarker := filepath.Join(t.TempDir(), "crash")
	w.mount(t, map[string]any{
		"crash": server(t, map[string]string{".ts": "typescript"}, map[string]string{"LSP_FAKE_CRASH_ON_OPEN": "1", "LSP_FAKE_EXIT_MARKER": exitMarker}, nil),
		"idle":  server(t, map[string]string{".go": "go"}, map[string]string{"LSP_FAKE_EXIT_AFTER_REPLY": "1", "LSP_FAKE_DEF": locJSON}, nil),
	})
	// Crash on open: the transport is replaced once and the retry crashes too.
	_, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "a.ts", dir))
	if codeOf(err) != "LSP_SERVER_EXITED" {
		t.Fatal(err)
	}
	// An idle death is evicted and the next query is served by a fresh server.
	for i := 0; i < 3; i++ {
		result, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "b.go", dir))
		if err != nil || len(result.Locations) != 1 {
			t.Fatal(i, result, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestLifecycleParallelWorkspacesAndDisposal(t *testing.T) {
	w := newWorld(t)
	one := workspace(t, map[string]string{"a.ts": "x"})
	two := workspace(t, map[string]string{"a.ts": "x"})
	fiber := w.mount(t, map[string]any{"ts": server(t, map[string]string{".ts": "typescript"},
		map[string]string{"LSP_FAKE_NO_SHUTDOWN": "1"}, map[string]any{"shutdownTimeoutMs": 100})})
	var wg sync.WaitGroup
	for _, dir := range []string{one, two} {
		wg.Add(1)
		go func(dir string) {
			defer wg.Done()
			if _, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "a.ts", dir)); err != nil {
				t.Error(err)
			}
		}(dir)
	}
	wg.Wait()
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "a.ts", one)); codeOf(err) != "LSP_UNAVAILABLE" {
		t.Fatal(err)
	}
}

func TestProviderLoadValidation(t *testing.T) {
	w := newWorld(t)
	cases := []struct {
		servers map[string]any
		match   string
	}{
		{map[string]any{}, "lsp-stdio: servers must contain at least one server"},
		{map[string]any{" ": server(t, map[string]string{".ts": "ts"}, nil, nil)}, "lsp-stdio: server ids must be non-empty strings"},
		{map[string]any{"a": server(t, map[string]string{".ts": "ts"}, nil, map[string]any{"shutdownTimeoutMs": 0})}, "lsp-stdio: servers.a.shutdownTimeoutMs must be a positive integer no greater than 2147483647"},
		{map[string]any{"a": server(t, map[string]string{".ts": "ts"}, nil, map[string]any{"killGraceMs": 1.5})}, "lsp-stdio: servers.a.killGraceMs must be a positive integer no greater than 2147483647"},
		{map[string]any{"a": server(t, map[string]string{".ts": "ts"}, nil, map[string]any{"maxStderrBytes": 0})}, "lsp-stdio: servers.a.maxStderrBytes must be a positive integer"},
		{map[string]any{"a": server(t, map[string]string{".ts": "ts"}, nil, map[string]any{"command": "definitely-not-a-real-lsp-binary"})}, "definitely-not-a-real-lsp-binary"},
		{map[string]any{"a": server(t, map[string]string{".ts": "ts"}, nil, map[string]any{"command": t.TempDir()})}, ""},
	}
	for _, c := range cases {
		_, err := mountPlugin(w.root, &Plugin{}, map[string]any{"servers": c.servers})
		if err == nil || !strings.Contains(err.Error(), c.match) {
			t.Fatal(c.match, err)
		}
	}
}

func TestProviderRollsBackOnConflict(t *testing.T) {
	w := newWorld(t)
	dir := workspace(t, map[string]string{"a.ts": "x", "a.py": "y"})
	_, err := mountPlugin(w.root, &Plugin{}, map[string]any{"servers": map[string]any{
		"a": server(t, map[string]string{".py": "python"}, nil, nil),
		"b": server(t, map[string]string{".ts": "typescript", ".py": "python"}, nil, nil),
	}})
	if err == nil || !strings.Contains(err.Error(), `extension ".py" is already handled by another LSP provider`) {
		t.Fatal(err)
	}
	if _, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "a.py", dir)); codeOf(err) != "LSP_UNAVAILABLE" {
		t.Fatal(err)
	}
	// A fresh mount of the first server succeeds afterwards.
	w.mount(t, map[string]any{"a": server(t, map[string]string{".py": "python"}, nil, nil)})
	if _, err := w.lsp.Query(nil, query(lsp.GoToDefinition, "a.py", dir)); err != nil {
		t.Fatal(err)
	}
}

func TestProviderRejectsQueryAfterDispose(t *testing.T) {
	_, runtime := runtimeFor(t)
	provider := newLocalLspProvider("p", &osFS{}, LspLocalServerConfig{ExtensionToLanguage: map[string]string{".ts": "ts"}, MaxDocumentBytes: 10}, fakeCommand(t), runtime.Spawn)
	if err := provider.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	_, err := provider.Query(nil, lsp.LspProviderQuery{LspQueryRequest: query(lsp.GoToDefinition, "a.ts", t.TempDir())})
	if codeOf(err) != "LSP_DISPOSED" {
		t.Fatal(err)
	}
}

func TestQueryAndTeardownFailure(t *testing.T) {
	query := lsp.NewLspError("query failed", "LSP_SERVER_ERROR", nil)
	teardown := errors.New("teardown failed")
	combined := queryAndTeardownFailure(query, teardown)
	if nameOf(combined) != "LspError" || codeOf(combined) != "LSP_SERVER_ERROR" ||
		combined.Error() != "query failed; language server teardown also failed: teardown failed" ||
		!errors.Is(combined, teardown) {
		t.Fatal(combined)
	}
	plain := queryAndTeardownFailure(errors.New("x"), teardown)
	var aggregate *AggregateError
	if !errors.As(plain, &aggregate) || aggregate.Message != "LSP operation and teardown failed" {
		t.Fatal(plain)
	}
	if err := throwTeardownFailures([]error{nil, teardown, nil}, "m"); err != teardown {
		t.Fatal(err)
	}
	if err := throwTeardownFailures([]error{teardown, teardown}, "m"); err.Error() != "m" {
		t.Fatal(err)
	}
	var _ cordis.Plugin = &Plugin{}
}

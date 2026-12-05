// Go tests for the dispatcher (DSH covers src/index.ts only through its
// packaged-executable suite, which needs a Docker sshd — not ported).

package sshhelperruntime

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func TestDispatchesToTheHelperByDefault(t *testing.T) {
	var stderr bytes.Buffer
	if code := RunSshHelperRuntime([]string{"unexpected"}, strings.NewReader(""), io.Discard, &stderr); code != 127 ||
		!strings.Contains(stderr.String(), "SSH helper accepts no command arguments") {
		t.Fatal(code, stderr.String())
	}
	called := false
	previous := helperMain
	helperMain = func([]string, io.Reader, io.Writer, io.Writer) int { called = true; return 0 }
	t.Cleanup(func() { helperMain = previous })
	if code := RunSshHelperRuntime(nil, nil, nil, io.Discard); code != 0 || !called {
		t.Fatal(code, called)
	}
}

func TestConsumesWorkerSelectionsBeforeDispatch(t *testing.T) {
	previous := helperMain
	helperMain = func([]string, io.Reader, io.Writer, io.Writer) int { t.Fatal("helper started"); return 0 }
	t.Cleanup(func() { helperMain = previous })
	t.Setenv(PtcRuntimeNodeEnv, "1")
	t.Setenv(SubprocessRunnerEnv, "job")
	var stderr bytes.Buffer
	if code := RunSshHelperRuntime(nil, nil, nil, &stderr); code != 127 || !strings.Contains(stderr.String(), "PTC worker") {
		t.Fatal(code, stderr.String())
	}
	for _, name := range []string{PtcRuntimeNodeEnv, SubprocessRunnerEnv} {
		if _, ok := os.LookupEnv(name); ok {
			t.Fatal(name, "survived dispatch")
		}
	}
	t.Setenv(SubprocessRunnerEnv, "job")
	stderr.Reset()
	if code := RunSshHelperRuntime(nil, nil, nil, &stderr); code != 127 || !strings.Contains(stderr.String(), `subprocess runner "job"`) {
		t.Fatal(code, stderr.String())
	}
	if _, ok := os.LookupEnv(SubprocessRunnerEnv); ok {
		t.Fatal("runner selection survived dispatch")
	}
}

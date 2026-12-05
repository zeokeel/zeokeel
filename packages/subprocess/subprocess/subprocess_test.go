// Ports DSH packages/subprocess/subprocess/tests/{error,service}.spec.ts.

package subprocess

import (
	"errors"
	"os/exec"
	"slices"
	"syscall"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func TestSubprocessErrorCarriesALiteralNameAndACodeFromTheClosedList(t *testing.T) {
	cause := errors.New("low level")
	err := NewSubprocessError("runner failed", CodeRunnerFailed, cause)
	var harness *dsherror.HarnessError
	if !errors.As(err, &harness) || harness.Name != "SubprocessError" || harness.Code != CodeRunnerFailed || !errors.Is(err, cause) {
		t.Fatalf("unexpected error shape: %#v", err)
	}
	if !slices.Contains(SubprocessErrorCodes, err.Code) {
		t.Fatal("code outside the closed list")
	}
}

func TestKeepsTheExecutableLookupMissAsItsOwnSubclass(t *testing.T) {
	err := NewExecutableNotFoundError("not on PATH", nil)
	if !IsSubprocessError(err, CodeExecutableNotFound) || err.Name != "SubprocessExecutableNotFoundError" {
		t.Fatalf("unexpected: %#v", err.HarnessError)
	}
}

func TestClassifiesENOENTAndOtherSpawnRejectionsKeepingTheOriginalAsCause(t *testing.T) {
	missing := &exec.Error{Name: "pwsh", Err: exec.ErrNotFound}
	got := SubprocessSpawnFailure(missing, "pwsh")
	if !IsSubprocessError(got, CodeSpawnNotFound) || !errors.Is(got, missing) {
		t.Fatalf("got %v", got)
	}
	want := `cannot start "pwsh": the program or the working directory does not exist (` + missing.Error() + ")"
	if got.Error() != want {
		t.Fatalf("message %q", got.Error())
	}
	denied := &errorWithErrno{errno: syscall.EACCES}
	if got := SubprocessSpawnFailure(denied, "bash"); !IsSubprocessError(got, CodeSpawnFailed) || !errors.Is(got, denied) {
		t.Fatalf("got %v", got)
	}
}

type errorWithErrno struct{ errno syscall.Errno }

func (e *errorWithErrno) Error() string { return "spawn bash EACCES" }
func (e *errorWithErrno) Unwrap() error { return e.errno }

func TestReturnsValuesWithoutAnErrnoCodeUnchanged(t *testing.T) {
	internal := errors.New("subprocess implementation dropped a requested collect stream")
	if SubprocessSpawnFailure(internal, "bash") != internal {
		t.Fatal("changed")
	}
	coded := dsherror.New("sandbox unavailable", "SANDBOX_UNAVAILABLE", nil)
	if SubprocessSpawnFailure(coded, "bash") != error(coded) {
		t.Fatal("changed coded")
	}
}

type stubRuntime struct{ Runtime }

func TestAConcreteImplementationRegistersAsCtxSubprocessAndASecondOneIsRejected(t *testing.T) {
	root := cordis.Root()
	if _, err := root.Provide(Key, Runtime(stubRuntime{})); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(Key); !ok {
		t.Fatal("ctx.subprocess missing")
	}
	if _, err := root.Provide(Key, Runtime(stubRuntime{})); err == nil {
		t.Fatal("second subprocess service accepted")
	}
}

func TestScrubbedParentEnvDropsCredentialShapedAndDshNamesButKeepsPath(t *testing.T) {
	t.Setenv("DSH_SCRUB_PROBE", "stale")
	t.Setenv("dsh_scrub_probe_lower", "stale")
	t.Setenv("SCRUB_PROBE_TOKEN", "secret")
	t.Setenv("SCRUB_PROBE_PASSWORD", "secret")
	t.Setenv("SCRUB_PROBE_PLAIN", "visible")
	env := ScrubbedParentEnv()
	for _, gone := range []string{"DSH_SCRUB_PROBE", "dsh_scrub_probe_lower", "SCRUB_PROBE_TOKEN", "SCRUB_PROBE_PASSWORD"} {
		if _, ok := env[gone]; ok {
			t.Fatalf("%s survived", gone)
		}
	}
	if env["SCRUB_PROBE_PLAIN"] != "visible" || env["PATH"] == "" {
		t.Fatal("ordinary entries lost")
	}
}

// The port renames DSH's non-home facts to `ZEOKEEL_*` (HANDOFF §7 D15), so a
// harness child must not inherit those either (AUDIT-2026-12-03 #12).
func TestScrubbedParentEnvDropsZeokeelNamesToo(t *testing.T) {
	t.Setenv("ZEOKEEL_HOME", "/home/u/.zeokeel")
	t.Setenv("ZEOKEEL_SCRUB_PROBE", "stale")
	t.Setenv("zeokeel_scrub_probe_lower", "stale")
	t.Setenv("ZEOKEEL_SCRUB_PROBE_PLAIN", "visible")
	env := ScrubbedParentEnv()
	for _, gone := range []string{"ZEOKEEL_HOME", "ZEOKEEL_SCRUB_PROBE", "zeokeel_scrub_probe_lower"} {
		if _, ok := env[gone]; ok {
			t.Fatalf("%s survived", gone)
		}
	}
	if env["ZEOKEEL_SCRUB_PROBE_PLAIN"] != "" {
		t.Fatal("all ZEOKEEL_* facts must be scrubbed, not only credential-shaped ones")
	}
	if env["PATH"] == "" {
		t.Fatal("ordinary entries lost")
	}
}

func TestOpenInheritedControlChannelRequiresTheMarker(t *testing.T) {
	t.Setenv(SubprocessControlEnv, "")
	if _, err := OpenInheritedControlChannel(); err == nil || err.Error() != "subprocess control channel was not inherited" {
		t.Fatalf("got %v", err)
	}
}

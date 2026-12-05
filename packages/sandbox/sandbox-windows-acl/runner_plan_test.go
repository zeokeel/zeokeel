// The runner's seam contract — capability-SID derivation, the pair checks
// against their owning paths, and the standalone private temp directory — is
// platform-neutral (runner.go), so it is verified on every host. DSH's
// runner.spec.ts pins the same facts; the Win32 half (`run`) needs a Windows
// host (see PARITY.md) but nothing here does.
package sandboxwindowsacl

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// plannedContract resolves the parsed arguments the way RunnerMain does, up to
// (and excluding) the platform-specific run.
func plannedContract(t *testing.T, argv []string) (runnerPlan, *bytes.Buffer) {
	t.Helper()
	var stderr bytes.Buffer
	r := runnerIO{stderr: &stderr}
	parsed, err := r.parseArgs(argv)
	if err != nil {
		t.Fatal(err)
	}
	seamManaged, err := r.validate(parsed)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := r.planned(parsed, seamManaged)
	if err != nil {
		t.Fatal(err)
	}
	return plan, &stderr
}

func TestRunnerPlanDerivesTheSeamContract(t *testing.T) {
	workspace, temp := t.TempDir(), t.TempDir()
	workspaceSid := WorkspaceWriteSid(workspace)
	tempSid := TempWriteSid(temp)

	readOnly, _ := plannedContract(t, []string{"--workspace", workspace, "--temp", temp,
		"--mode", "read-only", "--", "cmd"})
	if readOnly.SeamManaged || !readOnly.ManageDacls {
		t.Fatalf("read-only manages DACLs itself: %+v", readOnly)
	}
	if readOnly.WriteSid != "" || readOnly.PrivateTempDir != "" || readOnly.TempWriteSid != "" ||
		readOnly.OwnedTempRoot != "" || readOnly.OwnedTempDir != "" {
		t.Fatalf("read-only carries capabilities: %+v", readOnly)
	}

	seam, _ := plannedContract(t, []string{"--workspace", workspace, "--temp", temp,
		"--mode", "workspace-write", "--write-sid", workspaceSid, "--temp-write-sid", tempSid, "--", "cmd"})
	if !seam.SeamManaged || seam.ManageDacls {
		t.Fatalf("the seam-managed plan manages DACLs: %+v", seam)
	}
	if seam.WriteSid != workspaceSid || seam.PrivateTempDir != temp || seam.TempWriteSid != tempSid {
		t.Fatalf("seam plan = %+v", seam)
	}
	if seam.OwnedTempRoot != "" || seam.OwnedTempDir != "" {
		t.Fatalf("the seam-managed plan owns a directory: %+v", seam)
	}

	standalone, _ := plannedContract(t, []string{"--workspace", workspace, "--temp", temp,
		"--mode", "workspace-write", "--", "cmd"})
	if standalone.SeamManaged || !standalone.ManageDacls {
		t.Fatalf("the standalone plan is seam-managed: %+v", standalone)
	}
	if standalone.WriteSid != workspaceSid || standalone.OwnedTempRoot != temp {
		t.Fatalf("standalone plan = %+v", standalone)
	}
	if standalone.PrivateTempDir != "" || standalone.TempWriteSid != "" || standalone.OwnedTempDir != "" {
		t.Fatalf("the private directory exists before it is created: %+v", standalone)
	}
}

// TestRunnerRejectsAMismatchedSeamPair: each value is checked against its owning
// path, and the failure keeps the runner's signature and exit code.
func TestRunnerRejectsAMismatchedSeamPair(t *testing.T) {
	workspace, temp := t.TempDir(), t.TempDir()
	for _, c := range []struct {
		name string
		argv []string
		want string
	}{
		{"workspace", []string{"--workspace", workspace, "--temp", temp, "--mode", "workspace-write",
			"--write-sid", WorkspaceWriteSid(temp), "--temp-write-sid", TempWriteSid(temp), "--", "cmd"},
			"--write-sid does not match --workspace"},
		{"temp", []string{"--workspace", workspace, "--temp", temp, "--mode", "workspace-write",
			"--write-sid", WorkspaceWriteSid(workspace), "--temp-write-sid", TempWriteSid(workspace), "--", "cmd"},
			"--temp-write-sid does not match --temp"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := RunnerMain(c.argv, &stderr); code != RunnerFailureExit {
				t.Fatalf("exit = %d", code)
			}
			if line := stderr.String(); line != RunnerSignature+": "+c.want+"\n" {
				t.Fatalf("stderr = %q", line)
			}
		})
	}
}

// TestRunnerOwnsAPrivateTempDirectoryUnderItsRoot: the standalone flow creates
// `<temp>/dsh-*` and derives the capability SID from the directory it actually
// created, so the grant matches the path the child sees.
func TestRunnerOwnsAPrivateTempDirectoryUnderItsRoot(t *testing.T) {
	workspace, temp := t.TempDir(), t.TempDir()
	plan, _ := plannedContract(t, []string{"--workspace", workspace, "--temp", temp,
		"--mode", "workspace-write", "--", "cmd"})

	var root, pattern string
	created := filepath.Join(temp, "dsh-private")
	original := mkdirTemp
	mkdirTemp = func(dir, prefix string) (string, error) {
		root, pattern = dir, prefix
		if err := os.MkdirAll(created, 0o700); err != nil {
			return "", err
		}
		return created, nil
	}
	t.Cleanup(func() { mkdirTemp = original })

	var stderr bytes.Buffer
	if err := (runnerIO{stderr: &stderr}).ownPrivateTempDir(&plan); err != nil {
		t.Fatal(err)
	}
	if root != temp || pattern != "dsh-" {
		t.Fatalf("created under %q with %q", root, pattern)
	}
	if plan.OwnedTempDir != created || plan.PrivateTempDir != created {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.TempWriteSid != TempWriteSid(created) {
		t.Fatalf("temp SID = %q", plan.TempWriteSid)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}

	failing, _ := plannedContract(t, []string{"--workspace", workspace, "--temp", temp,
		"--mode", "workspace-write", "--", "cmd"})
	mkdirTemp = func(string, string) (string, error) { return "", errors.New("temp root is not writable") }
	err := (runnerIO{stderr: &stderr}).ownPrivateTempDir(&failing)
	if err == nil || !strings.Contains(err.Error(), "temp root is not writable") {
		t.Fatalf("err = %v", err)
	}
	if failing.OwnedTempDir != "" || failing.PrivateTempDir != "" {
		t.Fatalf("a failed creation completed the plan: %+v", failing)
	}
}

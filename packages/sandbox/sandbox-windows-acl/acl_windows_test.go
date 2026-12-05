//go:build windows

// Ports the Windows-only suites of DSH
// packages/sandbox/sandbox-windows-acl: tests/acl.spec.ts and
// tests/grant.spec.ts (the packed grant shape against a LIVE descriptor),
// tests/probe.spec.ts + tests/index-failure-paths.spec.ts (Init/Spawn
// preconditions and confinement), and tests/runner.spec.ts (SID-pair
// validation, exit-code mirroring, TMP/TEMP rewrite, owned-temp cleanup).
//
// DSH drives the same surfaces through koffi; the Go port calls Win32
// directly, so these tests materialize real ACLs on real directories and
// confine real children. They run on a Windows runner
// (.github/workflows/windows-parity.yml); on Linux `GOOS=windows go vet` only
// type-checks them.

package sandboxwindowsacl

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// runnerArgsEnv carries the runner argv into the self-executed runner
	// process (JSON: an environment value cannot hold NUL separators).
	runnerArgsEnv = "ZEOKEEL_WINDOWS_ACL_RUNNER_ARGV"
	// errorAccessDenied is ERROR_ACCESS_DENIED, reported by the confined
	// child when the write-restricted token has no capability SID for the
	// target.
	errorAccessDenied = 5
)

// aceRecord is one ACE read back from a live ACL.
type aceRecord struct {
	Type  byte
	Flags byte
	Mask  uint32
	Sid   string
}

// commandInterpreter is the confined child: cmd.exe is always present and its
// exit code, files and error text are fully scriptable.
func commandInterpreter() string {
	if comspec := os.Getenv("ComSpec"); comspec != "" {
		return comspec
	}
	return `C:\Windows\System32\cmd.exe`
}

// directorySecurity reads a directory's explicit DACL and its mandatory
// label (either nil when absent).
func directorySecurity(t *testing.T, path string) (dacl, label *windows.ACL) {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.LABEL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfoW(%s): %v", path, err)
	}
	if descriptor == nil {
		return nil, nil
	}
	if read, _, err := descriptor.DACL(); err == nil {
		dacl = read
	}
	if read, _, err := descriptor.SACL(); err == nil {
		label = read
	}
	return dacl, label
}

// aclEntries enumerates an ACL's ACEs (type, flags, mask, trustee SID).
func aclEntries(t *testing.T, acl *windows.ACL) []aceRecord {
	t.Helper()
	if acl == nil {
		return nil
	}
	records := make([]aceRecord, 0, acl.AceCount)
	for index := uint32(0); index < uint32(acl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, index, &ace); err != nil {
			t.Fatalf("GetAce(%d): %v", index, err)
		}
		if ace == nil {
			continue
		}
		// The mandatory-label ACE shares the allowed ACE's Mask/SidStart
		// layout, so one view reads both.
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		records = append(records, aceRecord{
			Type: ace.Header.AceType, Flags: ace.Header.AceFlags,
			Mask: uint32(ace.Mask), Sid: sid.String(),
		})
	}
	return records
}

// findEntry returns the first record matching type/mask/trustee.
func findEntry(records []aceRecord, aceType byte, mask uint32, sid string) (aceRecord, int, bool) {
	for index, record := range records {
		if record.Type == aceType && record.Mask == mask && record.Sid == sid {
			return record, index, true
		}
	}
	return aceRecord{}, -1, false
}

// hasEntry reports whether any record grants/denies mask to sid.
func hasEntry(records []aceRecord, aceType byte, mask uint32, sid string) bool {
	_, _, found := findEntry(records, aceType, mask, sid)
	return found
}

// wellKnownSidString renders a well-known SID the way the ACE stores it.
func wellKnownSidString(t *testing.T, kind windows.WELL_KNOWN_SID_TYPE) string {
	t.Helper()
	sid, err := makeWellKnownSid(kind)
	if err != nil {
		t.Fatalf("CreateWellKnownSid(%d): %v", kind, err)
	}
	return sid.String()
}

// TestGrantWriteMaterializesThePackedShape is acl.spec.ts + grant.spec.ts
// against a LIVE descriptor: one merge writes the Everyone delete-child deny,
// the capability allow ACE with the exact mask, and the Low no-write-up
// label. revokeWrite then removes only the capability ACE and clears the
// label (no other grant relies on it).
func TestGrantWriteMaterializesThePackedShape(t *testing.T) {
	granted := t.TempDir()
	revoked := t.TempDir()
	world := wellKnownSidString(t, WinWorldSid)
	low := wellKnownSidString(t, WinLowLabelSid)

	grantSid, err := parseSid(WorkspaceWriteSid(granted))
	if err != nil {
		t.Fatalf("parse workspace SID: %v", err)
	}
	if err := grantWrite(granted, grantSid, mustSid(t, WinLowLabelSid), mustSid(t, WinWorldSid)); err != nil {
		t.Fatalf("grantWrite: %v", err)
	}
	dacl, label := directorySecurity(t, granted)
	records := aclEntries(t, dacl)
	deny, denyIndex, ok := findEntry(records, ACCESS_DENIED_ACE_TYPE, FILE_DELETE_CHILD, world)
	if !ok {
		t.Fatalf("no world delete-child deny: %+v", records)
	}
	if deny.Flags != CONTAINER_INHERIT_ACE {
		t.Fatalf("deny inheritance = %#x, want CONTAINER_INHERIT_ACE", deny.Flags)
	}
	allow, allowIndex, ok := findEntry(records, ACCESS_ALLOWED_ACE_TYPE, GRANT_MASK, grantSid.String())
	if !ok {
		t.Fatalf("no capability allow ACE: %+v", records)
	}
	if allow.Flags != SUB_CONTAINERS_AND_OBJECTS_INHERIT {
		t.Fatalf("allow inheritance = %#x, want SUB_CONTAINERS_AND_OBJECTS_INHERIT", allow.Flags)
	}
	// DSH's order: the ambient deny is packed BEFORE the capability grant.
	if denyIndex > allowIndex {
		t.Fatalf("deny at %d, allow at %d: the deny must come first", denyIndex, allowIndex)
	}
	// The grant must never hand out DACL ownership.
	if GRANT_MASK&windows.WRITE_DAC != 0 || GRANT_MASK&windows.WRITE_OWNER != 0 {
		t.Fatalf("GRANT_MASK carries %#x", GRANT_MASK&(windows.WRITE_DAC|windows.WRITE_OWNER))
	}
	labelRecords := aclEntries(t, label)
	entry, _, ok := findEntry(labelRecords, SYSTEM_MANDATORY_LABEL_ACE_TYPE, SYSTEM_MANDATORY_LABEL_NO_WRITE_UP, low)
	if !ok {
		t.Fatalf("no Low no-write-up label: %+v", labelRecords)
	}
	if entry.Flags != SUB_CONTAINERS_AND_OBJECTS_INHERIT {
		t.Fatalf("label inheritance = %#x", entry.Flags)
	}
	// A second grant is a no-op: the exact ACE + deny + label skip the apply.
	if err := grantWrite(granted, grantSid, mustSid(t, WinLowLabelSid), mustSid(t, WinWorldSid)); err != nil {
		t.Fatalf("idempotent grantWrite: %v", err)
	}
	if again := aclEntries(t, mustDacl(t, granted)); len(again) != len(records) {
		t.Fatalf("a repeated grant added entries: %+v", again)
	}

	// revokeWrite removes the capability ACE, keeps the world deny, and
	// clears the shared Low label.
	revokeTarget, err := parseSid(WorkspaceWriteSid(revoked))
	if err != nil {
		t.Fatalf("parse revoke SID: %v", err)
	}
	if err := grantWrite(revoked, revokeTarget, mustSid(t, WinLowLabelSid), mustSid(t, WinWorldSid)); err != nil {
		t.Fatalf("grantWrite for revoke: %v", err)
	}
	removed, err := revokeWrite(revoked, revokeTarget)
	if err != nil || !removed {
		t.Fatalf("revokeWrite = %v, %v", removed, err)
	}
	after := aclEntries(t, mustDacl(t, revoked))
	if hasEntry(after, ACCESS_ALLOWED_ACE_TYPE, GRANT_MASK, revokeTarget.String()) {
		t.Fatalf("the capability ACE survived the revoke: %+v", after)
	}
	if !hasEntry(after, ACCESS_DENIED_ACE_TYPE, FILE_DELETE_CHILD, world) {
		t.Fatalf("the ambient deny was removed by the revoke: %+v", after)
	}
	_, revokedLabel := directorySecurity(t, revoked)
	if len(aclEntries(t, revokedLabel)) != 0 {
		t.Fatalf("the Low label survived the last capability revoke: %+v", aclEntries(t, revokedLabel))
	}
}

// mustSid builds a well-known SID or fails the test.
func mustSid(t *testing.T, kind windows.WELL_KNOWN_SID_TYPE) *windows.SID {
	t.Helper()
	sid, err := makeWellKnownSid(kind)
	if err != nil {
		t.Fatalf("CreateWellKnownSid(%d): %v", kind, err)
	}
	return sid
}

// mustDacl re-reads a directory's DACL.
func mustDacl(t *testing.T, path string) *windows.ACL {
	t.Helper()
	dacl, _ := directorySecurity(t, path)
	return dacl
}

// TestAclWriteGrantKeepsStandingPathsAndRevokesTempOnDispose is grant.ts's
// provider contract: the workspace ACE is the cross-session reuse cache (it
// outlives the grant) while the temp ACE is revoked.
func TestAclWriteGrantKeepsStandingPathsAndRevokesTempOnDispose(t *testing.T) {
	standing := t.TempDir()
	vocable := t.TempDir()
	sidString := TempWriteSid(vocable)
	grant, err := NewAclWriteGrant(sidString)
	if err != nil {
		t.Fatalf("NewAclWriteGrant: %v", err)
	}
	if grant.WriteSid != sidString {
		t.Fatalf("WriteSid = %q", grant.WriteSid)
	}
	if err := grant.Add(standing, true); err != nil {
		t.Fatalf("Add(standing): %v", err)
	}
	if err := grant.Add(vocable, false); err != nil {
		t.Fatalf("Add(revocable): %v", err)
	}
	if paths := grant.Paths(); len(paths) != 2 || paths[0] != standing || paths[1] != vocable {
		t.Fatalf("Paths = %v", paths)
	}
	for _, path := range []string{standing, vocable} {
		if !hasEntry(aclEntries(t, mustDacl(t, path)), ACCESS_ALLOWED_ACE_TYPE, GRANT_MASK, sidString) {
			t.Fatalf("%s carries no grant before Dispose", path)
		}
	}
	if err := grant.Dispose(); err != nil {
		t.Fatalf("Dispose: %v", err)
	}
	if !hasEntry(aclEntries(t, mustDacl(t, standing)), ACCESS_ALLOWED_ACE_TYPE, GRANT_MASK, sidString) {
		t.Fatal("the standing workspace ACE must survive Dispose")
	}
	if hasEntry(aclEntries(t, mustDacl(t, vocable)), ACCESS_ALLOWED_ACE_TYPE, GRANT_MASK, sidString) {
		t.Fatal("the revocable temp ACE must be revoked by Dispose")
	}
	// A SID that is not a SID string fails closed.
	if _, err := NewAclWriteGrant("not-a-sid"); err == nil {
		t.Fatal("an unparsable write SID must fail")
	}
}

// newWorkspaceWriteSandbox builds and initializes a workspace-write sandbox
// over a fresh workspace + private temp directory.
func newWorkspaceWriteSandbox(t *testing.T) (*AclSandbox, string, string) {
	t.Helper()
	workspace := t.TempDir()
	temp := t.TempDir()
	sandbox, err := NewAclSandbox(AclSandboxOptions{
		WritableDirs: []string{workspace},
		TempDir:      PrivateTempDir(temp),
		WriteSid:     WorkspaceWriteSid(workspace),
		TempWriteSid: TempWriteSid(temp),
		Mode:         ModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("NewAclSandbox: %v", err)
	}
	if err := sandbox.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = sandbox.Dispose() })
	return sandbox, workspace, temp
}

// TestAclSandboxConfinesAWorkspaceWriteChild is the end-to-end probe: inside
// the granted workspace and the private temp directory a write succeeds,
// outside them the write-restricted token is denied, reads stay allowed, and
// the child's exit code and stdio are reported.
func TestAclSandboxConfinesAWorkspaceWriteChild(t *testing.T) {
	sandbox, workspace, temp := newWorkspaceWriteSandbox(t)
	resolved, known := sandbox.TempDir()
	if !known || resolved == nil || *resolved != temp {
		t.Fatalf("TempDir = %v, %v (want %s)", resolved, known, temp)
	}
	// The control pipe is only valid with inherited stdio (index-failure
	// paths).
	if _, err := sandbox.Spawn(AclSandboxSpawnOptions{
		Command: commandInterpreter(), Args: []string{"/d", "/s", "/c", "exit 0"},
		Cwd: workspace, Stdio: "pipe", ControlFileDescriptor: 7,
	}); err == nil || !strings.Contains(err.Error(), "control pipe requires inherited stdio") {
		t.Fatalf("control pipe with piped stdio: %v", err)
	}
	// (1) A write inside the workspace succeeds.
	inside := spawnOrFail(t, sandbox, AclSandboxSpawnOptions{
		Command: commandInterpreter(),
		Args:    []string{"/d", "/s", "/c", "echo allowed>allowed.txt"},
		Cwd:     workspace, Stdio: "pipe",
	})
	if inside.ExitCode != 0 {
		t.Fatalf("workspace write exit = %d, stderr = %q", inside.ExitCode, inside.Stderr)
	}
	if _, err := os.Stat(filepath.Join(workspace, "allowed.txt")); err != nil {
		t.Fatalf("the allowed write produced no file: %v", err)
	}
	// (2) A write into the granted private temp directory succeeds.
	tempResult := spawnOrFail(t, sandbox, AclSandboxSpawnOptions{
		Command: commandInterpreter(),
		Args:    []string{"/d", "/s", "/c", `echo temp>` + filepath.Join(temp, "temp.txt")},
		Cwd:     workspace, Stdio: "pipe",
	})
	if tempResult.ExitCode != 0 {
		t.Fatalf("temp write exit = %d, stderr = %q", tempResult.ExitCode, tempResult.Stderr)
	}
	if _, err := os.Stat(filepath.Join(temp, "temp.txt")); err != nil {
		t.Fatalf("the temp write produced no file: %v", err)
	}
	// (3) A write outside every grant is denied by the write-restricted
	// token, and the child reports Access is denied.
	outside := filepath.Join(os.TempDir(), "zeokeel-parity-denied.txt")
	_ = os.Remove(outside)
	denied := spawnOrFail(t, sandbox, AclSandboxSpawnOptions{
		Command: commandInterpreter(),
		Args:    []string{"/d", "/s", "/c", `echo nope>` + outside},
		Cwd:     workspace, Stdio: "pipe",
	})
	if denied.ExitCode == 0 {
		t.Fatalf("the out-of-sandbox write succeeded; stderr = %q", denied.Stderr)
	}
	// The file's absence is the locale-independent proof of denial; cmd's
	// wording is localized, so the English text is only reported on failure.
	if _, err := os.Stat(outside); err == nil {
		t.Fatalf("the denied write created %s", outside)
	}
	// Step (1) runs the SAME redirection shape inside the workspace with exit 0,
	// so the non-zero exit above can only come from the path, not the command.
	// (4) Reads stay unrestricted: the confined child can read a workspace
	// file.
	if err := os.WriteFile(filepath.Join(workspace, "readable.txt"), []byte("readable"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := spawnOrFail(t, sandbox, AclSandboxSpawnOptions{
		Command: commandInterpreter(),
		Args:    []string{"/d", "/s", "/c", "type readable.txt"},
		Cwd:     workspace, Stdio: "pipe",
	})
	if read.ExitCode != 0 || !strings.Contains(string(read.Stdout), "readable") {
		t.Fatalf("read exit = %d, stdout = %q", read.ExitCode, read.Stdout)
	}
	// (5) The exit code is mirrored full width.
	mirrored := spawnOrFail(t, sandbox, AclSandboxSpawnOptions{
		Command: commandInterpreter(), Args: []string{"/d", "/s", "/c", "exit 42"},
		Cwd: workspace, Stdio: "pipe",
	})
	if mirrored.ExitCode != 42 {
		t.Fatalf("exit = %d, want 42", mirrored.ExitCode)
	}
}

// spawnOrFail spawns and waits, failing the test on a spawn error.
func spawnOrFail(t *testing.T, sandbox *AclSandbox, options AclSandboxSpawnOptions) AclSandboxChildResult {
	t.Helper()
	child, err := sandbox.Spawn(options)
	if err != nil {
		t.Fatalf("Spawn(%v): %v", options.Args, err)
	}
	result, err := child.Wait()
	if err != nil {
		t.Fatalf("Wait(%v): %v", options.Args, err)
	}
	return result
}

// TestAclSandboxReadOnlyModeDeniesEveryWrite is the read-only half: the token
// carries only the logon SID and Everyone, so even the "workspace" directory
// accepts reads but no writes.
func TestAclSandboxReadOnlyModeDeniesEveryWrite(t *testing.T) {
	workspace := t.TempDir()
	sandbox, err := NewAclSandbox(AclSandboxOptions{
		WritableDirs: []string{workspace},
		TempDir:      NoTempDir(),
		Mode:         ModeReadOnly,
	})
	if err != nil {
		t.Fatalf("NewAclSandbox: %v", err)
	}
	if err := sandbox.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() {
		if err := sandbox.Dispose(); err != nil {
			t.Fatalf("Dispose: %v", err)
		}
	}()
	if path, known := sandbox.TempDir(); !known || path != nil {
		t.Fatalf("read-only TempDir = %v, %v", path, known)
	}
	if err := os.WriteFile(filepath.Join(workspace, "existing.txt"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	write := spawnOrFail(t, sandbox, AclSandboxSpawnOptions{
		Command: commandInterpreter(),
		Args:    []string{"/d", "/s", "/c", "echo x>read-only-denied.txt"},
		Cwd:     workspace, Stdio: "pipe",
	})
	if write.ExitCode == 0 {
		t.Fatalf("the read-only write succeeded; stderr = %q", write.Stderr)
	}
	if _, err := os.Stat(filepath.Join(workspace, "read-only-denied.txt")); err == nil {
		t.Fatal("the read-only write created a file")
	}
	read := spawnOrFail(t, sandbox, AclSandboxSpawnOptions{
		Command: commandInterpreter(),
		Args:    []string{"/d", "/s", "/c", "type existing.txt"},
		Cwd:     workspace, Stdio: "pipe",
	})
	if read.ExitCode != 0 || !strings.Contains(string(read.Stdout), "existing") {
		t.Fatalf("read exit = %d, stdout = %q", read.ExitCode, read.Stdout)
	}
}

// TestRunnerMainReportsItsFailures covers runner.spec.ts's validation half:
// every runner-side failure exits 127 behind the signature line, and the
// child's exit code passes through untouched.
func TestRunnerMainReportsItsFailures(t *testing.T) {
	workspace := t.TempDir()
	temp := t.TempDir()
	cases := []struct {
		name   string
		argv   []string
		detail string
	}{
		{"missing workspace", []string{"--temp", temp, "--mode", "read-only", "--", "cmd.exe", "/c", "exit 0"}, "missing --workspace"},
		{"missing temp", []string{"--workspace", workspace, "--mode", "read-only", "--", "cmd.exe", "/c", "exit 0"}, "missing --temp"},
		{"unknown mode", []string{"--workspace", workspace, "--temp", temp, "--mode", "read-write", "--", "cmd.exe", "/c", "exit 0"}, "unknown mode: read-write"},
		{"missing command", []string{"--workspace", workspace, "--temp", temp, "--mode", "read-only", "--"}, "missing command after --"},
		{"missing value", []string{"--workspace"}, "missing value after --workspace"},
		{"unknown argument", []string{"--nope", "x", "--workspace", workspace, "--temp", temp, "--mode", "read-only", "--", "cmd.exe"}, "unknown argument: --nope"},
		{"read-only with a SID pair", []string{"--workspace", workspace, "--temp", temp, "--mode", "read-only", "--write-sid", WorkspaceWriteSid(workspace), "--temp-write-sid", TempWriteSid(temp), "--", "cmd.exe"}, "read-only does not accept --write-sid or --temp-write-sid"},
		{"half a SID pair", []string{"--workspace", workspace, "--temp", temp, "--mode", "workspace-write", "--write-sid", WorkspaceWriteSid(workspace), "--", "cmd.exe"}, "workspace-write requires --write-sid and --temp-write-sid together"},
		{"mismatched workspace SID", []string{"--workspace", workspace, "--temp", temp, "--mode", "workspace-write", "--write-sid", "S-1-4-1-1", "--temp-write-sid", TempWriteSid(temp), "--", "cmd.exe"}, "--write-sid does not match --workspace"},
		{"mismatched temp SID", []string{"--workspace", workspace, "--temp", temp, "--mode", "workspace-write", "--write-sid", WorkspaceWriteSid(workspace), "--temp-write-sid", "S-1-4-1-1-1", "--", "cmd.exe"}, "--temp-write-sid does not match --temp"},
		{"missing directory", []string{"--workspace", filepath.Join(workspace, "gone"), "--temp", temp, "--mode", "read-only", "--", "cmd.exe"}, "--workspace is not an existing directory"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var stderr strings.Builder
			code := RunnerMain(testCase.argv, &stderr)
			if code != RunnerFailureExit {
				t.Fatalf("exit = %d, want %d (stderr %q)", code, RunnerFailureExit, stderr.String())
			}
			want := RunnerSignature + ": " + testCase.detail
			if !strings.Contains(stderr.String(), want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), want)
			}
		})
	}
}

// TestRunnerProcessMirrorsTheChildExitCodeAndRewritesTemp runs the REAL
// runner in its own process with inherited stdio (the shape the sandbox seam
// uses) and asserts the whole runner contract: it provisions an owned temp
// directory, rewrites TMP/TEMP for the child, mirrors the child's exit code
// full width, and removes the owned temp directory again.
func TestRunnerProcessMirrorsTheChildExitCodeAndRewritesTemp(t *testing.T) {
	if raw := os.Getenv(runnerArgsEnv); raw != "" {
		var argv []string
		if err := json.Unmarshal([]byte(raw), &argv); err != nil {
			os.Stderr.WriteString("bad runner argv: " + err.Error() + "\n")
			os.Exit(125)
		}
		os.Exit(RunnerMain(argv, os.Stderr))
	}
	workspace := t.TempDir()
	temp := t.TempDir()
	argv := []string{
		"--workspace", workspace, "--temp", temp, "--mode", "workspace-write",
		"--", commandInterpreter(), "/d", "/s", "/c",
		"echo written>runner.txt & echo TEMP=%TEMP%",
	}
	encoded, err := json.Marshal(argv)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(os.Args[0], "-test.run=^TestRunnerProcessMirrorsTheChildExitCodeAndRewritesTemp$")
	// The runner spawns the child in ITS OWN cwd (the sandbox seam's shape
	// passes cwd through the child argv), so run the runner in the workspace.
	command.Dir = workspace
	command.Env = append(os.Environ(), runnerArgsEnv+"="+string(encoded))
	output, err := command.Output()
	if err != nil { // a clean exit 0 is err == nil; any ExitError is a non-zero exit
		t.Fatalf("runner process: %v, output %q", err, output)
	}
	if _, err := os.Stat(filepath.Join(workspace, "runner.txt")); err != nil {
		t.Fatalf("the confined child wrote nothing: %v (output %q)", err, output)
	}
	text := string(output)
	if !strings.Contains(text, "TEMP="+temp) || !strings.Contains(text, "dsh-") {
		t.Fatalf("TMP/TEMP were not rewritten to the owned temp directory: %q", text)
	}
	entries, err := os.ReadDir(temp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "dsh-") {
			t.Fatalf("the runner left its owned temp directory behind: %s", entry.Name())
		}
	}
	// A child that fails is reported through the exit code, not the runner.
	failing := exec.Command(os.Args[0], "-test.run=^TestRunnerProcessMirrorsTheChildExitCodeAndRewritesTemp$")
	failing.Dir = workspace
	failing.Env = append(os.Environ(), runnerArgsEnv+"="+string(mustJSON(t, []string{
		"--workspace", workspace, "--temp", temp, "--mode", "read-only", "--",
		commandInterpreter(), "/d", "/s", "/c", "exit 3",
	})))
	var exit *exec.ExitError
	if err := failing.Run(); err == nil {
		t.Fatal("the runner must mirror a non-zero child exit")
	} else if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("runner exit = %v, want 3", err)
	}
}

// mustJSON encodes a runner argv.
func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

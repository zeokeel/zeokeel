//go:build windows

// Ports the Windows-only suites of DSH
// packages/subprocess/win32-process: tests/process.spec.ts (suspended create,
// Job assignment, resume, pipe EOF), tests/ordinary-process.spec.ts
// (current-token Job process, poll, Job accounting, terminate, checked
// close), tests/process-failure-paths.spec.ts (the reported API name + Win32
// code on a real failure), tests/quote.spec.ts's CommandLineToArgvW
// round-trip, and the CRT descriptor table over live handle types.
//
// DSH mocks the koffi bindings; the Go port calls Win32 directly, so these
// tests drive real processes. They run on a Windows runner
// (.github/workflows/windows-parity.yml); on Linux `GOOS=windows go vet`
// only type-checks them.
//
// tests/process-allocation-failure.spec.ts has no Go counterpart: it asserts
// koffi slot allocation/free accounting, and the Go port allocates with the
// GC (no native slots to free).

package win32process

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// waitTimeout bounds every real process wait; a Windows runner is slow but
// a hung child must fail the suite instead of the job timeout.
const waitTimeout = 30 * time.Second

var procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")
var procCommandLineToArgvW = windows.NewLazySystemDLL("shell32.dll").NewProc("CommandLineToArgvW")

const (
	disableMaxPrivilege = 0x1
	errorFileNotFound   = 2
	errorDirectory      = 267
)

// commandInterpreter is the child every test runs: cmd.exe needs no extra
// software on a runner and its exit code is fully scriptable.
func commandInterpreter() string {
	if comspec := os.Getenv("ComSpec"); comspec != "" {
		return comspec
	}
	return `C:\Windows\System32\cmd.exe`
}

// systemDirectory is a cwd that exists on every Windows install.
func systemDirectory() string {
	if root := os.Getenv("SystemRoot"); root != "" {
		return root + `\System32`
	}
	return `C:\Windows\System32`
}

// childEnvironment is a complete environment block for the current-token
// launch (CreateProcessW with CREATE_UNICODE_ENVIRONMENT replaces it).
func childEnvironment() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		env[name] = value
	}
	return env
}

// nullStdio are inheritable handles to the NUL device: a child that must not
// touch the test's stdio.
func nullStdio(t *testing.T) (ProcessStandardHandles, func()) {
	t.Helper()
	file, err := os.OpenFile("NUL", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open NUL: %v", err)
	}
	handle := windows.Handle(file.Fd())
	stdio := ProcessStandardHandles{Stdin: handle, Stdout: handle, Stderr: handle}
	return stdio, func() { _ = file.Close() }
}

// restrictedToken is a restricted version of THIS process's primary token
// (CreateRestrictedToken, DISABLE_MAX_PRIVILEGE only). CreateProcessAsUser
// needs no SE_ASSIGNPRIMARYTOKEN/SE_INCREASE_QUOTA privilege for that shape,
// which is exactly the shape sandbox-windows-acl hands spawnPipedProcess /
// spawnInheritedJobProcess. The write-restricted SID list itself belongs to
// that package's own suite.
func restrictedToken(t *testing.T) windows.Token {
	t.Helper()
	var current windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY, &current); err != nil {
		t.Fatalf("OpenProcessToken: %v", err)
	}
	defer current.Close()
	var restricted windows.Token
	// CreateRestrictedToken takes nine arguments: token, flags, then three
	// (count, array) pairs — disabled SIDs, deleted privileges, restricting
	// SIDs — and the out handle.
	ok, _, callErr := procCreateRestrictedToken.Call(
		uintptr(current), disableMaxPrivilege, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&restricted)))
	if ok == 0 {
		t.Fatalf("CreateRestrictedToken: %v", callErr)
	}
	if restricted == 0 {
		t.Fatal("CreateRestrictedToken returned a null token")
	}
	t.Cleanup(func() { _ = restricted.Close() })
	return restricted
}

// waitFor polls condition until it holds or the timeout expires.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// win32CodeOf extracts the exact Win32 code the port reports.
func win32CodeOf(t *testing.T, err error) uint32 {
	t.Helper()
	var failure *Win32Error
	if !errors.As(err, &failure) {
		t.Fatalf("expected a Win32Error, got %v", err)
	}
	var harness interface{ ErrorCode() string }
	if !errors.As(err, &harness) || harness.ErrorCode() != WIN32_ERROR {
		t.Fatalf("error code is not %s: %v", WIN32_ERROR, err)
	}
	return failure.Win32Code
}

// TestKillOnCloseJobEndsItsMembers is process.spec.ts's central invariant:
// the child is created suspended, assigned to a kill-on-close Job, resumed,
// and killed when the Job handle closes.
func TestKillOnCloseJobEndsItsMembers(t *testing.T) {
	if err := ProbeCurrentTokenJobSupport(); err != nil {
		t.Fatalf("ProbeCurrentTokenJobSupport: %v", err)
	}
	stdio, closeStdio := nullStdio(t)
	defer closeStdio()
	child, err := SpawnCurrentTokenJobProcess(CurrentTokenProcessSpawnOptions{
		Command:         commandInterpreter(),
		Args:            []string{"/d", "/s", "/c", "ping -n 60 127.0.0.1 >nul"},
		Cwd:             systemDirectory(),
		ApplicationName: commandInterpreter(),
		Env:             childEnvironment(),
		Stdio:           stdio,
	})
	if err != nil {
		t.Fatalf("SpawnCurrentTokenJobProcess: %v", err)
	}
	if child.Pid == 0 || child.Process == 0 || child.Job == 0 {
		t.Fatalf("incomplete handle set: %+v", child)
	}
	if _, ok, err := PollProcessExit(child.Process); err != nil || ok {
		t.Fatalf("the child should still run: ok=%v err=%v", ok, err)
	}
	if active, err := JobActiveProcesses(child.Job); err != nil || active == 0 {
		t.Fatalf("Job active processes = %d, err = %v", active, err)
	}
	// Closing the last job handle terminates every member (kill-on-close).
	if err := CloseHandleChecked(child.Job, "kill-on-close job"); err != nil {
		t.Fatalf("close job: %v", err)
	}
	waitFor(t, "the child terminated with its Job", func() bool {
		_, ok, err := PollProcessExit(child.Process)
		return err == nil && ok
	})
	if err := CloseHandleChecked(child.Process, "child process"); err != nil {
		t.Fatalf("close process: %v", err)
	}
}

// TestSpawnCurrentTokenJobProcessReportsARealCreateProcessFailure is the
// failure-path shape: the API name, DSH's exact numeric code, and the
// command/cwd detail.
func TestSpawnCurrentTokenJobProcessReportsARealCreateProcessFailure(t *testing.T) {
	stdio, closeStdio := nullStdio(t)
	defer closeStdio()
	// A missing file in an existing directory: ERROR_FILE_NOT_FOUND (2). A
	// missing directory would be ERROR_PATH_NOT_FOUND (3).
	missing := filepath.Join(systemDirectory(), "zeokeel-does-not-exist-win32-process-test.exe")
	_, err := SpawnCurrentTokenJobProcess(CurrentTokenProcessSpawnOptions{
		Command:         missing,
		Cwd:             systemDirectory(),
		ApplicationName: missing,
		Env:             childEnvironment(),
		Stdio:           stdio,
	})
	if err == nil {
		t.Fatal("a missing executable must fail the launch")
	}
	if code := win32CodeOf(t, err); code != errorFileNotFound {
		t.Fatalf("Win32 code = %d, want %d: %v", code, errorFileNotFound, err)
	}
	for _, want := range []string{"CreateProcessW failed (Win32 2)", "command: " + missing, "cwd: " + systemDirectory()} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("%q does not contain %q", err.Error(), want)
		}
	}
}

// TestSpawnPipedProcessCapturesBothStreamsThroughEOF covers process.spec.ts's
// piped half: two anonymous pipes plus stdin immediately at EOF, over a
// restricted token, with the child's exit code preserved.
func TestSpawnPipedProcessCapturesBothStreamsThroughEOF(t *testing.T) {
	child, err := SpawnPipedProcess(RestrictedProcessSpawnOptions{
		Command: commandInterpreter(),
		Args:    []string{"/d", "/s", "/c", "echo out & echo err 1>&2 & exit 5"},
		Cwd:     systemDirectory(),
		Token:   restrictedToken(t),
	})
	if err != nil {
		t.Fatalf("SpawnPipedProcess: %v", err)
	}
	var stdout, stderr []byte
	var stdoutErr, stderrErr error
	var group sync.WaitGroup
	group.Add(2)
	go func() { defer group.Done(); stdout, stdoutErr = DrainPipe(child.StdoutRead) }()
	go func() { defer group.Done(); stderr, stderrErr = DrainPipe(child.StderrRead) }()
	code, waitErr := WaitForProcessExit(child.Process)
	group.Wait()
	if waitErr != nil || stdoutErr != nil || stderrErr != nil {
		t.Fatalf("wait = %v, stdout = %v, stderr = %v", waitErr, stdoutErr, stderrErr)
	}
	if code != 5 {
		t.Fatalf("exit code = %d, want 5 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !bytes.Contains(stdout, []byte("out")) {
		t.Fatalf("stdout = %q", stdout)
	}
	if !bytes.Contains(stderr, []byte("err")) {
		t.Fatalf("stderr = %q", stderr)
	}
}

// TestTerminateJobPollsAndAccountsForTheJobsMembers covers the
// ordinary-process.spec.ts surface: Job accounting, poll-until-exit, and the
// terminate path with the job's exit code.
func TestTerminateJobPollsAndAccountsForTheJobsMembers(t *testing.T) {
	stdio, closeStdio := nullStdio(t)
	defer closeStdio()
	child, err := SpawnCurrentTokenJobProcess(CurrentTokenProcessSpawnOptions{
		Command:         commandInterpreter(),
		Args:            []string{"/d", "/s", "/c", "ping -n 60 127.0.0.1 >nul"},
		Cwd:             systemDirectory(),
		ApplicationName: commandInterpreter(),
		Env:             childEnvironment(),
		Stdio:           stdio,
	})
	if err != nil {
		t.Fatalf("SpawnCurrentTokenJobProcess: %v", err)
	}
	defer func() {
		_ = windows.CloseHandle(child.Job)
		_ = windows.CloseHandle(child.Process)
	}()
	if active, err := JobActiveProcesses(child.Job); err != nil || active != 1 {
		t.Fatalf("active = %d, err = %v", active, err)
	}
	if empty, err := IsJobEmpty(child.Job); err != nil || empty {
		t.Fatalf("IsJobEmpty = %v, err = %v", empty, err)
	}
	if err := TerminateJob(child.Job, 4242); err != nil {
		t.Fatalf("TerminateJob: %v", err)
	}
	var code uint32
	waitFor(t, "the terminated child to be reaped", func() bool {
		polled, ok, err := PollProcessExit(child.Process)
		if err != nil || !ok {
			return false
		}
		code = polled
		return true
	})
	if code != 4242 {
		t.Fatalf("exit code = %d, want 4242", code)
	}
	// Job accounting settles asynchronously after the process object is
	// signalled.
	waitFor(t, "the Job to report no active process", func() bool {
		empty, err := IsJobEmpty(child.Job)
		return err == nil && empty
	})
}

// TestCloseHandleCheckedReportsARealFailure pins the checked-close shape on
// an already-closed handle (ERROR_INVALID_HANDLE = 6).
func TestCloseHandleCheckedReportsARealFailure(t *testing.T) {
	job, err := CreateKillOnCloseJob()
	if err != nil {
		t.Fatalf("CreateKillOnCloseJob: %v", err)
	}
	if err := CloseHandleChecked(job, "job"); err != nil {
		t.Fatalf("first close: %v", err)
	}
	err = CloseHandleChecked(job, "job")
	if err == nil {
		t.Fatal("closing a closed handle must fail")
	}
	if code := win32CodeOf(t, err); code != 6 {
		t.Fatalf("Win32 code = %d, want 6: %v", code, err)
	}
	if !strings.Contains(err.Error(), "CloseHandle failed (Win32 6): job") {
		t.Fatalf("message = %q", err.Error())
	}
}

// TestSpawnInheritedJobProcessInheritsLiveStdioAndTheControlPipe covers
// spawnInheritedJobProcess's real shape: this process's standard handles plus
// the CRT descriptor-7 control pipe.
func TestSpawnInheritedJobProcessInheritsLiveStdioAndTheControlPipe(t *testing.T) {
	token := restrictedToken(t)
	for _, control := range []bool{false, true} {
		var read, write windows.Handle
		if control {
			if err := windows.CreatePipe(&read, &write, nil, 0); err != nil {
				t.Fatalf("CreatePipe: %v", err)
			}
		}
		child, err := SpawnInheritedJobProcess(RestrictedProcessSpawnOptions{
			Command: commandInterpreter(),
			Args:    []string{"/d", "/s", "/c", "exit 42"},
			Cwd:     systemDirectory(),
			Token:   token,
		}, write)
		if control {
			_ = windows.CloseHandle(write) // the child holds the only write end now
		}
		if err != nil {
			t.Fatalf("SpawnInheritedJobProcess (control=%v): %v", control, err)
		}
		code, err := WaitForProcessExit(child.Process)
		if err != nil || code != 42 {
			t.Fatalf("control=%v: exit = %d, err = %v", control, code, err)
		}
		if err := CloseHandleChecked(child.Job, "job"); err != nil {
			t.Fatalf("control=%v: %v", control, err)
		}
		if control {
			// The child exits without writing: the read end reports EOF.
			got, err := DrainPipe(read)
			if err != nil || len(got) != 0 {
				t.Fatalf("control pipe = %q, err = %v", got, err)
			}
		}
	}
}

// TestCommandLineToArgvWRoundTripsTheQuotedCommandLine is quote.spec.ts's
// native half: the emitted command line must decode back to the same argv
// through the very parser CreateProcessW children use.
func TestCommandLineToArgvWRoundTripsTheQuotedCommandLine(t *testing.T) {
	program := `C:\Program Files\ZeoKeel\zeokeel.exe`
	args := []string{
		"plain", "a b", `a"b`, `a\b\`, `a b\\`, `a\\"b`, "", "  ", `%PATH%`, "héllo → 世界", `C:\x y\`,
	}
	line := BuildCommandLine(program, args)
	decoded := commandLineToArgv(t, line)
	if len(decoded) != len(args)+1 {
		t.Fatalf("decoded %d entries, want %d: %q", len(decoded), len(args)+1, decoded)
	}
	if decoded[0] != program {
		t.Fatalf("argv[0] = %q, want %q", decoded[0], program)
	}
	for index, want := range args {
		if got := decoded[index+1]; got != want {
			t.Fatalf("argv[%d] = %q, want %q (line %q)", index+1, got, want, line)
		}
	}
}

// commandLineToArgv decodes a command line with shell32!CommandLineToArgvW,
// exactly as a CRT child does, and frees the block.
func commandLineToArgv(t *testing.T, line string) []string {
	t.Helper()
	pointer, err := windows.UTF16PtrFromString(line)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	var count int32
	result, _, callErr := procCommandLineToArgvW.Call(uintptr(unsafe.Pointer(pointer)), uintptr(unsafe.Pointer(&count)))
	if result == 0 {
		t.Fatalf("CommandLineToArgvW(%q): %v", line, callErr)
	}
	defer func() { _, _ = windows.LocalFree(windows.Handle(result)) }()
	// LocalFree owns the block; keep the uintptr→pointer reconstruction
	// explicit so vet's uintptr heuristics stay quiet.
	block := *(*unsafe.Pointer)(unsafe.Pointer(&result))
	entries := unsafe.Slice((**uint16)(block), int(count))
	argv := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry == nil {
			argv = append(argv, "")
			continue
		}
		argv = append(argv, windows.UTF16PtrToString(entry))
	}
	return argv
}

// TestEncodeInheritedControlStdioReadsLiveHandleTypes covers the CRT
// descriptor table over real handle types: a character device is marked
// FDEV, a pipe FPIPE, the control descriptor must BE a pipe, and the handle
// values land at their descriptor slots.
func TestEncodeInheritedControlStdioReadsLiveHandleTypes(t *testing.T) {
	var read, write windows.Handle
	if err := windows.CreatePipe(&read, &write, nil, 0); err != nil {
		t.Fatalf("CreatePipe: %v", err)
	}
	defer func() {
		_ = windows.CloseHandle(read)
		_ = windows.CloseHandle(write)
	}()
	null, err := os.OpenFile("NUL", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open NUL: %v", err)
	}
	defer null.Close()
	nullHandle := uint64(null.Fd())
	liveType := func(handle uint64) uint32 {
		kind, _ := windows.GetFileType(windows.Handle(handle))
		return kind
	}
	block, err := EncodeInheritedControlStdio(liveType, InheritedControlStdio{
		Stdin: nullHandle, Stdout: uint64(write), Stderr: uint64(read),
		ControlFileDescriptor: 7, ControlHandle: uint64(write),
	})
	if err != nil {
		t.Fatalf("EncodeInheritedControlStdio: %v", err)
	}
	if count := uint32(block[0]) | uint32(block[1])<<8 | uint32(block[2])<<16 | uint32(block[3])<<24; count != 8 {
		t.Fatalf("descriptor count = %d, want 8", count)
	}
	handleOffset := 4 + 8
	readHandle := func(fd int) uint64 {
		var value uint64
		for index := 0; index < 8; index++ {
			value |= uint64(block[handleOffset+fd*8+index]) << (8 * index)
		}
		return value
	}
	if flags := block[4+0]; flags != crtFOPEN|crtFDEV {
		t.Fatalf("stdin flags = %#x, want %#x", flags, crtFOPEN|crtFDEV)
	}
	if flags := block[4+1]; flags != crtFOPEN|crtFPIPE {
		t.Fatalf("stdout flags = %#x, want %#x", flags, crtFOPEN|crtFPIPE)
	}
	if got := readHandle(7); got != uint64(write) {
		t.Fatalf("descriptor 7 handle = %#x, want %#x", got, uint64(write))
	}
	if invalid := readHandle(6); invalid != ^uint64(0) {
		t.Fatalf("unused descriptor 6 = %#x, want the invalid-handle sentinel", invalid)
	}
	// A control descriptor that is not a pipe is rejected before any spawn.
	if _, err := EncodeInheritedControlStdio(liveType, InheritedControlStdio{
		Stdin: nullHandle, Stdout: uint64(write), Stderr: uint64(read),
		ControlFileDescriptor: 7, ControlHandle: nullHandle,
	}); err == nil || !strings.Contains(err.Error(), "not a Windows pipe") {
		t.Fatalf("non-pipe control descriptor: %v", err)
	}
}

// TestConPtyRunsACommandAndResizes covers the Go-only ConPTY replacement for
// node-pty (subprocess-local's terminal carrier).
func TestConPtyRunsACommandAndResizes(t *testing.T) {
	process, err := CreatePseudoConsoleProcess(commandInterpreter(),
		[]string{"/d", "/s", "/c", "echo conpty-ok"}, systemDirectory(), childEnvironment(), 80, 24)
	if err != nil {
		t.Fatalf("CreatePseudoConsoleProcess: %v", err)
	}
	type readResult struct {
		bytes []byte
		err   error
	}
	// Reading must start now: a full console buffer would block the child.
	done := make(chan readResult, 1)
	go func() {
		var collected bytes.Buffer
		buffer := make([]byte, 4096)
		for {
			read, err := process.Output.Read(buffer)
			collected.Write(buffer[:read])
			if err != nil {
				done <- readResult{collected.Bytes(), err}
				return
			}
		}
	}()
	if err := process.Resize(120, 40); err != nil {
		t.Fatalf("ResizePseudoConsole: %v", err)
	}
	code, err := WaitForProcessExit(process.Process)
	if err != nil {
		t.Fatalf("WaitForProcessExit: %v", err)
	}
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	process.Close()
	select {
	case result := <-done:
		// Closing the console ends the output stream; the terminal error is
		// whatever ReadFile reports for a closed pipe (EOF, ERROR_BROKEN_PIPE
		// or a closed file), so only the bytes are asserted.
		if !bytes.Contains(result.bytes, []byte("conpty-ok")) {
			t.Fatalf("console output = %q (read ended with %v)", result.bytes, result.err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the console output stream never ended")
	}
}

//go:build windows

// Port of the native operations of DSH
// packages/subprocess/win32-process/src/process.ts (and the binding table of
// src/ffi.ts) over golang.org/x/sys/windows. Go-only addition: the ConPTY
// launch (CreatePseudoConsoleProcess) used by subprocess-local's Windows
// terminal, which DSH obtains from node-pty.

package win32process

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// lastErrorCode extracts the Win32 code from a syscall error.
func lastErrorCode(err error) uint32 {
	var errno windows.Errno
	if errors.As(err, &errno) {
		return uint32(errno)
	}
	return 0
}

// errorText formats a Win32 code through FormatMessageW — DSH's `errorText`,
// which becomes the default detail of every thrown Win32Error.
func errorText(win32Code uint32) string {
	buffer := make([]uint16, 1024)
	length, err := windows.FormatMessage(
		windows.FORMAT_MESSAGE_FROM_SYSTEM|windows.FORMAT_MESSAGE_IGNORE_INSERTS,
		0, win32Code, 0, buffer, nil,
	)
	if err != nil || length == 0 {
		return ""
	}
	return TrimSystemMessage(windows.UTF16ToString(buffer[:length]))
}

// detailOrErrorText mirrors DSH's `detail ?? errorText(api, win32Code)`.
func detailOrErrorText(win32Code uint32, detail string) string {
	if detail != "" {
		return detail
	}
	return errorText(win32Code)
}

func win32Failure(api string, err error, detail string) error {
	code := lastErrorCode(err)
	failure := NewWin32Error(api, code, detailOrErrorText(code, detail))
	failure.Cause = err
	return failure
}

// startupInfo mirrors STARTUPINFOW with the CRT reserved fields exported
// (x/sys/windows hides cbReserved2/lpReserved2).
type startupInfo struct {
	Cb            uint32
	_             *uint16
	Desktop       *uint16
	Title         *uint16
	X             uint32
	Y             uint32
	XSize         uint32
	YSize         uint32
	XCountChars   uint32
	YCountChars   uint32
	FillAttribute uint32
	Flags         uint32
	ShowWindow    uint16
	CbReserved2   uint16
	LpReserved2   *byte
	StdInput      windows.Handle
	StdOutput     windows.Handle
	StdErr        windows.Handle
}

// SpawnedJobProcess is a suspended child assigned to one caller-owned
// kill-on-close Job before resume.
type SpawnedJobProcess struct {
	Pid     uint32
	Process windows.Handle
	Job     windows.Handle
}

// SpawnedPipedProcess holds piped child resources whose process and read
// handles remain caller-owned.
type SpawnedPipedProcess struct {
	Pid        uint32
	Process    windows.Handle
	StdoutRead windows.Handle
	StderrRead windows.Handle
}

// ProcessStandardHandles are the child's standard handles and the optional
// fd-7 control pipe.
type ProcessStandardHandles struct {
	Stdin, Stdout, Stderr windows.Handle
	// Control is the optional control pipe inherited at CRT descriptor 7.
	Control windows.Handle
}

// CurrentTokenProcessSpawnOptions are the ordinary process creation inputs.
type CurrentTokenProcessSpawnOptions struct {
	// Command is the executable argv entry preserved in the command line.
	Command string
	Args    []string
	Cwd     string
	// ApplicationName is the resolved executable path.
	ApplicationName string
	// Env is the complete target environment.
	Env   map[string]string
	Stdio ProcessStandardHandles
}

// RestrictedProcessSpawnOptions are restricted-token creation inputs owned by
// the Windows ACL sandbox.
type RestrictedProcessSpawnOptions struct {
	Command string
	Args    []string
	Cwd     string
	Token   windows.Token
}

// CreateKillOnCloseJob creates an unnamed Job that terminates every member
// when its final handle closes.
func CreateKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, win32Failure("CreateJobObjectW", err, "")
	}
	var information windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	information.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&information)), uint32(unsafe.Sizeof(information))); err != nil {
		_ = windows.CloseHandle(job)
		return 0, win32Failure("SetInformationJobObject", err, "")
	}
	return job, nil
}

// ProbeCurrentTokenJobSupport verifies that an unnamed kill-on-close Job can
// be created and released now.
func ProbeCurrentTokenJobSupport() error {
	job, err := CreateKillOnCloseJob()
	if err != nil {
		return err
	}
	return CloseHandleChecked(job, "current-token Job capability probe")
}

func utf16OrNil(value string) (*uint16, error) {
	if value == "" {
		return nil, nil
	}
	return windows.UTF16PtrFromString(value)
}

// spawnJobProcess is the shared suspended-create, Job-assignment, and resume lifecycle.
func spawnJobProcess(
	command, cwd string,
	stdio ProcessStandardHandles,
	createName string,
	create func(info *startupInfo, processInfo *windows.ProcessInformation) error,
) (*SpawnedJobProcess, error) {
	job, err := CreateKillOnCloseJob()
	if err != nil {
		return nil, err
	}
	inherited := []struct {
		handle windows.Handle
		label  string
	}{{stdio.Stdin, "stdin"}, {stdio.Stdout, "stdout"}, {stdio.Stderr, "stderr"}}
	if stdio.Control != 0 {
		inherited = append(inherited, struct {
			handle windows.Handle
			label  string
		}{stdio.Control, "control"})
	}
	var enabled []windows.Handle
	restore := func() {
		for _, handle := range enabled {
			// Cleanup failure must not mask the child.
			_ = windows.SetHandleInformation(handle, HANDLE_FLAG_INHERIT, 0)
		}
	}
	for _, entry := range inherited {
		if err := windows.SetHandleInformation(entry.handle, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT); err != nil {
			restore()
			_ = windows.CloseHandle(job)
			return nil, win32Failure("SetHandleInformation", err, entry.label+" (enable inherit)")
		}
		enabled = append(enabled, entry.handle)
	}
	info := startupInfo{
		Flags:      STARTF_USESTDHANDLES | STARTF_USESHOWWINDOW,
		ShowWindow: SW_HIDE,
		StdInput:   stdio.Stdin,
		StdOutput:  stdio.Stdout,
		StdErr:     stdio.Stderr,
	}
	info.Cb = uint32(unsafe.Sizeof(info))
	var controlBlock []byte
	if stdio.Control != 0 {
		controlBlock, err = EncodeInheritedControlStdio(func(handle uint64) uint32 {
			kind, _ := windows.GetFileType(windows.Handle(handle))
			return kind
		}, InheritedControlStdio{
			Stdin: uint64(stdio.Stdin), Stdout: uint64(stdio.Stdout), Stderr: uint64(stdio.Stderr),
			ControlFileDescriptor: 7, ControlHandle: uint64(stdio.Control),
		})
		if err != nil {
			restore()
			_ = windows.CloseHandle(job)
			return nil, err
		}
		info.CbReserved2 = uint16(len(controlBlock))
		info.LpReserved2 = &controlBlock[0]
	}
	var processInfo windows.ProcessInformation
	createErr := create(&info, &processInfo)
	restore()
	if createErr != nil {
		_ = windows.CloseHandle(job)
		return nil, win32Failure(createName, createErr, fmt.Sprintf("command: %s, cwd: %s", command, cwd))
	}
	if processInfo.Process == 0 || processInfo.Thread == 0 {
		if processInfo.Process != 0 {
			_ = windows.TerminateProcess(processInfo.Process, 1)
			_ = windows.CloseHandle(processInfo.Process)
		}
		if processInfo.Thread != 0 {
			_ = windows.CloseHandle(processInfo.Thread)
		}
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("%s succeeded but returned null process/thread handles (pid %d)", createName, processInfo.ProcessId)
	}
	if err := windows.AssignProcessToJobObject(job, processInfo.Process); err != nil {
		_ = windows.TerminateProcess(processInfo.Process, 1)
		_ = windows.CloseHandle(processInfo.Thread)
		_ = windows.CloseHandle(processInfo.Process)
		_ = windows.CloseHandle(job)
		return nil, win32Failure("AssignProcessToJobObject", err, fmt.Sprintf("pid %d", processInfo.ProcessId))
	}
	if _, err := windows.ResumeThread(processInfo.Thread); err != nil {
		_ = windows.CloseHandle(processInfo.Thread)
		_ = windows.CloseHandle(processInfo.Process)
		_ = windows.CloseHandle(job)
		return nil, win32Failure("ResumeThread", err, fmt.Sprintf("pid %d", processInfo.ProcessId))
	}
	_ = windows.CloseHandle(processInfo.Thread)
	return &SpawnedJobProcess{Pid: processInfo.ProcessId, Process: processInfo.Process, Job: job}, nil
}

// SpawnCurrentTokenJobProcess spawns an ordinary process suspended with hidden
// initial windows, assigns its Job, then resumes it.
func SpawnCurrentTokenJobProcess(options CurrentTokenProcessSpawnOptions) (*SpawnedJobProcess, error) {
	commandLine, err := windows.UTF16PtrFromString(BuildCommandLine(options.Command, options.Args))
	if err != nil {
		return nil, err
	}
	application, err := utf16OrNil(options.ApplicationName)
	if err != nil {
		return nil, err
	}
	cwd, err := utf16OrNil(options.Cwd)
	if err != nil {
		return nil, err
	}
	environment := EncodeWindowsEnvironment(options.Env)
	return spawnJobProcess(options.Command, options.Cwd, options.Stdio, "CreateProcessW",
		func(info *startupInfo, processInfo *windows.ProcessInformation) error {
			return windows.CreateProcess(application, commandLine, nil, nil, true,
				CREATE_SUSPENDED|CREATE_UNICODE_ENVIRONMENT, &environment[0], cwd,
				(*windows.StartupInfo)(unsafe.Pointer(info)), processInfo)
		})
}

// SpawnInheritedJobProcess spawns a restricted-token process suspended with
// this process's standard handles, assigns its Job, then resumes it.
func SpawnInheritedJobProcess(options RestrictedProcessSpawnOptions, control windows.Handle) (*SpawnedJobProcess, error) {
	stdio := ProcessStandardHandles{Control: control}
	for _, entry := range []struct {
		selector uint32
		target   *windows.Handle
		label    string
	}{
		{windows.STD_INPUT_HANDLE, &stdio.Stdin, "stdin"},
		{windows.STD_OUTPUT_HANDLE, &stdio.Stdout, "stdout"},
		{windows.STD_ERROR_HANDLE, &stdio.Stderr, "stderr"},
	} {
		handle, err := windows.GetStdHandle(entry.selector)
		if err != nil || handle == 0 {
			return nil, win32Failure("GetStdHandle", err, "null "+entry.label+" handle")
		}
		*entry.target = handle
	}
	commandLine, err := windows.UTF16PtrFromString(BuildCommandLine(options.Command, options.Args))
	if err != nil {
		return nil, err
	}
	cwd, err := utf16OrNil(options.Cwd)
	if err != nil {
		return nil, err
	}
	return spawnJobProcess(options.Command, options.Cwd, stdio, "CreateProcessAsUserW",
		func(info *startupInfo, processInfo *windows.ProcessInformation) error {
			// lpEnvironment stays NULL (see DSH createRestrictedProcess).
			return windows.CreateProcessAsUser(options.Token, nil, commandLine, nil, nil, true,
				CREATE_SUSPENDED, nil, cwd, (*windows.StartupInfo)(unsafe.Pointer(info)), processInfo)
		})
}

// SpawnPipedProcess spawns a restricted-token process with anonymous-pipe
// stdout/stderr and immediate stdin EOF.
func SpawnPipedProcess(options RestrictedProcessSpawnOptions) (*SpawnedPipedProcess, error) {
	var owned []windows.Handle
	closeAll := func() {
		for _, handle := range owned {
			_ = windows.CloseHandle(handle)
		}
	}
	pipe := func() (read, write windows.Handle, err error) {
		if err = windows.CreatePipe(&read, &write, nil, 0); err != nil {
			return 0, 0, win32Failure("CreatePipe", err, "")
		}
		owned = append(owned, read, write)
		return read, write, nil
	}
	inRead, inWrite, err := pipe()
	if err != nil {
		closeAll()
		return nil, err
	}
	outRead, outWrite, err := pipe()
	if err != nil {
		closeAll()
		return nil, err
	}
	errRead, errWrite, err := pipe()
	if err != nil {
		closeAll()
		return nil, err
	}
	for _, entry := range []struct {
		handle windows.Handle
		label  string
	}{{inRead, "stdin read end"}, {outWrite, "stdout write end"}, {errWrite, "stderr write end"}} {
		if err := windows.SetHandleInformation(entry.handle, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT); err != nil {
			closeAll()
			return nil, win32Failure("SetHandleInformation", err, entry.label)
		}
	}
	info := startupInfo{
		Flags: STARTF_USESTDHANDLES | STARTF_USESHOWWINDOW, ShowWindow: SW_HIDE,
		StdInput: inRead, StdOutput: outWrite, StdErr: errWrite,
	}
	info.Cb = uint32(unsafe.Sizeof(info))
	commandLine, err := windows.UTF16PtrFromString(BuildCommandLine(options.Command, options.Args))
	if err != nil {
		closeAll()
		return nil, err
	}
	cwd, err := utf16OrNil(options.Cwd)
	if err != nil {
		closeAll()
		return nil, err
	}
	var processInfo windows.ProcessInformation
	if err := windows.CreateProcessAsUser(options.Token, nil, commandLine, nil, nil, true, 0, nil, cwd,
		(*windows.StartupInfo)(unsafe.Pointer(&info)), &processInfo); err != nil {
		closeAll()
		return nil, win32Failure("CreateProcessAsUserW", err, fmt.Sprintf("command: %s, cwd: %s", options.Command, options.Cwd))
	}
	for _, handle := range []windows.Handle{inRead, inWrite, outWrite, errWrite, processInfo.Thread} {
		_ = windows.CloseHandle(handle)
	}
	return &SpawnedPipedProcess{Pid: processInfo.ProcessId, Process: processInfo.Process, StdoutRead: outRead, StderrRead: errRead}, nil
}

// DrainPipe drains one anonymous pipe until the writer closes it; the handle
// is always closed.
func DrainPipe(handle windows.Handle) ([]byte, error) {
	file := os.NewFile(uintptr(handle), "pipe")
	defer file.Close()
	var chunks []byte
	buffer := make([]byte, 32*1024)
	for {
		var read uint32
		err := windows.ReadFile(handle, buffer, &read, nil)
		chunks = append(chunks, buffer[:read]...)
		if err != nil {
			code := lastErrorCode(err)
			if code == ERROR_BROKEN_PIPE || code == ERROR_NO_DATA {
				return chunks, nil
			}
			return chunks, win32Failure("ReadFile", err, "drain failure")
		}
		if read == 0 {
			return chunks, nil
		}
	}
}

// WaitForProcessExit waits for a process and always closes its handle.
func WaitForProcessExit(process windows.Handle) (uint32, error) {
	defer windows.CloseHandle(process)
	if _, err := windows.WaitForSingleObject(process, INFINITE); err != nil {
		return 0, win32Failure("WaitForSingleObject", err, "")
	}
	var code uint32
	if err := windows.GetExitCodeProcess(process, &code); err != nil {
		return 0, win32Failure("GetExitCodeProcess", err, "")
	}
	return code, nil
}

// PollProcessExit polls one process handle without blocking; ok is false
// while the process runs.
func PollProcessExit(process windows.Handle) (code uint32, ok bool, err error) {
	event, err := windows.WaitForSingleObject(process, 0)
	if err != nil {
		return 0, false, win32Failure("WaitForSingleObject", err, "")
	}
	if event == WAIT_TIMEOUT {
		return 0, false, nil
	}
	if err := windows.GetExitCodeProcess(process, &code); err != nil {
		return 0, false, win32Failure("GetExitCodeProcess", err, "")
	}
	return code, true, nil
}

// JobActiveProcesses returns a Job's active-process count.
func JobActiveProcesses(job windows.Handle) (uint32, error) {
	var information [JOBOBJECT_BASIC_ACCOUNTING_SIZE]byte
	if err := windows.QueryInformationJobObject(job, JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&information[0])), uint32(len(information)), nil); err != nil {
		return 0, win32Failure("QueryInformationJobObject", err, "active process count")
	}
	return *(*uint32)(unsafe.Pointer(&information[JOBOBJECT_BASIC_ACCOUNTING_ACTIVE_PROCESSES_OFFSET])), nil
}

// IsJobEmpty reports whether a Job has no active processes.
func IsJobEmpty(job windows.Handle) (bool, error) {
	count, err := JobActiveProcesses(job)
	return count == 0, err
}

// TerminateJob terminates every process in a Job.
func TerminateJob(job windows.Handle, exitCode uint32) error {
	if err := windows.TerminateJobObject(job, exitCode); err != nil {
		return win32Failure("TerminateJobObject", err, "")
	}
	return nil
}

// CloseHandleChecked closes a caller-owned handle and reports a labelled failure.
func CloseHandleChecked(handle windows.Handle, detail string) error {
	if err := windows.CloseHandle(handle); err != nil {
		return win32Failure("CloseHandle", err, detail)
	}
	return nil
}

// PseudoConsoleProcess is one process attached to a ConPTY (Go-only; DSH
// gets this from node-pty).
type PseudoConsoleProcess struct {
	Pid     uint32
	Process windows.Handle
	Console windows.Handle
	// Input writes to the console input; Output reads the console output.
	Input  *os.File
	Output *os.File
}

// CreatePseudoConsoleProcess allocates a ConPTY of cols×rows and starts
// command inside it with the given environment and working directory.
func CreatePseudoConsoleProcess(command string, args []string, cwd string, env map[string]string, cols, rows int) (*PseudoConsoleProcess, error) {
	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, win32Failure("CreatePipe", err, "")
	}
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		return nil, win32Failure("CreatePipe", err, "")
	}
	var console windows.Handle
	if err := windows.CreatePseudoConsole(windows.Coord{X: int16(cols), Y: int16(rows)}, inRead, outWrite, 0, &console); err != nil {
		for _, handle := range []windows.Handle{inRead, inWrite, outRead, outWrite} {
			_ = windows.CloseHandle(handle)
		}
		return nil, win32Failure("CreatePseudoConsole", err, "")
	}
	// The console owns its ends now.
	_ = windows.CloseHandle(inRead)
	_ = windows.CloseHandle(outWrite)
	fail := func(err error) (*PseudoConsoleProcess, error) {
		windows.ClosePseudoConsole(console)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, err
	}
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return fail(err)
	}
	defer attributes.Delete()
	if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)); err != nil {
		return fail(err)
	}
	info := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	info.Cb = uint32(unsafe.Sizeof(info))
	// node-pty (DSH's terminal backend) sets STARTF_USESTDHANDLES with null
	// handles: otherwise a console child inherits the host's own standard
	// handles when they are redirected (service, CI, a parent pipe) and writes
	// there instead of into the pseudo console.
	info.Flags |= STARTF_USESTDHANDLES
	info.StdInput, info.StdOutput, info.StdErr = 0, 0, 0
	commandLine, err := windows.UTF16PtrFromString(BuildCommandLine(command, args))
	if err != nil {
		return fail(err)
	}
	directory, err := utf16OrNil(cwd)
	if err != nil {
		return fail(err)
	}
	environment := EncodeWindowsEnvironment(env)
	var processInfo windows.ProcessInformation
	if err := windows.CreateProcess(nil, commandLine, nil, nil, false,
		windows.EXTENDED_STARTUPINFO_PRESENT|CREATE_UNICODE_ENVIRONMENT, &environment[0], directory,
		&info.StartupInfo, &processInfo); err != nil {
		return fail(win32Failure("CreateProcessW", err, fmt.Sprintf("command: %s, cwd: %s", command, cwd)))
	}
	_ = windows.CloseHandle(processInfo.Thread)
	return &PseudoConsoleProcess{
		Pid: processInfo.ProcessId, Process: processInfo.Process, Console: console,
		Input: os.NewFile(uintptr(inWrite), "conpty-in"), Output: os.NewFile(uintptr(outRead), "conpty-out"),
	}, nil
}

// Resize changes the ConPTY dimensions.
func (p *PseudoConsoleProcess) Resize(cols, rows int) error {
	return windows.ResizePseudoConsole(p.Console, windows.Coord{X: int16(cols), Y: int16(rows)})
}

// Close releases the console (which ends the output stream) and the input.
func (p *PseudoConsoleProcess) Close() {
	windows.ClosePseudoConsole(p.Console)
	_ = p.Input.Close()
}

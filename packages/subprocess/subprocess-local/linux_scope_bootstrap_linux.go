//go:build linux

// The one-shot Linux scope bootstrap: consume the private launch request,
// restore the target's working directory and environment, make the inherited
// descriptors usable, and replace this process image with the target.
//
// Port of DSH packages/subprocess/subprocess-local/src/spawn-runner.ts
// (`runLinux`, `execLinuxTarget`, `execLinuxFile`) and src/linux-execve.ts,
// reached through this executable's reserved
// `__subprocess-scope-bootstrap` subcommand instead of DSH's private Node
// runner entry (PARITY.md deviation 2).

package subprocesslocal

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// ScopeBootstrapUsage is the reserved argv shape of the bootstrap.
const ScopeBootstrapUsage = "<launch-request.json> -- <target-argv…>"

// ScopeBootstrapMain runs the reserved scope-bootstrap subcommand and reports
// its exit code; a successful start never returns (the process image is
// replaced by the target).
func ScopeBootstrapMain(args []string, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprintf(stderr, "subprocess runner requires the private launch-request locator: %s\n", ScopeBootstrapUsage)
		return 127
	}
	locator := args[0]
	rest := args[1:]
	if len(rest) < 2 || rest[0] != "--" {
		fmt.Fprintln(stderr, "subprocess runner requires target argv after a private -- delimiter")
		return 127
	}
	targetArgv := rest[1:]
	files, err := LinuxLaunchFilesFromLocator(locator)
	if err != nil {
		writeBootstrapStderr(stderr, err)
		return 127
	}
	request, err := ConsumeLinuxLaunchRequest(files.RequestPath)
	if err != nil {
		if writeErr := WriteLinuxStartupError(files, LinuxStartupError{Type: "error", Error: serializeError(err)}); writeErr != nil {
			writeBootstrapStderr(stderr, writeErr)
		}
		return 127
	}
	if err := execLinuxTarget(request, targetArgv); err != nil {
		published := LinuxStartupError{Type: "error", Error: spawnErrorFor(err, targetArgv[0])}
		if writeErr := WriteLinuxStartupError(files, published); writeErr != nil {
			writeBootstrapStderr(stderr, writeErr)
		}
		return 127
	}
	return 0
}

// writeBootstrapStderr reports a failure that has no launch files to publish to.
func writeBootstrapStderr(stderr io.Writer, err error) {
	fmt.Fprintf(stderr, "subprocess runner: %v\n", err)
}

// execLinuxTarget restores the request state and replaces the process image.
func execLinuxTarget(request LinuxLaunchRequest, argv []string) error {
	if len(argv) == 0 || argv[0] == "" {
		return errors.New("subprocess runner requires a target program")
	}
	// An empty cwd means "keep the inherited one": this port's spawn path hands
	// os/exec a empty Dir (inherit) where DSH would hand uv_spawn "", so the
	// scope path must not turn that accepted spec into a failure.
	if request.Cwd != "" {
		if err := os.Chdir(request.Cwd); err != nil {
			return err
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	program := argv[0]
	if strings.Contains(program, "/") {
		return execLinuxFile(program, argv, request)
	}
	path := request.Env["PATH"]
	if path == "" {
		path = "/usr/bin:/bin"
	}
	var permissionFailure error
	for _, directory := range strings.Split(path, ":") {
		root := directory
		if !strings.HasPrefix(directory, "/") {
			root = cwd + "/" + directory
		}
		candidate := root + "/" + program
		err := execLinuxFile(candidate, argv, request)
		var errno syscall.Errno
		if errors.As(err, &errno) {
			switch errno {
			case unix.EACCES, unix.EPERM:
				if permissionFailure == nil {
					permissionFailure = err
				}
				continue
			case unix.ENOENT, unix.ENOTDIR:
				continue
			}
		}
		return err
	}
	if permissionFailure != nil {
		return permissionFailure
	}
	return &RunnerError{
		Name:    "Error",
		Message: "spawn " + program + " ENOENT",
		Code:    "ENOENT",
		Syscall: "spawn " + program,
		Path:    program,
	}
}

// execLinuxFile makes the inherited descriptors usable and replaces the
// process image; an ENOEXEC file is retried through /bin/sh.
func execLinuxFile(file string, argv []string, request LinuxLaunchRequest) error {
	err := execveLinux(file, argv, request)
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == unix.ENOEXEC {
		return execveLinux("/bin/sh", append([]string{"/bin/sh", file}, argv[1:]...), request)
	}
	return err
}

// execveLinux clears FD_CLOEXEC on the target's descriptors and O_NONBLOCK on
// the child-owned pipes, then replaces the process image.
func execveLinux(file string, argv []string, request LinuxLaunchRequest) error {
	descriptors := []int{0, 1, 2}
	if request.Control == "pipe" {
		descriptors = append(descriptors, subprocess.SubprocessControlFD)
	}
	for _, fd := range descriptors {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			return errnoError(err, "fcntl", "")
		}
		if flags&unix.FD_CLOEXEC == 0 {
			continue
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags&^unix.FD_CLOEXEC); err != nil {
			return errnoError(err, "fcntl", "")
		}
	}
	// F_SETFL changes the open file description in every process sharing it.
	// Only pipes created for this child are safe to make blocking.
	for _, fd := range request.PipeFds {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
		if err != nil {
			return errnoError(err, "fcntl", "")
		}
		if flags&unix.O_NONBLOCK == 0 {
			continue
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags&^unix.O_NONBLOCK); err != nil {
			return errnoError(err, "fcntl", "")
		}
	}
	return syscall.Exec(file, argv, environList(request.Env))
}

// errnoError renders one syscall failure with Node's code and subject.
func errnoError(err error, syscallName, path string) error {
	code := nodeErrnoName(err)
	subject := syscallName
	if path != "" {
		subject = fmt.Sprintf("%s '%s'", syscallName, path)
	}
	message := subject
	if code != "" {
		message = code + ": " + subject
	}
	return &RunnerError{Name: "Error", Message: message, Code: code, Syscall: syscallName, Path: path}
}

// spawnErrorFor converts a bootstrap failure into DSH's bounded spawn record:
// a Node error code becomes `spawn <program> <CODE>`, anything else travels
// with its own message.
func spawnErrorFor(err error, program string) SerializedRunnerError {
	code := nodeErrnoName(err)
	if code == "" {
		return serializeError(err)
	}
	failure := spawnFailureError(program, code)
	return SerializedRunnerError{
		Name:    failure.Name,
		Message: failure.Message,
		Code:    failure.Code,
		Syscall: failure.Syscall,
		Path:    failure.Path,
	}
}

// nodeErrnoName maps one filesystem failure to its Node error code.
func nodeErrnoName(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return "ENOENT"
		case errors.Is(err, fs.ErrPermission):
			return "EACCES"
		}
		return ""
	}
	switch errno {
	case unix.ENOENT:
		return "ENOENT"
	case unix.EACCES:
		return "EACCES"
	case unix.ENOTDIR:
		return "ENOTDIR"
	case unix.EPERM:
		return "EPERM"
	case unix.ENOEXEC:
		return "ENOEXEC"
	case unix.ETXTBSY:
		return "ETXTBSY"
	case unix.ENOMEM:
		return "ENOMEM"
	case unix.E2BIG:
		return "E2BIG"
	case unix.ELOOP:
		return "ELOOP"
	case unix.ENAMETOOLONG:
		return "ENAMETOOLONG"
	}
	return ""
}

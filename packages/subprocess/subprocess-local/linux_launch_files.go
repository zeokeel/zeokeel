// Port of the Linux halves of DSH packages/subprocess/subprocess-local/src/runner-protocol.ts.
//
// The private one-shot launch files a scope bootstrap consumes: a 0700
// directory holding one 0600 launch request (target cwd, complete
// environment, child-owned pipe descriptors, control marker) and, when the
// bootstrap cannot start the target, one 0600 startup error beside it.
//
// The transport is Go-only in one respect (PARITY.md deviation 2): DSH's Node
// bootstrap receives the request locator through the private
// `DSH_SUBPROCESS_RUNNER` environment variable, while this build passes it as
// a reserved argv slot of the same executable, because the Go bootstrap never
// has a Node module graph to consume it before restoring target state.

package subprocesslocal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// launchRequestFilename is the only file name a bootstrap accepts as a request locator.
const launchRequestFilename = "launch-request.json"

// startupErrorFilename is the sibling a failed bootstrap publishes.
const startupErrorFilename = "startup-error.json"

// linuxLaunchDirectoryPrefix is the mkdtemp prefix (DSH `dsh-subprocess-launch-`).
const linuxLaunchDirectoryPrefix = "dsh-subprocess-launch-"

// LinuxLaunchRequest is the target state a Linux bootstrap restores before it
// replaces its process image.
type LinuxLaunchRequest struct {
	// Cwd is the target working directory.
	Cwd string `json:"cwd"`
	// Env is the complete target environment (already scrubbed by the parent).
	Env map[string]string `json:"env"`
	// PipeFds lists child-owned pipe endpoints whose shared file status flags
	// may be cleared of O_NONBLOCK (0, 1, and/or 2).
	PipeFds []int `json:"pipeFds,omitempty"`
	// Control is the control-channel marker; "pipe" means fd 7 is the target's.
	Control string `json:"control,omitempty"`
}

// SerializedRunnerError is the bounded Node-shaped error record allowed across
// the private launch-file boundary.
type SerializedRunnerError struct {
	// Name is the JavaScript error name.
	Name string `json:"name"`
	// Message is the rendered message.
	Message string `json:"message"`
	// Code is the Node error code (ENOENT, EACCES, …).
	Code string `json:"code,omitempty"`
	// Syscall is Node's syscall field.
	Syscall string `json:"syscall,omitempty"`
	// Path is Node's path field.
	Path string `json:"path,omitempty"`
}

// LinuxStartupError is a pre-exec failure published beside its consumed request.
type LinuxStartupError struct {
	// Type is always "error".
	Type string `json:"type"`
	// Error is the bounded failure record.
	Error SerializedRunnerError `json:"error"`
}

// LinuxLaunchFiles are the private paths owned by one ordinary or PTY launch.
type LinuxLaunchFiles struct {
	// Directory is the private 0700 launch directory.
	Directory string
	// RequestPath is the launch request the bootstrap consumes.
	RequestPath string
	// StartupErrorPath is where a failed bootstrap publishes its failure.
	StartupErrorPath string
}

// CreateLinuxLaunchFiles creates a private 0700 directory and one complete
// 0600 launch request.
func CreateLinuxLaunchFiles(request LinuxLaunchRequest) (LinuxLaunchFiles, error) {
	directory, err := os.MkdirTemp("", linuxLaunchDirectoryPrefix)
	if err != nil {
		return LinuxLaunchFiles{}, err
	}
	files := LinuxLaunchFiles{
		Directory:        directory,
		RequestPath:      filepath.Join(directory, launchRequestFilename),
		StartupErrorPath: filepath.Join(directory, startupErrorFilename),
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		CleanupLinuxLaunchFiles(files)
		return LinuxLaunchFiles{}, err
	}
	record, marshalErr := json.Marshal(request)
	if marshalErr != nil {
		CleanupLinuxLaunchFiles(files)
		return LinuxLaunchFiles{}, marshalErr
	}
	file, createErr := os.OpenFile(files.RequestPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if createErr != nil {
		CleanupLinuxLaunchFiles(files)
		return LinuxLaunchFiles{}, createErr
	}
	_, writeErr := file.Write(record)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		CleanupLinuxLaunchFiles(files)
		return LinuxLaunchFiles{}, err
	}
	return files, nil
}

// LinuxLaunchFilesFromLocator derives the only permitted startup-error path
// from an absolute request locator.
func LinuxLaunchFilesFromLocator(requestPath string) (LinuxLaunchFiles, error) {
	if !filepath.IsAbs(requestPath) || filepath.Base(requestPath) != launchRequestFilename {
		return LinuxLaunchFiles{}, errors.New("subprocess runner received an invalid Linux launch-request locator")
	}
	directory := filepath.Dir(requestPath)
	return LinuxLaunchFiles{
		Directory:        directory,
		RequestPath:      requestPath,
		StartupErrorPath: filepath.Join(directory, startupErrorFilename),
	}, nil
}

// ConsumeLinuxLaunchRequest strictly reads and removes a one-shot request.
func ConsumeLinuxLaunchRequest(requestPath string) (LinuxLaunchRequest, error) {
	text, err := os.ReadFile(requestPath)
	if err != nil {
		return LinuxLaunchRequest{}, err
	}
	if err := os.Remove(requestPath); err != nil {
		return LinuxLaunchRequest{}, err
	}
	var raw struct {
		Cwd     *string            `json:"cwd"`
		Env     *map[string]string `json:"env"`
		PipeFds *[]int             `json:"pipeFds"`
		Control *string            `json:"control"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(text)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return LinuxLaunchRequest{}, errors.New("subprocess runner received an invalid Linux launch request")
	}
	if raw.Cwd == nil || raw.Env == nil {
		return LinuxLaunchRequest{}, errors.New("subprocess runner received an invalid Linux launch request")
	}
	if raw.Control != nil && *raw.Control != "pipe" {
		return LinuxLaunchRequest{}, errors.New("subprocess runner received an invalid Linux launch request")
	}
	if raw.PipeFds != nil && !isStdioFdList(*raw.PipeFds) {
		return LinuxLaunchRequest{}, errors.New("subprocess runner received an invalid Linux launch request")
	}
	request := LinuxLaunchRequest{Cwd: *raw.Cwd, Env: *raw.Env}
	if raw.PipeFds != nil {
		request.PipeFds = *raw.PipeFds
	}
	if raw.Control != nil {
		request.Control = *raw.Control
	}
	return request, nil
}

// isStdioFdList accepts only the three standard descriptors: exec changes the
// shared file status flags of these endpoints.
func isStdioFdList(value []int) bool {
	for _, fd := range value {
		if fd != 0 && fd != 1 && fd != 2 {
			return false
		}
	}
	return true
}

// WriteLinuxStartupError publishes one strict 0600 pre-exec error.
func WriteLinuxStartupError(files LinuxLaunchFiles, startup LinuxStartupError) error {
	record, err := json.Marshal(startup)
	if err != nil {
		return err
	}
	return os.WriteFile(files.StartupErrorPath, record, 0o600)
}

// ReadLinuxStartupError reads the pre-exec error when the bootstrap published one.
func ReadLinuxStartupError(path string) (*LinuxStartupError, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var raw struct {
		Type  *string                `json:"type"`
		Error *SerializedRunnerError `json:"error"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(text)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return nil, errors.New("subprocess runner emitted an invalid startup error")
	}
	if raw.Type == nil || raw.Error == nil || *raw.Type != "error" {
		return nil, errors.New("subprocess runner emitted an unknown error result")
	}
	return &LinuxStartupError{Type: *raw.Type, Error: *raw.Error}, nil
}

// CleanupLinuxLaunchFiles is the best-effort removal of only the private paths
// this launch created; crash residue stays private and is never reused.
func CleanupLinuxLaunchFiles(files LinuxLaunchFiles) {
	if info, err := os.Lstat(files.Directory); err == nil && info.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(files.Directory)
		return
	}
	for _, path := range []string{files.RequestPath, files.StartupErrorPath} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
	_ = os.Remove(files.Directory)
}

// deserializeRunnerError rebuilds a Node-shaped error from a strict record.
func deserializeRunnerError(serialized SerializedRunnerError) *RunnerError {
	return &RunnerError{
		Name:    serialized.Name,
		Message: serialized.Message,
		Code:    serialized.Code,
		Syscall: serialized.Syscall,
		Path:    serialized.Path,
	}
}

// serializeError converts any failure into the bounded launch-file record.
func serializeError(err error) SerializedRunnerError {
	serialized := SerializedRunnerError{Name: "Error", Message: err.Error()}
	var runner *RunnerError
	if errors.As(err, &runner) {
		serialized.Name = runner.Name
		serialized.Code = runner.Code
		serialized.Syscall = runner.Syscall
		serialized.Path = runner.Path
	}
	if serialized.Name == "" {
		serialized.Name = "Error"
	}
	return serialized
}

// RunnerError is the Go carrier for DSH's bounded Node-shaped error fields.
type RunnerError struct {
	// Name is the JavaScript error name.
	Name string
	// Message is the rendered message.
	Message string
	// Code is the Node error code.
	Code string
	// Syscall is Node's syscall field.
	Syscall string
	// Path is Node's path field.
	Path string
}

// Error implements error.
func (e *RunnerError) Error() string { return e.Message }

// NodeErrorCode exposes Node's string `code` to subprocess.SpawnErrno.
func (e *RunnerError) NodeErrorCode() string { return e.Code }

// NodeSyscall exposes Node's `syscall` field to sandbox spawn diagnostics.
func (e *RunnerError) NodeSyscall() string { return e.Syscall }

// NodePath exposes Node's `path` field to sandbox spawn diagnostics.
func (e *RunnerError) NodePath() string { return e.Path }

// spawnFailureError renders Node's child_process spawn failure for one
// program and errno name (`spawn <program> <CODE>`).
func spawnFailureError(program, code string) *RunnerError {
	return &RunnerError{
		Name:    "Error",
		Message: fmt.Sprintf("spawn %s %s", program, code),
		Code:    code,
		Syscall: fmt.Sprintf("spawn %s", program),
		Path:    program,
	}
}

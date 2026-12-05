// Port of DSH packages/sandbox/sandbox-windows-acl/src/index.ts: the
// platform-neutral half (options, constructor validation, result types).
// Init/Spawn/Dispose are in index_windows.go (index_other.go off Windows).

package sandboxwindowsacl

import (
	"fmt"
	"os"
	"path/filepath"
)

// Sandbox modes: the restricted token's restricting-SID list selection.
const (
	ModeReadOnly       = "read-only"
	ModeWorkspaceWrite = "workspace-write"
)

// TempDirOption is DSH's `tempDir?: string | null`: the zero value is
// undefined (omitted), NoTempDir() is null (temp writes disabled), and
// PrivateTempDir(path) names an existing private temp directory.
type TempDirOption struct {
	set  bool
	path *string
}

// NoTempDir is `tempDir: null`.
func NoTempDir() TempDirOption { return TempDirOption{set: true} }

// PrivateTempDir is `tempDir: path`.
func PrivateTempDir(path string) TempDirOption { return TempDirOption{set: true, path: &path} }

func (o TempDirOption) undefined() bool { return !o.set }
func (o TempDirOption) null() bool      { return o.set && o.path == nil }

// AclSandboxOptions are the construction options: the workspace/temp
// allowlists and their distinct SID identities.
type AclSandboxOptions struct {
	// WritableDirs are the directories the confined child may write into
	// (must exist and be caller-owned).
	WritableDirs []string
	// TempDir is the existing private temp directory to grant.
	// Workspace-write callers must pass it explicitly or pass NoTempDir() to
	// disable temp writes; the ambient temp root is never an implicit grant.
	// Read-only accepts only undefined/null.
	TempDir TempDirOption
	// WriteSid is the write SID forming the workspace-write allowlist
	// (WorkspaceWriteSid): REQUIRED under workspace-write, absent ("") under
	// read-only.
	WriteSid string
	// TempWriteSid is the private temp directory's write SID (TempWriteSid).
	// Required whenever workspace-write grants a temp directory, absent
	// otherwise; distinct from WriteSid.
	TempWriteSid string
	// Mode is the file-effect mode this instance confines under (ModeReadOnly
	// pairs with zero grants).
	Mode string
	// ManageDacls says whether this instance owns its DACL grants (nil =
	// true). False means the CALLER has already materialized the ACEs:
	// Init/Dispose skip grant/revoke entirely.
	ManageDacls *bool
}

// AclSandboxSpawnOptions are the per-spawn options: the program, its
// argv/cwd, and the stdio shape.
type AclSandboxSpawnOptions struct {
	// Command is the program to run (resolved via PATH search when
	// unqualified, like CreateProcess).
	Command string
	// Args are quoted per CommandLineToArgvW rules.
	Args []string
	// Cwd defaults to the caller's cwd.
	Cwd string
	// Stdio is "pipe" (default: capture stdout/stderr via anonymous pipes) or
	// "inherit" (the child inherits the caller's stdio directly, always
	// wrapped in a kill-on-close job; stdout/stderr in the result are empty).
	Stdio string
	// ControlFileDescriptor forwards this process's inherited control pipe
	// (CRT descriptor 7) to the same payload descriptor; 0 = none.
	ControlFileDescriptor int
}

// AclSandboxChildResult is a settled confined child: captured stdio and the
// exit code.
type AclSandboxChildResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode uint32
}

// AclSandboxChild is a running confined child: its pid and its settlement.
type AclSandboxChild struct {
	// Pid is the child process id.
	Pid  uint32
	wait func() (AclSandboxChildResult, error)
}

// Wait resolves stdout/stderr and the exit code once the child exits.
func (c *AclSandboxChild) Wait() (AclSandboxChildResult, error) { return c.wait() }

// AclSandbox is one write-restricted sandbox instance: token + write-SID
// grants + spawn. Init is fail-closed — any Win32 failure revokes the
// revocable (temp) grants and fails; Dispose revokes the temp grants, leaves
// the standing workspace ACEs in place (the cross-instance reuse cache),
// releases every handle, and reports every cleanup failure. With ManageDacls
// false the caller owns the grants: Init applies none and Dispose revokes
// none.
type AclSandbox struct {
	// WritableDirs are the absolute writable directories (constructor-validated).
	WritableDirs []string
	// WriteSid is the workspace SID string whose ACEs form the workspace allowlist.
	WriteSid string
	// TempWriteSid is the private temp directory's write SID (workspace-write with temp only).
	TempWriteSid string
	// Mode is the file-effect mode — the restricted token's restricting-SID list selection.
	Mode string

	tempDirOption   TempDirOption
	manageDacls     bool
	tempDirResolved *string
	tempDirKnown    bool
	native          *nativeState
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// NewAclSandbox validates the options exactly as DSH's constructor does.
func NewAclSandbox(options AclSandboxOptions) (*AclSandbox, error) {
	s := &AclSandbox{
		Mode:          options.Mode,
		manageDacls:   options.ManageDacls == nil || *options.ManageDacls,
		tempDirOption: options.TempDir,
		WriteSid:      options.WriteSid,
		TempWriteSid:  options.TempWriteSid,
	}
	for _, directory := range options.WritableDirs {
		absolute, err := filepath.Abs(directory)
		if err != nil {
			return nil, err
		}
		if !isDirectory(absolute) {
			return nil, fmt.Errorf("AclSandbox writable dir does not exist or is not a directory: %s", absolute)
		}
		s.WritableDirs = append(s.WritableDirs, absolute)
	}
	if s.WritableDirs == nil {
		s.WritableDirs = []string{}
	}
	switch {
	case s.Mode == ModeWorkspaceWrite && s.WriteSid == "":
		return nil, errString("AclSandbox workspace-write requires a write SID — derive it from the workspace via workspaceWriteSid()")
	case s.Mode == ModeWorkspaceWrite && s.tempDirOption.undefined():
		return nil, errString("AclSandbox workspace-write requires an explicit private temp directory or null")
	case s.Mode == ModeReadOnly && s.tempDirOption.path != nil:
		return nil, errString("AclSandbox read-only does not accept a temp directory")
	case s.Mode == ModeReadOnly && (s.WriteSid != "" || s.TempWriteSid != ""):
		return nil, errString("AclSandbox read-only does not accept write SIDs")
	case s.Mode == ModeWorkspaceWrite && !s.tempDirOption.null() && s.TempWriteSid == "":
		return nil, errString("AclSandbox workspace-write with temp requires a temp write SID — derive it via tempWriteSid()")
	case s.tempDirOption.null() && s.TempWriteSid != "":
		return nil, errString("AclSandbox temp write SID requires a temp directory")
	case s.WriteSid != "" && s.TempWriteSid == s.WriteSid:
		return nil, errString("AclSandbox workspace and temp write SIDs must be distinct")
	}
	return s, nil
}

// TempDir is the resolved temp directory (available after Init; ok false
// before Init, path nil when temp grants are disabled).
func (s *AclSandbox) TempDir() (path *string, ok bool) { return s.tempDirResolved, s.tempDirKnown }

// resolveTempDir is Init's pre-grant temp resolution: null under read-only or
// a disabled temp; otherwise the existing directory, disjoint from every
// writable directory.
func (s *AclSandbox) resolveTempDir() (*string, error) {
	if s.Mode == ModeReadOnly || s.tempDirOption.null() {
		return nil, nil
	}
	if s.tempDirOption.undefined() {
		// Constructor validation requires workspace-write to supply an
		// explicit temp directory or null.
		return nil, errString("AclSandbox workspace-write temp directory was not resolved")
	}
	tempDir := *s.tempDirOption.path
	if !isDirectory(tempDir) {
		return nil, fmt.Errorf("AclSandbox temp dir does not exist or is not a directory: %s", tempDir)
	}
	if err := assertPrivateTempDisjoint(s.WritableDirs, tempDir); err != nil {
		return nil, err
	}
	return &tempDir, nil
}

// validateSpawn is Spawn's platform-neutral precondition check.
func (s *AclSandbox) validateSpawn(options AclSandboxSpawnOptions) error {
	if s.native == nil {
		return errString("AclSandbox is not initialized: call init() first")
	}
	if options.ControlFileDescriptor != 0 && options.Stdio != "inherit" {
		return errString("control pipe requires inherited stdio")
	}
	return nil
}

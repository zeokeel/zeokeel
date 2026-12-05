//go:build windows

// Port of DSH packages/sandbox/sandbox-windows-acl/src/index.ts (Init, Spawn,
// Dispose) and src/spawn.ts (restricted-token adapters over win32-process).

package sandboxwindowsacl

import (
	"fmt"
	"os"
	"sync"

	"golang.org/x/sys/windows"

	win32process "github.com/zeokeel/zeokeel/packages/subprocess/win32-process"
)

// nativeState is what a successful Init holds.
type nativeState struct {
	token        windows.Token
	writeSid     *windows.SID
	tempWriteSid *windows.SID
	grantedPaths []grantedPath
}

type grantedPath struct {
	path string
	sid  *windows.SID
}

func parseSid(sid string) (*windows.SID, error) {
	parsed, err := windows.StringToSid(sid)
	if err != nil {
		return nil, newWin32Error("ConvertStringSidToSidW", lastError(err), sid)
	}
	if parsed == nil {
		return nil, newWin32Error("ConvertStringSidToSidW", lastError(nil), sid)
	}
	return parsed, nil
}

// Init creates the restricted token and applies the capability-SID grants.
// Once per instance.
func (s *AclSandbox) Init() error {
	if s.native != nil {
		return errString("AclSandbox is already initialized")
	}
	currentToken, err := openCurrentProcessToken()
	if err != nil {
		return err
	}
	currentTokenOpen := true
	var restricted windows.Token
	state := &nativeState{}
	fail := func(cause error) error {
		// Fail-closed cleanup: never leave a revocable (temp) grant behind a
		// failed init. Standing workspace ACEs are NOT revoked — they are the
		// intended end state (the reuse cache), not an error artifact.
		var cleanupFailures []error
		if currentTokenOpen {
			if err := currentToken.Close(); err != nil {
				cleanupFailures = append(cleanupFailures, newWin32Error("CloseHandle", lastError(err), "current process token after init failure"))
			}
		}
		if restricted != 0 {
			if err := restricted.Close(); err != nil {
				cleanupFailures = append(cleanupFailures, newWin32Error("CloseHandle", lastError(err), "restricted token after init failure"))
			}
		}
		for _, grant := range state.grantedPaths {
			if _, err := revokeWrite(grant.path, grant.sid); err != nil {
				cleanupFailures = append(cleanupFailures, err)
			}
		}
		s.tempDirResolved, s.tempDirKnown = nil, false
		if len(cleanupFailures) > 0 {
			return &AggregateError{
				Message: fmt.Sprintf("AclSandbox init failed and %d cleanup operation(s) also failed", len(cleanupFailures)),
				Errors:  append([]error{cause}, cleanupFailures...),
			}
		}
		return cause
	}

	if s.WriteSid != "" {
		if state.writeSid, err = parseSid(s.WriteSid); err != nil {
			return fail(err)
		}
	}
	if s.TempWriteSid != "" {
		if state.tempWriteSid, err = parseSid(s.TempWriteSid); err != nil {
			return fail(err)
		}
	}
	tempDir, err := s.resolveTempDir()
	if err != nil {
		return fail(err)
	}
	s.tempDirResolved, s.tempDirKnown = tempDir, true

	// The Low label SID and the world SID the grants deny and label with.
	lowLabelSid, err := makeWellKnownSid(WinLowLabelSid)
	if err != nil {
		return fail(err)
	}
	worldSid, err := makeWellKnownSid(WinWorldSid)
	if err != nil {
		return fail(err)
	}
	// ManageDacls false — the caller (the sandbox seam's grant) already
	// materialized the ACEs; this instance must neither add nor remove any.
	// Otherwise writable-dir ACEs are STANDING (never revoked) and the temp
	// ACE is REVOCABLE.
	if s.manageDacls && state.writeSid != nil {
		for _, path := range s.WritableDirs {
			if err := grantWrite(path, state.writeSid, lowLabelSid, worldSid); err != nil {
				return fail(err)
			}
		}
		if tempDir != nil && state.tempWriteSid != nil {
			// Record BEFORE granting: the fail-closed cleanup must still
			// revoke a path whose apply succeeded before a later failure.
			state.grantedPaths = append(state.grantedPaths, grantedPath{*tempDir, state.tempWriteSid})
			if err := grantWrite(*tempDir, state.tempWriteSid, lowLabelSid, worldSid); err != nil {
				return fail(err)
			}
		}
	}
	logonSid, err := findLogonSid(currentToken)
	if err != nil {
		return fail(err)
	}
	var writeSids []*windows.SID
	for _, sid := range []*windows.SID{state.writeSid, state.tempWriteSid} {
		if sid != nil {
			writeSids = append(writeSids, sid)
		}
	}
	if restricted, err = createRestrictedTokenFor(currentToken, logonSid, writeSids, worldSid, s.Mode); err != nil {
		restricted = 0
		return fail(err)
	}
	if err := restrictTokenIntegrity(restricted, lowLabelSid); err != nil {
		return fail(err)
	}
	// The restricted token's default DACL still names only the user's
	// ambient SIDs — none of the restricting SIDs. Merge a full-access ACE
	// for a restricting SID (the PRIVATE temp SID when present, otherwise the
	// workspace SID, or Everyone under read-only) so new objects the confined
	// process creates (anonymous stdio pipes) pass pass-2. Choosing the temp
	// SID prevents default-DACL objects in one session's temp tree from
	// acquiring the shared workspace capability.
	defaultSid := worldSid
	if state.writeSid != nil {
		defaultSid = state.writeSid
	}
	if state.tempWriteSid != nil {
		defaultSid = state.tempWriteSid
	}
	if err := setTokenDefaultDaclGrant(restricted, defaultSid); err != nil {
		return fail(err)
	}
	if err := currentToken.Close(); err != nil {
		return fail(newWin32Error("CloseHandle", lastError(err), "current process token"))
	}
	currentTokenOpen = false
	state.token = restricted
	s.native = state
	return nil
}

// Spawn spawns a process under the restricted token. Fails closed: every
// Win32 failure returns; the child is never created unrestricted. With Stdio
// "inherit" the child shares the caller's stdio directly and is placed in a
// kill-on-close job (dies with the caller). Call Dispose only after all
// children have exited.
func (s *AclSandbox) Spawn(options AclSandboxSpawnOptions) (*AclSandboxChild, error) {
	if err := s.validateSpawn(options); err != nil {
		return nil, err
	}
	token := s.native.token
	cwd := options.Cwd
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return nil, err
		}
	}
	restricted := win32process.RestrictedProcessSpawnOptions{Command: options.Command, Args: options.Args, Cwd: cwd, Token: token}

	if options.Stdio == "inherit" {
		var control windows.Handle
		if options.ControlFileDescriptor != 0 {
			handle, err := inheritedDescriptorHandle(options.ControlFileDescriptor, "control")
			if err != nil {
				return nil, err
			}
			control = handle
		}
		native, err := win32process.SpawnInheritedJobProcess(restricted, control)
		if err != nil {
			return nil, err
		}
		var once sync.Once
		var exitCode uint32
		var waitErr error
		return &AclSandboxChild{Pid: native.Pid, wait: func() (AclSandboxChildResult, error) {
			once.Do(func() { exitCode, waitErr = win32process.WaitForProcessExit(native.Process) })
			if waitErr != nil {
				return AclSandboxChildResult{}, waitErr
			}
			if err := windows.CloseHandle(native.Job); err != nil {
				return AclSandboxChildResult{}, newWin32Error("CloseHandle", lastError(err), "kill-on-close job")
			}
			return AclSandboxChildResult{Stdout: []byte{}, Stderr: []byte{}, ExitCode: exitCode}, nil
		}}, nil
	}

	native, err := win32process.SpawnPipedProcess(restricted)
	if err != nil {
		return nil, err
	}
	type drained struct {
		bytes []byte
		err   error
	}
	drain := func(handle windows.Handle) <-chan drained {
		result := make(chan drained, 1)
		go func() {
			bytes, err := win32process.DrainPipe(handle)
			result <- drained{bytes, err}
		}()
		return result
	}
	stdout, stderr := drain(native.StdoutRead), drain(native.StderrRead)
	// The process wait is deliberately NOT started here: the drains settle
	// only after the child closed its pipe ends — by then the wait returns
	// immediately.
	var once sync.Once
	var result AclSandboxChildResult
	var resultErr error
	return &AclSandboxChild{Pid: native.Pid, wait: func() (AclSandboxChildResult, error) {
		once.Do(func() {
			out, errOut := <-stdout, <-stderr
			if out.err != nil {
				resultErr = out.err
				return
			}
			if errOut.err != nil {
				resultErr = errOut.err
				return
			}
			code, err := win32process.WaitForProcessExit(native.Process)
			result, resultErr = AclSandboxChildResult{Stdout: out.bytes, Stderr: errOut.bytes, ExitCode: code}, err
		})
		return result, resultErr
	}}, nil
}

// Dispose revokes the revocable (temp) grants and closes the token; the
// standing workspace ACEs stay (the reuse cache). Reports every cleanup
// failure. A no-op before Init.
func (s *AclSandbox) Dispose() error {
	state := s.native
	if state == nil {
		return nil
	}
	var failures []error
	if s.manageDacls {
		for _, grant := range state.grantedPaths {
			if _, err := revokeWrite(grant.path, grant.sid); err != nil {
				failures = append(failures, err)
			}
		}
	}
	if err := state.token.Close(); err != nil {
		failures = append(failures, newWin32Error("CloseHandle", lastError(err), "restricted token"))
	}
	s.native = nil
	if len(failures) > 0 {
		return &AggregateError{Message: fmt.Sprintf("AclSandbox dispose completed with %d cleanup failure(s)", len(failures)), Errors: failures}
	}
	return nil
}

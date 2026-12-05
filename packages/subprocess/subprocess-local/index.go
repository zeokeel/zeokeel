// Port of DSH packages/subprocess/subprocess-local/src/index.ts.
//
// Local Service Provider for the subprocess capability seam. Each spawn owns
// a platform-selected managed range with the spec's per-stream stdio
// dispositions. Normal disposal terminates and joins live ranges. It has no
// config: every disposition and limit arrives on the spec.

package subprocesslocal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// LocalSubprocessRuntime is the local subprocess service: platform-selected
// managed ranges, Node-shaped stdio dispositions, credential-scrubbed
// environment, and provider-owned range signalling. POSIX paths stage TERM
// before KILL; Windows paths terminate immediately.
type LocalSubprocessRuntime struct {
	ctx cordis.Context

	mu              sync.Mutex
	live            map[LocalSubprocessHandle]struct{}
	terminals       map[*LocalTerminalHandle]struct{}
	controlChannels map[interface{ Close() error }]struct{}
	fallbackWarned  bool

	// Internals are test hooks forwarded to SpawnSubprocess.
	Internals SpawnInternals
	// ScopeInternals are the systemd client seams used by the Linux scope path.
	ScopeInternals LinuxScopeInternals
	// TerminalInspector is a test hook for platform process inspection.
	TerminalInspector ProcessInspector

	// linuxScope is the provider-lifetime Linux containment selector.
	linuxScope *LinuxScopeSelector
	// linuxScopeDecision is the most recent scope decision (DSH's field of the
	// same role); concurrent callers must read it through scopeDecision().
	linuxScopeDecision *LinuxScopeDecision
}

var _ subprocess.Runtime = (*LocalSubprocessRuntime)(nil)

// NewLocalSubprocessRuntime builds the runtime on its plugin context.
func NewLocalSubprocessRuntime(ctx cordis.Context) *LocalSubprocessRuntime {
	runtime := &LocalSubprocessRuntime{
		ctx:             ctx,
		live:            map[LocalSubprocessHandle]struct{}{},
		terminals:       map[*LocalTerminalHandle]struct{}{},
		controlChannels: map[interface{ Close() error }]struct{}{},
	}
	// The observations read ScopeInternals on every call so a test seam set
	// after construction still reaches the probes.
	runtime.linuxScope = NewLinuxScopeSelector(LinuxScopeObservations{
		Probe:            func() (LiteralArgvOptions, bool) { return probeLinuxNative(runtime.ScopeInternals) },
		ManagerListener:  func() (string, bool) { return linuxManagerListener(runtime.ScopeInternals) },
		ConfirmManager:   func() bool { return confirmLinuxManager(runtime.ScopeInternals) },
		LauncherIdentity: func() (string, bool) { return systemdRunIdentity(runtime.ScopeInternals) },
	})
	return runtime
}

func (r *LocalSubprocessRuntime) platform() string {
	if r.Internals.Platform != "" {
		return r.Internals.Platform
	}
	return hostPlatform()
}

func (r *LocalSubprocessRuntime) logger() *cordis.Logger { return r.ctx.Logger() }

// reportSpillFailure sends spill failures to the plugin logger.
func (r *LocalSubprocessRuntime) reportSpillFailure() SpillFailureReporter {
	return LogSpillFailure(func(message string, err error) {
		r.logger().Error(message, map[string]any{"error": err.Error()})
	}, "subprocess-local")
}

// TerminateForHostExit force-stops every range the service still owns.
func (r *LocalSubprocessRuntime) TerminateForHostExit() {
	r.mu.Lock()
	handles := make([]LocalSubprocessHandle, 0, len(r.live))
	for handle := range r.live {
		handles = append(handles, handle)
	}
	terminals := make([]*LocalTerminalHandle, 0, len(r.terminals))
	for terminal := range r.terminals {
		terminals = append(terminals, terminal)
	}
	r.mu.Unlock()
	for _, handle := range handles {
		func() {
			defer func() { _ = recover() }()
			handle.TerminateForHostExit()
		}()
	}
	for _, terminal := range terminals {
		func() {
			defer func() { _ = recover() }()
			terminal.TerminateForHostExit()
		}()
	}
}

// DisposeManagedProcesses requests termination, then awaits MANAGED-RANGE
// exit — not just the direct command's settlement.
func (r *LocalSubprocessRuntime) DisposeManagedProcesses() error {
	r.mu.Lock()
	handles := make([]LocalSubprocessHandle, 0, len(r.live))
	for handle := range r.live {
		handles = append(handles, handle)
	}
	terminals := make([]*LocalTerminalHandle, 0, len(r.terminals))
	for terminal := range r.terminals {
		terminals = append(terminals, terminal)
	}
	r.mu.Unlock()
	var wg sync.WaitGroup
	var failuresMu sync.Mutex
	var failures []error
	record := func(err error) {
		failuresMu.Lock()
		failures = append(failures, err)
		failuresMu.Unlock()
	}
	for _, handle := range handles {
		handle.Terminate()
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Direct result and range observation are independent; start both.
			directDone := make(chan struct{})
			go func() { _, _ = handle.Done(); close(directDone) }()
			_, err := handle.WaitForExit(nil)
			<-directDone
			if err != nil {
				record(err)
				return
			}
			r.mu.Lock()
			delete(r.live, handle)
			r.mu.Unlock()
		}()
	}
	for _, terminal := range terminals {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := terminal.Terminate(); err != nil {
				record(err)
				return
			}
			r.mu.Lock()
			delete(r.terminals, terminal)
			r.mu.Unlock()
		}()
	}
	wg.Wait()
	r.mu.Lock()
	controls := make([]interface{ Close() error }, 0, len(r.controlChannels))
	for control := range r.controlChannels {
		controls = append(controls, control)
	}
	r.controlChannels = map[interface{ Close() error }]struct{}{}
	r.mu.Unlock()
	for _, control := range controls {
		_ = control.Close()
	}
	if len(failures) > 0 {
		r.TerminateForHostExit()
	}
	switch len(failures) {
	case 0:
		return nil
	case 1:
		return failures[0]
	}
	return fmt.Errorf("local subprocess teardown failed: %w", errors.Join(failures...))
}

// ResolveExecutable resolves one configured executable.
func (r *LocalSubprocessRuntime) ResolveExecutable(ctx context.Context, command string, env map[string]string) (string, error) {
	if command == "" {
		return "", errors.New("subprocess-local: executable must be non-empty")
	}
	if err := ctxErr(ctx); err != nil {
		return "", err
	}
	extra := make(map[string]*string, len(env))
	for key, value := range env {
		extra[key] = subprocess.Str(value)
	}
	environment := ChildEnv(extra)
	absolute := filepath.IsAbs(command)
	if !absolute && (strings.Contains(command, "/") || (hostPlatform() == "win32" && strings.Contains(command, `\`))) {
		return "", fmt.Errorf("subprocess-local: command %s is a relative path; use an absolute path or a bare PATH name", jsonString(command))
	}
	candidates := []string{command}
	if !absolute {
		candidates = r.executableCandidates(command, environment)
	}
	for _, candidate := range candidates {
		if err := ctxErr(ctx); err != nil {
			return "", err
		}
		if isExecutableFile(candidate) {
			return candidate, nil
		}
	}
	if err := ctxErr(ctx); err != nil {
		return "", err
	}
	if absolute {
		return "", subprocess.NewExecutableNotFoundError(fmt.Sprintf("subprocess-local: command %s is not an executable file", jsonString(command)), nil)
	}
	return "", subprocess.NewExecutableNotFoundError(fmt.Sprintf("subprocess-local: command %s was not found on PATH", jsonString(command)), nil)
}

func ctxErr(ctx context.Context) error {
	if ctx == nil || ctx.Err() == nil {
		return nil
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return ctx.Err()
}

func (r *LocalSubprocessRuntime) executableCandidates(command string, env map[string]string) []string {
	path := environmentValue(env, "PATH")
	extensions := []string{""}
	if hostPlatform() == "win32" && filepath.Ext(command) == "" {
		pathext := environmentValue(env, "PATHEXT")
		if pathext == "" {
			pathext = ".COM;.EXE;.BAT;.CMD"
		}
		extensions = strings.Split(pathext, ";")
	}
	cwd, _ := os.Getwd()
	var candidates []string
	for _, directory := range strings.Split(path, string(os.PathListSeparator)) {
		for _, extension := range extensions {
			candidate := filepath.Join(directory, command+extension)
			if !filepath.IsAbs(candidate) {
				candidate = filepath.Join(cwd, candidate)
			}
			candidates = append(candidates, candidate)
		}
	}
	return candidates
}

// environmentValue reads PATH/PATHEXT with Windows' case-insensitive semantics.
func environmentValue(env map[string]string, name string) string {
	if value, ok := env[name]; ok || hostPlatform() != "win32" {
		return value
	}
	for key, value := range env {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

// Spawn starts one managed child process.
func (r *LocalSubprocessRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	if err := ValidateSubprocessSpec(spec); err != nil {
		return nil, err
	}
	env, err := TargetEnvironment(spec.Argv, spec.Cwd, spec.Env, spec.Stdio.Control)
	if err != nil {
		return nil, err
	}
	internals := r.Internals
	internals.OnSpillFailure = r.reportSpillFailure()
	containmentMode, selectedScope := r.selectContainmentMode("ordinary")
	var handle LocalSubprocessHandle
	if containmentMode == "fallback" {
		handle, err = SpawnSubprocess(spec, internals)
		if err != nil {
			return nil, err
		}
	} else {
		binding, bindErr := PrepareManagedProcessBinding(internals.SpillDir, internals.OnSpillFailure)
		if bindErr != nil {
			return nil, bindErr
		}
		linuxScope := selectedScope
		var launch ManagedProcessLaunch
		if linuxScope == nil {
			launch, err = launchWindowsJob(spec, env)
		} else {
			launch, err = launchLinuxScope(spec, env, linuxScope.LiteralArgv, r.ScopeInternals)
		}
		if err != nil {
			return nil, err
		}
		var beforeSettle func(subprocess.Outcome, error)
		if linuxScope != nil {
			beforeSettle = r.scopeStartRecorder(linuxScope.Generation)
		}
		handle = bindManagedProcess(spec, launch, binding, beforeSettle)
	}
	r.mu.Lock()
	r.live[handle] = struct{}{}
	control := handle.Control()
	if control != nil {
		r.controlChannels[control] = struct{}{}
	}
	r.mu.Unlock()
	// Release ownership only once the whole managed range is gone, not at
	// direct-child settlement.
	go func() {
		<-handle.Settled()
		_, _ = handle.WaitForExit(nil)
		r.mu.Lock()
		delete(r.live, handle)
		r.mu.Unlock()
	}()
	return handle, nil
}

// scopeStartRecorder records a scope's not-started verdict while its outcome
// is being published, i.e. before any caller can observe `Done()`. Recording it
// from a separate watcher goroutine instead left a window in which the next
// launch still selected the failed scope: the verdict is a documented
// post-condition of the not-started outcome, so it must be visible to whoever
// observed that outcome.
func (r *LocalSubprocessRuntime) scopeStartRecorder(generation int) func(subprocess.Outcome, error) {
	return func(_ subprocess.Outcome, err error) {
		var notStarted *LinuxScopeNotStartedError
		if errors.As(err, &notStarted) {
			r.linuxScope.ScopeNotStarted(generation)
		}
	}
}

// scopeDecision is the most recent Linux scope decision, nil when the last
// selection fell back.
func (r *LocalSubprocessRuntime) scopeDecision() *LinuxScopeDecision {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.linuxScopeDecision
}

// selectContainmentMode picks the managed-range owner: a transient user-systemd
// scope on Linux (linux-scope.go, linux-scope-selector.ts), a Win32 Job for
// ordinary Windows targets, or the detached-PGID / taskkill fallback. The
// returned decision is this launch's, so a concurrent selection cannot swap it.
func (r *LocalSubprocessRuntime) selectContainmentMode(kind string) (string, *LinuxScopeDecision) {
	platform := r.platform()
	fallbackReason := ""
	if platform == "linux" {
		decision := r.linuxScope.Select()
		probe := ""
		if decision.Probe != "" {
			probe = ", probed after " + string(decision.Probe)
		}
		r.logger().Debug(fmt.Sprintf("linux native containment: %s (%s%s)", decision.Kind, decision.Reason, probe), nil)
		if decision.Kind == LinuxScopeKindScope {
			selected := decision
			r.mu.Lock()
			r.linuxScopeDecision = &selected
			r.mu.Unlock()
			return "linux-scope", &selected
		}
		r.mu.Lock()
		r.linuxScopeDecision = nil
		r.mu.Unlock()
		fallbackReason = "the current user-systemd scope or private bootstrap is unavailable"
	}
	if kind == "ordinary" && platform == "win32" && probeWindowsJob() {
		return "windows-job", nil
	}
	r.warnFallback(platform, kind, fallbackReason)
	return "fallback", nil
}

func (r *LocalSubprocessRuntime) warnFallback(platform, kind, selectedReason string) {
	r.mu.Lock()
	if r.fallbackWarned {
		r.mu.Unlock()
		return
	}
	r.fallbackWarned = true
	r.mu.Unlock()
	reason := selectedReason
	if reason == "" {
		switch {
		case platform == "darwin":
			reason = "macOS has no supported persistent process-range owner"
		case platform == "win32" && kind == "terminal":
			reason = "Windows ConPTY remains outside Job containment"
		case platform == "win32":
			reason = "the Win32 Job runner is unavailable"
		default:
			reason = fmt.Sprintf("platform %s has no native managed range", platform)
		}
	}
	r.logger().Warn(fmt.Sprintf("subprocess-local is using weaker process-tree containment because %s; descendants that escape the process group or direct-parent tree are not guaranteed to terminate or delay waitForExit()", reason), nil)
}

// TerminalEnvironment inspects shell-selection facts.
func (r *LocalSubprocessRuntime) TerminalEnvironment(ctx context.Context) (subprocess.TerminalEnvironment, error) {
	if err := ctxErr(ctx); err != nil {
		return subprocess.TerminalEnvironment{}, err
	}
	if hostPlatform() == "win32" {
		return subprocess.TerminalEnvironment{Platform: "windows", DefaultShell: os.Getenv("ComSpec")}, nil
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = loginShell()
	}
	return subprocess.TerminalEnvironment{Platform: "posix", DefaultShell: shell}, nil
}

// loginShell is os.userInfo().shell (the passwd entry's shell).
func loginShell() string {
	current, err := user.Current()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 7 && fields[2] == current.Uid {
			return fields[6]
		}
	}
	return ""
}

// SpawnTerminal allocates a real terminal and starts one owned session.
func (r *LocalSubprocessRuntime) SpawnTerminal(spec subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
	if len(spec.Argv) == 0 || spec.Argv[0] == "" {
		return nil, subprocess.NewSubprocessError("subprocess-local: terminal argv must contain a program", subprocess.CodeInvalidArgv, nil)
	}
	if err := ctxErr(spec.Signal); err != nil {
		return nil, err
	}
	inspector := r.TerminalInspector
	if inspector == nil {
		created, err := CreateProcessInspector("", "", nil)
		if err != nil {
			return nil, err
		}
		inspector = created
	}
	_, selectedScope := r.selectContainmentMode("terminal")
	extra := make(map[string]*string, len(spec.Env))
	for key, value := range spec.Env {
		extra[key] = subprocess.Str(value)
	}
	env, err := TargetEnvironment(spec.Argv, spec.Cwd, extra, "")
	if err != nil {
		return nil, err
	}
	platform := r.platform()
	activity, err := PrepareShellActivity(spec, env, platform)
	if err != nil {
		return nil, err
	}
	argv := spec.Argv
	launchEnv := env
	if activity != nil {
		argv, launchEnv = activity.Argv(), activity.Env()
	}
	ptyEnv := make(map[string]string, len(launchEnv)+1)
	for key, value := range launchEnv {
		ptyEnv[key] = value
	}
	ptyEnv["TERM"] = spec.TerminalType
	linuxScope := selectedScope
	var scope *LinuxTerminalScopeLaunch
	if linuxScope != nil {
		// The scope's target environment travels in the launch request.
		scopeEnv := make(map[string]string, len(launchEnv)+2)
		for key, value := range launchEnv {
			scopeEnv[key] = value
		}
		scopeEnv["PWD"] = spec.Cwd
		scopeEnv["TERM"] = spec.TerminalType
		scopeSpec := spec
		scopeSpec.Argv = argv
		scope, err = prepareLinuxTerminalScope(scopeSpec, scopeEnv, linuxScope.LiteralArgv, r.ScopeInternals)
		if err != nil {
			if activity != nil {
				activity.Dispose()
			}
			return nil, err
		}
	}
	var terminal ptyProcess
	if scope != nil {
		terminal, err = spawnPty(scope.Command, scope.Args, scope.Cwd, scope.Env, spec.Cols, spec.Rows)
	} else {
		terminal, err = spawnPty(argv[0], argv[1:], spec.Cwd, ptyEnv, spec.Cols, spec.Rows)
	}
	if err != nil {
		if scope != nil {
			scope.Cleanup()
		}
		if activity != nil {
			activity.Dispose()
		}
		return nil, err
	}
	var handle *LocalTerminalHandle
	var observer shellActivityObserver
	if activity != nil {
		observer = activity
	}
	settled := make(chan struct{})
	var owner BoundProcessOwner
	var resolveManagedOutcome func(subprocess.Outcome) (subprocess.Outcome, error)
	if scope != nil {
		pid := terminal.Pid()
		owner = scope.BindOwner(directRange{
			running: func() bool { return handle == nil || handle.Running() },
			// The PTY backend swallows signal errors; the scope owner requires
			// their delivery result.
			signal: func(signal subprocess.TerminalSignal) bool {
				return signalLinuxDirectProcess(pid, func() bool { return terminal.Kill(signal) == nil })
			},
			settled: settled,
		})
		resolveManagedOutcome = scope.ResolveOutcome
	}
	var beforeSettle func(subprocess.Outcome, error)
	if linuxScope != nil {
		beforeSettle = r.scopeStartRecorder(linuxScope.Generation)
	}
	handle = newLocalTerminalHandle(terminal, inspector, spec.GraceMs, platform, owner, resolveManagedOutcome, observer, func() {
		r.mu.Lock()
		delete(r.terminals, handle)
		r.mu.Unlock()
	}, spec.ShellActivity, beforeSettle)
	r.mu.Lock()
	r.terminals[handle] = struct{}{}
	r.mu.Unlock()
	go func() {
		<-handle.Settled()
		// terminate() can wait on this direct-exit notification.
		close(settled)
		if spec.ShellActivity {
			return
		}
		if handle.Terminate() == nil {
			r.mu.Lock()
			delete(r.terminals, handle)
			r.mu.Unlock()
		}
	}()
	return handle, nil
}

// isExecutableFile reports a regular file the current user may execute.
func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return canExecute(path, info)
}

func jsonString(value string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&builder, `\u%04x`, r)
			} else {
				builder.WriteRune(r)
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

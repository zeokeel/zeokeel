// Port of DSH packages/subprocess/subprocess-local/src/linux-scope.ts (the
// probes, the transient-scope owner, and the launch scaffolding shared by the
// ordinary and terminal paths).
//
// DSH reaches the scope through its private Node runner (deviation 1 in
// PARITY.md); this build reaches it through the same executable acting as a
// one-shot bootstrap (`__subprocess-scope-bootstrap`, see
// linux_scope_bootstrap_linux.go), so `scopeArgs` names this binary instead of
// `[node, ...runner]` and the launch request locator travels in argv instead of
// the private `DSH_SUBPROCESS_RUNNER` environment variable.

package subprocesslocal

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// systemctlTimeout bounds every systemd client query and signal.
const systemctlTimeout = 5 * time.Second

// scopeInitialPollInterval is the first managed-range poll delay.
const scopeInitialPollInterval = 50 * time.Millisecond

// literalArgvOption keeps target argv literal in scope mode (systemd ≥ 254).
const literalArgvOption = "--expand-environment=no"

// lint: literalArgvOptionRejected matches `systemd-run` before v254, where the
// option is unknown; its scope mode passes argv to execvpe unexpanded, so the
// scope is still usable without the option.
var literalArgvOptionRejected = regexp.MustCompile(`(?i)unrecognized option\b.*expand-environment`)

// missingUnit matches a systemd client report that the transient unit is gone.
var missingUnit = regexp.MustCompile(`(?i)\bunit\b[^\r\n]*(?:could not be found|not found|not loaded)`)

// killAllMembers is the spelling before systemctl v252 and an unambiguous
// prefix of the later `--kill-whom`.
const killAllMembers = "--kill-who=all"

// unixSocketAccepting is the /proc/net/unix flag bit for a listening socket
// (__SO_ACCEPTCON).
const unixSocketAccepting = 0x10000

// sigKill is the escalation signal the owner special-cases.
const sigKill = subprocess.SIGKILL

// systemctlResult is one systemd client invocation: Node's execFile callback
// facts (error absent only for exit status 0).
type systemctlResult struct {
	// Status is the exit status when the client ran.
	Status int
	// HasStatus reports a numeric exit status (absent for a spawn failure).
	HasStatus bool
	// Stdout and Stderr are the captured streams.
	Stdout string
	Stderr string
	// Err is nil only when the client ran and exited 0.
	Err error
}

// failed reports Node's `result.error !== undefined`.
func (r systemctlResult) failed() bool { return r.Err != nil }

// succeeded reports Node's `result.error === undefined && result.status === 0`.
func (r systemctlResult) succeeded() bool { return r.Err == nil && r.HasStatus && r.Status == 0 }

// combined is Node's `${stdout}\n${stderr}` matching text.
func (r systemctlResult) combined() string { return r.Stdout + "\n" + r.Stderr }

// LinuxScopeInternals are the injectable systemd seams used by tests.
type LinuxScopeInternals struct {
	// SystemdRun overrides the `systemd-run` executable name.
	SystemdRun string
	// Systemctl overrides the `systemctl` executable name.
	Systemctl string
	// BootstrapInvocation overrides the bootstrap argv prefix.
	BootstrapInvocation []string
	// SyncCommand overrides the blocking (spawnSync-shaped) systemd client call.
	SyncCommand func(command string, args []string, env map[string]string, timeout time.Duration) systemctlResult
	// Query overrides the asynchronous (execFile-shaped) systemd client call.
	Query func(command string, args []string, env map[string]string, timeout time.Duration) systemctlResult
	// Sleep overrides the range-poll delay.
	Sleep func(delay time.Duration)
	// UnixSocketTable overrides the kernel socket table path.
	UnixSocketTable string
}

func (i LinuxScopeInternals) systemdRun() string {
	if i.SystemdRun != "" {
		return i.SystemdRun
	}
	return "systemd-run"
}

func (i LinuxScopeInternals) systemctl() string {
	if i.Systemctl != "" {
		return i.Systemctl
	}
	return "systemctl"
}

func (i LinuxScopeInternals) syncCommand() func(string, []string, map[string]string, time.Duration) systemctlResult {
	if i.SyncCommand != nil {
		return i.SyncCommand
	}
	return runSystemctl
}

func (i LinuxScopeInternals) query() func(string, []string, map[string]string, time.Duration) systemctlResult {
	if i.Query != nil {
		return i.Query
	}
	return runSystemctl
}

func (i LinuxScopeInternals) sleep() func(time.Duration) {
	if i.Sleep != nil {
		return i.Sleep
	}
	return time.Sleep
}

// runSystemctl runs one systemd client command with a bounded deadline.
func runSystemctl(command string, args []string, env map[string]string, timeout time.Duration) systemctlResult {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Env = environList(env)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := systemctlResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		result.HasStatus = true
		return result
	}
	result.Err = err
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if code := exitErr.ExitCode(); code >= 0 {
			result.Status = code
			result.HasStatus = true
		}
	}
	return result
}

// managerEnvironment is childEnv({ LC_ALL: 'C' }) without SYSTEMD_LOG_TARGET.
func managerEnvironment() map[string]string {
	env := ChildEnv(map[string]*string{"LC_ALL": subprocess.Str("C")})
	delete(env, "SYSTEMD_LOG_TARGET")
	return env
}

// quietSystemdEnvironment is childEnv({ LC_ALL: 'C', SYSTEMD_LOG_TARGET: 'null' }).
func quietSystemdEnvironment() map[string]string {
	return ChildEnv(map[string]*string{
		"LC_ALL":             subprocess.Str("C"),
		"SYSTEMD_LOG_TARGET": subprocess.Str("null"),
	})
}

// unitStem is `${prefix}-${pid}-${12 hex}`.
func unitStem(prefix string) string {
	return fmt.Sprintf("%s-%d-%s", prefix, os.Getpid(), randomHex(6))
}

// randomHex renders n random bytes as lowercase hex.
func randomHex(n int) string {
	buffer := make([]byte, n)
	if _, err := crand.Read(buffer); err != nil {
		// The unit name only has to be unique per launch; fall back to the clock.
		return fmt.Sprintf("%012x", time.Now().UnixNano()&0xffffffffffff)
	}
	const digits = "0123456789abcdef"
	var builder strings.Builder
	for _, value := range buffer {
		builder.WriteByte(digits[value>>4])
		builder.WriteByte(digits[value&0x0f])
	}
	return builder.String()
}

// linuxManagerListener identifies the user manager's listener on
// `$XDG_RUNTIME_DIR/systemd/private`, the socket `systemd-run --user`
// connects through.
func linuxManagerListener(internals LinuxScopeInternals) (string, bool) {
	runtimeDirectory := childEnvValue("XDG_RUNTIME_DIR")
	if runtimeDirectory == "" {
		return "", false
	}
	table := internals.UnixSocketTable
	if table == "" {
		table = "/proc/net/unix"
	}
	return unixSocketListener(filepath.Join(runtimeDirectory, "systemd", "private"), table)
}

// unixSocketListener finds the socket a process in this network namespace
// listens on at path. The kernel lists a bound socket only while a process
// holds it open, so a socket file that a stopped listener left behind does not
// count.
func unixSocketListener(path, table string) (string, bool) {
	text, err := os.ReadFile(table)
	if err != nil {
		// Without the socket table nothing is known.
		return "", false
	}
	suffix := " " + path
	for _, line := range strings.Split(string(text), "\n") {
		if !strings.HasSuffix(line, suffix) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		if strings.Join(fields[7:], " ") != path {
			continue
		}
		flags, parseErr := strconv.ParseInt(fields[3], 16, 64)
		if parseErr != nil || flags&unixSocketAccepting == 0 {
			continue
		}
		return fields[6], true
	}
	return "", false
}

// systemdRunIdentity identifies the systemd-run binary that scope launches
// resolve through PATH, so a package upgrade that replaces it triggers another
// probe of its literal-argv options.
func systemdRunIdentity(internals LinuxScopeInternals) (string, bool) {
	command := internals.systemdRun()
	var candidates []string
	if strings.Contains(command, "/") {
		candidates = []string{command}
	} else {
		for _, directory := range strings.Split(childEnvValue("PATH"), string(os.PathListSeparator)) {
			if directory != "" {
				candidates = append(candidates, filepath.Join(directory, command))
			}
		}
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		return fileIdentity(candidate, info), true
	}
	return "", false
}

// confirmLinuxManager confirms the user manager before a scope launch. A
// listener on its private socket confirms it without a child process;
// otherwise one systemctl query decides.
func confirmLinuxManager(internals LinuxScopeInternals) bool {
	if _, ok := linuxManagerListener(internals); ok {
		return true
	}
	return probeLinuxManager(internals)
}

// probeLinuxManager queries the user manager once through systemctl.
func probeLinuxManager(internals LinuxScopeInternals) bool {
	return internals.syncCommand()(internals.systemctl(), []string{
		"--user", "show", "--property=Version", "--value",
	}, managerEnvironment(), systemctlTimeout).succeeded()
}

// probeLinuxBootstrap confirms this exact bootstrap entry without a probe mode.
func probeLinuxBootstrap(internals LinuxScopeInternals) bool {
	invocation, ok := bootstrapInvocation(internals)
	if !ok {
		return false
	}
	return bootstrapInvocationAvailable(invocation)
}

// probeLinuxScope confirms current literal-argv transient-scope support before
// selecting the native launch.
func probeLinuxScope(internals LinuxScopeInternals) (LiteralArgvOptions, bool) {
	attempt := func(literalArgv LiteralArgvOptions) (bool, string) {
		unitBase := unitStem("dsh-subprocess-probe")
		args := []string{"--user", "--scope", "--quiet", "--collect"}
		args = append(args, literalArgv...)
		args = append(args, "--unit="+unitBase, "--", internals.systemctl(), "--user", "show", unitBase+".scope", "--property=ActiveState", "--value")
		result := internals.syncCommand()(internals.systemdRun(), args, quietSystemdEnvironment(), systemctlTimeout)
		return result.succeeded(), result.Stderr
	}
	created, stderr := attempt(LiteralArgvOptions{literalArgvOption})
	if created {
		return LiteralArgvOptions{literalArgvOption}, true
	}
	if !literalArgvOptionRejected.MatchString(stderr) {
		return nil, false
	}
	if created, _ := attempt(nil); created {
		return LiteralArgvOptions{}, true
	}
	return nil, false
}

// probeLinuxNative checks every Linux native prerequisite on each call.
func probeLinuxNative(internals LinuxScopeInternals) (LiteralArgvOptions, bool) {
	if !probeLinuxBootstrap(internals) {
		return nil, false
	}
	return probeLinuxScope(internals)
}

// newLinuxScopeObservations wires the selector to the real host checks.
func newLinuxScopeObservations(internals LinuxScopeInternals) LinuxScopeObservations {
	return LinuxScopeObservations{
		Probe: func() (LiteralArgvOptions, bool) {
			return probeLinuxNative(internals)
		},
		ManagerListener:  func() (string, bool) { return linuxManagerListener(internals) },
		ConfirmManager:   func() bool { return confirmLinuxManager(internals) },
		LauncherIdentity: func() (string, bool) { return systemdRunIdentity(internals) },
	}
}

// LinuxScopeNotStartedError reports a scope launch whose bootstrap never
// consumed its launch request, so its target never ran.
type LinuxScopeNotStartedError struct {
	// Message is DSH's rendered diagnostic.
	Message string
}

// Error implements error.
func (e *LinuxScopeNotStartedError) Error() string { return e.Message }

// LinuxScopeStartup is one launch's startup facts: the private files, the
// termination signals already requested for it, and the outcome resolution
// that turns a request that outlived its scope into the not-started error.
type LinuxScopeStartup struct {
	// Files are the private launch paths owned by this launch.
	Files LinuxLaunchFiles
	// Kind is "subprocess" or "terminal" (DSH's diagnostic subject).
	Kind string

	mu                 sync.Mutex
	terminationSignals map[string]struct{}
}

// newLinuxScopeStartup builds one launch's startup state.
func newLinuxScopeStartup(files LinuxLaunchFiles, kind string) *LinuxScopeStartup {
	return &LinuxScopeStartup{Files: files, Kind: kind, terminationSignals: map[string]struct{}{}}
}

// recordTerminationSignal notes that this launch was asked to terminate.
func (s *LinuxScopeStartup) recordTerminationSignal(signal subprocess.TerminalSignal) {
	s.mu.Lock()
	s.terminationSignals[string(signal)] = struct{}{}
	s.mu.Unlock()
}

// ResolveOutcome turns one direct outcome into the caller's or the
// not-started error.
func (s *LinuxScopeStartup) ResolveOutcome(outcome subprocess.Outcome) (subprocess.Outcome, error) {
	startup, err := ReadLinuxStartupError(s.Files.StartupErrorPath)
	if err != nil {
		return outcome, err
	}
	if startup != nil {
		return outcome, deserializeRunnerError(startup.Error)
	}
	if _, statErr := os.Stat(s.Files.RequestPath); statErr == nil {
		s.mu.Lock()
		_, terminating := s.terminationSignals[outcome.Signal]
		s.mu.Unlock()
		if !(outcome.Signal != "" && terminating) {
			return outcome, &LinuxScopeNotStartedError{Message: fmt.Sprintf(
				"%s scope exited before its bootstrap consumed the launch request; the provider probes native containment again before its next command",
				s.Kind,
			)}
		}
	}
	return outcome, nil
}

// directRange is the direct (systemd-run) process behind one scope launch.
type directRange struct {
	// running reports whether the direct process has not exited.
	running func() bool
	// signal submits signal to the direct process group (or one process).
	signal func(signal subprocess.TerminalSignal) bool
	// settled closes when the direct outcome settles.
	settled <-chan struct{}
}

// scopeOwnerEstablishment is the managed range's establishment state.
type scopeOwnerEstablishment int

const (
	// scopeEstablishmentPending is a scope that has not proven its payload entered.
	scopeEstablishmentPending scopeOwnerEstablishment = iota
	// scopeEstablishmentEstablished is a scope proven to have started its payload.
	scopeEstablishmentEstablished
)

// SystemdScopeOwner owns one transient systemd scope: it signals the whole
// cgroup, observes the managed range, and distinguishes an empty range from a
// launch still placing its payload.
type SystemdScopeOwner struct {
	unit      string
	startup   *LinuxScopeStartup
	direct    directRange
	sync      func(command string, args []string, env map[string]string, timeout time.Duration) systemctlResult
	query     func(command string, args []string, env map[string]string, timeout time.Duration) systemctlResult
	systemctl string
	sleep     func(time.Duration)

	mu                   sync.Mutex
	establishment        scopeOwnerEstablishment
	stopped              bool
	terminationRequested bool
	observation          *promise[struct{}]
	killFailure          error
	directKillSettlement <-chan struct{}
	wakeGeneration       int
	wakeWaiter           chan struct{}
}

var _ BoundProcessOwner = (*SystemdScopeOwner)(nil)

// newSystemdScopeOwner builds the owner for one transient scope.
func newSystemdScopeOwner(unit string, startup *LinuxScopeStartup, direct directRange, internals LinuxScopeInternals) *SystemdScopeOwner {
	return &SystemdScopeOwner{
		unit:      unit,
		startup:   startup,
		direct:    direct,
		sync:      internals.syncCommand(),
		query:     internals.query(),
		systemctl: internals.systemctl(),
		sleep:     internals.sleep(),
	}
}

// inspectTaskCountArgs is the property query shared by the count and the range probe.
func (o *SystemdScopeOwner) inspectTaskCountArgs() []string {
	return []string{"--user", "show", "--property=LoadState", "--property=ActiveState", "--property=TasksCurrent", o.unit}
}

// InspectTaskCount counts tasks in the native range; ok false when unavailable.
func (o *SystemdScopeOwner) InspectTaskCount() (int, bool) {
	result := o.sync(o.systemctl, o.inspectTaskCountArgs(), managerEnvironment(), systemctlTimeout)
	if result.failed() || !result.HasStatus || result.Status != 0 {
		return 0, false
	}
	state, err := parseUnitState(o.unit, result.Stdout)
	if err != nil {
		return 0, false
	}
	if state.loadState != "loaded" || state.activeState != "active" || state.tasksCurrent == nil {
		return 0, false
	}
	return *state.tasksCurrent, true
}

// Signal signals the whole managed range, falling back to the direct process
// while the scope has not proven its payload entered.
func (o *SystemdScopeOwner) Signal(signal subprocess.TerminalSignal, _ error) {
	o.mu.Lock()
	if o.stopped {
		o.mu.Unlock()
		return
	}
	o.terminationRequested = true
	o.mu.Unlock()
	if o.direct.running() {
		o.startup.recordTerminationSignal(signal)
	}
	o.observeRequestConsumption()
	o.mu.Lock()
	directFallbackRequired := o.establishment == scopeEstablishmentPending
	o.mu.Unlock()
	directSignalled := false
	if directFallbackRequired && o.direct.running() {
		directSignalled = o.direct.signal(signal)
	}
	result := o.sync(o.systemctl, []string{"--user", "kill", killAllMembers, "--signal=" + string(signal), o.unit}, managerEnvironment(), systemctlTimeout)
	o.wakeObservation()
	if result.succeeded() {
		if signal == sigKill {
			o.mu.Lock()
			o.killFailure = nil
			o.directKillSettlement = nil
			o.mu.Unlock()
		}
		return
	}
	if !directFallbackRequired && o.direct.running() {
		directSignalled = o.direct.signal(signal)
	}
	if signal != sigKill {
		return
	}
	output := result.combined()
	if missingUnit.MatchString(output) {
		return
	}
	failure := result.Err
	if failure == nil {
		detail := strings.TrimSpace(output)
		if detail == "" {
			detail = fmt.Sprintf("exit %d", result.Status)
		}
		failure = fmt.Errorf("systemctl could not signal %s: %s", o.unit, detail)
	}
	o.mu.Lock()
	o.killFailure = failure
	// The direct outcome retains errors; this barrier only joins its physical settlement.
	if directSignalled {
		o.directKillSettlement = o.direct.settled
	} else {
		o.directKillSettlement = nil
	}
	o.mu.Unlock()
}

// TerminateForHostExit synchronously forces final termination.
func (o *SystemdScopeOwner) TerminateForHostExit() {
	o.mu.Lock()
	stopped := o.stopped
	o.mu.Unlock()
	if stopped {
		return
	}
	func() {
		defer func() { _ = recover() }()
		if o.direct.running() {
			o.direct.signal(sigKill)
		}
	}()
	// Host exit cannot report one range; the runtime continues with the rest.
	func() {
		defer func() { _ = recover() }()
		o.sync(o.systemctl, []string{"--user", "kill", killAllMembers, "--signal=SIGKILL", o.unit}, managerEnvironment(), systemctlTimeout)
	}()
}

// Cleanup releases provider-private artifacts after settlement.
func (o *SystemdScopeOwner) Cleanup() { CleanupLinuxLaunchFiles(o.startup.Files) }

// observeRequestConsumption records that the payload consumed its request.
func (o *SystemdScopeOwner) observeRequestConsumption() {
	o.mu.Lock()
	pending := o.establishment == scopeEstablishmentPending
	o.mu.Unlock()
	if !pending {
		return
	}
	if _, err := os.Stat(o.startup.Files.RequestPath); err != nil {
		o.mu.Lock()
		if o.establishment == scopeEstablishmentPending {
			o.establishment = scopeEstablishmentEstablished
		}
		o.mu.Unlock()
	}
}

// absentUnit reports whether the scope's absence is proven rather than a
// launch still placing its payload.
func (o *SystemdScopeOwner) absentUnit() (bool, error) {
	o.observeRequestConsumption()
	o.mu.Lock()
	established := o.establishment == scopeEstablishmentEstablished
	killFailure := o.killFailure
	o.mu.Unlock()
	if established {
		return false, nil
	}
	if !o.direct.running() {
		if _, err := os.Stat(o.startup.Files.RequestPath); err == nil {
			return false, nil
		}
	}
	if killFailure != nil {
		return false, killFailure
	}
	return true, nil
}

// emptyRange reports an active unit with no processes that is the empty
// managed range rather than a launch still placing its payload.
func (o *SystemdScopeOwner) emptyRange(tasksCurrent *int) bool {
	o.mu.Lock()
	terminationRequested := o.terminationRequested
	o.mu.Unlock()
	if !terminationRequested || tasksCurrent == nil || *tasksCurrent != 0 {
		return false
	}
	if !o.direct.running() {
		return true
	}
	_, err := os.Stat(o.startup.Files.RequestPath)
	return err != nil
}

// releaseEmptyRange releases a leftover empty scope so the transient unit is
// collected and cannot accumulate.
func (o *SystemdScopeOwner) releaseEmptyRange() {
	func() {
		defer func() { _ = recover() }()
		o.sync(o.systemctl, []string{"--user", "stop", o.unit}, managerEnvironment(), systemctlTimeout)
	}()
}

// unitState is the parsed `systemctl show` triple.
type unitState struct {
	loadState    string
	activeState  string
	tasksCurrent *int
}

// parseUnitState strictly parses the three property lines.
func parseUnitState(unit, stdout string) (unitState, error) {
	values := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		separator := strings.IndexByte(line, '=')
		if separator <= 0 {
			return unitState{}, fmt.Errorf("systemctl returned malformed state for %s: %s", unit, jsonString(strings.TrimSpace(stdout)))
		}
		name := line[:separator]
		if _, seen := values[name]; seen {
			return unitState{}, fmt.Errorf("systemctl returned duplicate %s for %s", name, unit)
		}
		values[name] = line[separator+1:]
	}
	loadState, hasLoad := values["LoadState"]
	activeState, hasActive := values["ActiveState"]
	reportedTasks, hasTasks := values["TasksCurrent"]
	var tasksCurrent *int
	if hasTasks && reportedTasks != "[not set]" {
		if !isAllDigits(reportedTasks) {
			return unitState{}, fmt.Errorf("systemctl returned a non-numeric TasksCurrent for %s: %s", unit, jsonString(reportedTasks))
		}
		count, err := strconv.Atoi(reportedTasks)
		if err != nil {
			return unitState{}, fmt.Errorf("systemctl returned a non-numeric TasksCurrent for %s: %s", unit, jsonString(reportedTasks))
		}
		tasksCurrent = &count
	}
	expected := 2
	if hasTasks {
		expected = 3
	}
	if len(values) != expected || !hasLoad || !hasActive {
		return unitState{}, fmt.Errorf("systemctl returned incomplete state for %s: %s", unit, jsonString(strings.TrimSpace(stdout)))
	}
	return unitState{loadState: loadState, activeState: activeState, tasksCurrent: tasksCurrent}, nil
}

// isAllDigits reports a non-negative decimal integer spelling.
func isAllDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// rangeActive observes whether the managed range still owns processes.
func (o *SystemdScopeOwner) rangeActive() (bool, error) {
	for {
		o.observeRequestConsumption()
		generation := o.currentGeneration()
		directRunning := o.direct.running()
		result := o.query(o.systemctl, []string{"--user", "show", o.unit, "--property=LoadState", "--property=ActiveState", "--property=TasksCurrent"}, managerEnvironment(), systemctlTimeout)
		// A signal invalidates state queried before its delivery and direct fallback.
		if generation != o.currentGeneration() {
			return true, nil
		}
		output := result.combined()
		if result.Err == nil && result.HasStatus && result.Status == 0 {
			state, err := parseUnitState(o.unit, result.Stdout)
			if err != nil {
				return false, err
			}
			if state.loadState == "not-found" && state.activeState == "inactive" {
				return o.absentUnit()
			}
			if state.loadState != "loaded" {
				return false, fmt.Errorf("systemctl returned unknown state for %s: %s", o.unit, systemctlDetail(state.loadState, state.activeState))
			}
			o.mu.Lock()
			wasPending := o.establishment == scopeEstablishmentPending
			o.mu.Unlock()
			if state.activeState == "inactive" && wasPending && directRunning {
				// systemd-run registers the transient scope as loaded/inactive
				// for a moment before starting it. While the launch request is
				// still unconsumed and systemd-run is alive, that is a launch
				// still placing its payload, not an exited range (otherwise the
				// owner stops before the payload runs and a later TERM is
				// dropped).
				if _, err := os.Stat(o.startup.Files.RequestPath); err == nil {
					return true, nil
				}
			}
			o.mu.Lock()
			o.establishment = scopeEstablishmentEstablished
			o.mu.Unlock()
			if state.activeState == "inactive" || state.activeState == "failed" {
				return false, nil
			}
			switch state.activeState {
			case "active", "activating", "reloading", "deactivating":
			default:
				return false, fmt.Errorf("systemctl returned unknown ActiveState for %s: %s", o.unit, jsonString(state.activeState))
			}
			if o.emptyRange(state.tasksCurrent) {
				o.releaseEmptyRange()
				return false, nil
			}
			o.mu.Lock()
			killFailure := o.killFailure
			settlement := o.directKillSettlement
			o.mu.Unlock()
			if killFailure != nil {
				if directRunning && settlement != nil {
					o.mu.Lock()
					o.directKillSettlement = nil
					o.mu.Unlock()
					<-settlement
					// A query preceding direct exit cannot prove that its
					// signalled processes survived.
					continue
				}
				return false, killFailure
			}
			return true, nil
		}
		if !missingUnit.MatchString(output) {
			if result.Err != nil {
				return false, result.Err
			}
			detail := strings.TrimSpace(output)
			if detail == "" {
				detail = fmt.Sprintf("exit %d", result.Status)
			}
			return false, fmt.Errorf("systemctl could not read %s: %s", o.unit, detail)
		}
		return o.absentUnit()
	}
}

// systemctlDetail renders DSH's `{ loadState, activeState }` JSON payload.
func systemctlDetail(loadState, activeState string) string {
	return fmt.Sprintf(`{"loadState":%s,"activeState":%s}`, jsonString(loadState), jsonString(activeState))
}

// currentGeneration reads the wake generation under the owner lock.
func (o *SystemdScopeOwner) currentGeneration() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.wakeGeneration
}

// wakeObservation invalidates a poll already in flight.
func (o *SystemdScopeOwner) wakeObservation() {
	o.mu.Lock()
	o.wakeGeneration++
	waiter := o.wakeWaiter
	o.wakeWaiter = nil
	o.mu.Unlock()
	if waiter != nil {
		close(waiter)
	}
}

// waitForPoll waits one poll delay, returning early when a signal woke the
// observer after generation.
func (o *SystemdScopeOwner) waitForPoll(delay time.Duration, generation int) {
	if generation != o.currentGeneration() {
		return
	}
	wake := make(chan struct{})
	o.mu.Lock()
	o.wakeWaiter = wake
	o.mu.Unlock()
	timer := time.NewTimer(delay)
	select {
	case <-timer.C:
	case <-wake:
	}
	timer.Stop()
	o.mu.Lock()
	if o.wakeWaiter != nil && sameWaiter(o.wakeWaiter, wake) {
		o.wakeWaiter = nil
	}
	o.mu.Unlock()
}

// sameWaiter reports channel identity (Go channels compare by value).
func sameWaiter(left, right chan struct{}) bool { return left == right }

// WaitForExit waits until the managed range is empty.
func (o *SystemdScopeOwner) WaitForExit() error {
	o.mu.Lock()
	if o.stopped {
		o.mu.Unlock()
		return nil
	}
	if o.observation == nil {
		o.observation = newPromise[struct{}]()
		// One poll loop serves every waiter, as DSH's single cached promise does.
		go o.observeRange(o.observation)
	}
	observation := o.observation
	o.mu.Unlock()
	_, err := observation.wait()
	if err != nil {
		o.mu.Lock()
		if o.observation == observation {
			o.observation = nil
		}
		o.mu.Unlock()
	}
	return err
}

// observeRange runs the poll loop until the range is empty or unreadable.
func (o *SystemdScopeOwner) observeRange(observation *promise[struct{}]) {
	interval := scopeInitialPollInterval
	generation := o.currentGeneration()
	for {
		active, err := o.rangeActive()
		if err != nil {
			observation.reject(err)
			return
		}
		if !active {
			o.mu.Lock()
			o.stopped = true
			o.mu.Unlock()
			observation.resolve(struct{}{})
			return
		}
		o.waitForPoll(interval, generation)
		generation = o.currentGeneration()
		// Keep establishment responsive, then reduce systemctl process churn
		// while systemd remains the authoritative owner of an active range.
		o.mu.Lock()
		established := o.establishment == scopeEstablishmentEstablished
		o.mu.Unlock()
		if established && interval < systemctlTimeout {
			interval *= 2
			if interval > systemctlTimeout {
				interval = systemctlTimeout
			}
		}
	}
}

// LinuxTerminalScopeLaunch is a prepared Linux PTY scope invocation and owner.
type LinuxTerminalScopeLaunch struct {
	// Command is the executable the PTY backend starts (systemd-run).
	Command string
	// Args are the scope argv (unit, bootstrap, target).
	Args []string
	// Cwd is the provider's working directory (the target cwd travels in the request).
	Cwd string
	// Env is the launch environment for systemd-run.
	Env map[string]string
	// BindOwner builds the managed-range owner around the PTY's direct process.
	BindOwner func(direct directRange) BoundProcessOwner
	// ResolveOutcome turns the PTY exit into the caller's or the not-started error.
	ResolveOutcome func(subprocess.Outcome) (subprocess.Outcome, error)
	// Cleanup releases the private launch files.
	Cleanup func()
}

// scopeArgs is the `systemd-run` argument list for one scope launch.
func scopeArgs(unitBase string, literalArgv LiteralArgvOptions, invocation, argv []string) []string {
	args := []string{"--user", "--scope", "--quiet", "--collect"}
	args = append(args, literalArgv...)
	args = append(args, "--unit="+unitBase, "--")
	args = append(args, invocation...)
	args = append(args, "--")
	return append(args, argv...)
}

// signalLinuxDirectProcess sends a direct-process signal, distinguishing an
// absent PID from failed delivery.
func signalLinuxDirectProcess(pid int, send func() bool) bool {
	signalled := false
	func() {
		// A failed signal still permits an independent absence observation.
		defer func() { _ = recover() }()
		signalled = send()
	}()
	if signalled {
		return true
	}
	return linuxDirectProcessAbsent(pid)
}

// childEnvValue reads one variable from the scrubbed parent environment.
func childEnvValue(name string) string { return ChildEnv(nil)[name] }

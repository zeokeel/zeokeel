// Unit cases for the Linux scope selector, the launch-file protocol, the
// managed-range owner, and the startup outcome rules. Ported from DSH
// tests/linux-scope-selector.spec.ts and tests/linux-scope.spec.ts where the
// case is separable from the systemd client; the real scope runs in
// linux_scope_e2e_test.go.

package subprocesslocal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// scriptedObservations is one scripted host-observation sequence.
type scriptedObservations struct {
	mu           sync.Mutex
	probes       []probeAnswer
	listeners    []string
	listenerOK   []bool
	confirms     []bool
	launchers    []string
	probeCall    int
	managerCall  int
	confirmCall  int
	launcherCall int
}

type probeAnswer struct {
	literalArgv LiteralArgvOptions
	ok          bool
}

func (s *scriptedObservations) observations() LinuxScopeObservations {
	return LinuxScopeObservations{
		Probe: func() (LiteralArgvOptions, bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			index := s.probeCall
			s.probeCall++
			if index >= len(s.probes) {
				return nil, false
			}
			return s.probes[index].literalArgv, s.probes[index].ok
		},
		ManagerListener: func() (string, bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			index := s.managerCall
			s.managerCall++
			if index >= len(s.listeners) {
				return "", false
			}
			ok := true
			if index < len(s.listenerOK) {
				ok = s.listenerOK[index]
			}
			return s.listeners[index], ok
		},
		ConfirmManager: func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			index := s.confirmCall
			s.confirmCall++
			if index >= len(s.confirms) {
				return false
			}
			return s.confirms[index]
		},
		LauncherIdentity: func() (string, bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			index := s.launcherCall
			s.launcherCall++
			if index >= len(s.launchers) {
				return "", false
			}
			return s.launchers[index], true
		},
	}
}

func TestScopeSelectorProbesOnceThenConfirmsTheManager(t *testing.T) {
	script := &scriptedObservations{
		probes: []probeAnswer{
			{literalArgv: LiteralArgvOptions{literalArgvOption}, ok: true},
			{literalArgv: LiteralArgvOptions{literalArgvOption}, ok: true},
		},
		listeners: []string{"1000", "1000"},
		confirms:  []bool{true},
		launchers: []string{"dev:1", "dev:1", "dev:2", "dev:2"},
	}
	selector := NewLinuxScopeSelector(script.observations())
	first := selector.Select()
	if first.Kind != LinuxScopeKindScope || first.Reason != LinuxReasonProbeAvailable ||
		first.Probe != LinuxProbeFirst || first.Generation != 1 {
		t.Fatalf("first decision %+v", first)
	}
	if len(first.LiteralArgv) != 1 || first.LiteralArgv[0] != literalArgvOption {
		t.Fatalf("literal argv %v", first.LiteralArgv)
	}
	second := selector.Select()
	if second.Kind != LinuxScopeKindScope || second.Reason != LinuxReasonManagerConfirmed ||
		second.Probe != "" || second.Generation != 1 {
		t.Fatalf("cached decision %+v", second)
	}
	if script.probeCall != 1 {
		t.Fatalf("probe ran %d times", script.probeCall)
	}
	// A replaced systemd-run binary invalidates the cached literal-argv verdict.
	third := selector.Select()
	if third.Kind != LinuxScopeKindScope || third.Reason != LinuxReasonProbeAvailable ||
		third.Probe != LinuxProbeLauncherChanged || third.Generation != 2 {
		t.Fatalf("launcher-changed decision %+v", third)
	}
}

func TestScopeSelectorFallsBackAndReprobesOnANewListener(t *testing.T) {
	script := &scriptedObservations{
		probes: []probeAnswer{
			{ok: false},
			{literalArgv: LiteralArgvOptions{}, ok: true},
		},
		listeners:  []string{"1000", "1000", "2000", "2000"},
		listenerOK: []bool{true, true, true, true},
		confirms:   []bool{true},
	}
	selector := NewLinuxScopeSelector(script.observations())
	first := selector.Select()
	if first.Kind != LinuxScopeKindFallback || first.Reason != LinuxReasonProbeUnavailable || first.Probe != LinuxProbeFirst {
		t.Fatalf("first decision %+v", first)
	}
	// The same listener as at the failed probe cannot have fixed anything.
	same := selector.Select()
	if same.Kind != LinuxScopeKindFallback || same.Reason != LinuxReasonSameListener {
		t.Fatalf("same-listener decision %+v", same)
	}
	// A different listener is evidence worth another probe.
	fresh := selector.Select()
	if fresh.Kind != LinuxScopeKindScope || fresh.Reason != LinuxReasonProbeAvailable ||
		fresh.Probe != LinuxProbeNewListener || fresh.Generation != 2 {
		t.Fatalf("new-listener decision %+v", fresh)
	}
}

func TestScopeSelectorFallsBackWhenTheManagerCannotBeConfirmed(t *testing.T) {
	script := &scriptedObservations{
		probes:    []probeAnswer{{literalArgv: LiteralArgvOptions{literalArgvOption}, ok: true}},
		listeners: []string{""},
		confirms:  []bool{false},
	}
	selector := NewLinuxScopeSelector(script.observations())
	if decision := selector.Select(); decision.Kind != LinuxScopeKindScope {
		t.Fatalf("first decision %+v", decision)
	}
	unconfirmed := selector.Select()
	if unconfirmed.Kind != LinuxScopeKindFallback || unconfirmed.Reason != LinuxReasonManagerUnconfirmed || unconfirmed.Probe != "" {
		t.Fatalf("unconfirmed decision %+v", unconfirmed)
	}
}

func TestScopeSelectorReprobesAfterANotStartedLaunch(t *testing.T) {
	script := &scriptedObservations{
		probes: []probeAnswer{
			{literalArgv: LiteralArgvOptions{literalArgvOption}, ok: true},
			{literalArgv: LiteralArgvOptions{}, ok: true},
		},
		launchers: []string{"dev:1", "dev:1", "dev:1", "dev:1"},
		confirms:  []bool{true},
	}
	selector := NewLinuxScopeSelector(script.observations())
	first := selector.Select()
	// A superseded generation cannot invalidate the current verdict.
	selector.ScopeNotStarted(first.Generation + 1)
	if decision := selector.Select(); decision.Reason != LinuxReasonManagerConfirmed {
		t.Fatalf("superseded generation reprobed: %+v", decision)
	}
	selector.ScopeNotStarted(first.Generation)
	reprobed := selector.Select()
	if reprobed.Kind != LinuxScopeKindScope || reprobed.Reason != LinuxReasonProbeAvailable ||
		reprobed.Probe != LinuxProbeScopeNotStarted || reprobed.Generation != 2 {
		t.Fatalf("reprobed decision %+v", reprobed)
	}
}

func TestParseUnitStateRejectsMalformedReports(t *testing.T) {
	state, err := parseUnitState("u.scope", "LoadState=loaded\nActiveState=active\nTasksCurrent=3\n")
	if err != nil || state.loadState != "loaded" || state.activeState != "active" ||
		state.tasksCurrent == nil || *state.tasksCurrent != 3 {
		t.Fatalf("%+v %v", state, err)
	}
	// The manager prints this sentinel for a property the unit does not carry.
	unset, err := parseUnitState("u.scope", "LoadState=loaded\nActiveState=active\nTasksCurrent=[not set]\n")
	if err != nil || unset.tasksCurrent != nil {
		t.Fatalf("%+v %v", unset, err)
	}
	cases := map[string]string{
		"malformed":     "LoadState\n",
		"duplicate":     "LoadState=loaded\nLoadState=loaded\n",
		"incomplete":    "LoadState=loaded\nActiveState=active\nTasksCurrent=1\nPath=/x\n",
		"non-numeric":   "LoadState=loaded\nActiveState=active\nTasksCurrent=three\n",
		"missing-tasks": "LoadState=loaded\n",
	}
	for name, stdout := range cases {
		if _, err := parseUnitState("u.scope", stdout); err == nil {
			t.Fatalf("%s: expected a rejection for %q", name, stdout)
		}
	}
}

func TestCreateAndConsumeLaunchRequestIsStrict(t *testing.T) {
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{
		Cwd: "/target", Env: map[string]string{"PATH": "/bin"}, PipeFds: []int{0, 1}, Control: "pipe",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(files)
	info, err := os.Stat(files.RequestPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("request mode %v", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(files.Directory)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", dirInfo, err)
	}
	request, err := ConsumeLinuxLaunchRequest(files.RequestPath)
	if err != nil {
		t.Fatal(err)
	}
	if request.Cwd != "/target" || request.Env["PATH"] != "/bin" || request.Control != "pipe" ||
		len(request.PipeFds) != 2 {
		t.Fatalf("%+v", request)
	}
	if _, err := os.Stat(files.RequestPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the request must be removed when consumed")
	}
	// The second consume finds nothing.
	if _, err := ConsumeLinuxLaunchRequest(files.RequestPath); err == nil {
		t.Fatal("expected a missing-request failure")
	}
	rejections := []string{
		`{"cwd":"/target"}`,
		`{"env":{}}`,
		`{"cwd":"/target","env":{},"extra":1}`,
		`{"cwd":"/target","env":{},"pipeFds":[3]}`,
		`{"cwd":"/target","env":{},"control":"socket"}`,
		`{"cwd":"/target","env":{"A":1}}`,
		`not json`,
	}
	for _, payload := range rejections {
		path := filepath.Join(t.TempDir(), launchRequestFilename)
		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ConsumeLinuxLaunchRequest(path); err == nil {
			t.Fatalf("expected a rejection for %s", payload)
		}
	}
}

func TestLaunchFilesRejectAForeignLocator(t *testing.T) {
	for _, locator := range []string{"relative/launch-request.json", "/tmp/other.json", "/tmp/launch-request.json/other"} {
		if _, err := LinuxLaunchFilesFromLocator(locator); err == nil {
			t.Fatalf("expected a rejection for %q", locator)
		}
	}
	if _, err := LinuxLaunchFilesFromLocator("/tmp/dir/launch-request.json"); err != nil {
		t.Fatal(err)
	}
}

func TestCleanupRemovesThePrivateLaunchFiles(t *testing.T) {
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteLinuxStartupError(files, LinuxStartupError{Type: "error", Error: SerializedRunnerError{Name: "Error", Message: "boom", Code: "ENOENT"}}); err != nil {
		t.Fatal(err)
	}
	startup, err := ReadLinuxStartupError(files.StartupErrorPath)
	if err != nil || startup == nil || startup.Error.Message != "boom" || startup.Error.Code != "ENOENT" {
		t.Fatalf("%+v %v", startup, err)
	}
	CleanupLinuxLaunchFiles(files)
	if _, err := os.Stat(files.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("launch directory survived cleanup")
	}
}

func TestStartupOutcomeRules(t *testing.T) {
	// A published startup error wins over the direct outcome.
	failed, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(failed)
	if err := WriteLinuxStartupError(failed, LinuxStartupError{Type: "error", Error: SerializedRunnerError{
		Name: "Error", Message: "spawn nope ENOENT", Code: "ENOENT", Syscall: "spawn nope", Path: "nope",
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := newLinuxScopeStartup(failed, "subprocess").ResolveOutcome(subprocess.Outcome{}); err == nil ||
		!strings.Contains(err.Error(), "spawn nope ENOENT") {
		t.Fatalf("%v", err)
	}

	// An unconsumed request means the target never started.
	pending, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(pending)
	startup := newLinuxScopeStartup(pending, "terminal")
	_, notStarted := startup.ResolveOutcome(subprocess.Outcome{})
	var scopeError *LinuxScopeNotStartedError
	if !errors.As(notStarted, &scopeError) ||
		scopeError.Message != "terminal scope exited before its bootstrap consumed the launch request; the provider probes native containment again before its next command" {
		t.Fatalf("%v", notStarted)
	}
	// A requested termination keeps the observed signal instead.
	startup = newLinuxScopeStartup(pending, "subprocess")
	startup.recordTerminationSignal(subprocess.SIGTERM)
	outcome, err := startup.ResolveOutcome(subprocess.Outcome{Signal: "SIGTERM"})
	if err != nil || outcome.Signal != "SIGTERM" {
		t.Fatalf("%+v %v", outcome, err)
	}
	// A consumed request is an ordinary outcome.
	if _, err := ConsumeLinuxLaunchRequest(pending.RequestPath); err != nil {
		t.Fatal(err)
	}
	if outcome, err := startup.ResolveOutcome(subprocess.Outcome{}); err != nil || outcome.Signal != "" {
		t.Fatalf("%+v %v", outcome, err)
	}
}

func TestDirectProcessSignalToleratesAFailedDelivery(t *testing.T) {
	submitted := false
	if !signalLinuxDirectProcess(os.Getpid(), func() bool { return true }) {
		t.Fatal("a submitted signal must count as delivered")
	}
	submitted = signalLinuxDirectProcess(os.Getpid(), func() bool { return false })
	if submitted {
		t.Fatal("a live process that refused the signal is not an absent process")
	}
	if !signalLinuxDirectProcess(1<<30, func() bool { return false }) {
		t.Fatal("an absent pid counts as delivered")
	}
}

func TestScopeOwnerSignalsTheWholeRangeAndReleasesAnEmptyOne(t *testing.T) {
	var mu sync.Mutex
	var calls [][]string
	run := func(command string, args []string, _ map[string]string, _ time.Duration) systemctlResult {
		mu.Lock()
		calls = append(calls, append([]string{command}, args...))
		mu.Unlock()
		if len(args) > 1 && args[1] == "stop" {
			return systemctlResult{HasStatus: true}
		}
		return systemctlResult{HasStatus: true}
	}
	internals := LinuxScopeInternals{
		SyncCommand: run,
		Query: func(command string, args []string, env map[string]string, timeout time.Duration) systemctlResult {
			return systemctlResult{HasStatus: true, Stdout: "LoadState=not-found\nActiveState=inactive\nTasksCurrent=[not set]\n"}
		},
	}
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(files)
	// A consumed request proves the payload entered the scope.
	if _, err := ConsumeLinuxLaunchRequest(files.RequestPath); err != nil {
		t.Fatal(err)
	}
	startup := newLinuxScopeStartup(files, "subprocess")
	settled := make(chan struct{})
	close(settled)
	var directSignals int
	owner := newSystemdScopeOwner("zk.scope", startup, directRange{
		running: func() bool { return false },
		signal:  func(subprocess.TerminalSignal) bool { directSignals++; return true },
		settled: settled,
	}, internals)
	owner.Signal(subprocess.SIGTERM, nil)
	mu.Lock()
	defer_ := len(calls)
	mu.Unlock()
	if defer_ != 1 {
		t.Fatalf("expected one systemctl kill, saw %v", calls)
	}
	if calls[0][2] != "kill" || calls[0][3] != killAllMembers || calls[0][4] != "--signal=SIGTERM" || calls[0][5] != "zk.scope" {
		t.Fatalf("kill argv %v", calls[0])
	}
	if directSignals != 0 {
		t.Fatal("an established range signals through systemd only")
	}
	if err := owner.WaitForExit(); err != nil {
		t.Fatal(err)
	}
	// The bound handle runs the owner's cleanup once the outcome settles.
	owner.Cleanup()
	if _, err := os.Stat(files.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owner cleanup must remove the launch files")
	}
}

func TestScopeOwnerReportsAFailedKillThatIsNotAMissingUnit(t *testing.T) {
	internals := LinuxScopeInternals{
		SyncCommand: func(_ string, args []string, _ map[string]string, _ time.Duration) systemctlResult {
			return systemctlResult{HasStatus: true, Status: 1, Err: errors.New("exit 1"), Stderr: "Failed to connect to bus"}
		},
	}
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(files)
	startup := newLinuxScopeStartup(files, "subprocess")
	owner := newSystemdScopeOwner("zk.scope", startup, directRange{
		running: func() bool { return true },
		signal:  func(subprocess.TerminalSignal) bool { return false },
		settled: make(chan struct{}),
	}, internals)
	owner.Signal(subprocess.SIGKILL, nil)
	owner.mu.Lock()
	failure := owner.killFailure
	owner.mu.Unlock()
	if failure == nil || !strings.Contains(failure.Error(), "exit 1") {
		t.Fatalf("%v", failure)
	}

	// Without a client error, the composed diagnostic names the unit.
	owner = newSystemdScopeOwner("zk.scope", newLinuxScopeStartup(files, "subprocess"), directRange{
		running: func() bool { return true },
		signal:  func(subprocess.TerminalSignal) bool { return false },
		settled: make(chan struct{}),
	}, LinuxScopeInternals{
		SyncCommand: func(string, []string, map[string]string, time.Duration) systemctlResult {
			return systemctlResult{HasStatus: true, Status: 1, Stderr: "Failed to kill unit"}
		},
	})
	owner.Signal(subprocess.SIGKILL, nil)
	owner.mu.Lock()
	composed := owner.killFailure
	owner.mu.Unlock()
	if composed == nil || !strings.Contains(composed.Error(), "systemctl could not signal zk.scope: Failed to kill unit") {
		t.Fatalf("%v", composed)
	}
}

func TestScopeOwnerIgnoresAMissingUnitOnKill(t *testing.T) {
	internals := LinuxScopeInternals{
		SyncCommand: func(_ string, args []string, _ map[string]string, _ time.Duration) systemctlResult {
			return systemctlResult{HasStatus: true, Status: 1, Err: errors.New("exit 1"), Stderr: "Unit zk.scope could not be found."}
		},
	}
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(files)
	owner := newSystemdScopeOwner("zk.scope", newLinuxScopeStartup(files, "subprocess"), directRange{
		running: func() bool { return false },
		signal:  func(subprocess.TerminalSignal) bool { return true },
		settled: make(chan struct{}),
	}, internals)
	owner.Signal(subprocess.SIGKILL, nil)
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if owner.killFailure != nil {
		t.Fatalf("a missing unit is not a kill failure: %v", owner.killFailure)
	}
}

func TestScopeArgsKeepTheBootstrapAndTargetSeparate(t *testing.T) {
	args := scopeArgs("zk-unit", LiteralArgvOptions{literalArgvOption}, []string{"/exe", ScopeBootstrapSubcommand}, []string{"val$HOME", "-x"})
	expected := []string{"--user", "--scope", "--quiet", "--collect", literalArgvOption, "--unit=zk-unit", "--",
		"/exe", ScopeBootstrapSubcommand, "--", "val$HOME", "-x"}
	if len(args) != len(expected) {
		t.Fatalf("%v", args)
	}
	for index, want := range expected {
		if args[index] != want {
			t.Fatalf("argv[%d] = %q, want %q (%v)", index, args[index], want, args)
		}
	}
}

func TestScopeOwnerSignalsTheDirectProcessWhileEstablishmentIsPending(t *testing.T) {
	var killArgs []string
	internals := LinuxScopeInternals{
		SyncCommand: func(_ string, args []string, _ map[string]string, _ time.Duration) systemctlResult {
			killArgs = args
			return systemctlResult{HasStatus: true}
		},
	}
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(files)
	// The request is still there: the payload has not provably entered the scope.
	startup := newLinuxScopeStartup(files, "subprocess")
	directSignals := 0
	owner := newSystemdScopeOwner("zk.scope", startup, directRange{
		running: func() bool { return true },
		signal:  func(subprocess.TerminalSignal) bool { directSignals++; return true },
		settled: make(chan struct{}),
	}, internals)
	owner.Signal(subprocess.SIGTERM, nil)
	if directSignals != 1 {
		t.Fatalf("pending establishment must also signal the direct process, saw %d", directSignals)
	}
	if len(killArgs) == 0 || killArgs[2] != killAllMembers {
		t.Fatalf("kill argv %v", killArgs)
	}
	// The requested termination is what keeps a start-up loss from looking like
	// a bootstrap that never ran.
	if _, err := startup.ResolveOutcome(subprocess.Outcome{Signal: "SIGTERM"}); err != nil {
		t.Fatalf("%v", err)
	}
}

func TestScopeOwnerWaitForExitIsSharedByEveryWaiter(t *testing.T) {
	var mu sync.Mutex
	queries := 0
	internals := LinuxScopeInternals{
		Query: func(string, []string, map[string]string, time.Duration) systemctlResult {
			mu.Lock()
			queries++
			mu.Unlock()
			return systemctlResult{HasStatus: true, Stdout: "LoadState=not-found\nActiveState=inactive\nTasksCurrent=[not set]\n"}
		},
	}
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(files)
	settled := make(chan struct{})
	close(settled)
	owner := newSystemdScopeOwner("zk.scope", newLinuxScopeStartup(files, "subprocess"), directRange{
		running: func() bool { return false },
		signal:  func(subprocess.TerminalSignal) bool { return true },
		settled: settled,
	}, internals)
	var wg sync.WaitGroup
	for index := 0; index < 4; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := owner.WaitForExit(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if queries > 1 {
		t.Fatalf("one managed range must be observed once, saw %d queries", queries)
	}
}

// TestScopeOwnerKeepsAStartingScopeActive pins the startup window systemd-run
// opens: the transient scope is briefly loaded/inactive before it starts. With
// the request unconsumed and systemd-run alive, that is a payload still being
// placed; reading it as an exited range let a later TERM be dropped while the
// payload then ran to completion.
func TestScopeOwnerKeepsAStartingScopeActive(t *testing.T) {
	var mu sync.Mutex
	states := []string{
		"LoadState=loaded\nActiveState=inactive\nTasksCurrent=[not set]\n",
		"LoadState=loaded\nActiveState=active\nTasksCurrent=1\n",
	}
	internals := LinuxScopeInternals{
		Query: func(string, []string, map[string]string, time.Duration) systemctlResult {
			mu.Lock()
			defer mu.Unlock()
			state := states[0]
			if len(states) > 1 {
				states = states[1:]
			}
			return systemctlResult{HasStatus: true, Stdout: state}
		},
	}
	files, err := CreateLinuxLaunchFiles(LinuxLaunchRequest{Cwd: "/x", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer CleanupLinuxLaunchFiles(files)
	owner := newSystemdScopeOwner("zk.scope", newLinuxScopeStartup(files, "subprocess"), directRange{
		running: func() bool { return true },
		signal:  func(subprocess.TerminalSignal) bool { return true },
		settled: make(chan struct{}),
	}, internals)
	if active, err := owner.rangeActive(); err != nil || !active {
		t.Fatalf("a starting scope must stay active: %v %v", active, err)
	}
	if owner.establishment != scopeEstablishmentPending {
		t.Fatal("a starting scope has not proven its payload entered")
	}
	if active, err := owner.rangeActive(); err != nil || !active {
		t.Fatalf("the started scope is active: %v %v", active, err)
	}
	// Once established, loaded/inactive is the exited range again.
	mu.Lock()
	states = []string{"LoadState=loaded\nActiveState=inactive\nTasksCurrent=[not set]\n"}
	mu.Unlock()
	if active, err := owner.rangeActive(); err != nil || active {
		t.Fatalf("an established inactive scope has exited: %v %v", active, err)
	}
}

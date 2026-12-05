// Port of DSH packages/sandbox/sandbox-local/src/index.ts.
//
// Local sandbox backend. It selects the platform runner chain (Linux bwrap
// then Landlock; macOS Seatbelt; Windows the ACL restricted-token runner),
// functionally probes competing candidates once, and reports each wrap's
// enforcement and stderr classification facts. Missing or unusable
// confinement fails closed rather than returning the original argv.
//
// The windows-acl rung additionally owns the write grants: the write SID is
// the per-WORKSPACE identity derived from the canonical workspace path,
// while every live session receives a RANDOM private temp directory and its
// own derived capability. The workspace-root ACE materializes once per
// workspace per server lifetime and STANDS; the private-temp ACEs are
// revoked on dispose.

package sandboxlocal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxwindowsacl "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-windows-acl"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// aclPreparationFailure classifies one failed Windows ACL preparation step.
func aclPreparationFailure(step string, err error, cleanupFailures []error) *sandbox.SandboxPreparationError {
	failed := step + " failed"
	if len(cleanupFailures) > 0 {
		failed = step + " failed and its cleanup also failed"
	}
	var cause error = err
	if len(cleanupFailures) > 0 {
		cause = &aggregateError{message: "sandbox-local windows-acl " + failed, errors: append([]error{err}, cleanupFailures...)}
	}
	return sandbox.NewSandboxPreparationError(
		"sandbox-local: windows-acl "+failed+": "+errorString(err)+". The command did not run; "+
			"check that the current user can change permissions on the workspace and temp directories, or run with danger-full-access.",
		"SANDBOX_PREPARATION_FAILED", cause)
}

// errorString is JS String(error) for a Go error.
func errorString(err error) string { return "Error: " + err.Error() }

// aggregateError is JS AggregateError.
type aggregateError struct {
	message string
	errors  []error
}

func (e *aggregateError) Error() string   { return e.message }
func (e *aggregateError) Unwrap() []error { return e.errors }

// Config is the plugin config (DSH `Config`); every field is defaulted by
// ConfigSchema.
type Config struct {
	// RunnerCommand overrides the runner argv; bwrap-compatible profile
	// arguments are appended. A non-empty override asserts full enforcement
	// and skips built-in selection and probing.
	RunnerCommand []string `json:"runnerCommand"`
	// RunnerFailureSignatures are case-insensitive stderr substrings emitted
	// when a configured RunnerCommand refuses its profile. Required and
	// non-empty with RunnerCommand; rejected without it.
	RunnerFailureSignatures []string `json:"runnerFailureSignatures"`
	// ProbeTimeoutMs is the positive timeout for each functional probe.
	ProbeTimeoutMs float64 `json:"probeTimeoutMs"`
}

// ConfigSchema is DSH `LocalSandboxProvider.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("runnerCommand", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("runnerFailureSignatures", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("probeTimeoutMs", schemastery.Natural().Default(5_000)),
)

// Runner names one rung of a platform chain.
type Runner = string

// The four rungs.
const (
	RunnerBwrap      Runner = "bwrap"
	RunnerLandlock   Runner = "landlock"
	RunnerSeatbelt   Runner = "seatbelt"
	RunnerWindowsAcl Runner = "windows-acl"
)

// SandboxInternals is the test hook: inject probe verdicts, a fake
// launcher, or a platform without real runners (DSH `SandboxInternals`).
type SandboxInternals struct {
	// Platform replaces runtime.GOOS (DSH process.platform spelling:
	// `linux`, `darwin`, `win32`, …) for chain selection.
	Platform string
	// Chain replaces the platform's chain wholesale.
	Chain []Runner
	// ProbeBwrap replaces the functional bwrap probe.
	ProbeBwrap func() bool
	// ProbeLandlock replaces the functional Landlock launcher probe.
	ProbeLandlock func(launcher []string) string
	// ProbeSeatbelt replaces the functional Seatbelt probe.
	ProbeSeatbelt func(seatbeltExec string) bool
	// LandlockLauncher replaces the launcher invocation prefix (a fake
	// launcher script; DSH a single path).
	LandlockLauncher []string
	// SeatbeltExec replaces the `sandbox-exec` executable.
	SeatbeltExec string
	// WindowsAclRunnerArgs replaces the windows-acl runner argv prefix; a
	// non-nil empty slice is an empty invocation.
	WindowsAclRunnerArgs []string
	// ProbeWindowsAcl replaces the functional windows-acl probe.
	ProbeWindowsAcl func() bool
	// RmTempDir replaces the private-temp-directory removal at dispose.
	RmTempDir func(path string) error
}

// selectedRunner is the chain's verdict.
type selectedRunner struct {
	runner      Runner
	enforcement sandbox.SandboxEnforcement
}

// aclTempCapability is one live session/workspace pair's private temp
// directory and capability.
type aclTempCapability struct {
	dir      string
	writeSid string
	grant    *sandboxwindowsacl.AclWriteGrant
}

// platformChains is the runner chain per platform (DSH process.platform keys).
var platformChains = map[string][]Runner{
	"linux":  {RunnerBwrap, RunnerLandlock},
	"darwin": {RunnerSeatbelt},
	"win32":  {RunnerWindowsAcl},
}

// staticEnforcement is what a rung claims when selected WITHOUT a probe.
var staticEnforcement = map[Runner]sandbox.SandboxEnforcement{
	RunnerBwrap:      "full",
	RunnerLandlock:   "full",
	RunnerSeatbelt:   "full",
	RunnerWindowsAcl: "partial",
}

// denialSignatures is the denial dialect each runner's kernel speaks.
var denialSignatures = map[string][]string{
	RunnerBwrap:      {"read-only file system"},
	RunnerLandlock:   {"permission denied"},
	RunnerSeatbelt:   {"operation not permitted"},
	RunnerWindowsAcl: {"access is denied", "access to the path", "permission denied", "operation not permitted"},
	"runnerCommand":  {"read-only file system", "permission denied"},
}

// windowsAclRunnerFailureExit is the windows-acl runner's documented failure exit.
const windowsAclRunnerFailureExit = 127

// runnerFailureRules are the runner-owned fatal diagnostics per rung.
var runnerFailureRules = map[Runner][]sandbox.RunnerFailureRule{
	RunnerBwrap: {{FatalSignatures: []string{"bwrap: "}}},
	RunnerLandlock: {{
		AllowedExitCodes:   []int{LAUNCHER_FAILURE_EXIT},
		FatalSignatures:    []string{LAUNCHER_BIN + ": "},
		InformationalLines: []string{LAUNCHER_BIN + ": partial enforcement (older Landlock ABI)"},
	}},
	RunnerSeatbelt:   {{FatalSignatures: []string{"sandbox-exec: "}}},
	RunnerWindowsAcl: {{AllowedExitCodes: []int{windowsAclRunnerFailureExit}, FatalSignatures: []string{"windows-acl-run: "}}},
}

// nodePlatform is process.platform for runtime.GOOS.
func nodePlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// LocalSandboxProvider is the local process-sandbox provider (`ctx.sandbox`).
// It caches the chain verdict and, on the windows-acl rung, the write grants.
type LocalSandboxProvider struct {
	ctx cordis.Context
	// Internals is the test hook (DSH `internals`).
	Internals SandboxInternals

	runnerCommand                     []string
	configuredRunnerFailureSignatures []string
	probeTimeoutMs                    float64

	mu               sync.Mutex
	selected         *selectedRunner
	unavailable      bool
	workspaceGrants  map[string]*sandboxwindowsacl.AclWriteGrant
	workspaceOrder   []string
	tempCapabilities map[string]*aclTempCapability
	tempOrder        []string
}

var _ sandbox.SandboxProvider = (*LocalSandboxProvider)(nil)

// NewLocalSandboxProvider validates config and builds the provider (DSH
// constructor, minus the cordis registrations Plugin.Activate performs).
func NewLocalSandboxProvider(ctx cordis.Context, config Config) (*LocalSandboxProvider, error) {
	runner := config.RunnerCommand
	signatures := config.RunnerFailureSignatures
	if len(runner) == 0 && len(signatures) > 0 {
		return nil, errors.New("sandbox-local: runnerFailureSignatures requires runnerCommand")
	}
	if len(runner) > 0 && len(signatures) == 0 {
		return nil, errors.New("sandbox-local: runnerCommand requires at least one runnerFailureSignatures entry")
	}
	for _, signature := range signatures {
		if strings.TrimSpace(signature) == "" || strings.ContainsAny(signature, "\r\n") {
			return nil, errors.New("sandbox-local: runnerFailureSignatures entries must be non-empty single-line strings")
		}
	}
	if config.ProbeTimeoutMs <= 0 {
		return nil, errors.New("sandbox-local: probeTimeoutMs must be a positive finite number")
	}
	p := &LocalSandboxProvider{
		ctx:                               ctx,
		configuredRunnerFailureSignatures: signatures,
		probeTimeoutMs:                    config.ProbeTimeoutMs,
		workspaceGrants:                   map[string]*sandboxwindowsacl.AclWriteGrant{},
		tempCapabilities:                  map[string]*aclTempCapability{},
	}
	if len(runner) > 0 {
		p.runnerCommand = runner
	}
	return p, nil
}

// Plugin mounts LocalSandboxProvider as `ctx.sandbox` (DSH default export).
type Plugin struct {
	// Prepare adjusts the provider before it is published (test seam for Internals).
	Prepare func(*LocalSandboxProvider)
	// Provider is the mounted provider after Activate (Go-only test access).
	Provider *LocalSandboxProvider
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "LocalSandboxProvider" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	provider, err := NewLocalSandboxProvider(ctx, config)
	if err != nil {
		return err
	}
	if p.Prepare != nil {
		p.Prepare(provider)
	}
	// An operator-supplied runner does not use the ACL backend. The skills
	// registry remains optional and may be mounted after this provider.
	if runtime.GOOS == "windows" && provider.runnerCommand == nil {
		if _, err := ctx.Inject([]string{skill.ServiceName}, func(skillsCtx cordis.Context) error {
			return sandboxwindowsacl.RegisterAclDiagnosisSkill(skillsCtx)
		}); err != nil {
			return err
		}
	}
	// The temp grants are revoked with the provider.
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(provider.revokeAclGrants)}
	}); err != nil {
		return err
	}
	if _, err := ctx.Provide(sandbox.Key, sandbox.SandboxProvider(provider)); err != nil {
		return err
	}
	p.Provider = provider
	return nil
}

// Confine wraps argv in the selected runner's invocation for policy — the
// configured RunnerCommand when present (the operator's assertion, no
// probe), else the platform chain's runner speaking its own profile dialect.
func (p *LocalSandboxProvider) Confine(ctx context.Context, argv []string, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	if ctx != nil && ctx.Err() != nil {
		return sandbox.ConfinedArgv{}, context.Cause(ctx)
	}
	policy.WorkspaceRoot = sandbox.CanonicalPath(policy.WorkspaceRoot)
	if p.runnerCommand != nil {
		profile, err := BwrapProfileArgs(policy)
		if err != nil {
			return sandbox.ConfinedArgv{}, err
		}
		return sandbox.ConfinedArgv{
			Argv:               concat(p.runnerCommand, profile, []string{"--"}, argv),
			Enforcement:        "full",
			DenialSignatures:   clone(denialSignatures["runnerCommand"]),
			RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: clone(p.configuredRunnerFailureSignatures)}},
		}, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	selected, err := p.selectRunner(policy.Mode)
	if err != nil {
		return sandbox.ConfinedArgv{}, err
	}
	runnerArgv, err := p.runnerArgv(selected.runner, policy)
	if err != nil {
		return sandbox.ConfinedArgv{}, err
	}
	return sandbox.ConfinedArgv{
		Argv:               concat(runnerArgv, []string{"--"}, argv),
		Enforcement:        selected.enforcement,
		DenialSignatures:   clone(denialSignatures[selected.runner]),
		RunnerFailureRules: cloneRules(runnerFailureRules[selected.runner]),
	}, nil
}

func concat(parts ...[]string) []string {
	out := []string{}
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func clone(values []string) []string { return append([]string{}, values...) }

func cloneRules(rules []sandbox.RunnerFailureRule) []sandbox.RunnerFailureRule {
	out := make([]sandbox.RunnerFailureRule, len(rules))
	for i, rule := range rules {
		out[i] = sandbox.RunnerFailureRule{FatalSignatures: clone(rule.FatalSignatures)}
		if rule.AllowedExitCodes != nil {
			out[i].AllowedExitCodes = append([]int{}, rule.AllowedExitCodes...)
		}
		if rule.InformationalLines != nil {
			out[i].InformationalLines = clone(rule.InformationalLines)
		}
	}
	return out
}

// unreachable is DSH assertNever's message, returned as an error.
func unreachable(value string) error {
	encoded, _ := json.Marshal(value)
	return fmt.Errorf("unreachable variant: %s", encoded)
}

// runnerArgv is the selected rung's runner invocation (program + profile).
func (p *LocalSandboxProvider) runnerArgv(runner Runner, policy sandbox.SandboxPolicy) ([]string, error) {
	switch runner {
	case RunnerBwrap:
		profile, err := BwrapProfileArgs(policy)
		if err != nil {
			return nil, err
		}
		return concat([]string{"bwrap"}, profile), nil
	case RunnerLandlock:
		profile, err := LandlockProfileArgs(policy)
		if err != nil {
			return nil, err
		}
		return concat(p.landlockLauncher(), profile), nil
	case RunnerSeatbelt:
		profile, err := SeatbeltProfileArgs(policy)
		if err != nil {
			return nil, err
		}
		return concat([]string{p.seatbeltExec()}, profile), nil
	case RunnerWindowsAcl:
		return p.windowsAclRunnerArgv(policy)
	}
	return nil, unreachable(runner)
}

// windowsAclRunnerArgv is the windows-acl runner argv for one policy. With a
// calling session under workspace-write, the grants are materialized once
// per provider lifetime; agentless workspace-write calls pass the ambient
// temp ROOT and no SID flags. Additional directory grants apply only to
// harness filesystem operations on Windows.
func (p *LocalSandboxProvider) windowsAclRunnerArgv(policy sandbox.SandboxPolicy) ([]string, error) {
	if policy.SessionID == "" || policy.Mode == sandbox.ModeReadOnly {
		return concat(p.windowsAclRunnerInvocation(), []string{
			"--workspace", policy.WorkspaceRoot,
			"--temp", sandbox.NodeTmpdir(),
			"--mode", policy.Mode,
		}), nil
	}
	temp, err := p.materializeAclGrant(policy.SessionID, policy.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	return concat(p.windowsAclRunnerInvocation(), []string{
		"--workspace", policy.WorkspaceRoot,
		"--temp", temp.dir,
		"--mode", policy.Mode,
		"--write-sid", sandboxwindowsacl.WorkspaceWriteSid(policy.WorkspaceRoot),
		"--temp-write-sid", temp.writeSid,
	}), nil
}

// materializeAclGrant materializes one workspace-write policy's ACEs once
// per provider lifetime (fail-closed, rolled back on failure).
func (p *LocalSandboxProvider) materializeAclGrant(sessionID, workspaceRoot string) (*aclTempCapability, error) {
	tmp := sandbox.NodeTmpdir()
	inside, err := sandboxwindowsacl.IsTempRootInsideWorkspace(workspaceRoot, tmp)
	if err != nil {
		return nil, aclPreparationFailure("workspace and temp directory resolution", err, nil)
	}
	if inside {
		return nil, sandbox.NewSandboxPreparationError(
			"sandbox-local: windows-acl temp root must be outside the workspace: workspace="+workspaceRoot+"; temp="+tmp+". "+
				"A private temp directory there would inherit the workspace grant, so the command did not run. "+
				"Set TEMP and TMP to a directory outside the workspace, or open a workspace that does not contain the temp directory.",
			"SANDBOX_INVALID_TEMP_ROOT", nil)
	}
	writeSid := sandboxwindowsacl.WorkspaceWriteSid(workspaceRoot)
	if _, ok := p.workspaceGrants[workspaceRoot]; !ok {
		grant, err := sandboxwindowsacl.NewAclWriteGrant(writeSid)
		if err != nil {
			return nil, aclPreparationFailure("workspace grant", err, nil)
		}
		if err := grant.Add(workspaceRoot, true); err != nil {
			if cleanupErr := grant.Dispose(); cleanupErr != nil {
				return nil, aclPreparationFailure("workspace grant", err, []error{cleanupErr})
			}
			return nil, aclPreparationFailure("workspace grant", err, nil)
		}
		p.workspaceGrants[workspaceRoot] = grant
		p.workspaceOrder = append(p.workspaceOrder, workspaceRoot)
	}
	keyBytes, _ := json.Marshal([]string{sessionID, workspaceRoot})
	key := string(keyBytes)
	if existing, ok := p.tempCapabilities[key]; ok {
		return existing, nil
	}
	tempDir, err := os.MkdirTemp(tmp, "dsh-")
	if err != nil {
		return nil, aclPreparationFailure("private temp directory creation", err, nil)
	}
	tempSid := sandboxwindowsacl.TempWriteSid(tempDir)
	grant, err := sandboxwindowsacl.NewAclWriteGrant(tempSid)
	if err == nil {
		err = grant.Add(tempDir, false)
	}
	if err != nil {
		cleanupFailures := []error{}
		if grant != nil {
			if cleanupErr := grant.Dispose(); cleanupErr != nil {
				cleanupFailures = append(cleanupFailures, cleanupErr)
			}
		}
		if cleanupErr := p.removeTempDir(tempDir); cleanupErr != nil {
			cleanupFailures = append(cleanupFailures, cleanupErr)
		}
		return nil, aclPreparationFailure("temp grant materialization", err, cleanupFailures)
	}
	capability := &aclTempCapability{dir: tempDir, writeSid: tempSid, grant: grant}
	p.tempCapabilities[key] = capability
	p.tempOrder = append(p.tempOrder, key)
	return capability, nil
}

// revokeAclGrants disposes every write grant (provider dispose). Cleanup
// failures are reported, not thrown.
func (p *LocalSandboxProvider) revokeAclGrants() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.workspaceGrants) == 0 && len(p.tempCapabilities) == 0 {
		return
	}
	failures := []error{}
	grants := []*sandboxwindowsacl.AclWriteGrant{}
	for _, root := range p.workspaceOrder {
		grants = append(grants, p.workspaceGrants[root])
	}
	for _, key := range p.tempOrder {
		grants = append(grants, p.tempCapabilities[key].grant)
	}
	for _, grant := range grants {
		if err := grant.Dispose(); err != nil {
			failures = append(failures, err)
		}
	}
	for _, key := range p.tempOrder {
		if err := p.removeTempDir(p.tempCapabilities[key].dir); err != nil {
			failures = append(failures, err)
		}
	}
	p.workspaceGrants = map[string]*sandboxwindowsacl.AclWriteGrant{}
	p.tempCapabilities = map[string]*aclTempCapability{}
	p.workspaceOrder, p.tempOrder = nil, nil
	if len(failures) > 0 {
		logger := p.ctx.Logger()
		logger.Warn(fmt.Sprintf("sandbox-local: windows-acl grant cleanup completed with %d failure(s)", len(failures)), nil)
		for _, err := range failures {
			logger.Warn(err.Error(), nil)
		}
	}
}

// removeTempDir removes one provider-owned private temp directory.
func (p *LocalSandboxProvider) removeTempDir(dir string) error {
	if p.Internals.RmTempDir != nil {
		return p.Internals.RmTempDir(dir)
	}
	return os.RemoveAll(dir)
}

// selectRunner resolves which runner confines commands, once, for the
// provider's lifetime. Caller holds p.mu.
func (p *LocalSandboxProvider) selectRunner(mode string) (selectedRunner, error) {
	if p.selected == nil && !p.unavailable {
		verdict, ok, err := p.chainVerdict()
		if err != nil {
			return selectedRunner{}, err
		}
		if ok {
			p.selected = &verdict
		} else {
			p.unavailable = true
		}
	}
	if p.unavailable {
		return selectedRunner{}, sandbox.NewSandboxUnavailableError(mode, "")
	}
	return *p.selected, nil
}

// chainVerdict walks this platform's chain: sole candidate unprobed, several
// probed in order, none usable → unavailable.
func (p *LocalSandboxProvider) chainVerdict() (selectedRunner, bool, error) {
	chain := p.Internals.Chain
	if chain == nil {
		platform := p.Internals.Platform
		if platform == "" {
			platform = nodePlatform()
		}
		chain = platformChains[platform]
	}
	if len(chain) == 0 {
		return selectedRunner{}, false, nil
	}
	if len(chain) == 1 {
		enforcement, ok := staticEnforcement[chain[0]]
		if !ok {
			return selectedRunner{}, false, unreachable(chain[0])
		}
		return selectedRunner{runner: chain[0], enforcement: enforcement}, true, nil
	}
	for _, runner := range chain {
		enforcement, err := p.probeRunner(runner)
		if err != nil {
			return selectedRunner{}, false, err
		}
		if enforcement != "unusable" {
			return selectedRunner{runner: runner, enforcement: enforcement}, true, nil
		}
	}
	return selectedRunner{}, false, nil
}

// probeRunner is one rung's functional probe.
func (p *LocalSandboxProvider) probeRunner(runner Runner) (string, error) {
	switch runner {
	case RunnerBwrap:
		probe := p.Internals.ProbeBwrap
		if probe == nil {
			probe = func() bool { return defaultProbeBwrap(p.probeTimeoutMs) }
		}
		if probe() {
			return "full", nil
		}
		return "unusable", nil
	case RunnerLandlock:
		probe := p.Internals.ProbeLandlock
		if probe == nil {
			probe = func(launcher []string) string { return Probe(launcher, p.probeTimeoutMs) }
		}
		return probe(p.landlockLauncher()), nil
	case RunnerSeatbelt:
		probe := p.Internals.ProbeSeatbelt
		if probe == nil {
			probe = func(exec string) bool { return defaultProbeSeatbelt(exec, p.probeTimeoutMs) }
		}
		if probe(p.seatbeltExec()) {
			return "full", nil
		}
		return "unusable", nil
	case RunnerWindowsAcl:
		probe := p.Internals.ProbeWindowsAcl
		if probe == nil {
			probe = func() bool { return defaultProbeWindowsAcl(p.windowsAclRunnerInvocation(), p.probeTimeoutMs) }
		}
		if probe() {
			return "partial", nil
		}
		return "unusable", nil
	}
	return "", unreachable(runner)
}

// defaultProbeBwrap probes whether `bwrap` can create the read-only profile.
func defaultProbeBwrap(timeoutMs float64) bool {
	profile, _ := BwrapProfileArgs(sandbox.SandboxPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: "/"})
	ok, _ := spawnSync(concat([]string{"bwrap"}, profile, []string{"--", "true"}), timeoutMs, false)
	return ok
}

// defaultProbeSeatbelt applies the real read-only profile through
// `sandbox-exec -p` and runs `true` under it.
func defaultProbeSeatbelt(seatbeltExec string, timeoutMs float64) bool {
	profile, _ := SeatbeltProfileArgs(sandbox.SandboxPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: "/"})
	ok, _ := spawnSync(concat([]string{seatbeltExec}, profile, []string{"--", "true"}), timeoutMs, false)
	return ok
}

// defaultProbeWindowsAcl runs the runner in read-only mode around
// `cmd /c exit 0`.
func defaultProbeWindowsAcl(runnerInvocation []string, timeoutMs float64) bool {
	if len(runnerInvocation) == 0 {
		return false
	}
	tmp := sandbox.NodeTmpdir()
	ok, _ := spawnSync(concat(runnerInvocation, []string{
		"--workspace", tmp, "--temp", tmp, "--mode", "read-only",
		"--", "cmd", "/c", "exit", "0",
	}), timeoutMs, false)
	return ok
}

func (p *LocalSandboxProvider) landlockLauncher() []string {
	if p.Internals.LandlockLauncher != nil {
		return p.Internals.LandlockLauncher
	}
	return LauncherPath()
}

func (p *LocalSandboxProvider) seatbeltExec() string {
	if p.Internals.SeatbeltExec != "" {
		return p.Internals.SeatbeltExec
	}
	return "sandbox-exec"
}

func (p *LocalSandboxProvider) windowsAclRunnerInvocation() []string {
	if p.Internals.WindowsAclRunnerArgs != nil {
		return p.Internals.WindowsAclRunnerArgs
	}
	return WindowsAclRunnerInvocation()
}

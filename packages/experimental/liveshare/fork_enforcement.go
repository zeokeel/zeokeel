// Port of DSH packages/experimental/liveshare/src/host/fork-enforcement.ts.
//
// The host's real enforcement wiring for one forked child. Three parts must
// land before a child counts as enforced: a producer on the child's own scoped
// runtime that resolves each execution's paths through the host's filesystem
// and records the verdict for that exact execution, the monotonic guard that
// refuses whatever the verdict did not confirm, and the fork-scoped replacements
// that check a resolved target against the granted root and delegate with that
// target's canonical path.
//
// The child's authorized root is the workspace its own session was granted,
// never the owner's deployment default. Containment is checked on the resolved
// path before the deployment's tool or the backend opens it again by path.

package liveshare

import (
	"context"
	"encoding/json"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	sessionstore "github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// The read, write, and edit tool names whose fork-scoped replacements this host
// installs.
const (
	forkReadTool  = "read"
	forkWriteTool = "write"
	forkEditTool  = "edit"
)

// The reasons a source Session carries no usable confined layer.
const (
	sourceAccessRefusalToolUnavailable   = "tool-unavailable"
	sourceAccessRefusalRegisterRefused   = "register-refused"
	sourceAccessRefusalNoLiveSession     = "no-live-session"
	sourceAccessRefusalNoLiveContext     = "no-live-context"
	sourceAccessRefusalNoSessionScope    = "no-session-scope"
	sourceAccessRefusalNoFilesystem      = "no-filesystem"
	sourceAccessRefusalNoToolRegistry    = "no-tool-registry"
	sourceAccessRefusalNoSandboxPolicy   = "no-sandbox-policy"
	sourceAccessRefusalNoWorkspaceRoot   = "no-workspace-root"
	sourceAccessRefusalNoSessionCwd      = "no-session-cwd"
	sourceAccessRefusalWorkspaceResolved = "workspace-unresolved"
	sourceAccessRefusalShareGone         = "share-gone"
	sourceAccessRefusalShareReassigned   = "share-reassigned"
	sourceAccessRefusalShareModeChanged  = "share-mode-changed"
	sourceAccessRefusalShareInactive     = "share-inactive"
)

// ForkToolRegistrationFailure is a confined tool whose registration a scope
// refused.
type ForkToolRegistrationFailure struct {
	Tool  string
	Error error
}

// SourceSessionAccessInstallation is what installing the source-session access
// layer achieved.
type SourceSessionAccessInstallation struct {
	// Dispose releases the guard and every replacement this installation
	// registered.
	Dispose func()
	// ReadConfined reports whether the read replacement anchors the layer.
	ReadConfined bool
	// WriteConfined reports whether this installation can enforce a bounded
	// write.
	WriteConfined bool
	// Refusal is why the layer is unusable, set only when ReadConfined is false.
	Refusal string
	// RegistrationFailure is the confined replacement a scope refused.
	RegistrationFailure *ForkToolRegistrationFailure
}

// SourceWriteGate is the bounded-write half of one installation.
type SourceWriteGate struct {
	// MayWrite reports whether the Session's current shares still allow
	// writing it.
	MayWrite func() bool
}

// SourceSessionAccess is one Session's access layer and everything the wrapper
// needs to judge one execution.
type SourceSessionAccess struct {
	SessionID string
	// Context is that Session's own scope.
	Context cordis.Context
	// GrantedRoot is the workspace its tool executions may read and write
	// inside.
	GrantedRoot fs.FsTarget
	// Cwd is the directory relative paths resolve against.
	Cwd string
	// ResolvePolicy resolves this Session's current sandbox policy.
	ResolvePolicy func() (sandbox.SandboxExecutionPolicy, error)
	Fs            ForkEnforcementFs
	Tools         *tools.ToolsService
	Describe      func(execution ForkToolExecution) SharedToolPaths
	// Write is present when this installation registers the bounded write.
	Write *SourceWriteGate
	// RefreshAuthorization refreshes the Session's Relay grants before an
	// operation that consumes its filesystem capability.
	RefreshAuthorization func(ctx context.Context) error
	// ConfinedExecution reports whether one execution belongs to a turn whose
	// entering input named a share viewer.
	ConfinedExecution func(execution ForkToolExecution) bool
}

// ForkEnforcementFs is path resolution and text writes as the filesystem
// capability exposes them; fs.FileSystem satisfies it.
type ForkEnforcementFs interface {
	Resolve(ctx context.Context, path string, opts fs.ResolveOptions) (fs.FsTarget, error)
	Contains(parent, child fs.FsTarget) bool
	ProcessPath(target fs.FsTarget) string
	WriteText(ctx context.Context, target fs.FsTarget, content string, expected *fs.FsWriteIntent,
		policy *sandbox.SandboxExecutionPolicy) (fs.FsWriteOutcome, error)
	EditText(ctx context.Context, target fs.FsTarget, edit fs.FsEditRequest, expected *fs.FsVersion,
		policy *sandbox.SandboxExecutionPolicy) (fs.FsEditOutcome, error)
}

// InstallSourceSessionAccess confines every viewer-started turn of one shared
// Session to its granted workspace.
func InstallSourceSessionAccess(target SourceSessionAccess) *SourceSessionAccessInstallation {
	confined := target.ConfinedExecution
	if confined == nil {
		confined = func(ForkToolExecution) bool { return true }
	}
	disposers := []func(){}
	// Names this installation registered, which its guard vouches for.
	installed := map[string]bool{}
	// Deployment definitions this installation vouches for without replacing
	// them.
	passthrough := map[string]*tools.ToolDefinition{}
	refusal := ""
	var registrationFailure *ForkToolRegistrationFailure

	deploymentOf := func(name string) *tools.ToolDefinition {
		return deploymentTool(target.Tools, target.Context, name)
	}
	// Without the deployment's read the layer has no anchor.
	if deploymentOf(forkReadTool) == nil {
		refusal = sourceAccessRefusalToolUnavailable
	}

	// register installs one confined replacement and records the name this
	// installation now vouches for.
	register := func(name string, deployment *tools.ToolDefinition, execute func(args json.RawMessage, exec *tools.ToolExecution) (any, error)) bool {
		replacement := *deployment
		replacement.Execute = execute
		disposer, err := target.Tools.Register(target.Context, &replacement)
		if err != nil {
			if registrationFailure == nil {
				registrationFailure = &ForkToolRegistrationFailure{Tool: name, Error: err}
			}
			if name == forkReadTool {
				refusal = sourceAccessRefusalRegisterRefused
			}
			return false
		}
		disposers = append(disposers, func() { disposer.Dispose() })
		installed[name] = true
		return true
	}

	resolveGranted := func(ctx context.Context, path, operation string) (string, error) {
		candidate, err := target.Fs.Resolve(ctx, path, fs.ResolveOptions{Cwd: target.Cwd})
		if err != nil {
			return "", err
		}
		if err := assertGranted(target.Fs, target.GrantedRoot, candidate, operation); err != nil {
			return "", err
		}
		return target.Fs.ProcessPath(candidate), nil
	}

	installShared := func(profile SharedToolProfile) {
		deployment := deploymentOf(profile.Name)
		// Nothing to replace: the guard below permits only registered names, so
		// the tool stays refused.
		if deployment == nil {
			return
		}
		if profile.NoFileEffect {
			passthrough[profile.Name] = deployment
			return
		}
		register(profile.Name, deployment, func(raw json.RawMessage, exec *tools.ToolExecution) (any, error) {
			// An owner-started turn keeps the deployment's own tool.
			if !confined(executionOf(raw, exec)) {
				return deployment.Execute(raw, exec)
			}
			if target.RefreshAuthorization != nil {
				if err := target.RefreshAuthorization(exec.Signal); err != nil {
					return nil, err
				}
			}
			input, ok := decodeArguments(raw)
			if !ok {
				return nil, tools.NewToolArgsError([]string{"a shared session may only use " + profile.Name + " with the paths it declares"})
			}
			call, ok := profile.Call(input)
			if !ok {
				return nil, tools.NewToolArgsError([]string{"a shared session may only use " + profile.Name + " with the paths it declares"})
			}
			// A pathless search reads the workspace default, so its replacement
			// supplies the working directory as the root it checks.
			named := call.Paths
			if len(named) == 0 && profile.DefaultsToWorkspace {
				named = []string{target.Cwd}
			}
			canonical := make([]string, 0, len(named))
			for _, path := range named {
				resolved, err := resolveGranted(exec.Signal, path, "read")
				if err != nil {
					return nil, err
				}
				canonical = append(canonical, resolved)
			}
			rewritten, err := encodeArguments(call.Rewrite(canonical))
			if err != nil {
				return nil, err
			}
			return deployment.Execute(rewritten, exec)
		})
	}

	for _, profile := range SharedToolProfiles {
		if profile.Tier == SharedToolTierView {
			installShared(profile)
		}
	}

	if target.Write != nil {
		gate := target.Write
		deploymentWrite := deploymentOf(forkWriteTool)
		if deploymentWrite != nil {
			register(forkWriteTool, deploymentWrite, func(raw json.RawMessage, exec *tools.ToolExecution) (any, error) {
				if !confined(executionOf(raw, exec)) {
					return deploymentWrite.Execute(raw, exec)
				}
				if target.RefreshAuthorization != nil {
					if err := target.RefreshAuthorization(exec.Signal); err != nil {
						return nil, err
					}
				}
				// The Session's current shares decide, not the tier the layer
				// was installed for.
				if !gate.MayWrite() {
					return nil, NewLiveshareForkDeniedError("this share does not allow writing this Session",
						ForkDeniedToolNotPermitted)
				}
				input, ok := decodeArguments(raw)
				if !ok {
					return nil, tools.NewToolArgsError([]string{"a shared session may only write a named file with text content"})
				}
				requested, _ := input["file_path"].(string)
				content, hasContent := input["content"].(string)
				if requested == "" || !hasContent {
					return nil, tools.NewToolArgsError([]string{"a shared session may only write a named file with text content"})
				}
				candidate, err := target.Fs.Resolve(exec.Signal, requested, fs.ResolveOptions{Cwd: target.Cwd})
				if err != nil {
					return nil, err
				}
				if err := assertGranted(target.Fs, target.GrantedRoot, candidate, "write"); err != nil {
					return nil, err
				}
				// The intent comes from the same waterfall the shipped write
				// uses, so a deployment's observation policy keeps deciding.
				intent, err := fs.WriteIntent(exec.Signal, target.Context, candidate, exec)
				if err != nil {
					return nil, err
				}
				if target.RefreshAuthorization != nil {
					if err := target.RefreshAuthorization(exec.Signal); err != nil {
						return nil, err
					}
				}
				policy, err := resolvePolicyValue(target.ResolvePolicy)
				if err != nil {
					return nil, err
				}
				// The shares can narrow while the intent awaited.
				if !gate.MayWrite() {
					return nil, NewLiveshareForkDeniedError("this share does not allow writing this Session",
						ForkDeniedToolNotPermitted)
				}
				outcome, err := target.Fs.WriteText(exec.Signal, candidate, content, intent, policy)
				if err != nil {
					return nil, err
				}
				target.Context.Emit(fs.EventObserved, candidate, fs.FsObservation{Kind: "present", Version: outcome.Version}, exec)
				return map[string]any{"path": target.Fs.ProcessPath(candidate), "operation": outcome.Operation,
					"before": outcome.Before, "after": outcome.After}, nil
			})
		}
		deploymentEdit := deploymentOf(forkEditTool)
		if deploymentEdit != nil {
			register(forkEditTool, deploymentEdit, func(raw json.RawMessage, exec *tools.ToolExecution) (any, error) {
				if !confined(executionOf(raw, exec)) {
					return deploymentEdit.Execute(raw, exec)
				}
				if target.RefreshAuthorization != nil {
					if err := target.RefreshAuthorization(exec.Signal); err != nil {
						return nil, err
					}
				}
				if !gate.MayWrite() {
					return nil, NewLiveshareForkDeniedError("this share does not allow writing this Session",
						ForkDeniedToolNotPermitted)
				}
				var editInput any
				if decoded, ok := decodeArguments(raw); ok {
					editInput = decoded
				}
				edit, ok := SharedEditArgumentsOf(editInput)
				if !ok {
					return nil, tools.NewToolArgsError([]string{"a shared session may only edit a named file by replacing non-empty text"})
				}
				candidate, err := target.Fs.Resolve(exec.Signal, edit.FilePath, fs.ResolveOptions{Cwd: target.Cwd})
				if err != nil {
					return nil, err
				}
				if err := assertGranted(target.Fs, target.GrantedRoot, candidate, "write"); err != nil {
					return nil, err
				}
				intent, err := fs.EditIntent(exec.Signal, target.Context, candidate, exec)
				if err != nil {
					return nil, err
				}
				if target.RefreshAuthorization != nil {
					if err := target.RefreshAuthorization(exec.Signal); err != nil {
						return nil, err
					}
				}
				policy, err := resolvePolicyValue(target.ResolvePolicy)
				if err != nil {
					return nil, err
				}
				if !gate.MayWrite() {
					return nil, NewLiveshareForkDeniedError("this share does not allow writing this Session",
						ForkDeniedToolNotPermitted)
				}
				outcome, err := target.Fs.EditText(exec.Signal, candidate,
					fs.FsEditRequest{OldString: edit.OldString, NewString: edit.NewString, ReplaceAll: edit.ReplaceAll},
					intent, policy)
				if err != nil {
					return nil, err
				}
				target.Context.Emit(fs.EventObserved, candidate, fs.FsObservation{Kind: "present", Version: outcome.Version}, exec)
				return map[string]any{"path": target.Fs.ProcessPath(candidate), "before": outcome.Before,
					"after": outcome.After}, nil
			})
		}
	}

	// This layer speaks for viewer-started turns only: the owner's own turns
	// keep every deployment tool.
	guard := func(execution *tools.ToolExecution) *tools.ToolGuardDenial {
		forkExecution := ForkToolExecution{Name: execution.Name, Arguments: rawArguments(execution.Arguments),
			Agent: execution.Agent, Token: execution.Token}
		if !confined(forkExecution) {
			return nil
		}
		// The PTC transport is not a registered tool.
		if execution.Name == RunCodeName {
			return nil
		}
		if installed[execution.Name] {
			return nil
		}
		// A no-effect tool keeps the deployment's own definition, which this
		// installation vouches for by identity.
		deployment := passthrough[execution.Name]
		if deployment != nil && deploymentOf(execution.Name) == deployment {
			return nil
		}
		denial := ForkToolDenialOf("a shared session may not use "+execution.Name, ForkDeniedToolNotPermitted)
		return &tools.ToolGuardDenial{Reason: denial.Reason, Info: &tools.ToolErrorInfo{Name: denial.Info.Name,
			Code: denial.Info.Code}}
	}
	if disposer, err := target.Tools.Guard(target.Context, guard); err == nil {
		disposers = append(disposers, func() { disposer.Dispose() })
	}
	installation := &SourceSessionAccessInstallation{ReadConfined: installed[forkReadTool],
		WriteConfined: installed[forkWriteTool], Refusal: refusal, RegistrationFailure: registrationFailure}
	if !installation.ReadConfined && refusal != "" {
		installation.Refusal = refusal
	}
	installation.Dispose = func() {
		for index := len(disposers) - 1; index >= 0; index-- {
			disposers[index]()
		}
	}
	return installation
}

// ForkEnforcementTarget is everything one child's limit is installed from.
type ForkEnforcementTarget struct {
	ChildSessionID string
	// ChildContext is the child's own scoped context.
	ChildContext cordis.Context
	// GrantedRoot is the canonical root of the workspace this child was granted.
	GrantedRoot   fs.FsTarget
	Cwd           string
	ResolvePolicy func() (sandbox.SandboxExecutionPolicy, error)
	Fs            ForkEnforcementFs
	Tools         *tools.ToolsService
	Forks         ForkRegistryService
	Describe      func(execution ForkToolExecution) SharedToolPaths
	// Write asks for a scope that may also write, through a write tool this
	// host installs itself.
	Write bool
	// Authorized re-checks the share's current grant before each execution.
	Authorized func(tool string) bool
	// RefreshAuthorized refreshes the child's current Relay grant before
	// consuming its filesystem capability.
	RefreshAuthorized func(ctx context.Context) error
}

// ForkEnforcementHost is the host services one host-side installation reads.
type ForkEnforcementHost struct {
	Forks    ForkRegistryService
	Describe func(execution ForkToolExecution) SharedToolPaths
	// Write puts this host's bounded write in the child's scope.
	Write bool
	// Authorized re-checks the share's current grant before each execution.
	Authorized func(tool string) bool
	// RefreshAuthorized refreshes the child's current Relay grant.
	RefreshAuthorized func(ctx context.Context) error
}

// ForkEnforcementFailure is what one installation could not do.
type ForkEnforcementFailure struct {
	Registration *ForkToolRegistrationFailure
}

// PreflightForkChild proves one recorded child's limit can be installed before
// its agent is published.
func PreflightForkChild(ctx cordis.Context, childSessionID string) error {
	query, ok := cordis.Get(ctx, sessionquery.Key)
	fsService, hasFs := cordis.Get(ctx, fs.Key)
	if !ok || query == nil || !hasFs || fsService == nil {
		return nil
	}
	observed, err := query.ObserveSession(sessionstore.SessionID(childSessionID), sessionquery.SessionObservationOptions{})
	if err != nil {
		return errors.New("fork " + childSessionID + " preflight failed: " + err.Error())
	}
	cwd := observed.Header.Cwd
	if cwd == "" {
		return errors.New("fork " + childSessionID + " has no workspace to confine")
	}
	if _, err := fsService.Resolve(context.Background(), cwd, fs.ResolveOptions{}); err != nil {
		return errors.New("fork " + childSessionID + " cannot be confined: its workspace does not resolve")
	}
	return nil
}

// InstallHostForkEnforcement installs one child's limit against the host's own
// services.
func InstallHostForkEnforcement(ctx cordis.Context, childSessionID string, host ForkEnforcementHost,
	failure *ForkEnforcementFailure) (func(), error) {
	agents, ok := cordis.Get(ctx, agent.Key)
	if !ok || agents == nil {
		return nil, nil
	}
	live, ok := agents.Get(sessionstore.SessionID(childSessionID))
	if !ok || live == nil {
		return nil, nil
	}
	return InstallForkEnforcementForAgent(ctx, childSessionID, live.Ctx(), live.Session(), host, failure)
}

// InstallForkEnforcementForAgent installs one child's limit from the scope the
// factory hands its setup.
func InstallForkEnforcementForAgent(ctx cordis.Context, childSessionID string, childContext cordis.Context,
	session *sessionstore.Session, host ForkEnforcementHost, failure *ForkEnforcementFailure) (func(), error) {
	fsService, hasFs := cordis.Get(ctx, fs.Key)
	sandboxPolicyService, hasPolicy := cordis.Get(ctx, sandboxpolicy.Key)
	toolsService, hasTools := cordis.Get(ctx, tools.Key)
	if !hasFs || !hasPolicy || !hasTools || fsService == nil || sandboxPolicyService == nil || toolsService == nil {
		return nil, nil
	}
	if scope.ScopeOf(childContext) == nil {
		return nil, nil
	}
	cwd := session.Header().Cwd
	// Without the child's own working directory a relative path could not be
	// resolved against the granted root.
	if cwd == "" {
		return nil, nil
	}
	policy, err := sandboxPolicyService.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: session})
	if err != nil {
		return nil, nil
	}
	grantedRoot, err := fsService.Resolve(context.Background(), policy.WorkspaceRoot, fs.ResolveOptions{})
	if err != nil {
		return nil, nil
	}
	target := ForkEnforcementTarget{ChildSessionID: childSessionID, ChildContext: childContext, GrantedRoot: grantedRoot,
		Cwd: cwd, Fs: fsService, Tools: toolsService, Forks: host.Forks, Describe: host.Describe, Write: host.Write,
		Authorized: host.Authorized, RefreshAuthorized: host.RefreshAuthorized,
		ResolvePolicy: func() (sandbox.SandboxExecutionPolicy, error) {
			return sandboxPolicyService.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: session})
		}}
	if failure == nil {
		failure = &ForkEnforcementFailure{}
	}
	return InstallForkEnforcement(target, failure), nil
}

// InstallForkEnforcement installs one child's limit and registers the parts
// that make it real.
func InstallForkEnforcement(target ForkEnforcementTarget, failure *ForkEnforcementFailure) func() {
	if failure == nil {
		failure = &ForkEnforcementFailure{}
	}
	requireAuthorized := func(tool string) error {
		if !target.Forks.EnforcementInstalled(target.ChildSessionID) ||
			(target.Authorized != nil && !target.Authorized(tool)) {
			return NewLiveshareForkDeniedError("this fork no longer holds permission for this tool",
				ForkDeniedToolNotPermitted)
		}
		return nil
	}
	vouchedNames := map[string]bool{}
	passthrough := map[string]*tools.ToolDefinition{}
	installedDisposers := []func(){}
	deploymentOf := func(name string) *tools.ToolDefinition {
		return deploymentTool(target.Tools, target.ChildContext, name)
	}
	register := func(name string, deployment *tools.ToolDefinition, execute func(json.RawMessage, *tools.ToolExecution) (any, error)) func() {
		replacement := *deployment
		replacement.Execute = execute
		disposer, err := target.Tools.Register(target.ChildContext, &replacement)
		if err != nil {
			if failure.Registration == nil {
				failure.Registration = &ForkToolRegistrationFailure{Tool: name, Error: err}
			}
			return nil
		}
		vouchedNames[name] = true
		release := func() {
			delete(vouchedNames, name)
			disposer.Dispose()
		}
		installedDisposers = append(installedDisposers, release)
		return release
	}
	confineShared := func(profile SharedToolProfile) func() {
		deployment := deploymentOf(profile.Name)
		if deployment == nil {
			return nil
		}
		if profile.NoFileEffect {
			passthrough[profile.Name] = deployment
			return nil
		}
		return register(profile.Name, deployment, func(raw json.RawMessage, exec *tools.ToolExecution) (any, error) {
			if target.RefreshAuthorized != nil {
				if err := target.RefreshAuthorized(exec.Signal); err != nil {
					return nil, err
				}
			}
			if err := requireAuthorized(profile.Name); err != nil {
				return nil, err
			}
			input, ok := decodeArguments(raw)
			if !ok {
				return nil, tools.NewToolArgsError([]string{"a fork may only use " + profile.Name + " with the paths it declares"})
			}
			call, ok := profile.Call(input)
			if !ok {
				return nil, tools.NewToolArgsError([]string{"a fork may only use " + profile.Name + " with the paths it declares"})
			}
			named := call.Paths
			if len(named) == 0 && profile.DefaultsToWorkspace {
				named = []string{target.Cwd}
			}
			canonical := make([]string, 0, len(named))
			for _, path := range named {
				candidate, err := target.Fs.Resolve(exec.Signal, path, fs.ResolveOptions{Cwd: target.Cwd})
				if err != nil {
					return nil, err
				}
				if !target.Fs.Contains(target.GrantedRoot, candidate) {
					return nil, fs.NewFsError("a fork may only read inside the workspace it was granted", "FS_SANDBOX_DENIED", nil)
				}
				canonical = append(canonical, target.Fs.ProcessPath(candidate))
			}
			if err := requireAuthorized(profile.Name); err != nil {
				return nil, err
			}
			rewritten, err := encodeArguments(call.Rewrite(canonical))
			if err != nil {
				return nil, err
			}
			return deployment.Execute(rewritten, exec)
		})
	}
	readReplacement := func() {}
	for _, profile := range SharedToolProfiles {
		if profile.Tier != SharedToolTierView {
			continue
		}
		release := confineShared(profile)
		if profile.Name == forkReadTool && release != nil {
			readReplacement = release
		}
	}
	// A deployment that ships the read tool must have its confined replacement
	// in place for this child.
	if deploymentOf(forkReadTool) != nil && !vouchedNames[forkReadTool] {
		for index := len(installedDisposers) - 1; index >= 0; index-- {
			installedDisposers[index]()
		}
		return nil
	}
	_ = readReplacement
	confineWrite := func(deployment *tools.ToolDefinition) func() {
		return register(forkWriteTool, deployment, func(raw json.RawMessage, exec *tools.ToolExecution) (any, error) {
			input, ok := decodeArguments(raw)
			if !ok {
				return nil, tools.NewToolArgsError([]string{"a fork may only write a named file with text content"})
			}
			requested, _ := input["file_path"].(string)
			content, hasContent := input["content"].(string)
			if requested == "" || !hasContent {
				return nil, tools.NewToolArgsError([]string{"a fork may only write a named file with text content"})
			}
			if target.RefreshAuthorized != nil {
				if err := target.RefreshAuthorized(exec.Signal); err != nil {
					return nil, err
				}
			}
			if err := requireAuthorized(forkWriteTool); err != nil {
				return nil, err
			}
			candidate, err := target.Fs.Resolve(exec.Signal, requested, fs.ResolveOptions{Cwd: target.Cwd})
			if err != nil {
				return nil, err
			}
			if !target.Fs.Contains(target.GrantedRoot, candidate) {
				return nil, fs.NewFsError("a fork may only write inside the workspace it was granted", "FS_SANDBOX_DENIED", nil)
			}
			intent, err := fs.WriteIntent(exec.Signal, target.ChildContext, candidate, exec)
			if err != nil {
				return nil, err
			}
			if target.RefreshAuthorized != nil {
				if err := target.RefreshAuthorized(exec.Signal); err != nil {
					return nil, err
				}
			}
			policy, err := resolvePolicyValue(target.ResolvePolicy)
			if err != nil {
				return nil, err
			}
			if err := requireAuthorized(forkWriteTool); err != nil {
				return nil, err
			}
			outcome, err := target.Fs.WriteText(exec.Signal, candidate, content, intent, policy)
			if err != nil {
				return nil, err
			}
			target.ChildContext.Emit(fs.EventObserved, candidate, fs.FsObservation{Kind: "present", Version: outcome.Version}, exec)
			return map[string]any{"path": requested, "operation": outcome.Operation, "before": outcome.Before,
				"after": outcome.After}, nil
		})
	}
	if target.Write {
		deploymentWrite := deploymentOf(forkWriteTool)
		// Without the replacement in place, a write-capable ceiling would
		// expose the deployment's own tool.
		if deploymentWrite == nil || confineWrite(deploymentWrite) == nil {
			for index := len(installedDisposers) - 1; index >= 0; index-- {
				installedDisposers[index]()
			}
			return nil
		}
	}
	confineEdit := func(deployment *tools.ToolDefinition) func() {
		return register(forkEditTool, deployment, func(raw json.RawMessage, exec *tools.ToolExecution) (any, error) {
			var editInput any
			if decoded, ok := decodeArguments(raw); ok {
				editInput = decoded
			}
			edit, ok := SharedEditArgumentsOf(editInput)
			if !ok {
				return nil, tools.NewToolArgsError([]string{"a fork may only edit a named file by replacing non-empty text"})
			}
			if target.RefreshAuthorized != nil {
				if err := target.RefreshAuthorized(exec.Signal); err != nil {
					return nil, err
				}
			}
			if err := requireAuthorized(forkEditTool); err != nil {
				return nil, err
			}
			candidate, err := target.Fs.Resolve(exec.Signal, edit.FilePath, fs.ResolveOptions{Cwd: target.Cwd})
			if err != nil {
				return nil, err
			}
			if !target.Fs.Contains(target.GrantedRoot, candidate) {
				return nil, fs.NewFsError("a fork may only write inside the workspace it was granted", "FS_SANDBOX_DENIED", nil)
			}
			intent, err := fs.EditIntent(exec.Signal, target.ChildContext, candidate, exec)
			if err != nil {
				return nil, err
			}
			if target.RefreshAuthorized != nil {
				if err := target.RefreshAuthorized(exec.Signal); err != nil {
					return nil, err
				}
			}
			policy, err := resolvePolicyValue(target.ResolvePolicy)
			if err != nil {
				return nil, err
			}
			if err := requireAuthorized(forkEditTool); err != nil {
				return nil, err
			}
			outcome, err := target.Fs.EditText(exec.Signal, candidate,
				fs.FsEditRequest{OldString: edit.OldString, NewString: edit.NewString, ReplaceAll: edit.ReplaceAll},
				intent, policy)
			if err != nil {
				return nil, err
			}
			target.ChildContext.Emit(fs.EventObserved, candidate, fs.FsObservation{Kind: "present", Version: outcome.Version}, exec)
			return map[string]any{"path": target.Fs.ProcessPath(candidate), "before": outcome.Before,
				"after": outcome.After}, nil
		})
	}
	if target.Write {
		if deploymentEdit := deploymentOf(forkEditTool); deploymentEdit != nil {
			confineEdit(deploymentEdit)
		}
	}
	describe := func(execution ForkToolExecution) SharedToolPaths {
		return WithDefaultSearchRoot(target.Describe(execution), execution.Name, target.Cwd)
	}
	// Verdicts are keyed by the runtime's per-execution token.
	verdicts := map[tools.ToolExecutionToken][]string{}
	var verdictMu = make(chan struct{}, 1)
	verdictMu <- struct{}{}
	lockVerdicts := func() { <-verdictMu }
	unlockVerdicts := func() { verdictMu <- struct{}{} }
	confirmPaths := func(execution *tools.ToolExecution) []string {
		described := describe(ForkToolExecution{Name: execution.Name, Arguments: rawArguments(execution.Arguments),
			Agent: execution.Agent, Token: execution.Token})
		if !described.Known {
			return nil
		}
		granted := []string{}
		for _, path := range described.Paths {
			candidate, err := target.Fs.Resolve(execution.Signal, path, fs.ResolveOptions{Cwd: target.Cwd})
			if err != nil {
				return nil
			}
			if target.Fs.Contains(target.GrantedRoot, candidate) {
				granted = append(granted, path)
			}
		}
		return granted
	}
	ceiling := ReadOnlyForkCeiling()
	if target.Write {
		ceiling = WriteForkCeiling()
	}
	guard := func(execution *tools.ToolExecution) *tools.ToolGuardDenial {
		childSessionID := ""
		if execution.Agent != nil && string(execution.Agent.ID()) == target.ChildSessionID {
			childSessionID = target.ChildSessionID
		}
		if childSessionID == "" {
			denial := ForkToolDenialOf("a fork may not act without a child session", ForkDeniedChildUnknown)
			return &tools.ToolGuardDenial{Reason: denial.Reason, Info: &tools.ToolErrorInfo{Name: denial.Info.Name,
				Code: denial.Info.Code}}
		}
		if !target.Forks.EnforcementInstalled(childSessionID) {
			denial := ForkToolDenialOf("read-only execution limits are not installed for this fork", ForkDeniedLimitsUninstalled)
			return &tools.ToolGuardDenial{Reason: denial.Reason, Info: &tools.ToolErrorInfo{Name: denial.Info.Name,
				Code: denial.Info.Code}}
		}
		forkExecution := ForkToolExecution{Name: execution.Name, Arguments: rawArguments(execution.Arguments),
			Agent: execution.Agent, Token: execution.Token}
		described := describe(forkExecution)
		decision := DecideForkToolUseOf(target.Forks.EnforcedCeiling(childSessionID), ForkToolGuardRequest{
			ChildSessionID: childSessionID, Tool: execution.Name, Paths: described.Paths, Known: described.Known,
			NoFileEffect: described.NoFileEffect, Token: execution.Token}, PickForkToolGuardPorts{
			ToolIsTrusted: func(_ string, tool string) bool {
				if target.Authorized != nil && !target.Authorized(tool) {
					return false
				}
				if tool == RunCodeName {
					return true
				}
				if vouchedNames[tool] {
					return true
				}
				deployment := passthrough[tool]
				return deployment != nil && deploymentOf(tool) == deployment
			},
			AuthorizeReadPath: func(_ string, path string, token tools.ToolExecutionToken) bool {
				if token == nil {
					return false
				}
				lockVerdicts()
				granted, ok := verdicts[token]
				unlockVerdicts()
				if !ok {
					return false
				}
				for _, candidate := range granted {
					if candidate == path {
						return true
					}
				}
				return false
			},
		})
		if decision.OK {
			return nil
		}
		denial := ForkToolDenialOf(decision.Message, refusalCodeOf(decision.Code))
		if decision.Code == ForkToolRefusalPathOutside {
			denial = OutsideWorkspaceDenial(decision.Message)
		}
		return &tools.ToolGuardDenial{Reason: denial.Reason, Info: &tools.ToolErrorInfo{Name: denial.Info.Name,
			Code: denial.Info.Code}}
	}
	guardDisposer, err := target.Tools.Guard(target.ChildContext, guard)
	if err != nil {
		for index := len(installedDisposers) - 1; index >= 0; index-- {
			installedDisposers[index]()
		}
		return nil
	}
	// The producer settles before the pipeline continues, so the guard sees this
	// execution's verdict.
	verdictDisposer, err := tools.OnPreExecute(target.ChildContext, func(c context.Context, exec *tools.ToolExecution,
		next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		described := describe(ForkToolExecution{Name: exec.Name, Arguments: rawArguments(exec.Arguments),
			Agent: exec.Agent, Token: exec.Token})
		if exec.Token != nil && described.Known {
			if granted := confirmPaths(exec); granted != nil {
				lockVerdicts()
				verdicts[exec.Token] = granted
				unlockVerdicts()
			}
		}
		return next()
	})
	if err != nil {
		guardDisposer.Dispose()
		for index := len(installedDisposers) - 1; index >= 0; index-- {
			installedDisposers[index]()
		}
		return nil
	}
	if !target.Forks.InstallEnforcement(target.ChildSessionID, ceiling) {
		verdictDisposer.Dispose()
		guardDisposer.Dispose()
		return nil
	}
	// One verdict belongs to one execution, so it is dropped as soon as that
	// execution settles.
	resultDisposer, err := tools.OnResult(target.ChildContext, func(exec *tools.ToolExecution, _ tools.ToolExecutionResult) error {
		if exec.Token != nil {
			lockVerdicts()
			delete(verdicts, exec.Token)
			unlockVerdicts()
		}
		return nil
	})
	if err != nil {
		target.Forks.ReleaseEnforcement(target.ChildSessionID)
		verdictDisposer.Dispose()
		guardDisposer.Dispose()
		return nil
	}
	return func() {
		resultDisposer.Dispose()
		lockVerdicts()
		verdicts = map[tools.ToolExecutionToken][]string{}
		unlockVerdicts()
		for index := len(installedDisposers) - 1; index >= 0; index-- {
			installedDisposers[index]()
		}
		verdictDisposer.Dispose()
		guardDisposer.Dispose()
		target.Forks.ReleaseEnforcement(target.ChildSessionID)
	}
}

// assertGranted refuses a resolved target the granted root does not contain.
func assertGranted(filesystem ForkEnforcementFs, root, candidate fs.FsTarget, operation string) error {
	if filesystem.Contains(root, candidate) {
		return nil
	}
	return fs.NewFsError("cannot "+operation+" \""+candidate.DisplayPath+
		"\": it is not inside the workspace this session was granted", "FS_SANDBOX_DENIED", nil)
}

// deploymentTool reads the definition one scope would run for a tool name.
func deploymentTool(service *tools.ToolsService, viewing cordis.Context, name string) *tools.ToolDefinition {
	if service == nil {
		return nil
	}
	if definition, err := service.Get(name, scope.ScopeOf(viewing)); err == nil && definition != nil {
		return definition
	}
	return nil
}

// resolvePolicyValue resolves one Session's policy, nil when it cannot be.
func resolvePolicyValue(resolve func() (sandbox.SandboxExecutionPolicy, error)) (*sandbox.SandboxExecutionPolicy, error) {
	if resolve == nil {
		return nil, nil
	}
	policy, err := resolve()
	if err != nil {
		return nil, err
	}
	return &policy, nil
}

// executionOf builds the fork-tool execution facts one guard reads.
func executionOf(_ json.RawMessage, exec *tools.ToolExecution) ForkToolExecution {
	return ForkToolExecution{Name: exec.Name, Arguments: rawArguments(exec.Arguments), Agent: exec.Agent, Token: exec.Token}
}

// rawArguments exposes one execution's raw arguments to the shared-surface
// readers.
func rawArguments(raw json.RawMessage) any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	decoded, ok := decodeArguments(raw)
	if !ok {
		return map[string]any{}
	}
	return decoded
}

// encodeArguments encodes rewritten arguments for delegation.
func encodeArguments(args map[string]any) ([]byte, error) {
	return json.Marshal(args)
}

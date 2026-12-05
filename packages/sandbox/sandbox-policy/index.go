// Port of DSH packages/sandbox/sandbox-policy/src/index.ts.
//
// The sandbox POLICY home (`ctx.sandboxPolicy`): the single owner of the
// deployment's sandbox fallbacks plus per-session resolution: the file-effect
// SandboxMode, the `workspace-write` root, the explicit extra writable
// directories from configuration and live Session registrations, and the
// override kit (the `sandbox/mode` event, its fold — the `sandboxMode`
// session-projection unit registered here — and its write path).
// Before each agent request the owner also contributes the resolved policy to
// the cache-safe runtime-context snapshot, so replay reconstructs the same
// mode and root the enforcing consumers resolve.
//
// Enforcing filesystem, one-shot bash, and terminal backends read the SAME
// resolved policy here; each backend retains its own enforcement dialect and
// each tool owns its operation-specific denial and escalation guidance.

package sandboxpolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH Context property (`ctx.sandboxPolicy`).
const ServiceName = "sandboxPolicy"

// Key resolves `ctx.sandboxPolicy`.
var Key = cordis.NewServiceKey[*SandboxPolicyService](ServiceName)

// ProjectionKey is the `sandboxMode` projection key (host-only).
const ProjectionKey = "sandboxMode"

// ContextName is the runtime-context contribution.
const ContextName = "sandbox:policy"

// isExecutionWorldPath reports whether a path is usable as an
// execution-world grant: absolute and free of NUL bytes.
func isExecutionWorldPath(path string) bool {
	return filepath.IsAbs(path) && !strings.Contains(path, "\x00")
}

// resolveAdditionalWritableRoots validates and detaches the configured extra
// writable directories, kept in their execution-world spelling (a local host
// must not canonicalize a remote path). nil when no extra grant exists.
func resolveAdditionalWritableRoots(roots []string) ([]string, error) {
	if len(roots) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		if !isExecutionWorldPath(root) {
			return nil, errors.New("sandbox-policy: writable directories must be absolute execution-world paths without NUL bytes")
		}
		if !slices.Contains(out, root) {
			out = append(out, root)
		}
	}
	return out, nil
}

func stringify(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return string(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}

// RenderPolicyContext renders the policy without claiming which capabilities
// are mounted.
func RenderPolicyContext(policy sandbox.SandboxExecutionPolicy) string {
	switch policy.Mode {
	case sandbox.ModeReadOnly:
		return "Current DSH file policy: read-only. Any available operation enforced by the DSH file sandbox cannot modify files in the standing mode. Do not refuse a required modification from this policy alone: try an available tool normally and follow any denial and escalation guidance it returns."
	case sandbox.ModeWorkspaceWrite:
		extra := ""
		if policy.AdditionalWritableRoots != nil {
			extra = " Additional writable directories: " + stringify(policy.AdditionalWritableRoots) + ". On Windows, these additional grants apply to file tools only, not sandboxed processes."
		}
		return "Current DSH file policy: workspace-write. Any available operation enforced by the DSH file sandbox may modify files under the session workspace: " + stringify(policy.WorkspaceRoot) + "." + extra + " Some platform temporary areas may also be writable."
	case sandbox.ModeDangerFullAccess:
		return "Current DSH file policy: danger-full-access. The DSH file sandbox does not restrict file modifications by available operations."
	default:
		panic(fmt.Sprintf("unreachable sandbox mode: %s", policy.Mode))
	}
}

// Config is the plugin config: the deployment's sandbox default. `mode:
// read-only` is the fail-safe default; a deployment that wants a
// workspace-writable agent opts in explicitly. The runner choice is NOT here
// (it is the `ctx.sandbox` provider's config).
type Config struct {
	// Mode is the file-sandbox mode a session starts from.
	Mode sandbox.SandboxMode `json:"mode"`
	// WorkspaceRoot is the absolute fallback root for agentless calls and,
	// without the working-directory service, sessions without a header
	// directory (nil = the process cwd).
	WorkspaceRoot *string `json:"workspaceRoot"`
	// AdditionalWritableRoots are extra physical absolute directories that
	// `workspace-write` may also write under (execution-world paths; the
	// enforcing host rejects missing, non-directory, or symlinked paths). They
	// grant nothing under `read-only`; Windows process confinement ignores
	// them, harness file tools honor them.
	AdditionalWritableRoots []string `json:"additionalWritableRoots"`
}

// ConfigSchema is DSH `SandboxPolicyService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("mode", schemastery.Union("read-only", "workspace-write", "danger-full-access").Default("read-only")),
	schemastery.Field("workspaceRoot", schemastery.String()),
	schemastery.Field("additionalWritableRoots", schemastery.Array(schemastery.String()).Default([]any{})),
)

// SandboxPolicyRequest selects the sandbox policy for one capability call.
type SandboxPolicyRequest struct {
	// Session is the calling session (nil = agentless); its working directory
	// becomes the workspace boundary.
	Session *session.Session
	// Mode is an explicit approved mode override ("" = none), which outranks
	// session policy.
	Mode sandbox.SandboxMode
}

type registration struct{ directory string }

// SandboxPolicyService is `ctx.sandboxPolicy`. It owns the deployment
// default mode, fallback workspace root, session-scoped directory grants,
// and the request-time policy section. Tool layers call Resolve for each
// execution so a session's mode log and working directory travel together
// to every enforcing capability.
type SandboxPolicyService struct {
	// DefaultMode is the deployment default mode — the fallback beneath a
	// session override.
	DefaultMode sandbox.SandboxMode
	// WorkspaceRoot is the absolute `workspace-write` fallback root for calls
	// without a session directory.
	WorkspaceRoot string
	// AdditionalWritableRoots are the extra writable directories shared by
	// every resolved policy (nil = none). Do not mutate.
	AdditionalWritableRoots []string

	ctx    cordis.Context
	handle *sessionprojection.ProjectionHandle[*sandbox.SandboxMode]

	mu            sync.Mutex
	registrations map[*session.Session][]*registration
}

// NewSandboxPolicyService validates config into a service bound to ctx (the
// projection is registered by Plugin.Activate).
func newService(ctx cordis.Context, config Config) (*SandboxPolicyService, error) {
	workspaceRoot := ""
	if config.WorkspaceRoot != nil {
		workspaceRoot = *config.WorkspaceRoot
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		workspaceRoot = cwd
	}
	if !isExecutionWorldPath(workspaceRoot) {
		return nil, errors.New("sandbox-policy: workspace root must be an absolute execution-world path without NUL bytes")
	}
	additional, err := resolveAdditionalWritableRoots(config.AdditionalWritableRoots)
	if err != nil {
		return nil, err
	}
	mode := config.Mode
	if mode == "" {
		mode = sandbox.ModeReadOnly
	}
	return &SandboxPolicyService{
		DefaultMode: mode, WorkspaceRoot: workspaceRoot, AdditionalWritableRoots: additional,
		ctx: ctx, registrations: map[*session.Session][]*registration{},
	}, nil
}

// Resolve resolves the complete policy for one capability call. An approved
// explicit mode outranks the session's last `sandbox/mode` event, which
// outranks the deployment default. A session's working directory is its
// workspace-write boundary, so a Host move of the Session moves the
// boundary; the configured root is the fallback for agentless calls and,
// without the working-directory service, sessions without a header
// directory. Configured extra roots and this Session's active registrations
// are snapshotted together; existing operations and processes keep their
// policy. It fails with *sandbox.SandboxInvalidRootError
// (`SANDBOX_INVALID_ROOT`) when the session's directory is relative or
// contains a NUL byte.
func (s *SandboxPolicyService) Resolve(request SandboxPolicyRequest) (sandbox.SandboxExecutionPolicy, error) {
	sess := request.Session
	additional := s.AdditionalWritableRoots
	if sess != nil {
		s.mu.Lock()
		registered := s.registrations[sess]
		directories := make([]string, 0, len(registered))
		for _, r := range registered {
			directories = append(directories, r.directory)
		}
		s.mu.Unlock()
		if len(directories) > 0 {
			merged, err := resolveAdditionalWritableRoots(append(append([]string{}, s.AdditionalWritableRoots...), directories...))
			if err != nil {
				return sandbox.SandboxExecutionPolicy{}, err
			}
			additional = merged
		}
	}
	mode := request.Mode
	if mode == "" && sess != nil {
		mode, _ = s.OverrideOf(sess)
	}
	if mode == "" {
		mode = s.DefaultMode
	}
	root, err := s.sessionWorkspaceRoot(sess)
	if err != nil {
		return sandbox.SandboxExecutionPolicy{}, err
	}
	policy := sandbox.SandboxExecutionPolicy{Mode: mode, WorkspaceRoot: root}
	if additional != nil {
		policy.AdditionalWritableRoots = append([]string{}, additional...)
	}
	if sess != nil {
		policy.SessionID = string(sess.ID())
	}
	return policy, nil
}

// sessionWorkspaceRoot is the workspace-write boundary: the session's
// directory from the working-directory service; without that service its
// header directory, else the configured root.
func (s *SandboxPolicyService) sessionWorkspaceRoot(sess *session.Session) (string, error) {
	if sess == nil {
		return s.WorkspaceRoot, nil
	}
	var cwd string
	if directories, ok := cordis.Get(s.ctx, workingdirectory.Key); ok && directories != nil {
		cwd = directories.Get(sess)
	} else {
		cwd = sess.Header().Cwd
	}
	if cwd == "" {
		return s.WorkspaceRoot, nil
	}
	if !isExecutionWorldPath(cwd) {
		return "", sandbox.NewSandboxInvalidRootError(cwd, "the Session working directory must be an absolute execution-world path without NUL bytes", "sandbox workspace root")
	}
	return cwd, nil
}

// RegisterWritableRoot permits writes under one directory in this Session's
// future workspace-write operations. owner (the calling context) owns the
// effect; disposal removes only this registration. Other grants to the
// directory remain effective. Existing operations and persistent processes
// retain their resolved permissions. Grants are runtime-only and must be
// registered again after resume or fork. On Windows, only harness file
// tools honor extra grants. It fails when the directory is relative or
// contains a NUL byte.
func (s *SandboxPolicyService) RegisterWritableRoot(owner cordis.Context, sess *session.Session, directory string) (*cordis.Disposer, error) {
	if _, err := resolveAdditionalWritableRoots([]string{directory}); err != nil {
		return nil, err
	}
	return owner.EffectLabeled("sandboxPolicy.registerWritableRoot()", func() cordis.Effect {
		entry := &registration{directory: directory}
		s.mu.Lock()
		s.registrations[sess] = append(s.registrations[sess], entry)
		s.mu.Unlock()
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			remaining := slices.DeleteFunc(s.registrations[sess], func(r *registration) bool { return r == entry })
			if len(remaining) == 0 {
				delete(s.registrations, sess)
			} else {
				s.registrations[sess] = remaining
			}
		})}
	})
}

// OverrideOf reads the session override without applying the deployment
// default; ok false without one.
func (s *SandboxPolicyService) OverrideOf(sess *session.Session) (sandbox.SandboxMode, bool) {
	state := s.handle.StateOf(sess)
	if state == nil {
		return "", false
	}
	return *state, true
}

func decodeModeState(raw json.RawMessage) (*sandbox.SandboxMode, error) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	var mode sandbox.SandboxMode
	if err := json.Unmarshal(raw, &mode); err != nil || !slices.Contains(SANDBOX_MODES, mode) {
		return nil, errors.New("sandboxMode: invalid sandbox mode")
	}
	return &mode, nil
}

// ModeDefinition is the `sandboxMode` projection unit (state equals the
// public shape: a mode or null).
func ModeDefinition() sessionprojection.ProjectionDefinition[*sandbox.SandboxMode] {
	return sessionprojection.ProjectionDefinition[*sandbox.SandboxMode]{
		Key:          ProjectionKey,
		StateVersion: 1,
		StateSchema:  decodeModeState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *sandbox.SandboxMode {
			return nil
		},
		Apply: func(state *sandbox.SandboxMode, event session.SessionEvent) *sandbox.SandboxMode {
			if event.Type != EventMode {
				return state
			}
			data, err := session.DecodeData[ModeData](event)
			if err != nil {
				return state
			}
			mode := data.Mode
			return &mode
		},
	}
}

// Plugin is the `@deepseek-ai/dsh-sandbox-policy` Loader row: it provides
// `ctx.sandboxPolicy`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "sandbox-policy" }

// Inject is DSH `static inject = ['sessionProjections']`.
func (*Plugin) Inject() []string { return []string{sessionprojection.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin: it registers the `sandboxMode`
// projection, contributes `sandbox:policy` while `systemPrompt` is
// available, and provides `ctx.sandboxPolicy`.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if value == nil {
		value = map[string]any{}
	}
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	service, err := newService(ctx, config)
	if err != nil {
		return err
	}
	handle, err := sessionprojection.Register(ctx, ModeDefinition())
	if err != nil {
		return err
	}
	service.handle = handle
	if _, err := ctx.Inject([]string{systemprompt.ServiceName}, func(scope cordis.Context) error {
		prompt, err := scope.Require(systemprompt.Key)
		if err != nil {
			return err
		}
		_, err = prompt.Context(scope, systemprompt.PromptContext{
			Name:  ContextName,
			Order: prompt.GetContextOrder("SANDBOX_POLICY"),
			TextFunc: func(actx *systemprompt.AssembleContext) string {
				agent, ok := coreagent.AssemblyAgent(actx)
				if !ok {
					return ""
				}
				policy, err := service.Resolve(SandboxPolicyRequest{Session: agent.Session()})
				if err != nil {
					panic(err)
				}
				return RenderPolicyContext(policy)
			},
		})
		return err
	}); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// Port of DSH packages/fs/tool-fs/src/sandbox.ts.
//
// The sandbox-escalation API shared by the mutating tools: the per-call
// policy resolution, the advertised escalation fields, and the denial-marker
// mapping — all delegating the vocabulary and the fail-closed approval
// sequence to the sandbox seam, so bash and fs escalate identically. Built
// ONCE per plugin from `ctx.fs.sandboxMode` and shared by every mutating tool.

package toolfs

import (
	"errors"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

// FsEscalationArgs are the two escalation arguments a mutating tool may
// carry (advertised only under a confining backend); nil = absent.
type FsEscalationArgs struct {
	SandboxPermissions *string `json:"sandbox_permissions,omitempty"`
	Justification      *string `json:"justification,omitempty"`
}

// FsSandboxController is the filesystem escalation API: advertisement
// gating, per-call policy resolution, the one-approved wider retry, and
// denial-marker mapping.
type FsSandboxController struct {
	// EscalationModes are the escalation targets this composition advertises
	// (empty when no confining backend is mounted).
	EscalationModes []sandbox.SandboxMode
	ctx             cordis.Context
	policy          *sandboxpolicy.SandboxPolicyService
}

// NewFsSandboxController builds the controller from the mounted filesystem's
// sandbox mode; a confining filesystem requires `ctx.sandboxPolicy`.
func NewFsSandboxController(ctx cordis.Context, fs dshfs.FileSystem) (*FsSandboxController, error) {
	controller := &FsSandboxController{ctx: ctx, EscalationModes: []sandbox.SandboxMode{}}
	if fs.SandboxMode() == "" {
		return controller, nil
	}
	controller.EscalationModes = append([]sandbox.SandboxMode{}, sandbox.ESCALATION_TARGETS...)
	policy, ok := cordis.Get(ctx, sandboxpolicy.Key)
	if !ok || policy == nil {
		return nil, errors.New("tool-fs: the mounted filesystem confines but ctx.sandboxPolicy is missing")
	}
	controller.policy = policy
	return controller, nil
}

// SchemaFields are the escalation parameter specs for a mutating tool; call
// only under a confining backend.
func (c *FsSandboxController) SchemaFields() tools.ParameterSchemaSpec {
	modes := make([]any, len(c.EscalationModes))
	for i, mode := range c.EscalationModes {
		modes[i] = mode
	}
	return tools.ParameterSchemaSpec{
		tools.Prop("sandbox_permissions", tools.ValueSchemaSpec{
			Type: "string", Enum: modes, Description: sandbox.SandboxPermissionsDescription("operation"),
		}),
		tools.Prop("justification", tools.ValueSchemaSpec{
			Type: "string",
			Description: "Required with sandbox_permissions: one sentence for the user explaining " +
				"why this exact file operation needs the wider access. Use the language of the user’s current request.",
		}),
	}
}

// parameters appends the escalation fields when a confining backend is mounted.
func (c *FsSandboxController) parameters(base tools.ParameterSchemaSpec) tools.ParameterSchemaSpec {
	if len(c.EscalationModes) > 0 {
		return append(base, c.SchemaFields()...)
	}
	return base
}

// approvalAdapter routes sandbox escalation asks through ctx.approval.
type approvalAdapter struct{ service *userapproval.ApprovalService }

func (a approvalAdapter) Request(req sandbox.EscalationRequestArgs) (sandbox.EscalationOutcome, error) {
	agent, _ := req.Agent.(coreagent.Agent)
	reason := req.Reason
	outcome, err := a.service.Request(userapproval.ApprovalRequest{
		Agent: agent, ToolName: req.ToolName, CallID: llm.ToolCallID(req.CallID),
		Reason: &reason, DisplayReason: req.DisplayReason, Signal: req.Signal,
	})
	return sandbox.EscalationOutcome(outcome), err
}

// ResolvePolicy returns the policy to stamp onto this mutation: an approved
// escalation grant (a strictly wider retry resolved through ctx.approval
// before anything executes), else the Session's standing mode; nil for an
// unsandboxed backend.
func (c *FsSandboxController) ResolvePolicy(toolName string, args FsEscalationArgs, exec *tools.ToolExecution) (*sandbox.SandboxExecutionPolicy, error) {
	if len(c.EscalationModes) == 0 && (args.SandboxPermissions != nil || (args.Justification != nil && strings.TrimSpace(*args.Justification) != "")) {
		return nil, tools.NewToolArgsError([]string{"sandbox_permissions and justification are not available in this composition (no sandboxing filesystem to escalate)"})
	}
	var standing *sandbox.SandboxExecutionPolicy
	if c.policy != nil {
		request := sandboxpolicy.SandboxPolicyRequest{}
		if exec.Agent != nil {
			request.Session = exec.Agent.Session()
		}
		resolved, err := c.policy.Resolve(request)
		if err != nil {
			return nil, err
		}
		standing = &resolved
	}
	if args.SandboxPermissions != nil && standing != nil && *args.SandboxPermissions == standing.Mode {
		return standing, nil
	}
	justification := args.Justification
	if args.SandboxPermissions == nil && args.Justification != nil && strings.TrimSpace(*args.Justification) == "" {
		justification = nil
	}
	if err := sandbox.ValidateEscalationArgs(args.SandboxPermissions, justification); err != nil {
		return nil, err
	}
	if args.SandboxPermissions == nil || args.Justification == nil {
		return standing, nil
	}
	approval := sandbox.EscalationApproval{CallID: string(exec.CallID), ToolName: toolName, Signal: exec.Signal}
	if service, ok := cordis.Get(c.ctx, userapproval.Key); ok && service != nil {
		approval.Approver = approvalAdapter{service}
	}
	if exec.Agent != nil {
		approval.Agent = exec.Agent
	}
	mode, err := sandbox.ApproveEscalation(sandbox.EscalationRequest{
		RequestedMode: *args.SandboxPermissions, Justification: *args.Justification,
		EffectiveMode: standing.Mode, Subject: "operation",
	}, approval)
	if err != nil {
		return nil, err
	}
	granted := *standing
	granted.Mode = mode
	return &granted, nil
}

// MapError maps a thrown provider error for the model: FS_SANDBOX_DENIED
// becomes an FsError whose text is the shared `[sandbox: …]` denial marker
// plus the same-turn escalation hint, keeping the code. Any other error
// passes through unchanged.
func (c *FsSandboxController) MapError(err error, policy *sandbox.SandboxExecutionPolicy) error {
	fsErr, ok := asFsError(err)
	if !ok || fsErr.Code != "FS_SANDBOX_DENIED" {
		return err
	}
	mode := ""
	if policy != nil {
		mode = policy.Mode
	}
	return dshfs.NewFsError(sandbox.SandboxDenialMarker(mode)+"\n"+sandbox.EscalationHintMarker("operation"), "FS_SANDBOX_DENIED", err)
}

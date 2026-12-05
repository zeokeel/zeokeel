// Port of DSH packages/fs/fs-sandbox/src/index.ts.
//
// SandboxedFileSystem: the sandbox-enforcing implementation of the
// @deepseek-ai/dsh-fs Service Definition. It embeds LocalFileSystem so all
// text-storage mechanics — resolve, stat, read/stream, list, the atomic write
// and the read-match-write edit critical section — are the local
// implementation's, verbatim; this package adds only the per-call POLICY
// fence on all six mutations. Reads pass through untouched: every mode
// permits reading.
//
// The fence is a policy check in TRUSTED code over a MODEL-CONTROLLED path,
// NOT a kernel boundary. The residual TOCTOU (an ancestor symlink swapped
// between the containment re-check and the syscall) is narrowed by
// re-canonicalizing immediately before delegating and is accepted for this
// threat model.
//
// Per-call policy: `read-only` denies every mutation; `workspace-write`
// allows a mutation only when the target canonicalizes under the policy's
// workspace root, an explicit additional writable root, or a platform temp
// area from the shared `writableRoots` policy; `danger-full-access`
// delegates unfenced. A denial is the structured FS_SANDBOX_DENIED.

package fssandbox

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config is the local backend's knobs verbatim (`cwd` resolution default and
// `diffBasisMaxBytes`). The sandbox default (mode + `workspace-write`
// fallback root) is NOT here — `sandboxPolicy` resolves each calling session.
type Config = fslocal.Config

// ConfigSchema is fs-local's schema.
var ConfigSchema = fslocal.ConfigSchema

// SandboxedFileSystem is the sandbox-enforcing filesystem backend. It
// registers as `ctx.fs` (loading it INSTEAD OF dsh-fs-local, together with a
// `sandboxPolicy`, is the whole swap). Its configured default mode is the
// capability fact exposed by SandboxMode; dsh-tool-fs resolves each session's
// mode and cwd into a policy for every mutation, while an approved
// escalation may stamp a strictly wider mode for one call.
type SandboxedFileSystem struct {
	*fslocal.LocalFileSystem

	policy      *sandboxpolicy.SandboxPolicyService
	defaultMode sandbox.SandboxMode
}

var _ dshfs.FileSystem = (*SandboxedFileSystem)(nil)

// NewSandboxedFileSystem builds the backend over a new LocalFileSystem.
func NewSandboxedFileSystem(ctx cordis.Context, config Config, policy *sandboxpolicy.SandboxPolicyService) (*SandboxedFileSystem, error) {
	local, err := fslocal.NewLocalFileSystem(ctx, config)
	if err != nil {
		return nil, err
	}
	return &SandboxedFileSystem{LocalFileSystem: local, policy: policy, defaultMode: policy.DefaultMode}, nil
}

// SandboxMode is the deployment default mode — the capability fact the tool
// layer reads to advertise escalation.
func (s *SandboxedFileSystem) SandboxMode() sandbox.SandboxMode { return s.defaultMode }

// WriteText fences the write by the per-call policy (nil = the deployment
// fallback), then delegates to the inherited atomic write.
func (s *SandboxedFileSystem) WriteText(ctx context.Context, target dshfs.FsTarget, content string, expected *dshfs.FsWriteIntent, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
	checked, err := s.checkedTarget(ctx, target, sandboxPolicy)
	if err != nil {
		return dshfs.FsWriteOutcome{}, err
	}
	return s.LocalFileSystem.WriteText(ctx, checked, content, expected, nil)
}

// WriteBytes fences the byte write, then delegates to the inherited atomic write.
func (s *SandboxedFileSystem) WriteBytes(ctx context.Context, target dshfs.FsTarget, data []byte, expected *dshfs.FsWriteIntent, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteBytesOutcome, error) {
	checked, err := s.checkedTarget(ctx, target, sandboxPolicy)
	if err != nil {
		return dshfs.FsWriteBytesOutcome{}, err
	}
	return s.LocalFileSystem.WriteBytes(ctx, checked, data, expected, nil)
}

// EditText fences the edit, then delegates to the inherited atomic edit.
func (s *SandboxedFileSystem) EditText(ctx context.Context, target dshfs.FsTarget, edit dshfs.FsEditRequest, expected *dshfs.FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	checked, err := s.checkedTarget(ctx, target, sandboxPolicy)
	if err != nil {
		return dshfs.FsEditOutcome{}, err
	}
	return s.LocalFileSystem.EditText(ctx, checked, edit, expected, nil)
}

// PatchText fences the mutation before delegating to the local provider.
func (s *SandboxedFileSystem) PatchText(ctx context.Context, target dshfs.FsTarget, hunks []fspatch.PatchHunk, expected *dshfs.FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	checked, err := s.checkedTarget(ctx, target, sandboxPolicy)
	if err != nil {
		return dshfs.FsEditOutcome{}, err
	}
	return s.LocalFileSystem.PatchText(ctx, checked, hunks, expected, nil)
}

// DeleteFile fences the mutation before delegating to the local provider.
func (s *SandboxedFileSystem) DeleteFile(ctx context.Context, target dshfs.FsTarget, expected *dshfs.FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsDeleteOutcome, error) {
	checked, err := s.checkedTarget(ctx, target, sandboxPolicy)
	if err != nil {
		return dshfs.FsDeleteOutcome{}, err
	}
	return s.LocalFileSystem.DeleteFile(ctx, checked, expected, nil)
}

// MoveFile fences both ends before delegating to the local provider.
func (s *SandboxedFileSystem) MoveFile(ctx context.Context, source, destination dshfs.FsTarget, options dshfs.MoveOptions, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
	checkedSource, err := s.checkedTarget(ctx, source, sandboxPolicy)
	if err != nil {
		return dshfs.FsMoveOutcome{}, err
	}
	checkedDestination, err := s.checkedTarget(ctx, destination, sandboxPolicy)
	if err != nil {
		return dshfs.FsMoveOutcome{}, err
	}
	return s.LocalFileSystem.MoveFile(ctx, checkedSource, checkedDestination, options, nil)
}

// checkedTarget enforces the per-call policy against target and returns the
// EXACT target the mutation must use, so the checked identity is the mutated
// one. `read-only` denies; `workspace-write` re-canonicalizes NOW, requires
// containment under a writable root, and returns THAT fresh target;
// `danger-full-access` returns the caller's target unfenced.
func (s *SandboxedFileSystem) checkedTarget(ctx context.Context, target dshfs.FsTarget, sandboxPolicy *sandbox.SandboxExecutionPolicy) (dshfs.FsTarget, error) {
	var policy sandbox.SandboxExecutionPolicy
	if sandboxPolicy != nil {
		policy = *sandboxPolicy
	} else {
		resolved, err := s.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{})
		if err != nil {
			return dshfs.FsTarget{}, err
		}
		policy = resolved
	}
	switch policy.Mode {
	case sandbox.ModeDangerFullAccess:
		return target, nil
	case sandbox.ModeReadOnly:
		return dshfs.FsTarget{}, dshfs.NewFsError(fmt.Sprintf("cannot write %q: file access denied under read-only mode", target.DisplayPath), "FS_SANDBOX_DENIED", nil)
	}
	// workspace-write: containment on the FRESH canonical path, and the
	// mutation delegates with THIS fresh target — never the stale one.
	fresh, err := s.Resolve(ctx, target.DisplayPath, dshfs.ResolveOptions{})
	if err != nil {
		return dshfs.FsTarget{}, err
	}
	roots, err := sandbox.WritableRoots(policy)
	if err != nil {
		return dshfs.FsTarget{}, err
	}
	for _, root := range roots {
		contained, err := IsPathUnder(string(fresh.TargetKey), root, DefaultCaseSensitive)
		if err != nil {
			return dshfs.FsTarget{}, err
		}
		if contained {
			return fresh, nil
		}
	}
	return dshfs.FsTarget{}, dshfs.NewFsError(fmt.Sprintf("cannot write %q: file access denied under workspace-write mode", target.DisplayPath), "FS_SANDBOX_DENIED", nil)
}

// Plugin is the Loader row `@deepseek-ai/dsh-fs-sandbox` (DSH default export
// SandboxedFileSystem, inject ['sandboxPolicy']).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "SandboxedFileSystem" }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return []string{sandboxpolicy.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate validates the config and provides `ctx.fs`.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	policy, err := ctx.Require(sandboxpolicy.Key)
	if err != nil {
		return err
	}
	sandboxed, err := NewSandboxedFileSystem(ctx, config, policy)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(sandboxed))
	return err
}
